package index

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// A rebuild is two renames, and between them the index directory does not
// exist. A reader that lands in that window — an agent recalling while
// `deja index --rebuild` runs in another terminal, which is the ordinary case —
// got a raw ENOENT naming a file it never chose: `open …/index.db/manifest.gob:
// no such file or directory` (#1317). Nothing is corrupted and no answer is
// wrong; what is wrong is the message.
//
// So a reader waits the window out instead of reporting it, and only while a
// swap is actually in flight. Everything else — a missing index, a deleted
// file, a typo in DEJA_INDEX_DIR — keeps failing at once with the message it
// already has.
const (
	swapWindowTries = 10
	swapWindowWait  = 20 * time.Millisecond
)

// waitOutSwapWindow is the pause a reader takes before looking again. It is a
// variable so a test can stand where the pause is instead of racing a
// goroutine against it: the point of those tests is what the second read sees,
// not which goroutine the scheduler picks (#1782).
var waitOutSwapWindow = func() { time.Sleep(swapWindowWait) }

var (
	openRawIndexFile = os.Open
	statRawIndexFile = os.Stat
	readRawIndexDir  = os.ReadDir
)

func isSwapTransient(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || renameHeldOpen(err)
}

func waitSwapWindow[T any](path string, op func(string) (T, error)) (T, error) {
	var zero T
	v, err := op(path)
	if err == nil || !isSwapTransient(err) {
		return v, err
	}
	// Observe the state first, then try the path. Both orders were wrong the
	// other way round: checking after a failed open gave up on a swap that had
	// just finished, so the reader was handed the very ENOENT this exists to
	// absorb. Reading the state first makes the miss decidable — if no swap was
	// in flight when we looked and the file is still not there (nor held open
	// by Windows), it is not coming.
	for range swapWindowTries {
		inFlight := swapInFlight(path)
		v2, err2 := op(path)
		if err2 == nil {
			return v2, nil
		}
		err = err2
		if !isSwapTransient(err) {
			return zero, err
		}
		if !renameHeldOpen(err) && !inFlight {
			return zero, err
		}
		waitOutSwapWindow()
	}
	return zero, err
}

// openIndexFile is os.Open for a file inside the index directory.
func openIndexFile(path string) (*os.File, error) {
	if err := ensureVaultUnlocked(vaultDirForFile(path)); err != nil {
		return nil, err
	}
	return openIndexFileRaw(path)
}

func openIndexFileRaw(path string) (*os.File, error) {
	return waitSwapWindow(path, openRawIndexFile)
}

// statIndexFile is os.Stat for a file inside the index directory, waiting out a
// swap the same way openIndexFile does.
//
// "Is there an index" is asked by every hook before it serves anything, and
// during the swap the answer was no — measured at 894 of 18912 asks while
// rebuilds ran. The hook then asked for another rebuild and returned without
// recall, so a prompt submitted in that window lost its memory because a
// directory was missing for a millisecond (#1319).
func statIndexFile(path string) (os.FileInfo, error) {
	return waitSwapWindow(path, statRawIndexFile)
}

func readIndexDir(path string) ([]os.DirEntry, error) {
	return waitSwapWindow(path, readRawIndexDir)
}

// swapInFlight reports whether a directory on the way to path has been renamed
// aside and not yet replaced: gone from where it belongs, and sitting at its
// ".old" parking spot, or one past it (see swapIndexDir).
//
// Both halves are needed. The parking spot alone survives a crashed swap until
// the next build clears it, and waiting on that would tax every read on a
// machine whose index is otherwise fine. Two levels cover records.bin and
// manifest.gob directly in the index directory, and the bucket files one level
// below it.
func swapInFlight(path string) bool {
	d := filepath.Dir(path)
	for range 2 {
		if len(parkedDirs(d)) > 0 {
			if _, err := os.Stat(d); errors.Is(err, fs.ErrNotExist) {
				return true
			}
		}
		d = filepath.Dir(d)
	}
	return false
}
