package hookengine

import (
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
