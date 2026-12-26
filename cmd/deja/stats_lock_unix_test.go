//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestRunStatsDoesNotBlockWhenIndexLockBusy(t *testing.T) {
	tmp := hermeticEnv(t)
	root := os.Getenv("DEJA_CLAUDE_ROOT")
	projDir := filepath.Join(root, "-payments-api")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"user","timestamp":"2026-07-10T10:00:00Z","sessionId":"stat0001-1111-4000-8000-d6e7f8a9b0c1","cwd":"/Users/alex/payments-api","message":{"role":"user","content":"check router metrics"}}` + "\n"
	if err := os.WriteFile(filepath.Join(projDir, "stat0001.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	idxPath := filepath.Join(tmp, "index.db")
	if err := index.Ensure(idxPath, "", false, nil); err != nil {
		t.Fatal(err)
	}

	release := holdIndexLock(t, idxPath)
	defer release()

	type res struct {
		out string
		err error
	}
	ch := make(chan res, 1)
	go func() {
		out, err := captureRun(t, "stats")
		ch <- res{out: out, err: err}
	}()

	select {
	case got := <-ch:
		if got.err != nil {
			t.Fatalf("stats failed while index lock held: %v", got.err)
		}
		if strings.TrimSpace(got.out) == "" || !strings.Contains(got.out, "1") {
			t.Fatalf("unexpected stats output while index lock held:\n%s", got.out)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("deja stats blocked on index lock")
	}
}

func TestRunStatsDefersRewriteToWarmupWhenLockFree(t *testing.T) {
	hermeticEnv(t)
	root := os.Getenv("DEJA_CLAUDE_ROOT")
	projDir := filepath.Join(root, "-payments-api")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	s1Path := filepath.Join(projDir, "stat0001.jsonl")
	s1Body := strings.Join([]string{
		`{"type":"user","timestamp":"2026-07-10T10:00:00Z","sessionId":"stat0001-1111-4000-8000-d6e7f8a9b0c1","cwd":"/Users/alex/payments-api","message":{"role":"user","content":"check router metrics and timeout budget"}}`,
		`{"type":"assistant","timestamp":"2026-07-10T10:00:05Z","sessionId":"stat0001-1111-4000-8000-d6e7f8a9b0c1","cwd":"/Users/alex/payments-api","message":{"role":"assistant","content":"verified router latency histogram and alert rules"}}`,
	}, "\n") + "\n"
	s2Body := `{"type":"user","timestamp":"2026-07-10T10:01:00Z","sessionId":"stat0002-1111-4000-8000-d6e7f8a9b0c2","cwd":"/Users/alex/payments-api","message":{"role":"user","content":"inspect billing retries"}}` + "\n"
	if err := os.WriteFile(s1Path, []byte(s1Body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "stat0002.jsonl"), []byte(s2Body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := captureRun(t, "index"); err != nil {
		t.Fatal(err)
	}
	// Clear the post-index warmup.done cooldown so the deferred rewrite spawn is observable.
	if err := os.Remove(filepath.Join(index.DefaultDir(), warmupDoneFile)); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}

	// Shorter rewritten file with newer timestamp triggers rewrite-grade staleness with the lock free.
	rewritten := `{"type":"user","timestamp":"2026-07-11T10:00:00Z","sessionId":"stat0001-1111-4000-8000-d6e7f8a9b0c1","cwd":"/Users/alex/payments-api","message":{"role":"user","content":"rewritten"}}` + "\n"
	if err := os.WriteFile(s1Path, []byte(rewritten), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Setenv("DEJA_WARMUP_SENTINEL", "")
	spawned := 0
	oldSpawn := spawnWarmup
	spawnWarmup = func(string, string) error { spawned++; return nil }
	t.Cleanup(func() { spawnWarmup = oldSpawn })

	var out string
	var runErr error
	said := captureStderr(t, func() {
		out, runErr = captureRun(t, "stats", "--json")
	})
	if runErr != nil {
		t.Fatalf("stats --json failed: %v", runErr)
	}
	if !strings.Contains(out, `"total_sessions": 2`) {
		t.Fatalf("stats --json did not serve snapshot with 2 sessions:\n%s", out)
	}
	if !strings.Contains(said, "answering from the index of") {
		t.Fatalf("stats --json did not report snapshot read on stderr:\n%s", said)
	}
	if spawned != 1 {
		t.Fatalf("spawnWarmup calls = %d, want 1", spawned)
	}
}
