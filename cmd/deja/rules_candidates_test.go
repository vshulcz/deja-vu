package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

func seedCandidateError(t *testing.T, rel, id string, at time.Time, fixed bool) {
	t.Helper()
	const cwd = "/home/u/proj"
	ts := at.UTC().Format(time.RFC3339)
	rows := []string{
		fixtureRow(id, "user", ts, cwd, "lint the shell scripts"),
		fixtureToolUse(id, ts, cwd, id+"1", "shellcheck scripts/*.sh"),
		fixtureToolResult(id, ts, cwd, id+"1", "zsh:1: command not found: shellcheck", true),
	}
	if fixed {
		rows = append(rows,
			fixtureToolUse(id, ts, cwd, id+"2", "brew install shellcheck"),
			fixtureToolResult(id, ts, cwd, id+"2", "==> Pouring shellcheck", false))
	}
	writeClaudeFixture(t, filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), rel, id+".jsonl"), id, rows)
}

func TestRulesCandidatesMixedEvidence(t *testing.T) {
	candidateEnv(t)
	const rel = "-home-u-proj"
	seedCandidateSession(t, rel, "dialogue", t0,
		candidateTurn{"user", "run the tests"}, candidateTurn{"assistant", "Skipped the race detector."},
		candidateTurn{"user", "no, always run the race detector"})
	seedCandidateError(t, rel, "first", t0.Add(time.Hour), true)
	seedCandidateError(t, rel, "second", t0.Add(2*time.Hour), true)
	seedCandidateError(t, rel, "thirdsession-full", t0.Add(3*time.Hour), false)
	got := runCandidatesJSON(t)
	if len(got) != 3 || got[0].Kind != "rule" || got[1].Kind != "fix" || got[2].Kind != "gotcha" {
		t.Fatalf("mixed results = %+v", got)
	}
	for i, c := range got {
		if c.N != i+1 {
			t.Fatalf("numbering = %+v", got)
		}
	}
	for i, ids := range [][]string{{"second", "first"}, {"thirdsession-full", "second", "first"}} {
		c := got[i+1]
		if !strings.Contains(c.Error, "shellcheck") || c.SessionCount != len(ids) || len(c.Sessions) != len(ids) {
			t.Fatalf("evidence = %+v", c)
		}
		for j, id := range ids {
			if ref := c.Sessions[j]; ref.Harness != "claude" || ref.SessionID != id || ref.Session != shortID(id) {
				t.Errorf("citation = %+v, want %s", ref, id)
			}
		}
	}
	if got[1].Command != "brew install shellcheck" || got[2].Command != "" {
		t.Fatalf("commands = %+v", got)
	}
	limited := runCandidatesJSON(t, "--limit", "2")
	if len(limited) != 2 || limited[0].N != 1 || limited[0].Kind != "fix" || limited[1].N != 2 || limited[1].Kind != "gotcha" {
		t.Fatalf("limited = %+v", limited)
	}
	out, err := captureRun(t, "rules", "candidates")
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"deja:dialogue", "#2 fix", "(2 sessions) deja:second deja:first", "previous workaround: brew install shellcheck", "#3 gotcha", "(3 sessions) deja:thirdsession deja:second deja:first"} {
		if !strings.Contains(out, part) {
			t.Errorf("missing %q in %s", part, out)
		}
	}
}

func TestRulesCandidatesFilterBeforeCounting(t *testing.T) {
	candidateEnv(t)
	t.Setenv("DEJA_INCLUDE_SUBAGENTS", "1")
	policyFile := filepath.Join(t.TempDir(), "policy.json")
	t.Setenv("DEJA_POLICY_FILE", policyFile)
	if err := os.WriteFile(policyFile, []byte(`{"ignore":["*ignored*"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	const rel = "-home-u-proj"
	now := time.Now().Add(-time.Hour)
	seedCandidateError(t, rel, "one", now, true)
	seedCandidateError(t, rel, "two", now, false)
	seedCandidateError(t, rel, "old", now.Add(-48*time.Hour), true)
	seedCandidateError(t, rel, "ignored", now, true)
	seedCandidateError(t, filepath.Join(rel, "one", "subagents"), "agent-a1", now, true)
	seedCandidateError(t, "-private-tmp-proj", "stand", now, true)
	seedCandidateError(t, "-home-u-other", "other", now, true)
	if got := runCandidatesJSON(t, "--since", "1d", "--project", "proj"); got == nil || len(got) != 0 {
		t.Fatalf("expected [], got %+v", got)
	}
	if got := runCandidatesJSON(t, "--since", "1d"); len(got) != 1 || got[0].Kind != "gotcha" || got[0].SessionCount != 3 || got[0].Project != "" {
		t.Fatalf("across projects = %+v", got)
	}
	if got := runCandidatesJSON(t, "--project", "proj"); len(got) != 2 {
		t.Fatalf("all dates = %+v", got)
	}
}

func TestOperationalCandidateSafeLines(t *testing.T) {
	c := operationalCandidate("gotcha", "error\n\x1b[31munsafe\u202e", t0, []index.SessionMeta{{ID: "id\x1b", Project: "app\u202e"}})
	if strings.ContainsAny(c.Error+c.Project+c.SessionID, "\n\x1b\u202e") {
		t.Fatalf("unsafe candidate = %+v", c)
	}
}

func TestRulesCandidatesSingleSightingIsNotRecurring(t *testing.T) {
	candidateEnv(t)
	seedCandidateError(t, "-home-u-proj", "only", t0, true)
	out, err := captureRun(t, "rules", "candidates")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "no corrections found and no recurring gotchas or fixes in the 1 indexed session") {
		t.Fatalf("unexpected single-session result: %q", out)
	}
}

func TestRulesCandidatesShowsBothSidesOfRepair(t *testing.T) {
	candidateEnv(t)
	const cwd = "/home/u/proj"
	const failed = "timeout 30 go test ./..."
	const fixed = "go test ./..."
	for _, id := range []string{"first", "second"} {
		ts := t0.Format(time.RFC3339)
		writeClaudeFixture(t, filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-home-u-proj", id+".jsonl"), id, []string{
			fixtureRow(id, "user", ts, cwd, "run the tests"),
			fixtureToolUse(id, ts, cwd, id+"1", failed),
			fixtureToolResult(id, ts, cwd, id+"1", "zsh:1: command not found: timeout", true),
			fixtureToolUse(id, ts, cwd, id+"2", fixed),
			fixtureToolResult(id, ts, cwd, id+"2", "ok example.com/proj", false),
		})
	}
	out, err := captureRun(t, "rules", "candidates")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "failed: "+failed+"\nprevious workaround: "+fixed+"\n") {
		t.Fatalf("expected failed command followed by its repair, got %q", out)
	}
}

func TestRulesCandidatesLimitBreaksTiesBySessionAndHarness(t *testing.T) {
	candidateEnv(t)
	const rel = "-home-u-proj"
	for _, id := range []string{"beta", "alpha"} {
		seedCandidateSession(t, rel, id, t0, candidateTurn{"user", "test the code"},
			candidateTurn{"assistant", "done"}, candidateTurn{"user", "no, always test " + id + " first"})
	}
	at := t0.Add(2 * time.Minute)
	root := os.Getenv("DEJA_CODEX_ROOT")
	writeCodexRolloutIn(t, root, "beta", "/home/u/proj", at, "build the code", "done")
	path := filepath.Join(root, "sessions", at.Format("2006/01/02"), "rollout-"+at.Format("2006-01-02T15-04-05")+"-beta.jsonl")
	appendTranscript(t, path, `{"type":"message","timestamp":"`+at.Format(time.RFC3339)+`","payload":{"role":"user","content":"no, always build in release mode"}}`+"\n")
	got := runCandidatesJSON(t, "--limit", "2")
	if len(got) != 2 || got[0].SessionID != "beta" || got[1].SessionID != "beta" || got[0].Harness != "claude" || got[1].Harness != "codex" {
		t.Fatalf("unexpected tie order: %+v", got)
	}
}

func TestRulesCandidatesUndatedEvents(t *testing.T) {
	candidateEnv(t)
	const rel = "-home-u-proj"
	const cwd = "/home/u/proj"
	now := time.Now().Add(-time.Hour).Truncate(time.Second)
	for i, id := range []string{"first", "second"} {
		path := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), rel, id+".jsonl")
		at := now.Add(time.Duration(i) * time.Minute)
		writeClaudeFixture(t, path, id, []string{
			fixtureRow(id, "user", at.UTC().Format(time.RFC3339), cwd, "lint the shell scripts"),
			fixtureToolUse(id, "", cwd, "1", "shellcheck scripts/*.sh"),
			fixtureToolResult(id, "", cwd, "1", "zsh:1: command not found: shellcheck", true),
			fixtureToolUse(id, "", cwd, "2", "brew install shellcheck"),
			fixtureToolResult(id, "", cwd, "2", "==> Pouring shellcheck", false),
		})
	}
	writeClaudeFixture(t, filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), rel, "dialogue.jsonl"), "dialogue", []string{
		fixtureRow("dialogue", "user", now.Add(2*time.Minute).UTC().Format(time.RFC3339), cwd, "run the tests"),
		fixtureRow("dialogue", "assistant", "", cwd, "Skipped the race detector."),
		fixtureRow("dialogue", "user", "", cwd, "no, always run the race detector"),
	})
	seedCandidateSession(t, rel, "older", now.Add(-10*24*time.Hour),
		candidateTurn{"user", "run the tests"}, candidateTurn{"assistant", "Skipped the race detector."},
		candidateTurn{"user", "no, always run the integration suite"})
	got := runCandidatesJSON(t, "--since", "1d")
	if len(got) != 2 {
		t.Fatalf("recent candidates = %+v", got)
	}
	if fix := got[0]; fix.Kind != "fix" || fix.SessionID != "second" || fix.Date != now.Add(time.Minute).Format(time.DateOnly) {
		t.Errorf("recent fix = %+v", fix)
	}
	if rule := got[1]; rule.Kind != "rule" || rule.SessionID != "dialogue" || rule.Date != now.Add(2*time.Minute).Format(time.DateOnly) {
		t.Errorf("recent correction = %+v", rule)
	}
	if latest := runCandidatesJSON(t, "--limit", "1"); len(latest) != 1 || latest[0].SessionID != "dialogue" {
		t.Errorf("latest = %+v", latest)
	}
}

func TestRulesCandidatesEnrichesTargetFilesDraftAndBugClusters(t *testing.T) {
	candidateEnv(t)
	projDir := filepath.Join(t.TempDir(), "alpha")
	storeDir := filepath.Join(projDir, "internal", "store")
	if err := os.MkdirAll(storeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projDir, "CODING_STANDARDS.md"), []byte("# Standards\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lockFile := filepath.Join(storeDir, "lock.go")
	if err := os.WriteFile(lockFile, []byte("package store\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	const rel = "-work-alpha"
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	for i, id := range []string{"s1", "s2"} {
		ts := t0.Add(time.Duration(i+1) * time.Hour).UTC().Format(time.RFC3339)
		writeClaudeFixture(t, filepath.Join(claudeRoot, rel, id+".jsonl"), id, []string{
			fixtureRow(id, "user", ts, projDir, "fix store locking flake"),
			fixtureRow(id, "assistant", ts, projDir, []any{map[string]any{
				"type": "tool_use", "id": id + "-edit", "name": "Edit",
				"input": map[string]any{
					"file_path":  lockFile,
					"old_string": "flock_retry()",
					"new_string": "renameio_atomic()",
				},
			}}),
			fixtureToolResult(id, ts, projDir, id+"-edit", "ok", false),
			fixtureToolUse(id, ts, projDir, id+"-fail", "timeout 30 go test ./internal/store/..."),
			fixtureToolResult(id, ts, projDir, id+"-fail", "zsh:1: command not found: timeout", true),
			fixtureToolUse(id, ts, projDir, id+"-ok", "go test ./internal/store/..."),
			fixtureToolResult(id, ts, projDir, id+"-ok", "ok example.com/alpha/internal/store", false),
			fixtureRow(id, "assistant", ts, projDir, "We replaced flock_retry with renameio_atomic because flock_retry lost locks on NFS."),
		})
	}
	ts3 := t0.Add(3 * time.Hour).UTC().Format(time.RFC3339)
	writeClaudeFixture(t, filepath.Join(claudeRoot, rel, "s3.jsonl"), "s3", []string{
		fixtureRow("s3", "user", ts3, projDir, "try loop cleanup"),
		fixtureToolUse("s3", ts3, projDir, "s3-ok", "go test ./internal/store/..."),
		fixtureToolResult("s3", ts3, projDir, "s3-ok", "ok example.com/alpha/internal/store", false),
		fixtureRow("s3", "assistant", ts3, projDir, "We replaced single_shot_experiment with plain_loop because single_shot_experiment added overhead."),
	})

	got := runCandidatesJSON(t)
	var fixCand, clusterCand *ruleCandidate
	for i := range got {
		c := &got[i]
		if c.Kind == "fix" {
			fixCand = c
		}
		if c.Kind == "bug-cluster" {
			if strings.Contains(strings.ToLower(c.Error+c.DraftRule), "single_shot_experiment") {
				t.Fatalf("unexpected one-off bug-cluster candidate: %+v", *c)
			}
			if strings.Contains(strings.ToLower(c.Error+c.DraftRule), "flock_retry") {
				clusterCand = c
			}
		}
	}
	if fixCand == nil {
		t.Fatalf("expected fix candidate, got %+v", got)
	}
	if fixCand.Target != "CODING_STANDARDS.md" {
		t.Errorf("fix Target = %q, want CODING_STANDARDS.md", fixCand.Target)
	}
	if !strings.Contains(strings.Join(fixCand.Files, ","), "internal/store/lock.go") {
		t.Errorf("fix Files = %v, want internal/store/lock.go", fixCand.Files)
	}
	if fixCand.DraftRule == "" {
		t.Errorf("fix DraftRule is empty: %+v", *fixCand)
	}
	if clusterCand == nil {
		t.Fatalf("expected bug-cluster candidate for flock_retry, got %+v", got)
	}
	if clusterCand.SessionCount != 2 {
		t.Errorf("bug-cluster SessionCount = %d, want 2", clusterCand.SessionCount)
	}
	if clusterCand.Target != "CODING_STANDARDS.md" {
		t.Errorf("bug-cluster Target = %q, want CODING_STANDARDS.md", clusterCand.Target)
	}
	if clusterCand.Command != "" {
		t.Errorf("bug-cluster Command = %q, want empty", clusterCand.Command)
	}
	if !strings.Contains(strings.Join(clusterCand.Files, ","), "internal/store/lock.go") {
		t.Errorf("bug-cluster Files = %v, want internal/store/lock.go", clusterCand.Files)
	}
	if !strings.Contains(strings.ToLower(clusterCand.DraftRule), "renameio_atomic") {
		t.Errorf("bug-cluster DraftRule = %q, want renameio_atomic", clusterCand.DraftRule)
	}

	out, err := captureRun(t, "rules", "candidates")
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"target: CODING_STANDARDS.md", "files: internal/store/lock.go", "draft: "} {
		if !strings.Contains(out, part) {
			t.Errorf("missing %q in text output:\n%s", part, out)
		}
	}

	jsonOut, err := captureRun(t, "rules", "candidates", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var rawJSON any
	if err := json.Unmarshal([]byte(jsonOut), &rawJSON); err != nil {
		t.Fatalf("rules candidates --json not JSON: %v\n%s", err, jsonOut)
	}
	emitted := map[string]bool{}
	collectJSONKeys(rawJSON, nil, nil, emitted)
	sec := docSection(t, jsonOutputDoc(t), "## `deja rules candidates --json`")
	for _, k := range sortedSet(emitted) {
		if !namesKey(sec, k) {
			t.Errorf("deja [rules candidates --json] prints %q, and its section never names it", k)
		}
	}
}

func TestDedupeCandidatesPreservesIndependentSessionsAndLongSuffix(t *testing.T) {
	prefix := "no, always " + strings.Repeat("keep strict bounds on every cache lookup ", 9)
	alpha := prefix + "alpha"
	beta := prefix + "beta"
	in := []ruleCandidate{
		{Kind: "rule", Harness: "claude", SessionID: "s1", lineageKey: "o1", Correction: "no, always run go test -race", AgentBefore: "skipped"},
		{Kind: "rule", Harness: "claude", SessionID: "s2", lineageKey: "o2", Correction: "no, always run go test -race", AgentBefore: "skipped"},
		{Kind: "rule", Harness: "claude", SessionID: "s1-fork", lineageKey: "o1", Correction: "no, always run go test -race", AgentBefore: "skipped"},
		{Kind: "rule", Harness: "claude", SessionID: "s3", lineageKey: "o3", Correction: squeezeTrim(alpha, candidateQuote), fullCorrection: alpha, AgentBefore: "a"},
		{Kind: "rule", Harness: "claude", SessionID: "s3", lineageKey: "o3", Correction: squeezeTrim(beta, candidateQuote), fullCorrection: beta, AgentBefore: "a"},
	}
	got := dedupeCandidates(in)
	if len(got) != 4 {
		t.Fatalf("dedupeCandidates len = %d, want 4: %+v", len(got), got)
	}
	if got[0].SessionID != "s1" || got[1].SessionID != "s2" {
		t.Fatalf("expected both independent sessions preserved, got %+v", got[:2])
	}
}

func TestRulesCandidatesBugClusterColdStoreAndSincePurity(t *testing.T) {
	candidateEnv(t)
	projDir := filepath.Join(t.TempDir(), "gamma")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	now := time.Now().Add(-time.Hour).Truncate(time.Second)

	oldTS := now.Add(-45 * 24 * time.Hour).UTC().Format(time.RFC3339)
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-gamma", "old-exp.jsonl"), "old-exp", []string{
		fixtureRow("old-exp", "user", oldTS, projDir, "swap queue"),
		fixtureRow("old-exp", "assistant", oldTS, projDir, "We replaced legacy_queue_v1 with old_secret_repl because old_secret_why."),
	})
	for i := range 6 {
		id := "recent-" + string(rune('a'+i))
		ts := now.Add(time.Duration(i) * time.Minute).UTC().Format(time.RFC3339)
		msg := "just checking status"
		if i < 2 {
			msg = "We replaced legacy_queue_v1 with fresh_repl because fresh_why."
		}
		writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-gamma", id+".jsonl"), id, []string{
			fixtureRow(id, "user", ts, projDir, "work on queue"),
			fixtureRow(id, "assistant", ts, projDir, msg),
		})
	}
	got := runCandidatesJSON(t, "--since", "7d")
	var found *ruleCandidate
	for i := range got {
		if got[i].Kind == "bug-cluster" && strings.Contains(got[i].Error+got[i].DraftRule, "legacy_queue_v1") {
			found = &got[i]
		}
	}
	if found == nil {
		t.Fatalf("expected bug-cluster across >4 cold dirty sessions, got %+v", got)
	}
	if strings.Contains(found.Error+found.DraftRule, "old_secret_repl") || strings.Contains(found.Error+found.DraftRule, "old_secret_why") {
		t.Fatalf("bug-cluster leaked pre-cutoff fields: %+v", *found)
	}
	if !strings.Contains(found.DraftRule, "fresh_repl") || !strings.Contains(found.Error, "fresh_why") {
		t.Fatalf("bug-cluster missing in-window replacement/why: %+v", *found)
	}
}
