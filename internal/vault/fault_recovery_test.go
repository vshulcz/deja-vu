package vault

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
)

func seedPlaintextStoreForFaultTest(t *testing.T, indexDir string) (wantRecords, wantSidecar, wantPrompt string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(indexDir, "buckets"), 0o770); err != nil {
		t.Fatal(err)
	}
	wantRecords = "fault-test-records-payload"
	wantSidecar = "{\"session\":\"fault-test\"}\n"
	wantPrompt = `{"prompt":"cached"}`

	if err := os.WriteFile(filepath.Join(indexDir, "records.bin"), []byte(wantRecords), 0o660); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(indexDir, "manifest.json"), []byte(`{"v":1}`), 0o660); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(indexDir+".injections.jsonl", []byte(wantSidecar), 0o660); err != nil {
		t.Fatal(err)
	}
	cacheDir, _ := promptCacheTargets(indexDir)
	if cacheDir == "" {
		t.Fatal("expected promptCacheTargets to resolve cacheDir under test cache root")
	}
	sub := filepath.Join(cacheDir, "sub")
	if err := os.MkdirAll(sub, 0o770); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, "entry.json"), []byte(wantPrompt), 0o660); err != nil {
		t.Fatal(err)
	}
	return wantRecords, wantSidecar, wantPrompt
}

func TestSealAndOpenTreeInterruptedStepsAndSharedGroup(t *testing.T) {
	t.Run("SharedGroupPreservedOnSealAndOpenTree", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX group permissions are not modeled on Windows")
		}
		indexDir, _ := withTestVaultEnv(t)
		t.Setenv("DEJA_SHARED_GROUP", "1")
		ClearCache()
		t.Cleanup(ClearCache)

		wantRecords, wantSidecar, wantPrompt := seedPlaintextStoreForFaultTest(t, indexDir)
		dek := make([]byte, 32)
		if _, err := rand.Read(dek); err != nil {
			t.Fatal(err)
		}
		defer clear(dek)

		if err := SealTree(indexDir, dek); err != nil {
			t.Fatalf("SealTree: %v", err)
		}
		archPath := ArchivePath(indexDir)
		afi, err := os.Stat(archPath)
		if err != nil {
			t.Fatalf("stat archive: %v", err)
		}
		if perm := afi.Mode().Perm(); perm != 0o660 {
			t.Fatalf("archive mode = %04o, want 0660", perm)
		}

		if err := OpenTree(indexDir, dek); err != nil {
			t.Fatalf("OpenTree: %v", err)
		}

		for _, dir := range []string{
			indexDir,
			filepath.Join(indexDir, "buckets"),
			filepath.Join(filepath.Dir(indexDir), "deja-vu"),
			filepath.Join(filepath.Dir(indexDir), "deja-vu", "sub"),
		} {
			di, err := os.Stat(dir)
			if err != nil {
				t.Fatalf("stat restored dir %s: %v", dir, err)
			}
			if !di.IsDir() || di.Mode().Perm()&0o070 != 0o070 {
				t.Errorf("restored dir %s mode = %v, want group rwx (0o070)", dir, di.Mode())
			}
		}

		for _, tc := range []struct {
			path string
			want string
		}{
			{filepath.Join(indexDir, "records.bin"), wantRecords},
			{indexDir + ".injections.jsonl", wantSidecar},
			{filepath.Join(filepath.Dir(indexDir), "deja-vu", "sub", "entry.json"), wantPrompt},
		} {
			fi, err := os.Stat(tc.path)
			if err != nil {
				t.Fatalf("stat restored file %s: %v", tc.path, err)
			}
			if fi.Mode().Perm()&0o060 != 0o060 {
				t.Errorf("restored file %s mode = %04o, want group rw (0o060)", tc.path, fi.Mode().Perm())
			}
			got, err := os.ReadFile(tc.path)
			if err != nil || string(got) != tc.want {
				t.Errorf("restored file %s = %q (%v), want %q", tc.path, got, err, tc.want)
			}
		}
	})

	t.Run("TransientRenameRefusalRetriesViaAtomicfileAndLeavesNoTemps", func(t *testing.T) {
		indexDir, _ := withTestVaultEnv(t)
		ClearCache()
		t.Cleanup(ClearCache)

		wantRecords, wantSidecar, wantPrompt := seedPlaintextStoreForFaultTest(t, indexDir)
		dek := make([]byte, 32)
		if _, err := rand.Read(dek); err != nil {
			t.Fatal(err)
		}
		defer clear(dek)

		var sealHookCalls atomic.Int32
		restore := atomicfile.SetPublishHookForTest(func(oldpath, newpath string, realRename func(string, string) error) error {
			n := sealHookCalls.Add(1)
			// Refuse the first two renames with Windows ERROR_ACCESS_DENIED (5).
			if n <= 2 {
				return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: syscall.Errno(5)}
			}
			return realRename(oldpath, newpath)
		})
		t.Cleanup(restore)

		if err := SealTree(indexDir, dek); err != nil {
			t.Fatalf("SealTree with transient rename refusal: %v", err)
		}
		if sealHookCalls.Load() < 3 {
			t.Fatalf("SealTree rename calls via atomicfile = %d, want >= 3 (2 refusals + retry)", sealHookCalls.Load())
		}

		// Reset refusal counter so OpenTree also exercises transient sharing refusal on sidecar publish.
		var openHookCalls atomic.Int32
		restoreOpen := atomicfile.SetPublishHookForTest(func(oldpath, newpath string, realRename func(string, string) error) error {
			n := openHookCalls.Add(1)
			if n <= 2 {
				return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: syscall.Errno(5)}
			}
			return realRename(oldpath, newpath)
		})
		t.Cleanup(restoreOpen)

		if err := OpenTree(indexDir, dek); err != nil {
			t.Fatalf("OpenTree with transient rename refusal: %v", err)
		}
		if openHookCalls.Load() < 3 {
			t.Fatalf("OpenTree rename calls via atomicfile = %d, want >= 3 (2 refusals + retry)", openHookCalls.Load())
		}

		if got, err := os.ReadFile(filepath.Join(indexDir, "records.bin")); err != nil || string(got) != wantRecords {
			t.Fatalf("records.bin = %q (%v), want %q", got, err, wantRecords)
		}
		if got, err := os.ReadFile(indexDir + ".injections.jsonl"); err != nil || string(got) != wantSidecar {
			t.Fatalf("sidecar = %q (%v), want %q", got, err, wantSidecar)
		}
		if got, err := os.ReadFile(filepath.Join(filepath.Dir(indexDir), "deja-vu", "sub", "entry.json")); err != nil || string(got) != wantPrompt {
			t.Fatalf("prompt cache = %q (%v), want %q", got, err, wantPrompt)
		}

		parent := filepath.Dir(indexDir)
		for _, pat := range []string{"*.tmp*", ".*.tmp-*", ".vault-unpack-*"} {
			matches, err := filepath.Glob(filepath.Join(parent, pat))
			if err != nil {
				t.Fatal(err)
			}
			if len(matches) != 0 {
				t.Errorf("leftover temp files matching %s in %s: %v", pat, parent, matches)
			}
		}
	})
}

func TestValidateArchiveEntrySizeAllowsLargeEntryBoundedByArchive(t *testing.T) {
	const overOldCap = int64(600 << 20)
	if err := validateArchiveEntrySize("records.bin", overOldCap, overOldCap+1024); err != nil {
		t.Fatalf("expected entry within archive size to pass: %v", err)
	}
	if err := validateArchiveEntrySize("records.bin", overOldCap+1024, overOldCap); err == nil {
		t.Fatal("expected entry larger than archive size to fail")
	}
	if err := validateArchiveEntrySize("records.bin", -1, 1024); err == nil {
		t.Fatal("expected negative entry size to fail")
	}
}

func TestSealTreeVerificationFailureLeavesPlaintextIntact(t *testing.T) {
	indexDir, _ := withTestVaultEnv(t)
	ClearCache()
	t.Cleanup(ClearCache)

	wantRecords, wantSidecar, _ := seedPlaintextStoreForFaultTest(t, indexDir)
	dek := make([]byte, 32)
	if _, err := rand.Read(dek); err != nil {
		t.Fatal(err)
	}
	defer clear(dek)

	oldVerify := verifyArchiveFn
	verifyArchiveFn = func(_ string, _ []byte) error {
		return errors.New("injected verify failure")
	}
	t.Cleanup(func() { verifyArchiveFn = oldVerify })

	if err := SealTree(indexDir, dek); err == nil {
		t.Fatal("SealTree succeeded despite staged archive verification failure")
	}
	if _, err := os.Stat(ArchivePath(indexDir)); !os.IsNotExist(err) {
		t.Fatalf("archive should not exist after failed verification, stat err = %v", err)
	}
	if _, err := os.Stat(sealPendingPath(indexDir)); !os.IsNotExist(err) {
		t.Fatalf("pending marker should not exist after failed verification, stat err = %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(indexDir, "records.bin")); err != nil || string(got) != wantRecords {
		t.Fatalf("records.bin = %q (%v), want %q", got, err, wantRecords)
	}
	if got, err := os.ReadFile(indexDir + ".injections.jsonl"); err != nil || string(got) != wantSidecar {
		t.Fatalf("sidecar = %q (%v), want %q", got, err, wantSidecar)
	}
}
