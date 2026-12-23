package hookengine

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
)

func TestLedgerLockReturnsBoundedWhenCrossProcessFlockHeld(t *testing.T) {
	indexDir := filepath.Join(t.TempDir(), "idx")
	l := NewLedger(indexDir)

	holdRelease, ok, busy := atomicfile.TakeAdvisoryLock(l.lockPath, false)
	if !ok || busy || holdRelease == nil {
		t.Fatalf("TakeAdvisoryLock holder failed: ok=%v busy=%v", ok, busy)
	}

	type lockResult struct {
		tx        *SeenTx
		release   func()
		contended bool
		elapsed   time.Duration
	}
	ch := make(chan lockResult, 1)
	start := time.Now()
	go func() {
		tx, release, contended := l.Lock()
		ch <- lockResult{
			tx:        tx,
			release:   release,
			contended: contended,
			elapsed:   time.Since(start),
		}
	}()

	var got bool
	var res lockResult
	defer func() {
		holdRelease()
		if !got {
			res = <-ch
		}
		if res.release != nil {
			res.release()
		}
	}()

	select {
	case res = <-ch:
		got = true
	case <-time.After(250 * time.Millisecond):
		t.Fatalf("Ledger.Lock blocked >250ms while advisory flock held")
	}

	if res.tx == nil {
		t.Fatal("Ledger.Lock returned nil SeenTx")
	}
	if !res.contended {
		t.Fatalf("contended = false, want true under active flock contention")
	}
	if res.elapsed >= 250*time.Millisecond {
		t.Fatalf("Ledger.Lock took %v, want <250ms", res.elapsed)
	}
	if res.release == nil {
		t.Fatal("Ledger.Lock returned nil release func")
	}
	res.release()
	res.release()
	res.release = nil
}

func TestLedgerLockCreatesParentDirAndEnforcesOwnedWrites(t *testing.T) {
	// Missing parent directory is created before taking the advisory lock.
	nestedIdx := filepath.Join(t.TempDir(), "missing", "parent", "idx")
	nl := NewLedger(nestedIdx)
	tx, release, contended := nl.Lock()
	if contended {
		release()
		t.Fatal("contended = true for uncontested ledger with missing parent dir")
	}
	if !tx.Owned() {
		release()
		t.Fatal("tx.Owned() = false after creating missing parent dir")
	}
	tx.RecordIDs("seed", "tok0")
	release()

	// External advisory lock marks tx unowned, contended, and skips all mutations.
	seedBytes, err := os.ReadFile(nl.path)
	if err != nil {
		t.Fatal(err)
	}
	holdRelease, ok, busy := atomicfile.TakeAdvisoryLock(nl.lockPath, false)
	if !ok || busy || holdRelease == nil {
		t.Fatalf("TakeAdvisoryLock holder failed: ok=%v busy=%v", ok, busy)
	}
	utx, urel, ucontended := nl.Lock()
	if !ucontended {
		urel()
		holdRelease()
		t.Fatal("contended = false while external advisory lock is held")
	}
	if utx.Owned() {
		urel()
		holdRelease()
		t.Fatal("tx.Owned() = true while external advisory lock is held")
	}
	if utx.ClaimOnce("once:s1", "tok1") {
		urel()
		holdRelease()
		t.Fatal("ClaimOnce returned true while unowned")
	}
	if utx.ForgetCheckpoint("conv-1", "marker-1") {
		urel()
		holdRelease()
		t.Fatal("ForgetCheckpoint returned true while unowned")
	}
	utx.RecordIDs("s1", "tok-unowned")
	utx.ForgetSessions("seed")
	urel()
	holdRelease()

	afterBytes, err := os.ReadFile(nl.path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(afterBytes, seedBytes) {
		t.Fatalf("unowned SeenTx modified ledger: got %q, want %q", afterBytes, seedBytes)
	}

	// Owned lock still reports false when persistence fails against a directory path.
	dirLedger := NewLedger(filepath.Join(t.TempDir(), "dir-idx"))
	if err := os.Mkdir(dirLedger.path, 0o700); err != nil {
		t.Fatal(err)
	}
	dtx, drel, dcontended := dirLedger.Lock()
	defer drel()
	if dcontended || !dtx.Owned() {
		t.Fatalf("dir ledger Lock: contended=%v owned=%v, want false/true", dcontended, dtx.Owned())
	}
	if dtx.ClaimOnce("once:s2", "tok2") {
		t.Fatal("ClaimOnce returned true when ledger path is a directory")
	}
	if dtx.ForgetCheckpoint("conv-2", "marker-2") {
		t.Fatal("ForgetCheckpoint returned true when ledger path is a directory")
	}
}
