package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/search"
)

func TestMCPHandoffExcludesUnstampedActiveCaller(t *testing.T) {
	tmp := hermeticEnv(t)
	proj := filepath.Join(tmp, "work", "payments")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(proj)

	setMCPClient("claude-code")
	t.Cleanup(func() { setMCPClient("") })

	claudeStore := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-work-payments")
	oldTS := time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339)
	nowTS := time.Now().UTC().Format(time.RFC3339)

	writeClaudeFixture(t, filepath.Join(claudeStore, "prior-1.jsonl"), "prior-1", []string{
		fmt.Sprintf(`{"type":"user","sessionId":"prior-1","cwd":"/work/payments","timestamp":%q,"message":{"role":"user","content":"implemented retry backoff in queue.go"}}`, oldTS),
		fmt.Sprintf(`{"type":"assistant","sessionId":"prior-1","cwd":"/work/payments","timestamp":%q,"message":{"role":"assistant","content":[{"type":"text","text":"Retry backoff uses capped exponential jitter in queue.go."}]}}`, oldTS),
	})
	writeClaudeFixture(t, filepath.Join(claudeStore, "caller-active.jsonl"), "caller-active", []string{
		fmt.Sprintf(`{"type":"user","sessionId":"caller-active","cwd":"/work/payments","timestamp":%q,"message":{"role":"user","content":"continue work from previous session"}}`, nowTS),
		fmt.Sprintf(`{"type":"assistant","sessionId":"caller-active","cwd":"/work/payments","timestamp":%q,"message":{"role":"assistant","content":[{"type":"text","text":"Checking previous handoff now."}]}}`, nowTS),
	})

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	out, served, err := mcpHandoff(dir, "deja", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("mcpHandoff: %v", err)
	}
	if served != 1 {
		t.Fatalf("mcpHandoff served = %d, want 1; out=%s", served, out)
	}
	if strings.Contains(out, "caller-active") {
		t.Fatalf("mcpHandoff picked unstamped active caller session instead of prior session:\n%s", out)
	}
	if !strings.Contains(out, "prior-1") && !strings.Contains(out, "retry backoff") {
		t.Fatalf("mcpHandoff did not return prior-1:\n%s", out)
	}

	// Explicit harness keeps returning a live-window session (usage-limit switch case).
	target, why := handoffTargetForAgent(dir, "", "claude")
	if why != "" || target.ID != "caller-active" {
		t.Fatalf("handoffTargetForAgent explicit harness = (%q, %q), want caller-active", target.ID, why)
	}
}

func TestMCPHandoffExcludesForkAndLiveLineage(t *testing.T) {
	tmp := hermeticEnv(t)
	proj := filepath.Join(tmp, "work", "billing")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(proj)

	claudeStore := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-work-billing")
	priorTS := time.Now().Add(-3 * time.Hour).UTC().Format(time.RFC3339)
	forkTS1 := time.Now().Add(-30 * time.Minute).UTC().Format(time.RFC3339)
	forkTS2 := time.Now().Add(-2 * time.Minute).UTC().Format(time.RFC3339)

	writeClaudeFixture(t, filepath.Join(claudeStore, "prior-2.jsonl"), "prior-2", []string{
		fmt.Sprintf(`{"type":"user","sessionId":"prior-2","cwd":"/work/billing","timestamp":%q,"message":{"role":"user","content":"finished billing invoice pdf generator"}}`, priorTS),
		fmt.Sprintf(`{"type":"assistant","sessionId":"prior-2","cwd":"/work/billing","timestamp":%q,"message":{"role":"assistant","content":[{"type":"text","text":"Invoice generator is complete."}]}}`, priorTS),
	})
	writeClaudeFixture(t, filepath.Join(claudeStore, "live-parent.jsonl"), "live-parent", []string{
		fmt.Sprintf(`{"type":"user","sessionId":"live-parent","uuid":"u1","cwd":"/work/billing","timestamp":%q,"message":{"role":"user","content":"draft parent billing branch"}}`, forkTS1),
		fmt.Sprintf(`{"type":"assistant","sessionId":"live-parent","uuid":"u2","cwd":"/work/billing","timestamp":%q,"message":{"role":"assistant","content":[{"type":"text","text":"Drafted parent billing step."}]}}`, forkTS1),
	})
	writeClaudeFixture(t, filepath.Join(claudeStore, "fork-child.jsonl"), "fork-child", []string{
		fmt.Sprintf(`{"type":"user","sessionId":"fork-child","uuid":"u1","forkedFrom":{"sessionId":"live-parent"},"cwd":"/work/billing","timestamp":%q,"message":{"role":"user","content":"draft parent billing branch"}}`, forkTS1),
		fmt.Sprintf(`{"type":"assistant","sessionId":"fork-child","uuid":"u2","forkedFrom":{"sessionId":"live-parent"},"cwd":"/work/billing","timestamp":%q,"message":{"role":"assistant","content":[{"type":"text","text":"Drafted parent billing step."}]}}`, forkTS1),
		fmt.Sprintf(`{"type":"user","sessionId":"fork-child","uuid":"u3","forkedFrom":{"sessionId":"live-parent"},"cwd":"/work/billing","timestamp":%q,"message":{"role":"user","content":"continue live-parent in fork"}}`, forkTS2),
	})

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}
	// Mark the child fork live: ExcludeUpTo cuts off live-parent at the shared fork prefix.
	markSessionLive(dir, "fork-child")

	target, why := handoffTargetForAgent(dir, "", "")
	if why != "" || target.ID != "prior-2" {
		t.Fatalf("handoffTargetForAgent = (%q, %q), want prior-2 (live fork source up to cut should be excluded)", target.ID, why)
	}
}

func TestMCPBlameExcludesLiveSessionAndSubagent(t *testing.T) {
	tmp := hermeticEnv(t)
	proj := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(proj)
	if cwd, err := os.Getwd(); err == nil {
		proj = cwd
	}
	workerFile := filepath.Join(proj, "worker.go")
	onlyLiveFile := filepath.Join(proj, "onlylive.go")
	for _, p := range []string{workerFile, onlyLiveFile} {
		if err := os.WriteFile(p, []byte("package repo\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	codexStore := filepath.Join(os.Getenv("DEJA_CODEX_ROOT"), "sessions", "2026", "09", "01")
	if err := os.MkdirAll(codexStore, 0o755); err != nil {
		t.Fatal(err)
	}
	oldTS := time.Now().Add(-3 * time.Hour).UTC().Format(time.RFC3339)
	nowTS := time.Now().UTC().Format(time.RFC3339)

	priorCodex := strings.Join([]string{
		fmt.Sprintf(`{"timestamp":%q,"type":"session_meta","payload":{"id":"prior-blame","cwd":%q}}`, oldTS, proj),
		fmt.Sprintf(`{"timestamp":%q,"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"text","text":"update worker.go timeout"}]}}`, oldTS),
		fmt.Sprintf(`{"timestamp":%q,"type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","input":"*** Begin Patch\n*** Update File: worker.go\n*** End Patch"}}`, oldTS),
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(codexStore, "rollout-2026-09-01T08-00-00-prior-blame.jsonl"), []byte(priorCodex), 0o644); err != nil {
		t.Fatal(err)
	}

	liveParentCodex := strings.Join([]string{
		fmt.Sprintf(`{"timestamp":%q,"type":"session_meta","payload":{"id":"live-blame","cwd":%q}}`, nowTS, proj),
		fmt.Sprintf(`{"timestamp":%q,"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"text","text":"edit onlylive.go right now"}]}}`, nowTS),
		fmt.Sprintf(`{"timestamp":%q,"type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","input":"*** Begin Patch\n*** Update File: onlylive.go\n*** End Patch"}}`, nowTS),
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(codexStore, "rollout-2026-09-01T11-00-00-live-blame.jsonl"), []byte(liveParentCodex), 0o644); err != nil {
		t.Fatal(err)
	}

	liveSubagentCodex := strings.Join([]string{
		fmt.Sprintf(`{"timestamp":%q,"type":"session_meta","payload":{"id":"sub-blame","cwd":%q,"source":{"subagent":{"thread_spawn":{"parent_thread_id":"live-blame"}}}}}`, nowTS, proj),
		fmt.Sprintf(`{"timestamp":%q,"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"text","text":"inspect worker.go in subagent"}]}}`, nowTS),
		fmt.Sprintf(`{"timestamp":%q,"type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","input":"*** Begin Patch\n*** Update File: worker.go\n*** End Patch"}}`, nowTS),
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(codexStore, "rollout-2026-09-01T11-01-00-sub-blame.jsonl"), []byte(liveSubagentCodex), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}
	markSessionLive(dir, "live-blame")

	body, found, servedIDs, _, err := blameTextResultServed(dir, search.BlameOptions{}, "worker.go", 10)
	if err != nil {
		t.Fatalf("blameTextResultServed(worker.go): %v", err)
	}
	if found != 1 || len(servedIDs) != 1 || servedIDs[0] != "prior-blame" {
		t.Fatalf("blameTextResultServed(worker.go) = found=%d ids=%v, want [prior-blame]; body=\n%s", found, servedIDs, body)
	}
	if strings.Contains(body, "sub-blame") || strings.Contains(body, "live-blame") {
		t.Fatalf("blameTextResultServed(worker.go) leaked live lineage:\n%s", body)
	}

	onlyBody, foundOnlyLive, _, _, err := blameTextResultServed(dir, search.BlameOptions{}, "onlylive.go", 10)
	if err != nil {
		t.Fatalf("blameTextResultServed(onlylive.go): %v", err)
	}
	if foundOnlyLive != 0 {
		t.Fatalf("blameTextResultServed(onlylive.go) found=%d, want 0; body=\n%s", foundOnlyLive, onlyBody)
	}
}
