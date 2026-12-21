package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

// A detached hook refresh that finds another deja holding the index lock
// leaves at once, whether or not an index is on disk yet, and keeps its
// sentinel so the next prompt does not start another one straight away.
// Waiting for the lock is how refreshers piled up: every prompt in every
// project could start one, none had a terminal to be closed with, and all of
// them sat behind a holder that never let go.
func TestHookRefreshDoesNotWaitForAHeldIndexLock(t *testing.T) {
	tmp := hermeticEnv(t)
	writeQuillmarshSessions(t, 0, 3, time.Now().Add(-time.Hour))
	built := filepath.Join(tmp, "index.db")
	if err := index.Ensure(built, "", false, io.Discard); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_PROJECT_DIR", tmp)

	for _, tc := range []struct {
		name string
		dir  string
	}{
		{"built index", built},
		{"unbuilt index", filepath.Join(tmp, "unbuilt.db")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sentinel := hookCachePath(tc.dir, tmp) + ".refreshing"
			if err := os.MkdirAll(filepath.Dir(sentinel), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(sentinel, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			unlock := holdIndexLock(t, tc.dir)
			defer unlock()

			done := make(chan struct{})
			go func() {
				runHookRefresh(tc.dir)
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("hook-refresh waited for an index lock another deja holds")
			}
			if _, err := os.Stat(sentinel); err != nil {
				t.Fatalf("a busy hook-refresh removed its sentinel: %v", err)
			}
		})
	}
}

func TestHookRefreshCooldownSuppressesImmediateRespawn(t *testing.T) {
	tmp := hermeticEnv(t)
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_HOOK_REFRESH", "")
	t.Setenv("CLAUDE_PROJECT_DIR", repo)

	spawns := 0
	oldStart := startRefresher
	startRefresher = func(_ *exec.Cmd) (int, error) {
		spawns++
		return 0, nil
	}
	t.Cleanup(func() { startRefresher = oldStart })

	runHookRefresh(dir)

	requestHookRefresh(dir, repo)
	_, _, _, _, _, _, _ = cachedHookDigestFor(dir, repo)
	if spawns != 0 {
		t.Fatalf("spawned %d hook-refreshers immediately after completion, want 0", spawns)
	}

	donePath := hookCachePath(dir, repo) + ".done"
	oldStamp := strconv.FormatInt(time.Now().Add(-2*time.Minute).UnixNano(), 10) + "\n"
	if err := os.WriteFile(donePath, []byte(oldStamp), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(hookCachePath(dir, repo) + ".refreshing")

	requestHookRefresh(dir, repo)
	if spawns != 1 {
		t.Fatalf("spawned %d hook-refreshers after cooldown expired, want 1", spawns)
	}
}
