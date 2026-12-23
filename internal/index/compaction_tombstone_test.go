package index

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestPutCompactionRechecksTombstoneAfterLock(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	dir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	state := CompactionState{
		SessionID:    "sess-tomb",
		Harness:      "claude",
		Workspace:    "/work/demo",
		SourceDigest: "digest-1",
		CapturedAt:   time.Now().UTC(),
		Data:         model.CompactionContext{Goal: model.ContextFact{Text: "keep deleted"}},
	}

	// Hold the index lock so PutCompaction waits after passing its pre-lock tombstone check.
	unlock, err := lockDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, putErr := PutCompaction(dir, state)
		done <- putErr
	}()
	time.Sleep(50 * time.Millisecond)
	if werr := writeTombstones(map[string]bool{state.Key(): true}); werr != nil {
		unlock()
		t.Fatal(werr)
	}
	unlock()
	if got := <-done; !errors.Is(got, ErrCompactionForgotten) {
		t.Fatalf("PutCompaction err = %v, want ErrCompactionForgotten", got)
	}

	// Reset global tombstones so only the index-local tombstone exists for the sidecar lock path.
	if werr := writeTombstones(map[string]bool{}); werr != nil {
		t.Fatal(werr)
	}
	if merr := writeTombstoneMirrorAt(dir, []string{state.Key()}); merr != nil {
		t.Fatal(merr)
	}
	sunlock, locked, serr := tryLockSidecarFor(dir, 500*time.Millisecond)
	if serr != nil || !locked {
		t.Fatalf("tryLockSidecarFor: locked=%v err=%v", locked, serr)
	}
	sdone := make(chan error, 1)
	go func() {
		_, putErr := putCompactionSidecar(dir, state)
		sdone <- putErr
	}()
	time.Sleep(50 * time.Millisecond)
	sunlock()
	if got := <-sdone; !errors.Is(got, ErrCompactionForgotten) {
		t.Fatalf("putCompactionSidecar err = %v, want ErrCompactionForgotten", got)
	}
}
