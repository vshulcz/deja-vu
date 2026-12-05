package main

import (
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

// A detached hook refresh that finds another deja holding the index lock
// leaves at once. Waiting for the lock is how refreshers piled up: every
// prompt in every project could start one, none had a terminal to be closed
// with, and all of them sat behind a holder that never let go.
func TestHookRefreshDoesNotWaitForAHeldIndexLock(t *testing.T) {
	tmp := hermeticEnv(t)
	writeQuillmarshSessions(t, 0, 3, time.Now().Add(-time.Hour))
	dir := filepath.Join(tmp, "index.db")
	if err := index.Ensure(dir, "", false, io.Discard); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_PROJECT_DIR", tmp)
	unlock := holdIndexLock(t, dir)
	defer unlock()

	done := make(chan struct{})
	go func() {
		runHookRefresh(dir)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("hook-refresh waited for an index lock another deja holds")
	}
}
