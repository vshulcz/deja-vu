package atomicfile

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"
)

func makeSetgidDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o770); err != nil {
		t.Fatal(err)
	}
	// On BSD/macOS under /tmp, directories inherit wheel so chmod strips S_ISGID
	// unless group matches the effective gid first.
	_ = os.Chown(dir, -1, os.Getegid())
	if err := os.Chmod(dir, 0o770|os.ModeSetgid); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&os.ModeSetgid == 0 {
		t.Skip("filesystem does not preserve setgid bit")
	}
}

func TestSharedGroupArbitrarySidecarSuffixes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX setgid bits are not modeled on Windows")
	}
	dir := filepath.Join(t.TempDir(), "team", "index.db")
	makeSetgidDir(t, dir)
	t.Setenv("DEJA_SHARED_GROUP", "")

	shouldShare := []string{
		dir + ".tip",
		dir + ".release",
		dir + ".lastversion",
		dir + ".lastimport",
		dir + ".embed-batch",
		dir + ".vault.wiping",
		filepath.Join(dir+".deferred", "s1", "item"),
		dir + ".brandnew.sub.ext",
		filepath.Join(dir, "buckets", "sub", "01.bin"),
	}
	for _, p := range shouldShare {
		if !SharedGroup(p) {
			t.Errorf("SharedGroup(%q) = false, want true", p)
		}
	}

	unrelated := filepath.Join(filepath.Dir(dir), "unrelated.txt")
	if SharedGroup(unrelated) {
		t.Errorf("SharedGroup(%q) = true, want false", unrelated)
	}
}

type failOnCall struct {
	target int32
	calls  atomic.Int32
	err    error
}

func (f *failOnCall) hit() error {
	if int(f.calls.Add(1)) == int(f.target) {
		return f.err
	}
	return nil
}

func withFaultAt(t *testing.T, target int32, err error) *failOnCall {
	t.Helper()
	f := &failOnCall{target: target, err: err}
	base := defaultSysOps()
	patched := sysOps{
		createTemp: func(dir, pattern string) (*os.File, error) {
			if e := f.hit(); e != nil {
				return nil, e
			}
			return base.createTemp(dir, pattern)
		},
		write: func(file *os.File, b []byte) (int, error) {
			if e := f.hit(); e != nil {
				return 0, e
			}
			return base.write(file, b)
		},
		sync: func(file *os.File) error {
			if e := f.hit(); e != nil {
				return e
			}
			return base.sync(file)
		},
		close: func(file *os.File) error {
			if e := f.hit(); e != nil {
				_ = base.close(file)
				return e
			}
			return base.close(file)
		},
		chmod: func(name string, mode os.FileMode) error {
			if e := f.hit(); e != nil {
				return e
			}
			return base.chmod(name, mode)
		},
		rename: func(oldpath, newpath string) error {
			if e := f.hit(); e != nil {
				return e
			}
			return base.rename(oldpath, newpath)
		},
		remove: func(name string) error {
			if e := f.hit(); e != nil {
				return e
			}
			return base.remove(name)
		},
	}
	orig := ops
	ops = patched
	t.Cleanup(func() { ops = orig })
	return f
}

func TestWriteSyncAndStageFaultInjection(t *testing.T) {
	t.Setenv("DEJA_SHARED_GROUP", "1")
	simulated := errors.New("injected io failure")

	cases := []struct {
		name string
		run  func(storeDir, target string) error
	}{
		{
			name: "WriteSync",
			run: func(_ string, target string) error {
				return WriteSync(target, []byte("v2-clean"), 0o600)
			},
		},
		{
			name: "StageCommit",
			run: func(_ string, target string) error {
				s, err := Stage(target, 0o600, true, func(w io.Writer) error {
					_, wErr := w.Write([]byte("v2-clean"))
					return wErr
				})
				if err != nil {
					return err
				}
				if err := s.Commit(); err != nil {
					s.Abort()
					return err
				}
				return nil
			},
		},
		{
			name: "StoreWriteSidecar",
			run: func(storeDir, _ string) error {
				st := NewStore(storeDir)
				return st.WriteSidecar(".side", []byte("v2-clean"))
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for k := int32(1); k <= 12; k++ {
				root := t.TempDir()
				storeDir := filepath.Join(root, "index.db")
				if err := MkdirSharedAll(storeDir); err != nil {
					t.Fatal(err)
				}
				target := filepath.Join(root, "target.dat")
				if tc.name == "StoreWriteSidecar" {
					target = storeDir + ".side"
				}
				if err := WriteSync(target, []byte("v1-clean"), 0o600); err != nil {
					t.Fatal(err)
				}

				fault := withFaultAt(t, k, simulated)
				err := tc.run(storeDir, target)
				totalOps := fault.calls.Load()

				if k <= totalOps && err == nil {
					t.Fatalf("k=%d (totalOps=%d): expected error, got nil", k, totalOps)
				}
				if err != nil {
					got, rErr := os.ReadFile(target)
					if rErr != nil {
						t.Fatalf("k=%d: read original target: %v", k, rErr)
					}
					if !bytes.Equal(got, []byte("v1-clean")) {
						t.Fatalf("k=%d: corrupted target = %q, want v1-clean", k, got)
					}
					leftTemps(t, filepath.Dir(target))
					continue
				}

				// Beyond the last syscall step, the operation completes cleanly.
				got, rErr := os.ReadFile(target)
				if rErr != nil {
					t.Fatalf("k=%d: read committed target: %v", k, rErr)
				}
				if !bytes.Equal(got, []byte("v2-clean")) {
					t.Fatalf("k=%d: committed target = %q, want v2-clean", k, got)
				}
				if runtime.GOOS != "windows" {
					fi, sErr := os.Stat(target)
					if sErr != nil {
						t.Fatal(sErr)
					}
					if fi.Mode().Perm() != 0o660 {
						t.Fatalf("k=%d: perm = %v, want 0660", k, fi.Mode().Perm())
					}
				}
				leftTemps(t, filepath.Dir(target))
				break
			}
		})
	}
}

func TestRecoverPendingKeepsMarkerOnFailureAndRemovesOnSuccess(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "append.pending")

	// Missing marker is a clean no-op.
	called := false
	if err := RecoverPending(marker, func([]byte) error {
		called = true
		return nil
	}); err != nil {
		t.Fatalf("RecoverPending missing marker = %v", err)
	}
	if called {
		t.Fatal("RecoverPending invoked callback on missing marker")
	}

	if err := WritePending(marker, []byte("128")); err != nil {
		t.Fatalf("WritePending = %v", err)
	}

	// Failure inside apply must keep marker on disk.
	boom := errors.New("truncate busy")
	err := RecoverPending(marker, func(payload []byte) error {
		if string(payload) != "128" {
			t.Fatalf("payload = %q, want 128", payload)
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("RecoverPending error = %v, want %v", err, boom)
	}
	got, rErr := os.ReadFile(marker)
	if rErr != nil || string(got) != "128" {
		t.Fatalf("marker after failed apply = (%q, %v), want 128", got, rErr)
	}

	// Remove failure keeps marker and returns remove error so next pass retries.
	rmErr := errors.New("unlink busy")
	orig := ops
	patched := defaultSysOps()
	patched.remove = func(string) error { return rmErr }
	ops = patched
	err = RecoverPending(marker, func([]byte) error { return nil })
	ops = orig
	if !errors.Is(err, rmErr) {
		t.Fatalf("RecoverPending remove failure = %v, want %v", err, rmErr)
	}
	if _, sErr := os.Stat(marker); sErr != nil {
		t.Fatalf("marker disappeared despite remove failure: %v", sErr)
	}

	// Clean apply removes marker.
	var parsed int64
	if err := RecoverPending(marker, func(payload []byte) error {
		v, pErr := strconv.ParseInt(string(payload), 10, 64)
		parsed = v
		return pErr
	}); err != nil {
		t.Fatalf("RecoverPending clean = %v", err)
	}
	if parsed != 128 {
		t.Fatalf("parsed = %d, want 128", parsed)
	}
	if _, sErr := os.Stat(marker); !os.IsNotExist(sErr) {
		t.Fatalf("marker still exists after clean recovery: %v", sErr)
	}
}
