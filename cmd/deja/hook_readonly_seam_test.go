package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSyncHooksSkipWarmupRequestWhileRebuildInProgress(t *testing.T) {
	dir := hermeticEnv(t)
	t.Setenv("DEJA_WARMUP_SENTINEL", "")

	oldSpawn := spawnWarmup
	oldRebuild := rebuildInProgress
	oldInstallBuilds := installBuildsIndex
	t.Cleanup(func() {
		spawnWarmup = oldSpawn
		rebuildInProgress = oldRebuild
		installBuildsIndex = oldInstallBuilds
	})

	installBuildsIndex = false
	spawned := 0
	spawnWarmup = func(string, string) error {
		spawned++
		return nil
	}
	rebuildInProgress = func(string) bool { return true }

	if err := runHookPromptMode(dir, strings.NewReader(`{"prompt":"fix bug in internal/index/retrieval.go TestRecall","cwd":"/Users/alex/proj"}`), io.Discard, false); err != nil {
		t.Fatalf("runHookPromptMode: %v", err)
	}
	if err := runHookTool(dir, strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"go test ./internal/index"},"cwd":"/Users/alex/proj"}`), io.Discard); err != nil {
		t.Fatalf("runHookTool Bash: %v", err)
	}
	if err := runHookTool(dir, strings.NewReader(`{"tool_name":"Task","tool_input":{"prompt":"inspect retrieval.go"},"cwd":"/Users/alex/proj"}`), io.Discard); err != nil {
		t.Fatalf("runHookTool Task: %v", err)
	}
	if err := runHookToolAfter(dir, strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"go test ./internal/index"},"tool_response":"FAIL","cwd":"/Users/alex/proj"}`), io.Discard); err != nil {
		t.Fatalf("runHookToolAfter: %v", err)
	}
	if err := runHookPlan(dir, strings.NewReader(`{"tool_name":"ExitPlanMode","tool_input":{"plan":"1. Edit internal/index/retrieval.go\n2. Run go test ./internal/index"},"cwd":"/Users/alex/proj"}`), io.Discard); err != nil {
		t.Fatalf("runHookPlan: %v", err)
	}
	_, _, _, _, _, _, _ = cachedHookDigestFor(dir, "/Users/alex/proj")

	if spawned != 0 {
		t.Fatalf("spawned = %d while rebuild in progress, want 0", spawned)
	}
	sentinel := filepath.Join(dir, "warmup.sentinel")
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("expected %s to stay absent while rebuild in progress, stat err = %v", sentinel, err)
	}

	rebuildInProgress = func(string) bool { return false }
	if err := runHookTool(dir, strings.NewReader(`{"tool_name":"Bash","tool_input":{"command":"go test ./internal/index"},"cwd":"/Users/alex/proj"}`), io.Discard); err != nil {
		t.Fatalf("runHookTool Bash idle: %v", err)
	}
	if spawned != 1 {
		t.Fatalf("spawned = %d once rebuild idle, want 1", spawned)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("expected %s to exist after idle hook warmup request: %v", sentinel, err)
	}
}
