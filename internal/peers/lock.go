package peers

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

const (
	// lockStale is when a lock is treated as left behind by a process that
	// died. Nothing holds this lock across a network call — it is taken around
	// a read, an edit and a write of one small file.
	lockStale = 30 * time.Second
	// lockPoll is how often the wait looks again.
	lockPoll = 5 * time.Millisecond
)

// lockWait bounds the wait for a lock nobody is going to release — a
// directory where the create keeps failing for a reason that is not
// contention, which is the only way past the staleness rule below. Past it
// the write runs unlocked, which is what deja did before locking existed.
//
// It used to be two seconds, and the write ran unlocked after them: on a
// box slow enough for sixteen writers not to drain in two seconds, that
// dropped two of them from the list — the lost update the lock exists to
// prevent (#3558). A lock held by a live writer is released in
// milliseconds and one left by a dead process goes stale in lockStale, so
// waiting past either of those buys nothing.
var lockWait = lockStale + 5*time.Second

// withLock serialises a read-modify-write of the peers file.
//
// Record reads the whole list, edits it and writes it back, so two syncs
// finishing at once kept only the last writer's row — and a lost row is a
// machine deja stops syncing with, silently (#1883).
//
// A sync is never failed for want of the lock: waiting is bounded, a lock left
// by a dead process is taken over, and a directory that cannot hold one at all
// (a read-only config mount) runs the write unlocked, which is what deja did
// before this existed.

// lockHeldElsewhere reports whether a refusal to create the lock file means
// somebody else has it rather than that deja cannot have it.
//
// Windows answers a create that races another process's open or delete with a
// sharing violation rather than "exists", and reading that as "no lock here"
// let a second writer through: measured under sixteen concurrent writers, one
// machine's row was lost from the peer list every run. Elsewhere the create is
// atomic and this never fires.
func lockHeldElsewhere(err error) bool { //nolint:unparam,nolintlint // true only on windows, so unparam fires everywhere else
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	switch uintptr(errno) {
	case 5, 32, 33: // ACCESS_DENIED, SHARING_VIOLATION, LOCK_VIOLATION
		return runtime.GOOS == "windows"
	}
	return false
}

func withLock(fn func() error) error {
	list := Path()
	if list == "" {
		// Nowhere to keep the list means nowhere to keep its lock, and
		// creating the directory anyway is what put a `.config` in whatever
		// checkout the command ran in (#2790).
		return errNoHome
	}
	path := list + ".lock"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fn()
	}
	deadline := time.Now().Add(lockWait)
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = f.Close()
			defer func() { _ = os.Remove(path) }() //nolint:gocritic // returns on the next line
			return fn()
		}
		if !errors.Is(err, fs.ErrExist) && !lockHeldElsewhere(err) {
			return fn()
		}
		if fi, serr := os.Stat(path); serr == nil && time.Since(fi.ModTime()) > lockStale {
			if os.Remove(path) == nil && !time.Now().After(deadline) {
				continue
			}
		}
		if time.Now().After(deadline) {
			// Better a write that races than a sync that refuses to record what
			// it just did: the exchange has already happened by the time this
			// runs. Reached only when the lock file can be neither created nor
			// taken over — a lock younger than lockStale is waited out above,
			// and an older one is removed.
			return fn()
		}
		time.Sleep(lockPoll)
	}
}
