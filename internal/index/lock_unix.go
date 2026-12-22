//go:build !windows

package index

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

func lockDir(dir string) (func(), error) {
	lockPath := dir + ".lock"
	// Before anything is created beside it: the swap would park a file at
	// this path as <dir>.old and then delete it.
	if err := checkIndexPath(dir); err != nil {
		return nil, err
	}
	// Tighten pre-existing indexes created before the 0700 default.
	chmodIndexDir(dir)
	if err := mkdirIndexAll(filepath.Dir(lockPath)); err != nil {
		return nil, err
	}
	f, err := openIndexFileWrite(lockPath, os.O_CREATE|os.O_RDWR)
	if err != nil {
		return nil, err
	}
	// Try without blocking first, only to learn whether there is a wait to
	// report: a reader that lands mid-rebuild sits here for the length of it
	// and printed nothing, so the command looked hung (#994).
	var waited time.Duration
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		waitStart := time.Now()
		ended := noteLockWait()
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		ended()
		waited = time.Since(waitStart)
		if err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("lock index: %w", err)
		}
	}
	// Under the lock: finish any swap interrupted mid-rename. Running this
	// before the flock raced a concurrent swap's missing-dir window (#181).
	recoverIndexDir(dir)
	noteIndexLockAcquired(dir, waited)
	return func() {
		noteIndexLockReleased(dir)
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, nil
}

// tryLockDir is lockDir without blocking: ok=false means another process
// (typically a detached rebuild) holds the lock. Read paths fall back to
// lock-free snapshot reads — the atomic directory swap plus the corrupt-index
// recovery retry make that safe, while waiting here would stall an MCP tool
// call for the length of a rebuild.
func tryLockDir(dir string) (func(), bool, error) {
	// Same refusal as lockDir: a reader that decides to build would delete a
	// file somebody had at this path.
	if err := checkIndexPath(dir); err != nil {
		return nil, false, err
	}
	if inReadOnlyBatch() {
		return nil, false, nil
	}
	chmodIndexDir(dir)
	unlock, ok, err := tryLockFile(dir + ".lock")
	if !ok || err != nil {
		return unlock, ok, err
	}
	recoverIndexDir(dir)
	return unlock, true, nil
}

func tryLockFile(lockPath string) (func(), bool, error) {
	if err := mkdirIndexAll(filepath.Dir(lockPath)); err != nil {
		if Unwritable(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	f, err := openIndexFileWrite(lockPath, os.O_CREATE|os.O_RDWR)
	if err != nil {
		// A read-only index is not an error for a reader: a container mount
		// or a locked-down machine can still answer every question asked of
		// it. Treat it the way a lock already held is treated — carry on
		// without one. The directory swap is atomic, so the snapshot read
		// stays safe.
		if Unwritable(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, false, nil //nolint:nilerr // another process holds the lock
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, true, nil
}

// tryLockWriteFile tries an exclusive non-blocking lock on a writer-only file
// and returns directory/file open errors (such as permission denial) instead of
// swallowing them like tryLockFile does for snapshot readers.
func tryLockWriteFile(lockPath string) (func(), bool, error) {
	if err := mkdirIndexAll(filepath.Dir(lockPath)); err != nil {
		return nil, false, err
	}
	f, err := openIndexFileWrite(lockPath, os.O_CREATE|os.O_RDWR)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, false, nil //nolint:nilerr // another process holds the lock
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
	}, true, nil
}

// lockDirHeld probes whether another open handle holds dir+".lock" without
// creating files, parent directories, or touching permissions on dir.
func lockDirHeld(dir string) bool {
	f, err := os.Open(dir + ".lock")
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.Is(err, syscall.EWOULDBLOCK)
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

func setgidDirGID(path string) (int, bool) {
	fi, err := os.Stat(path)
	if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSetgid == 0 {
		return -1, false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return -1, false
	}
	return int(st.Gid), true
}
