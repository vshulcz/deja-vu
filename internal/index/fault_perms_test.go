package index

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func makeSetgidIndexDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o770); err != nil {
		t.Fatal(err)
	}
	// On BSD/macOS under /tmp, new directories inherit wheel so chmod strips
	// S_ISGID unless the directory group matches the effective gid first.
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

func TestSharedGroupCoversTombstoneMirrorAndArbitrarySidecars(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions are not modeled on Windows")
	}
	tmp := t.TempDir()
	setHome(t, tmp)
	t.Setenv("DEJA_SHARED_GROUP", "")

	dir := filepath.Join(tmp, "team", "index.db")
	t.Setenv("DEJA_INDEX_DIR", dir)
	makeSetgidIndexDir(t, dir)
	makeSetgidIndexDir(t, filepath.Join(dir, "buckets"))

	// Seed arbitrary sibling sidecar files, a sibling directory, and tombstones
	// with owner-only permissions to mirror files left by pre-migration writers.
	fileSidecars := []string{
		dir + ".tip",
		dir + ".release",
		dir + ".lastversion",
		dir + ".lastimport",
		dir + ".custom.sidecar",
		filepath.Join(dir, "tombstones"),
	}
	for _, p := range fileSidecars {
		if err := os.WriteFile(p, []byte("seed"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	deferredDir := dir + ".deferred"
	if err := os.MkdirAll(deferredDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(deferredDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Transient/unrelated siblings must not be counted or re-permissioned.
	ignoredPaths := []string{
		dir + ".old",
		dir + ".old.1",
		dir + ".tmp-staging",
		filepath.Join(filepath.Dir(dir), ".hidden"),
		filepath.Join(filepath.Dir(dir), "unrelated.txt"),
	}
	for _, p := range ignoredPaths {
		if err := os.WriteFile(p, []byte("ignored"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if got := UnsharedFiles(dir); got != len(fileSidecars)+1 {
		t.Fatalf("UnsharedFiles(dir) = %d, want %d (6 sidecars/mirror + .deferred dir)", got, len(fileSidecars)+1)
	}

	ensureSharedIndexPerms(dir)
	if got := UnsharedFiles(dir); got != 0 {
		t.Fatalf("UnsharedFiles(dir) after ensureSharedIndexPerms = %d, want 0", got)
	}

	for _, p := range fileSidecars {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatalf("stat %s: %v", p, err)
		}
		if perm := fi.Mode().Perm(); perm != 0o660 {
			t.Errorf("%s mode = %04o, want 0660", p, perm)
		}
	}
	dfi, err := os.Stat(deferredDir)
	if err != nil {
		t.Fatalf("stat %s: %v", deferredDir, err)
	}
	if !dfi.IsDir() || dfi.Mode().Perm()&0o070 != 0o070 {
		t.Errorf("%s mode = %v, want directory with group rwx (0o070)", deferredDir, dfi.Mode())
	}

	for _, p := range ignoredPaths {
		fi, sErr := os.Stat(p)
		if sErr != nil {
			t.Fatalf("stat %s: %v", p, sErr)
		}
		if perm := fi.Mode().Perm(); perm != 0o600 {
			t.Errorf("ignored sibling %s mode = %04o, want untouched 0600", p, perm)
		}
	}

	// Rewriting tombstones must keep the shared mirror at 0o660.
	if rmErr := os.Remove(filepath.Join(dir, "tombstones")); rmErr != nil {
		t.Fatal(rmErr)
	}
	if wtErr := writeTombstones(map[string]bool{"claude:s1": true}); wtErr != nil {
		t.Fatalf("writeTombstones: %v", wtErr)
	}
	mfi, err := os.Stat(tombstoneMirrorPath(dir))
	if err != nil {
		t.Fatalf("stat mirror: %v", err)
	}
	if perm := mfi.Mode().Perm(); perm != 0o660 {
		t.Errorf("tombstone mirror mode = %04o, want 0660", perm)
	}
	if wiErr := writeIndexFile(filepath.Join(dir, "custom.meta"), []byte("ok\n")); wiErr != nil {
		t.Fatalf("writeIndexFile: %v", wiErr)
	}
	cfi, err := os.Stat(filepath.Join(dir, "custom.meta"))
	if err != nil {
		t.Fatalf("stat custom.meta: %v", err)
	}
	if perm := cfi.Mode().Perm(); perm != 0o660 {
		t.Errorf("writeIndexFile mode = %04o, want 0660", perm)
	}

	// Remove the unowned dummy files placed at parked paths above so the swap
	// below does not refuse to clear them as foreign entries.
	for _, parked := range []string{dir + ".old", dir + ".old.1"} {
		if rmParkedErr := os.Remove(parked); rmParkedErr != nil {
			t.Fatalf("remove dummy parked file %s: %v", parked, rmParkedErr)
		}
	}

	// Full rebuild swap must preserve the setgid bit and group even when parent dir is not setgid.
	t.Setenv("DEJA_NO_AUTO_INDEX", "")
	if eErr := Ensure(dir, "", true, io.Discard); eErr != nil {
		t.Fatalf("full rebuild Ensure: %v", eErr)
	}
	if !SharedGroup(dir) {
		t.Fatalf("SharedGroup(%s) = false after full rebuild swap", dir)
	}
	rfi, rfErr := os.Stat(dir)
	if rfErr != nil {
		t.Fatalf("stat rebuilt %s: %v", dir, rfErr)
	}
	if rfi.Mode()&os.ModeSetgid == 0 {
		t.Errorf("rebuilt %s lost ModeSetgid: mode=%v", dir, rfi.Mode())
	}
}

func TestAppendRecoveryFaultInjection(t *testing.T) {
	t.Setenv("DEJA_SHARED_GROUP", "1")
	proj, inc := replaceStore(t, 8)
	pendingPath := filepath.Join(inc, appendPendingFile)

	origTrunc := truncateRecordsFile
	t.Cleanup(func() {
		truncateRecordsFile = origTrunc
		beforeAppendSwap = nil
	})

	// Interrupt an in-place append pass while truncateRecordsFile fails: the
	// pending marker must survive with shared-group permissions until truncation works.
	rewriteSession(t, proj, "s003")
	beforeAppendSwap = func() error { return errors.New("interrupted before swap") }
	truncateRecordsFile = func(_ string, _ int64) error {
		return errors.New("injected truncate failure")
	}
	if err := Ensure(inc, "", false, io.Discard); err == nil {
		t.Fatal("expected Ensure failure under injected hook")
	}
	pfi, err := os.Stat(pendingPath)
	if err != nil {
		t.Fatalf("append.pending missing on failed truncate: %v", err)
	}
	if runtime.GOOS != "windows" && pfi.Mode().Perm() != 0o660 {
		t.Fatalf("append.pending mode = %04o, want 0660", pfi.Mode().Perm())
	}

	// Re-acquiring lockDir while truncate still fails preserves append.pending.
	unlock, lockErr := lockDir(inc)
	if lockErr != nil {
		t.Fatalf("lockDir: %v", lockErr)
	}
	unlock()
	if _, stErr := os.Stat(pendingPath); stErr != nil {
		t.Fatalf("append.pending removed on retry lock when truncate failed: %v", stErr)
	}

	// Once truncation succeeds, recovery trims records.bin, removes pending, and restores parity.
	beforeAppendSwap = nil
	truncateRecordsFile = origTrunc
	parityPass(t, inc, false)
	if _, st2Err := os.Stat(pendingPath); !os.IsNotExist(st2Err) {
		t.Fatalf("append.pending still exists after recovery: %v", st2Err)
	}
	sameAsRebuild(t, inc)

	// Shared-group append run still leaves zero leftover temp files.
	matches, err := filepath.Glob(filepath.Join(inc, "*tmp*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("leftover temp files in %s: %v", inc, matches)
	}
}

func TestSharedGroupSkipsSymlinksAndBackups(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions and symlinks are not modeled on Windows")
	}
	tmp := t.TempDir()
	setHome(t, tmp)
	t.Setenv("DEJA_SHARED_GROUP", "")

	dir := filepath.Join(tmp, "team", "index.db")
	t.Setenv("DEJA_INDEX_DIR", dir)
	makeSetgidIndexDir(t, dir)
	makeSetgidIndexDir(t, filepath.Join(dir, "buckets"))

	outside := filepath.Join(tmp, "outside.secret")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir+".link"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "buckets", "link.bin")); err != nil {
		t.Fatal(err)
	}
	excluded := []string{
		dir + ".vault",
		dir + ".vault.1",
		dir + ".vaultmig-abc",
		dir + ".bak",
		dir + ".bak.2026",
		dir + ".tar",
		dir + ".tar.gz",
		dir + ".backup.tar.gz",
		dir + ".zip",
		dir + ".gz",
		dir + ".zst",
	}
	for _, p := range excluded {
		if err := os.WriteFile(p, []byte("backup"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := UnsharedFiles(dir); got != 0 {
		t.Fatalf("UnsharedFiles(dir) = %d, want 0 (symlinks and backups must be ignored)", got)
	}
	ensureSharedIndexPerms(dir)
	fi, err := os.Stat(outside)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("symlink target mode = %04o, want 0600", fi.Mode().Perm())
	}
	for _, p := range excluded {
		bfi, berr := os.Lstat(p)
		if berr != nil {
			t.Fatal(berr)
		}
		if bfi.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %04o, want 0600", filepath.Base(p), bfi.Mode().Perm())
		}
	}
}
