package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/app"
	"github.com/vshulcz/deja-vu/internal/hookengine"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/prompt"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/usage"
)

func initTestGitRepo(t *testing.T, root string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
}

func TestComputeFileHookProjectNamesPrefersFileRepoRoot(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	alpha := filepath.Join(tmp, "work", "alpha")
	beta := filepath.Join(tmp, "work", "beta")
	initTestGitRepo(t, alpha)
	initTestGitRepo(t, beta)
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(beta, "cmd", "app", "service.go")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	clearFileHookProjMemo()
	t.Cleanup(clearFileHookProjMemo)

	names, _ := computeFileHookProjectNames(t.TempDir(), alpha, target)
	var hasBeta, hasAlpha bool
	for _, n := range names {
		low := strings.ToLower(n)
		if strings.Contains(low, "beta") {
			hasBeta = true
		}
		if strings.Contains(low, "alpha") {
			hasAlpha = true
		}
	}
	if !hasBeta || hasAlpha {
		t.Fatalf("computeFileHookProjectNames(cwd=%s, target=%s) = %v; want beta only, no alpha", alpha, target, names)
	}
}

func TestMentionsFileRejectsGenericStemsAndPartialWords(t *testing.T) {
	cases := []struct {
		path string
		text string
	}{
		{"/work/app/cmd/deja/hook_tool_file.go", "update the hook documentation for tool users"},
		{"/work/app/internal/index/compacted_in_place.go", "placement of widgets in the sidebar changed"},
		{"/work/app/cmd/deja/digest_cache.go", "browser caches expired after 10 minutes"},
		{"/work/app/cmd/deja/live_session.go", "we went live with the new billing tier"},
	}
	for _, tc := range cases {
		if mentionsFile(tc.path, tc.text) {
			t.Errorf("mentionsFile(%q, %q) = true; want false", tc.path, tc.text)
		}
	}
}

func TestPersonalNoteDecisionForFileRequiresExplicitFileOrSymbol(t *testing.T) {
	tmp := t.TempDir()
	notesPath := filepath.Join(tmp, "notes.jsonl")
	t.Setenv("DEJA_NOTES_FILE", notesPath)
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)

	now := time.Now().UTC()
	if err := sources.AppendNote("work/alpha", "widget placement stays pinned to the left rail", now); err != nil {
		t.Fatalf("AppendNote prose: %v", err)
	}
	if err := sources.AppendNote("work/alpha", "compacted_in_place.go preserves earlier records across rewrites", now.Add(time.Second)); err != nil {
		t.Fatalf("AppendNote explicit: %v", err)
	}
	if err := sources.AppendNote("work/alpha", "always run widgetSyncWorker before closing the stream", now.Add(2*time.Second)); err != nil {
		t.Fatalf("AppendNote symbol: %v", err)
	}
	projs := func() []string { return []string{"work/alpha"} }
	pol := policy.Load()

	if got := personalNoteDecisionForFile("/work/alpha/widget_layout.go", nil, projs, pol); got != "" {
		t.Fatalf("unexpected bare-stem personal note match: %q", got)
	}
	if got := personalNoteDecisionForFile("/work/alpha/internal/index/compacted_in_place.go", nil, projs, pol); !strings.Contains(got, "compacted_in_place.go") {
		t.Fatalf("expected explicit filename match, got %q", got)
	}
	if got := personalNoteDecisionForFile("/work/alpha/internal/worker.go", []string{"widgetSyncWorker"}, projs, pol); !strings.Contains(got, "widgetSyncWorker") {
		t.Fatalf("expected specific symbol match, got %q", got)
	}
}

func TestLiveRuleRepoKeyForPathsPrefersFileRepoRoot(t *testing.T) {
	tmp := t.TempDir()
	umbrella := filepath.Join(tmp, "umbrella")
	repoB := filepath.Join(umbrella, "repo-b")
	initTestGitRepo(t, repoB)
	t.Setenv("HOME", umbrella)
	t.Setenv("USERPROFILE", umbrella)
	target := filepath.Join(repoB, "pkg", "handler.go")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}

	if got := liveRuleRepoKey(umbrella); got != "" {
		t.Fatalf("liveRuleRepoKey(umbrella=%s) = %q; want empty for HOME outside git repo", umbrella, got)
	}
	got := liveRuleRepoKeyForPaths(umbrella, []string{target})
	want := liveRuleRepoKey(repoB)
	if got == "" || got != want {
		t.Fatalf("liveRuleRepoKeyForPaths = %q; want %q", got, want)
	}

	workspace := filepath.Join(tmp, "workspace")
	repoC := filepath.Join(workspace, "repo-c")
	initTestGitRepo(t, repoC)
	targetC := filepath.Join(repoC, "main.go")
	if gotC, wantC := liveRuleRepoKeyForPaths(workspace, []string{targetC}), liveRuleRepoKey(repoC); gotC == "" || gotC != wantC {
		t.Fatalf("liveRuleRepoKeyForPaths(workspace) = %q; want %q", gotC, wantC)
	}
}

func TestFilterSessionsForAutoInjectDropsSupersededAndRejected(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	ss := []model.Session{
		{Harness: "claude", ID: "rej-1", Lifecycle: model.LifecycleRejected, LifecycleNote: "broke retries", Updated: now},
		{Harness: "claude", ID: "sup-1", Lifecycle: model.LifecycleSuperseded, Updated: now.Add(-time.Minute)},
		{Harness: "claude", ID: "cur-1", Updated: now.Add(-2 * time.Minute)},
	}
	got, warn := filterSessionsForAutoInject(dir, ss)
	if len(got) != 1 || got[0].ID != "cur-1" {
		t.Fatalf("filterSessionsForAutoInject kept %+v; want only cur-1", got)
	}
	if !strings.Contains(warn, "broke retries") {
		t.Fatalf("expected rejection warning to carry note, got %q", warn)
	}
}

func TestBranchContinuityRejectsConflictingBranchAndPrefersExact(t *testing.T) {
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "alpha")
	initTestGitRepo(t, repo)
	now := time.Now().UTC()

	mA, cA := sessionBranchAffinity(model.Session{Messages: []model.Message{{Role: "user", Text: "work", Branch: "feat/other"}}}, "feat/target")
	if mA || !cA {
		t.Fatalf("expected conflicting branch affinity, got matches=%v conflicts=%v", mA, cA)
	}
	mB, cB := sessionBranchAffinity(model.Session{Messages: []model.Message{{Role: "user", Text: "work", Branch: "feat/target"}}}, "feat/target")
	if !mB || cB {
		t.Fatalf("expected exact branch affinity, got matches=%v conflicts=%v", mB, cB)
	}

	recent := []model.Session{
		{
			Harness: "claude", ID: "other-branch", Project: "alpha", Updated: now,
			Messages: []model.Message{
				{Role: "user", Text: "Implement parser fallback", Branch: "feat/other", Time: now},
				{Role: "assistant", Text: "Updated parser fallback and ran tests.", Branch: "feat/other", Time: now},
			},
		},
		{
			Harness: "claude", ID: "neutral-branch", Project: "alpha", Updated: now.Add(-time.Minute),
			Messages: []model.Message{
				{Role: "user", Text: "Fix cache eviction loop", Time: now.Add(-time.Minute)},
				{Role: "assistant", Text: "Patched eviction loop and left follow-up note.", Time: now.Add(-time.Minute)},
			},
		},
		{
			Harness: "claude", ID: "exact-branch", Project: "alpha", Updated: now.Add(-2 * time.Minute),
			Messages: []model.Message{
				{Role: "user", Text: "Wire retry backoff timer", Branch: "feat/target", Time: now.Add(-2 * time.Minute)},
				{Role: "assistant", Text: "Wired retry backoff timer cleanly.", Branch: "feat/target", Time: now.Add(-2 * time.Minute)},
			},
		},
	}
	chosen, _, ok := selectBranchContinuityForBranch(repo, "feat/target", recent)
	if !ok || chosen.ID != "exact-branch" {
		t.Fatalf("selectBranchContinuityForBranch chose %q (ok=%v); want exact-branch", chosen.ID, ok)
	}
	chosenNoExact, _, ok := selectBranchContinuityForBranch(repo, "feat/target", recent[:1])
	if ok {
		t.Fatalf("expected conflicting-only branch session to be skipped, got %q", chosenNoExact.ID)
	}
}

func TestCompactedCutoffAndResolveQueryScope(t *testing.T) {
	dir := t.TempDir()
	ws := filepath.Join(t.TempDir(), "alpha")
	initTestGitRepo(t, ws)
	t1 := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(30 * time.Minute)
	t3 := t2.Add(15 * time.Minute)

	_, err := index.PutCompaction(dir, index.CompactionState{
		SessionID:        "live-compacted",
		Harness:          "claude",
		Workspace:        ws,
		Project:          "alpha",
		SourceDigest:     "digest-1",
		CapturedAt:       t2.Add(time.Minute),
		CompactedThrough: t2,
	})
	if err != nil {
		t.Fatalf("PutCompaction: %v", err)
	}
	cutoff, ok := index.CompactedCutoff(dir, "live-compacted")
	if !ok || !cutoff.Equal(t2) {
		t.Fatalf("CompactedCutoff = (%v, %v); want (%v, true)", cutoff, ok, t2)
	}

	sc, err := app.ResolveQueryScope(app.QueryScopeInput{
		IndexDir:           dir,
		CWD:                ws,
		IncludeLiveLineage: true,
		LiveLineageCut: func(string) (map[string]bool, map[string]time.Time) {
			return map[string]bool{"live-compacted": true, "live-fresh": true}, nil
		},
		CompactedCutoff: index.CompactedCutoff,
	})
	if err != nil {
		t.Fatalf("ResolveQueryScope: %v", err)
	}
	if sc.ExcludeIDs["live-compacted"] || !sc.ExcludeIDs["live-fresh"] {
		t.Fatalf("ExcludeIDs = %v; want live-fresh only", sc.ExcludeIDs)
	}
	if !sc.ExcludeFrom["live-compacted"].Equal(t2) {
		t.Fatalf("ExcludeFrom = %v; want live-compacted at %v", sc.ExcludeFrom, t2)
	}

	var opts search.Options
	sc.ApplyToSearch(&opts)
	qo := query.Options{ExcludeFrom: opts.ExcludeFrom}
	if qo.CutRecord("live-compacted", t1) {
		t.Fatal("pre-compaction record must remain searchable")
	}
	if qo.CutRecord("live-compacted", t2) {
		t.Fatal("record at compaction boundary must remain searchable")
	}
	if !qo.CutRecord("live-compacted", t3) {
		t.Fatal("post-compaction record must be excluded")
	}
	if !qo.CutRecord("live-compacted", time.Time{}) {
		t.Fatal("untimed record of compacted live session must be excluded")
	}

	cut := cutSession(model.Session{
		ID: "live-compacted",
		Messages: []model.Message{
			{Role: "user", Text: "before", Time: t1},
			{Role: "user", Text: "after", Time: t3},
			{Role: "user", Text: "untimed"},
		},
	}, opts)
	if len(cut.Messages) != 1 || cut.Messages[0].Text != "before" {
		t.Fatalf("cutSession kept %+v; want only 'before'", cut.Messages)
	}
}

func TestMidSessionRefreshBucketsAndLimits(t *testing.T) {
	dir := t.TempDir()
	ws := filepath.Join(t.TempDir(), "alpha")
	initTestGitRepo(t, ws)
	transcript := filepath.Join(t.TempDir(), "session.jsonl")
	big := make([]byte, midSessionRefreshBytes+16)
	if err := os.WriteFile(transcript, big, 0o644); err != nil {
		t.Fatal(err)
	}

	if got, _ := maybeMidSessionRefresh(dir, ws, "sid-1", transcript, 0); got != "" {
		t.Fatalf("expected silence with no active rules and zero fail streak, got %q", got)
	}
	if got, _ := maybeMidSessionRefresh(dir, ws, "sid-1", transcript, 3); got != "" {
		t.Fatalf("expected silence with no active rules or goal even during fail streak, got %q", got)
	}
	appendLiveRuleWithRepo(filepath.Join(dir, "live_rules.jsonl"), sources.RepoEntry{
		ID: "r1", Kind: "rule", Text: "always run unit tests before committing", Files: []string{"worker.go"}, Date: "2026-06-04", From: "sid-1",
	}, nil, ws)
	smallTranscript := filepath.Join(t.TempDir(), "small.jsonl")
	if err := os.WriteFile(smallTranscript, []byte("small\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, _ := maybeMidSessionRefresh(dir, ws, "sid-1", smallTranscript, 0); got != "" {
		t.Fatalf("expected silence below size and tool bucket thresholds, got %q", got)
	}
	got, tok := maybeMidSessionRefresh(dir, ws, "sid-1", smallTranscript, 3)
	if !strings.Contains(got, "always run unit tests") || tok != "midrefresh:fail:1" {
		t.Fatalf("maybeMidSessionRefresh(fail=3) = (%q, %q); want rule with midrefresh:fail:1", got, tok)
	}
	if len(got) > midSessionRefreshMaxBytes {
		t.Fatalf("refresh block %d bytes exceeds %d", len(got), midSessionRefreshMaxBytes)
	}
	hookengine.NewLedger(dir).RecordIDs("sid-1", tok)
	if dup, _ := maybeMidSessionRefresh(dir, ws, "sid-1", smallTranscript, 3); dup != "" {
		t.Fatalf("expected ledger dedupe on second call, got %q", dup)
	}
}

func TestRememberPersonalScopeAcceptsTopic(t *testing.T) {
	tmp := t.TempDir()
	notesPath := filepath.Join(tmp, "notes.jsonl")
	t.Setenv("DEJA_NOTES_FILE", notesPath)
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("DEJA_INDEX_MANUAL", "1")
	ws := filepath.Join(tmp, "work", "alpha")
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	if err := runRemember(dir, []string{"--project", "alpha", "--topic", "retry-policy", "Cap retries at three attempts."}); err != nil {
		t.Fatalf("runRemember personal --topic failed: %v", err)
	}
	raw, err := os.ReadFile(notesPath)
	if err != nil {
		t.Fatalf("read notes: %v", err)
	}
	if !strings.Contains(string(raw), "topic:retry-policy") {
		t.Fatalf("expected topic:retry-policy tag in note, got %s", string(raw))
	}
}

func TestMidSessionRefreshPreCompactionGoal(t *testing.T) {
	dir := t.TempDir()
	ws := filepath.Join(t.TempDir(), "alpha")
	initTestGitRepo(t, ws)
	transcript := filepath.Join(t.TempDir(), "claude.jsonl")
	// Write a minimal Claude-format JSONL transcript with a clear user goal and
	// enough padding to exceed midSessionRefreshBytes without any compaction.
	pad := strings.Repeat("x", midSessionRefreshBytes)
	line := `{"type":"user","sessionId":"sid-precomp","timestamp":"2026-06-01T10:00:00Z","cwd":"` + filepath.ToSlash(ws) + `","message":{"role":"user","content":"Implement retry backoff cap for billing sync worker."}}` + "\n"
	filler := `{"type":"assistant","sessionId":"sid-precomp","timestamp":"2026-06-01T10:01:00Z","message":{"role":"assistant","content":"` + pad + `"}}` + "\n"
	if err := os.WriteFile(transcript, []byte(line+filler), 0o644); err != nil {
		t.Fatal(err)
	}

	got, tok := maybeMidSessionRefresh(dir, ws, "sid-precomp", transcript, 0)
	if got == "" || !strings.HasPrefix(tok, "midrefresh:sz:") {
		t.Fatalf("maybeMidSessionRefresh pre-compaction = (%q, %q); want goal refresh", got, tok)
	}
	if !strings.Contains(got, "retry backoff cap") {
		t.Fatalf("expected pre-compaction live goal in refresh, got %q", got)
	}
}

func TestCoordEditThrashRefreshAndResetOnVerify(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(t.TempDir(), "alpha")
	initTestGitRepo(t, repo)
	target := filepath.Join(repo, "pkg", "worker.go")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}

	runEdit := func(event, toolUseID string) string {
		return coordRunToolHook(t, dir, map[string]any{
			"hook_event_name": event,
			"tool_name":       "Edit",
			"tool_use_id":     toolUseID,
			"tool_input":      map[string]any{"file_path": target},
			"session_id":      "thrash-sess",
			"cwd":             repo,
		})
	}
	// Pre+Post pairs share tool_use_id and must count once each.
	for i := 1; i <= 3; i++ {
		id := "call-" + string(rune('0'+i))
		if w := runEdit("PreToolUse", id); strings.Contains(w, "repeated edits") {
			t.Fatalf("edit %d should not trigger thrash warning, got %q", i, w)
		}
		if w := runEdit("PostToolUse", id); strings.Contains(w, "repeated edits") {
			t.Fatalf("post edit %d should not double-count or trigger warning, got %q", i, w)
		}
	}
	w4 := runEdit("PreToolUse", "call-4")
	if !strings.Contains(w4, "repeated edits (4x)") || !strings.Contains(w4, "worker.go") {
		t.Fatalf("4th distinct edit must trigger thrash refresh, got %q", w4)
	}
	// Passing verify resets the edit count.
	coordRecordCommandOutcome(dir, repo, "thrash-sess", "go test ./pkg/...", false)
	for i := 5; i <= 7; i++ {
		id := "call-" + string(rune('0'+i))
		if w := runEdit("PreToolUse", id); strings.Contains(w, "repeated edits") {
			t.Fatalf("edit %d after passing verify should not trigger warning, got %q", i, w)
		}
	}
	// Identical duplicate PreToolUse Edit payloads without tool_use_id within
	// the dedup window must coalesce instead of tripping the thrash threshold.
	runDupEdit := func() string {
		return coordRunToolHook(t, dir, map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Edit",
			"tool_input":      map[string]any{"file_path": target, "old_string": "a", "new_string": "b"},
			"session_id":      "thrash-dup-sess",
			"cwd":             repo,
		})
	}
	for i := 1; i <= 4; i++ {
		if w := runDupEdit(); strings.Contains(w, "repeated edits") {
			t.Fatalf("duplicate edit %d without tool_use_id should coalesce, got %q", i, w)
		}
	}
	// Distinct edits without tool_use_id still count toward the thrash threshold.
	target2 := filepath.Join(repo, "pkg", "worker2.go")
	runNoIDEdit := func(i int) string {
		return coordRunToolHook(t, dir, map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Edit",
			"tool_input":      map[string]any{"file_path": target2, "old_string": "a", "new_string": fmt.Sprintf("v%d", i)},
			"session_id":      "thrash-noid-sess",
			"cwd":             repo,
		})
	}
	for i := 1; i <= 3; i++ {
		if w := runNoIDEdit(i); strings.Contains(w, "repeated edits") {
			t.Fatalf("distinct no-id edit %d should not trigger thrash warning, got %q", i, w)
		}
	}
	if w4 := runNoIDEdit(4); !strings.Contains(w4, "repeated edits (4x)") || !strings.Contains(w4, "worker2.go") {
		t.Fatalf("4th distinct no-id edit must trigger thrash refresh, got %q", w4)
	}
}

func TestAntigravityThrashRefreshDetectsRepeatedEdits(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "alpha")
	initTestGitRepo(t, repo)
	target := filepath.Join(repo, "pkg", "worker.go")
	makeEditStep := func() transcriptStep {
		return transcriptStep{
			Type: "PLANNER_RESPONSE",
			ToolCalls: []any{
				map[string]any{"name": "edit_file", "args": map[string]any{"Path": target}},
			},
		}
	}
	steps := []transcriptStep{makeEditStep(), makeEditStep(), makeEditStep(), makeEditStep()}
	file, count := antigravityThrashFile(repo, steps)
	if count != 4 || !strings.Contains(file, "worker.go") {
		t.Fatalf("antigravityThrashFile = (%q, %d); want (worker.go, 4)", file, count)
	}
	// A newer passing command clears the streak.
	stepsWithPass := append([]transcriptStep{{
		Type:    "PLANNER_RESPONSE",
		Content: "ok",
		ToolCalls: []any{
			map[string]any{"name": "run_command", "args": map[string]any{"CommandLine": "go test ./pkg/..."}},
		},
	}}, steps...)
	if file2, count2 := antigravityThrashFile(repo, stepsWithPass); count2 != 0 || file2 != "" {
		t.Fatalf("expected passing verify step to reset thrash streak, got (%q, %d)", file2, count2)
	}
}

func TestPromptHasDomainSpecificityFiltersConversationalAndBareNumbers(t *testing.T) {
	no := []string{
		"да, давай 1 потом 3",
		"что дальше делаем? хорошо ли ты критику проработал?",
		"продолжай, пункт 2 и 12",
	}
	for _, asked := range no {
		if promptHasDomainSpecificity(asked, prompt.Terms(focusPromptForTaskRecall(asked))) {
			t.Errorf("promptHasDomainSpecificity(%q) = true, want false", asked)
		}
	}
	yes := []string{
		"#6832",
		"v0.26.2",
		"hook_prompt.go",
		"exit 8",
		"arm64",
		"port 8080",
	}
	for _, asked := range yes {
		if !promptHasDomainSpecificity(asked, prompt.Terms(focusPromptForTaskRecall(asked))) {
			t.Errorf("promptHasDomainSpecificity(%q) = false, want true", asked)
		}
	}
}

func TestSelectAntigravityWorkspacesDropsNonGitParentAndPrefersNewestStep(t *testing.T) {
	parentDir := t.TempDir()
	alphaRepo := filepath.Join(parentDir, "alpha")
	betaRepo := filepath.Join(parentDir, "beta")
	initTestGitRepo(t, alphaRepo)
	initTestGitRepo(t, betaRepo)

	ws, proj := selectAntigravityWorkspaces([]string{parentDir, alphaRepo}, "", nil)
	if ws != alphaRepo || proj != alphaRepo {
		t.Fatalf("Case A: got (%q, %q), want (%q, %q)", ws, proj, alphaRepo, alphaRepo)
	}

	// transcriptTailSteps returns newest-first: steps[0] is the latest tool call.
	steps := []transcriptStep{
		{
			Type: "PLANNER_RESPONSE",
			ToolCalls: []any{
				map[string]any{"name": "edit_file", "args": map[string]any{"Path": filepath.Join(alphaRepo, "a.go")}},
			},
		},
		{
			Type: "PLANNER_RESPONSE",
			ToolCalls: []any{
				map[string]any{"name": "edit_file", "args": map[string]any{"Path": filepath.Join(betaRepo, "b.go")}},
			},
		},
	}
	ws2, proj2 := selectAntigravityWorkspaces([]string{parentDir, alphaRepo, betaRepo}, "", steps)
	if ws2 != alphaRepo || proj2 != alphaRepo {
		t.Fatalf("Case B: got (%q, %q), want (%q, %q)", ws2, proj2, alphaRepo, alphaRepo)
	}
}

func TestRecallMarathonSessionBoundsConclusionsToMatchedEpisode(t *testing.T) {
	hermeticEnv(t)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	cwd := "/work/alpha"
	base := time.Date(2026, 9, 10, 10, 0, 0, 0, time.UTC)
	ts := func(mins int) string { return base.Add(time.Duration(mins) * time.Minute).Format(time.RFC3339) }

	lines := []string{
		// Turn 1: unrelated opening.
		fixtureRow("marathon-1", "user", ts(0), cwd, "Check initial repository layout."),
		fixtureRow("marathon-1", "assistant", ts(1), cwd, "Layout looks clean."),
		// Turn 2: target episode about token_bucket_limiter.
		fixtureRow("marathon-1", "user", ts(2), cwd, "Fix token_bucket_limiter burst clamp."),
		fixtureRow("marathon-1", "assistant", ts(3), cwd, []any{map[string]any{
			"type": "tool_use", "id": "edit-1", "name": "Edit",
			"input": map[string]any{
				"file_path":  "/work/alpha/pkg/ratelimit/bucket.go",
				"old_string": "burst := n",
				"new_string": "burst := clamp(n)",
			},
		}}),
		fixtureToolResult("marathon-1", ts(3), cwd, "edit-1", "ok", false),
		fixtureToolUse("marathon-1", ts(4), cwd, "bash-1", "go test ./pkg/ratelimit/..."),
		fixtureToolResult("marathon-1", ts(4), cwd, "bash-1", "ok  pkg/ratelimit 0.1s", false),
		fixtureRow("marathon-1", "assistant", ts(5), cwd, "Fixed token_bucket_limiter burst clamp in bucket.go."),
	}
	// Turns 3..21: filler turns so userTurns >= longSessionTurns (20).
	for i := 3; i <= 21; i++ {
		lines = append(lines,
			fixtureRow("marathon-1", "user", ts(i*2), cwd, fmt.Sprintf("Filler check number %d.", i)),
			fixtureRow("marathon-1", "assistant", ts(i*2+1), cwd, fmt.Sprintf("Completed filler check number %d.", i)),
		)
	}
	// Turn 22: unrelated closing episode that would leak into whole-session touched/ran/diff.
	lines = append(lines,
		fixtureRow("marathon-1", "user", ts(50), cwd, "Build invoice_pdf_exporter module."),
		fixtureRow("marathon-1", "assistant", ts(51), cwd, []any{map[string]any{
			"type": "tool_use", "id": "edit-2", "name": "Edit",
			"input": map[string]any{
				"file_path":  "/work/alpha/pkg/billing/invoice.go",
				"old_string": "pdf := nil",
				"new_string": "pdf := newExporter()",
			},
		}}),
		fixtureToolResult("marathon-1", ts(51), cwd, "edit-2", "ok", false),
		fixtureToolUse("marathon-1", ts(52), cwd, "bash-2", "go test ./pkg/billing/..."),
		fixtureToolResult("marathon-1", ts(52), cwd, "bash-2", "ok  pkg/billing 0.2s", false),
		fixtureRow("marathon-1", "assistant", ts(53), cwd, "Added invoice_pdf_exporter in invoice.go."),
	)

	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-alpha", "marathon-1.jsonl"), "marathon-1", lines)
	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	text := recallPageText(t, dir, "token_bucket_limiter")
	for _, want := range []string{"bucket.go", "go test ./pkg/ratelimit/..."} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in marathon recall output:\n%s", want, text)
		}
	}
	for _, bad := range []string{"invoice.go", "go test ./pkg/billing/..."} {
		if strings.Contains(text, bad) {
			t.Errorf("unexpected unrelated episode artifact %q leaked into marathon recall output:\n%s", bad, text)
		}
	}
}

func TestRecallAnnotatesAndDemotesAbandonedApproachBelowPivotSession(t *testing.T) {
	hermeticEnv(t)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	cwd := "/work/alpha"
	oldLines := []string{
		fixtureRow("old-bus", "user", "2026-09-01T10:00:00Z", cwd, "Configure legacy_event_bus for event dispatch (old_bus_doc)."),
		fixtureRow("old-bus", "assistant", "2026-09-01T10:02:00Z", cwd, "Enabled legacy_event_bus retries and legacy_event_bus queue defaults for old_bus_doc."),
		fixtureRow("old-bus", "user", "2026-09-01T10:04:00Z", cwd, "Confirm legacy_event_bus startup settings for legacy_event_bus workers."),
		fixtureRow("old-bus", "assistant", "2026-09-01T10:05:00Z", cwd, "Verified legacy_event_bus startup defaults in old_bus_doc."),
	}
	newLines := []string{
		fixtureRow("new-pivot", "user", "2026-09-05T10:00:00Z", cwd, "Fix dropped messages under backpressure (new_pivot_doc)."),
		fixtureToolUse("new-pivot", "2026-09-05T10:01:00Z", cwd, "b-piv", "go test ./pkg/bus/..."),
		fixtureToolResult("new-pivot", "2026-09-05T10:01:00Z", cwd, "b-piv", "ok  pkg/bus 0.1s", false),
		fixtureRow("new-pivot", "assistant", "2026-09-05T10:02:00Z", cwd, "We replaced legacy_event_bus with nats_jetstream because legacy_event_bus dropped messages under backpressure (new_pivot_doc)."),
	}
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-alpha", "old-bus.jsonl"), "old-bus", oldLines)
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-alpha", "new-pivot.jsonl"), "new-pivot", newLines)

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	text := recallPageText(t, dir, "legacy_event_bus")
	newIdx := strings.Index(text, "new_pivot_doc")
	oldIdx := strings.Index(text, "old_bus_doc")
	if newIdx < 0 || oldIdx < 0 {
		t.Fatalf("expected both sessions in recall output (new=%d old=%d):\n%s", newIdx, oldIdx, text)
	}
	if newIdx > oldIdx {
		t.Errorf("expected pivot session before abandoned session:\n%s", text)
	}
	if !strings.Contains(text, "[a later decision replaced this") || !strings.Contains(text, "nats_jetstream") {
		t.Errorf("expected superseded annotation mentioning nats_jetstream:\n%s", text)
	}
}

func TestRecallIntraSessionPivotSurfacesLatestDatabaseChoice(t *testing.T) {
	hermeticEnv(t)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	cwd := "/work/alpha"
	lines := []string{
		fixtureRow("db-intra", "user", "2026-09-01T10:00:00Z", cwd, "What should we use for our database choice in this service?"),
		fixtureRow("db-intra", "assistant", "2026-09-01T10:01:00Z", cwd, "Use SQLite for the database choice so local setup stays small."),
		fixtureRow("db-intra", "user", "2026-09-01T10:05:00Z", cwd, "We hit SQLITE_BUSY under concurrent writes on the database choice."),
		fixtureRow("db-intra", "assistant", "2026-09-01T10:06:00Z", cwd, "Switching from SQLite to PostgreSQL for the database choice because SQLITE_BUSY broke concurrent writes."),
	}
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-alpha", "db-intra.jsonl"), "db-intra", lines)

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	text := recallPageText(t, dir, "database choice")
	if !strings.Contains(text, "PostgreSQL") {
		t.Fatalf("expected intra-session pivot to surface PostgreSQL in recall output:\n%s", text)
	}
}

func TestRecallCrossSessionSupersessionAndActiveInvariants(t *testing.T) {
	hermeticEnv(t)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	cwd := "/work/alpha"
	oldLines := []string{
		fixtureRow("db-old", "user", "2026-09-01T10:00:00Z", cwd, "Configure SQLite as our database layer (db_old_marker)."),
		fixtureRow("db-old", "assistant", "2026-09-01T10:02:00Z", cwd, "Configured SQLite defaults for the database layer (db_old_marker)."),
		fixtureRow("db-old", "user", "2026-09-01T10:04:00Z", cwd, "Confirm SQLite settings for the database (db_old_marker)."),
		fixtureRow("db-old", "assistant", "2026-09-01T10:05:00Z", cwd, "Verified SQLite startup defaults for the database (db_old_marker)."),
	}
	newLines := []string{
		fixtureRow("db-new", "user", "2026-09-05T10:00:00Z", cwd, "Fix concurrent write lock errors in the database (db_new_marker)."),
		fixtureToolUse("db-new", "2026-09-05T10:01:00Z", cwd, "b-db", "go test ./pkg/db/..."),
		fixtureToolResult("db-new", "2026-09-05T10:01:00Z", cwd, "b-db", "ok  pkg/db 0.1s", false),
		fixtureRow("db-new", "assistant", "2026-09-05T10:02:00Z", cwd, "We replaced SQLite with PostgreSQL as our database because SQLite locked under concurrent writes (db_new_marker)."),
	}
	unrelatedLines := []string{
		fixtureRow("palette-note", "user", "2026-09-06T10:00:00Z", cwd, "Adjust color palette spacing tokens (unrelated_marker)."),
		fixtureRow("palette-note", "assistant", "2026-09-06T10:01:00Z", cwd, "Updated spacing scale to 8px (unrelated_marker)."),
	}
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-alpha", "db-old.jsonl"), "db-old", oldLines)
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-alpha", "db-new.jsonl"), "db-new", newLines)
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-alpha", "palette-note.jsonl"), "palette-note", unrelatedLines)

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	text := recallPageText(t, dir, "database")
	newIdx := strings.Index(text, "db_new_marker")
	oldIdx := strings.Index(text, "db_old_marker")
	if newIdx < 0 || oldIdx < 0 {
		t.Fatalf("expected both database sessions in recall output (new=%d old=%d):\n%s", newIdx, oldIdx, text)
	}
	if newIdx > oldIdx {
		t.Errorf("expected replacement session before superseded SQLite session:\n%s", text)
	}
	if !strings.Contains(text, "[a later decision replaced this") || !strings.Contains(text, "PostgreSQL") {
		t.Errorf("expected superseded annotation mentioning PostgreSQL:\n%s", text)
	}
	invStart := strings.Index(text, "Active project invariants:\n")
	if invStart < 0 {
		t.Fatalf("expected Active project invariants header:\n%s", text)
	}
	invBlock := text[invStart:]
	if end := strings.Index(invBlock, "\n\n"); end >= 0 {
		invBlock = invBlock[:end+2]
	}
	if len(invBlock) > recallInvariantsMaxBytes {
		t.Errorf("Active project invariants block exceeded %d bytes (%d):\n%s", recallInvariantsMaxBytes, len(invBlock), invBlock)
	}
	lowInv := strings.ToLower(invBlock)
	if !strings.Contains(lowInv, "postgresql") || !strings.Contains(lowInv, "sqlite") {
		t.Errorf("expected Active project invariants to name PostgreSQL replacing SQLite:\n%s", invBlock)
	}

	unrelated := recallPageText(t, dir, "color palette spacing")
	if strings.Contains(unrelated, "Active project invariants:") {
		t.Errorf("expected Active project invariants to stay silent on unrelated query:\n%s", unrelated)
	}
}

func TestIsPlausibleInvariantReplacement(t *testing.T) {
	const proj = "repo:github.com/acme/widget"
	cases := []struct {
		rep  string
		want bool
	}{
		{"", false},
		{"user", false},
		{"assistant", false},
		{"system", false},
		{"чтение", false},
		{"something", false},
		{"the", false},
		{"read-only", false},
		{"along", false},
		{"avoid", false},
		{"hook", false},
		{"acme", false},
		{"still-open", false},
		{"stand", false},
		{"window", false},
		{"fixture", false},
		{"table", false},
		{"Switching", false},
		{"track", false},
		{"multi-step", false},
		{"pre-commit", false},
		{"PostgreSQL", true},
		{"redis_cluster", true},
		{"chi_router", true},
		{"pgxpool", true},
		{"readManifestCached", true},
		{"pgx-pool", true},
		{"chi-router", true},
	}
	for _, tc := range cases {
		if got := isPlausibleInvariantReplacement(proj, tc.rep); got != tc.want {
			t.Errorf("isPlausibleInvariantReplacement(%q, %q) = %v, want %v", proj, tc.rep, got, tc.want)
		}
	}
}

func TestFilterActiveInvariantsBlockDropsImplausibleSidecarItems(t *testing.T) {
	const proj = "repo:github.com/acme/widget"
	hits := []search.Hit{
		{Session: model.Session{Project: proj}},
	}
	items := []index.ExperienceItem{
		{Kind: index.ExperienceAbandoned, Project: proj, Subject: "along", Display: "along", Replacement: "hook", Why: "stale noise"},
		{Kind: index.ExperienceAbandoned, Project: proj, Subject: "readmanifest", Display: "readManifest", Replacement: "avoid", Why: "bad replacement"},
		{Kind: index.ExperienceAbandoned, Project: proj, Subject: "acme", Display: "acme", Replacement: "pgxpool", Why: "forge owner subject"},
		{Kind: index.ExperienceAbandoned, Project: proj, Subject: "still-open", Display: "still-open", Replacement: "pgxpool", Why: "modifier subject"},
		{Kind: index.ExperienceAbandoned, Project: proj, Subject: "badger", Display: "badger", Replacement: "acme", Why: "forge owner replacement"},
		{Kind: index.ExperienceSettled, Project: proj, Subject: "along", Display: "along", Why: "stopword settled"},
		{Kind: index.ExperienceAbandoned, Project: proj, Subject: "readmanifest", Display: "readManifest", Replacement: "readManifestCached", Why: "cached manifest reads"},
	}
	got := filterActiveInvariantsBlock(proj, "readManifest along acme still-open badger", hits, items)
	for _, banned := range []string{"along", "avoid", "hook", "acme", "still-open", "badger"} {
		if strings.Contains(got, banned) {
			t.Errorf("expected %q to be filtered from invariants block, got:\n%s", banned, got)
		}
	}
	if !strings.Contains(got, "readManifestCached") || !strings.Contains(got, "readManifest") {
		t.Errorf("expected valid readManifestCached replacing readManifest, got:\n%s", got)
	}
}

func TestApplyExperienceSupersessionPreservesAcceptedAndChecksHitSubject(t *testing.T) {
	hermeticEnv(t)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	cwd := filepath.Join(t.TempDir(), "alpha")
	oldLines := []string{
		fixtureRow("accepted-old", "user", "2026-09-01T10:00:00Z", cwd, "Use legacy_cache_x for sessions."),
		fixtureRow("accepted-old", "assistant", "2026-09-01T10:02:00Z", cwd, "Configured legacy_cache_x defaults."),
	}
	unrelatedLines := []string{
		fixtureRow("unrelated-old", "user", "2026-09-02T10:00:00Z", cwd, "Tune retry timeout defaults."),
		fixtureRow("unrelated-old", "assistant", "2026-09-02T10:02:00Z", cwd, "Updated retry timeout constant."),
	}
	pivotLines := []string{
		fixtureRow("pivot-new", "user", "2026-09-05T10:00:00Z", cwd, "Replace legacy_cache_x."),
		fixtureRow("pivot-new", "assistant", "2026-09-05T10:02:00Z", cwd, "We replaced legacy_cache_x with redis_cluster because legacy_cache_x stalled under load."),
	}
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-alpha", "accepted-old.jsonl"), "accepted-old", oldLines)
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-alpha", "unrelated-old.jsonl"), "unrelated-old", unrelatedLines)
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-alpha", "pivot-new.jsonl"), "pivot-new", pivotLines)

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	seedSessionLifecycle(t, dir, "accepted-old", model.LifecycleAccepted, "still active")
	hits := make([]search.Hit, 0, 2)
	for _, id := range []string{"accepted-old", "unrelated-old"} {
		s, ok, ferr := index.FindByID(dir, id)
		if ferr != nil || !ok {
			t.Fatalf("FindByID(%q): ok=%v err=%v", id, ok, ferr)
		}
		hits = append(hits, search.Hit{Session: s})
	}
	attachLifecycles(dir, hits)
	for _, h := range hits {
		if h.Session.ID == "accepted-old" {
			if h.Lifecycle != model.LifecycleAccepted {
				t.Fatalf("attachLifecycles dropped accepted state: got %q", h.Lifecycle)
			}
			if line := lifecycleLine(h); line != "" {
				t.Fatalf("lifecycleLine should stay empty for accepted hit, got %q", line)
			}
		}
	}
	applyExperienceSupersession(dir, "legacy_cache_x", hits)
	for _, h := range hits {
		if h.Session.ID == "accepted-old" && h.Lifecycle != model.LifecycleAccepted {
			t.Errorf("accepted hit was overwritten by experience supersession: %+v", h)
		}
		if h.Session.ID == "unrelated-old" && h.Lifecycle != "" {
			t.Errorf("unrelated hit without subject match was marked superseded: %+v", h)
		}
	}
}

func TestMidSessionRefreshRespectsPolicyIgnoreAndCompactionFailure(t *testing.T) {
	dir := t.TempDir()
	ws := filepath.Join(t.TempDir(), "alpha")
	ignoredRepo := filepath.Join(t.TempDir(), "secret")
	initTestGitRepo(t, ws)
	initTestGitRepo(t, ignoredRepo)

	polPath := filepath.Join(t.TempDir(), "policy.json")
	polJSON := `{"ignore":["` + filepath.ToSlash(ignoredRepo) + `"]}`
	if err := os.WriteFile(polPath, []byte(polJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_POLICY_FILE", polPath)

	transcript := filepath.Join(t.TempDir(), "claude.jsonl")
	pad := strings.Repeat("x", midSessionRefreshBytes)
	line := `{"type":"user","sessionId":"sid-pol","timestamp":"2026-06-01T10:00:00Z","cwd":"` + filepath.ToSlash(ignoredRepo) + `","message":{"role":"user","content":"Implement ignored repo task."}}` + "\n"
	filler := `{"type":"assistant","sessionId":"sid-pol","timestamp":"2026-06-01T10:01:00Z","message":{"role":"assistant","content":"` + pad + `"}}` + "\n"
	if err := os.WriteFile(transcript, []byte(line+filler), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, tok := maybeMidSessionRefresh(dir, ignoredRepo, "sid-pol", transcript, 0); got != "" || tok != "" {
		t.Fatalf("maybeMidSessionRefresh served ignored repo: (%q, %q)", got, tok)
	}

	rulesPath := filepath.Join(dir, "live_rules.jsonl")
	appendLiveRuleWithRepo(rulesPath, sources.RepoEntry{
		ID:   "r-ignored",
		Kind: "rule",
		Text: "Never leak ignored repo rule.",
		From: "sid-pol",
		Date: "2026-06-01",
	}, nil, ignoredRepo)
	if rules := activeMidSessionRules(dir, ws, "sid-pol"); len(rules) != 0 {
		t.Fatalf("activeMidSessionRules leaked rule from ignored repo: %v", rules)
	}

	canonIgnored := compactionWorkspace(ignoredRepo)
	canonPolJSON := `{"ignore":["` + filepath.ToSlash(canonIgnored) + `"]}`
	if err := os.WriteFile(polPath, []byte(canonPolJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, tok := maybeMidSessionRefresh(dir, ignoredRepo, "sid-pol", transcript, 0); got != "" || tok != "" {
		t.Fatalf("maybeMidSessionRefresh served canonically ignored repo: (%q, %q)", got, tok)
	}
	if rules := activeMidSessionRules(dir, ws, "sid-pol"); len(rules) != 0 {
		t.Fatalf("activeMidSessionRules leaked rule from canonically ignored repo: %v", rules)
	}

	// Compaction failure ledger must suppress stored packet lookup.
	now := time.Now().UTC()
	if _, err := index.PutCompaction(dir, index.CompactionState{
		SessionID:        "sid-fail",
		Harness:          "claude",
		Workspace:        ws,
		Project:          "alpha",
		CapturedAt:       now,
		CompactedThrough: now,
		Data: model.CompactionContext{
			Objective: model.ContextFact{Text: "stale failed compaction goal"},
		},
	}); err != nil {
		t.Fatalf("PutCompaction: %v", err)
	}
	if _, _, ok := lookupMidSessionCompaction(dir, ws, ws, "sid-fail"); !ok {
		t.Fatal("expected stored compaction lookup to succeed before failure marker")
	}
	rememberInjectedIDs(dir, compactionFailureKey("sid-fail"), compactionUnavailableToken(compactionWorkspace(ws)))
	if goal, rules, ok := lookupMidSessionCompaction(dir, ws, ws, "sid-fail"); ok || goal != "" || len(rules) != 0 {
		t.Fatalf("lookupMidSessionCompaction returned failed-compaction packet: (%q, %v, %v)", goal, rules, ok)
	}
}

func TestFileMetaInScopeRejectsRelativeTouchedAcrossRepos(t *testing.T) {
	tmp := t.TempDir()
	repoA := filepath.Join(tmp, "repo-a")
	repoB := filepath.Join(tmp, "repo-b")
	initTestGitRepo(t, repoA)
	initTestGitRepo(t, repoB)

	meta := index.SessionMeta{
		ID:             "other-repo-sess",
		Project:        "repo-b",
		Path:           filepath.Join(repoB, "session.jsonl"),
		SessionDerived: index.SessionDerived{Touched: []string{"pkg/worker.go"}},
	}
	if fileMetaInScope(meta, "pkg/worker.go", []string{repoA, "repo-a"}) {
		t.Fatal("fileMetaInScope matched unrelated repo via relative touched path")
	}
	absA := filepath.Join(repoA, "pkg", "worker.go")
	if fileMetaInScope(meta, absA, []string{repoA, "repo-a"}) {
		t.Fatal("fileMetaInScope matched unrelated repo for absolute path in repo-a")
	}
}

func TestWithCommandOutcomesRequiresExplicitPassVerdictAndPerInvocationMatch(t *testing.T) {
	t0 := time.Date(2026, 6, 2, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Minute)
	t2 := t0.Add(3 * time.Minute)
	t3 := t0.Add(5 * time.Minute)

	session := model.Session{
		Harness: "claude",
		ID:      "sess-outcomes",
		Project: "alpha",
		Messages: []model.Message{
			{Role: sources.RoleCommand, Text: "go test ./...", Branch: "feat/a", Time: t1},
			{Role: sources.RoleToolOutput, Text: "ok  \tpkg/a\t0.10s", Time: t1.Add(time.Second)},
			{Role: sources.RoleCommand, Text: "go test ./...", Branch: "feat/b", Time: t2},
			{Role: sources.RoleToolOutput, Text: "Compiling pkg...\nDone building fixtures", Time: t2.Add(time.Second)},
			{Role: sources.RoleCommand, Text: "go test ./pkg/panic", Time: t3},
			{Role: sources.RoleToolOutput, Text: "panic: boom in worker", Time: t3.Add(time.Second)},
		},
	}
	data := model.CompactionContext{
		Tests: []model.ContextTest{
			{Command: "$ go test ./...", Outcome: "recorded", Branch: "feat/a", Provenance: model.ContextRef{At: t1}},
			{Command: "$ go test ./...", Outcome: "recorded", Branch: "feat/b", Provenance: model.ContextRef{At: t2}},
			{Command: "$ go test ./pkg/panic", Outcome: "recorded", Provenance: model.ContextRef{At: t3}},
		},
	}
	withCommandOutcomes(&data, session)
	if data.Tests[0].Outcome != "passed" {
		t.Fatalf("Tests[0] explicit pass verdict = %q, want passed", data.Tests[0].Outcome)
	}
	if data.Tests[1].Outcome != "recorded" {
		t.Fatalf("Tests[1] progress-only output was promoted to %q, want recorded", data.Tests[1].Outcome)
	}
	if data.Tests[2].Outcome != "failed" {
		t.Fatalf("Tests[2] friction output = %q, want failed", data.Tests[2].Outcome)
	}
}

func TestCaptureCompactionEpochResetWithTrailingSummary(t *testing.T) {
	dir := t.TempDir()
	ws := filepath.Join(t.TempDir(), "alpha")
	initTestGitRepo(t, ws)
	normWS := compactionWorkspace(ws)
	t0 := time.Date(2026, 6, 3, 9, 0, 0, 0, time.UTC)

	if _, err := index.PutCompaction(dir, index.CompactionState{
		SessionID:        "sid-epoch-sum",
		Harness:          "pi",
		Workspace:        normWS,
		Project:          "alpha",
		CapturedAt:       t0,
		CompactedThrough: t0,
		Data: model.CompactionContext{
			Goal:     model.ContextFact{Text: "Fix orderbook websocket reconnect backoff", Provenance: model.ContextRef{SessionID: "sid-epoch-sum", Role: "user", At: t0}},
			Modified: []model.ContextFact{{Text: "internal/orderbook/reconnect.go"}},
			Carry:    []model.ContextCarry{{Kind: "open", Text: "Old reconnect PR #12", Age: 2}},
		},
	}); err != nil {
		t.Fatalf("PutCompaction: %v", err)
	}

	in := precompactHookInput{SessionID: "sid-epoch-sum", CWD: ws, Harness: "pi"}
	saved, ok := captureCompactionFromWith(nil, dir, in, func(workspace string) (sources.CompactionTranscript, string, usage.CompactionFailure) {
		return sources.CompactionTranscript{
			Harness:   "pi",
			Workspace: workspace,
			Session: model.Session{
				ID:      "sid-epoch-sum",
				Harness: "pi",
				Project: "alpha",
				Messages: []model.Message{
					{Role: "user", Text: "Redesign settings dialog typography and sidebar spacing", Time: t0.Add(time.Hour)},
					{Role: "assistant", Text: "Updated dialog typography tokens.", Time: t0.Add(65 * time.Minute)},
					{Role: sources.RoleSummary, Text: "Host compaction summary closing previous segment.", Time: t0.Add(70 * time.Minute)},
				},
			},
		}, "", usage.CompactionFailure{}
	})
	if !ok {
		t.Fatal("captureCompactionFromWith returned ok=false")
	}
	if strings.Contains(saved.Data.Goal.Text, "orderbook") {
		t.Fatalf("stale previous goal leaked past trailing host summary: %+v", saved.Data.Goal)
	}
	for _, c := range saved.Data.Carry {
		if strings.Contains(c.Text, "Old reconnect PR #12") {
			t.Fatalf("stale carry item leaked past epoch reset with trailing host summary: %+v", saved.Data.Carry)
		}
	}
}

func TestMidSessionRefreshPrefersLiveTailGoalOverStaleCompaction(t *testing.T) {
	t0 := time.Now().UTC().Add(-30 * time.Minute)
	staleGoal := "fix legacy tag parser in release workflow"
	compRule := "never push tags without explicit confirmation"

	seed := func(t *testing.T, sid string, userMsg string) (string, string, string) {
		t.Helper()
		dir := t.TempDir()
		repo := filepath.Join(t.TempDir(), "alpha")
		initTestGitRepo(t, repo)
		ws := compactionWorkspace(repo)
		if _, err := index.PutCompaction(dir, index.CompactionState{
			SessionID:        sid,
			Harness:          "claude",
			Workspace:        ws,
			Project:          "alpha",
			CapturedAt:       t0,
			CompactedThrough: t0,
			Data: model.CompactionContext{
				Goal: model.ContextFact{
					Text:       staleGoal,
					Provenance: model.ContextRef{SessionID: sid, Role: "user", At: t0},
				},
				Rules: []model.ContextFact{
					{Text: compRule, Provenance: model.ContextRef{SessionID: sid, Role: "user", At: t0}},
				},
			},
		}); err != nil {
			t.Fatalf("PutCompaction: %v", err)
		}
		transcript := filepath.Join(t.TempDir(), sid+".jsonl")
		pad := strings.Repeat("p", midSessionRefreshBytes)
		line := fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":"2026-06-04T10:30:00Z","cwd":%q,"message":{"role":"user","content":%q}}`, sid, filepath.ToSlash(repo), userMsg) + "\n"
		filler := fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":"2026-06-04T10:31:00Z","message":{"role":"assistant","content":%q}}`, sid, pad) + "\n"
		if err := os.WriteFile(transcript, []byte(line+filler), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir, repo, transcript
	}

	t.Run("new live objective overrides stale compaction goal while keeping compaction rules", func(t *testing.T) {
		dir, repo, transcript := seed(t, "sid-live-goal", "audit advisory lock ownership and mcp request cancellation in internal/hookengine")
		got, tok := maybeMidSessionRefresh(dir, repo, "sid-live-goal", transcript, 0)
		if got == "" || !strings.HasPrefix(tok, "midrefresh:sz:") {
			t.Fatalf("maybeMidSessionRefresh = (%q, %q); want size bucket refresh", got, tok)
		}
		if !strings.Contains(got, "audit advisory lock ownership") {
			t.Fatalf("expected live tail goal in refresh, got %q", got)
		}
		if strings.Contains(got, "legacy tag parser") {
			t.Fatalf("stale compaction goal overrode live tail goal: %q", got)
		}
		if !strings.Contains(got, compRule) {
			t.Fatalf("expected compaction standing rule to be preserved, got %q", got)
		}

		thrash := midSessionThrashLine(dir, "sid-live-goal", repo, transcript, "internal/hookengine/coord.go", midSessionThrashThreshold)
		if !strings.Contains(thrash, "audit advisory lock ownership") {
			t.Fatalf("expected live tail goal in thrash refresh, got %q", thrash)
		}
		if strings.Contains(thrash, "legacy tag parser") {
			t.Fatalf("stale compaction goal leaked into thrash refresh: %q", thrash)
		}
		if !strings.Contains(thrash, compRule) {
			t.Fatalf("expected compaction standing rule in thrash refresh, got %q", thrash)
		}
	})

	t.Run("trivial live continuation falls back to compaction goal", func(t *testing.T) {
		dir, repo, transcript := seed(t, "sid-trivial-tail", "продолжай")
		got, tok := maybeMidSessionRefresh(dir, repo, "sid-trivial-tail", transcript, 0)
		if got == "" || !strings.HasPrefix(tok, "midrefresh:sz:") {
			t.Fatalf("maybeMidSessionRefresh = (%q, %q); want size bucket refresh", got, tok)
		}
		if !strings.Contains(got, "legacy tag parser") {
			t.Fatalf("expected compaction goal fallback on trivial continuation, got %q", got)
		}
	})
}

func TestMidSessionRefreshCyrillicWordBoundaryAndBudget(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(t.TempDir(), "alpha")
	initTestGitRepo(t, repo)
	sid := "sid-cyrillic"
	goal := "провести тщательный аудит обработки блокировок, контекста поиска и отмены запросов во всех пакетах репозитория без потери совместимости с текущими тестами и контрактами"
	rule1 := "никогда не отправлять коммиты на удалённый сервер и не создавать запросы на слияние без явного подтверждения со стороны владельца репозитория"
	rule2 := "сохранять полную валидность строк при обрезке кириллицы, всегда откатываться к границе целого слова и добавлять многоточие в конце укороченной строки"

	storePath := filepath.Join(dir, "live_rules.jsonl")
	appendLiveRuleWithRepo(storePath, sources.RepoEntry{ID: "r1", Kind: "rule", Text: rule1, Files: []string{"cmd/deja/hook_midsession.go"}, Date: "2026-06-04", From: sid}, []string{"WordsEllipsis"}, repo)
	appendLiveRuleWithRepo(storePath, sources.RepoEntry{ID: "r2", Kind: "rule", Text: rule2, Files: []string{"cmd/deja/hook_midsession.go"}, Date: "2026-06-04", From: sid}, []string{"WordsEllipsis"}, repo)

	transcript := filepath.Join(t.TempDir(), sid+".jsonl")
	pad := strings.Repeat("p", midSessionRefreshBytes)
	line := fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":"2026-06-04T10:30:00Z","cwd":%q,"message":{"role":"user","content":%q}}`, sid, filepath.ToSlash(repo), goal) + "\n"
	filler := fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":"2026-06-04T10:31:00Z","message":{"role":"assistant","content":%q}}`, sid, pad) + "\n"
	if err := os.WriteFile(transcript, []byte(line+filler), 0o644); err != nil {
		t.Fatal(err)
	}

	assertWholeWordEllipsis := func(label, line, prefix, full string) {
		t.Helper()
		body := strings.TrimPrefix(line, prefix)
		if !strings.HasSuffix(body, "…") {
			t.Fatalf("%s missing trailing ellipsis: %q", label, line)
		}
		stem := strings.TrimSuffix(body, "…")
		if !strings.HasPrefix(full, stem) {
			t.Fatalf("%s stem %q is not a prefix of %q", label, stem, full)
		}
		rest := full[len(stem):]
		if rest != "" {
			next, _ := utf8.DecodeRuneInString(rest)
			if next != ' ' && next != ',' && next != ';' && next != ':' && next != '-' {
				t.Fatalf("%s cut mid-word before %q: %q", label, string(next), line)
			}
		}
	}

	got, _ := maybeMidSessionRefresh(dir, repo, sid, transcript, 0)
	if !utf8.ValidString(got) {
		t.Fatalf("refresh contains invalid UTF-8: %q", got)
	}
	if len(got) > midSessionRefreshMaxBytes {
		t.Fatalf("refresh %d bytes exceeds %d: %q", len(got), midSessionRefreshMaxBytes, got)
	}
	lines := strings.Split(got, "\n")
	if len(lines) < 4 {
		t.Fatalf("expected header + goal + 2 rules, got %d lines: %q", len(lines), got)
	}
	assertWholeWordEllipsis("goal", lines[1], "- Goal: ", goal)
	assertWholeWordEllipsis("rule2", lines[2], "- Rule: ", rule2)
	assertWholeWordEllipsis("rule1", lines[3], "- Rule: ", rule1)

	thrash := midSessionThrashLine(dir, sid, repo, transcript, "internal/digest/handoff.go", midSessionThrashThreshold)
	if !utf8.ValidString(thrash) {
		t.Fatalf("thrash contains invalid UTF-8: %q", thrash)
	}
	if len(thrash) > midSessionRefreshMaxBytes {
		t.Fatalf("thrash %d bytes exceeds %d: %q", len(thrash), midSessionRefreshMaxBytes, thrash)
	}
	tLines := strings.Split(thrash, "\n")
	if len(tLines) < 3 {
		t.Fatalf("expected thrash header + goal + rule, got %d lines: %q", len(tLines), thrash)
	}
	assertWholeWordEllipsis("thrash goal", tLines[1], "- Goal: ", goal)
}

func TestContextByIDKeepsFreshestConclusionsWithinMCPBudget(t *testing.T) {
	tmp := hermeticEnv(t)
	store := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-alpha")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 8, 2, 10, 0, 0, 0, time.UTC)
	sid := "sess-ctx-budget"
	var b strings.Builder
	writeRec := func(i int, typ string, content any) {
		t.Helper()
		line, err := json.Marshal(map[string]any{
			"type":      typ,
			"timestamp": base.Add(time.Duration(i) * time.Minute).Format(time.RFC3339),
			"sessionId": sid,
			"cwd":       "/alpha",
			"message":   map[string]any{"role": typ, "content": content},
		})
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	step := 0
	writeRec(step, "user", "Проведи аудит контекста и исправь обрезку хвоста.")
	step++
	writeRec(step, "assistant", []map[string]any{
		{
			"type": "tool_use",
			"id":   "edit-1",
			"name": "Edit",
			"input": map[string]any{
				"file_path":  "/alpha/internal/search/context_view.go",
				"old_string": strings.Repeat("oldLine := computeBudget()\n", 30),
				"new_string": strings.Repeat("newLine := computeBoundedBudget()\n", 30),
			},
		},
	})
	step++
	for i := range 20 {
		writeRec(step, "user", fmt.Sprintf("Шаг %d: проверь ограничение окна и сохранение свежих выводов.", i))
		step++
		writeRec(step, "assistant", fmt.Sprintf("На шаге %d проверили срез контекста и подтвердили сохранение свежих решений: %s", i, strings.Repeat("проверка ", 40)))
		step++
		if i%2 == 0 {
			writeRec(step, "assistant", "Подожду 45 с.")
			step++
		}
		if i%4 == 0 {
			writeRec(step, "assistant", "Жду ещё 3 минуты.")
			step++
			writeRec(step, "assistant", "Проверю через 30 секунд.")
			step++
		}
	}
	writeRec(step, "assistant", "Итог: все три бага закрыты, гонок в -race нет.")
	step++
	writeRec(step, "assistant", "Подожду 45 с.")
	step++
	writeRec(step, "assistant", "Проверю через минуту.")
	if err := os.WriteFile(filepath.Join(store, sid+".jsonl"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(tmp, "index.db")
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	framed, err := callMCPTool(dir, "deja", []byte(`{"mode":"context","q":"sess-ctx-budget"}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(framed) > contextMCPBudget {
		t.Fatalf("context reply %d bytes exceeds %d", len(framed), contextMCPBudget)
	}
	if !strings.Contains(framed, "## what it changed") {
		t.Fatalf("expected ## what it changed block in context reply:\n%s", framed)
	}
	if !strings.Contains(framed, "Итог: все три бага закрыты, гонок в -race нет.") {
		t.Fatalf("expected final substantive conclusion in context reply:\n%s", framed)
	}
	if strings.Contains(framed, "Подожду 45 с.") || strings.Contains(framed, "Жду ещё 3 минуты.") {
		t.Fatalf("pure wait turns leaked into context reply:\n%s", framed)
	}
	if strings.Contains(framed, "digest trimmed to fit") {
		t.Fatalf("contextByID overflowed into tail-chopped trim:\n%s", framed)
	}
}

func TestMidSessionRefreshSuppressesCurrentPromptEchoAndStaleCompactionGoal(t *testing.T) {
	t.Run("suppresses prompt echo without rules or fail streak", func(t *testing.T) {
		dir := t.TempDir()
		repo := filepath.Join(t.TempDir(), "webapp")
		initTestGitRepo(t, repo)
		sid := "sid-echo"
		promptText := "глянь лучше как сейчас стал работать deja, покритикуй еще, что он плохо делает и мешает"
		transcript := filepath.Join(t.TempDir(), sid+".jsonl")
		pad := strings.Repeat("p", midSessionRefreshBytes)
		line := fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":"2026-06-04T10:30:00Z","cwd":%q,"message":{"role":"user","content":%q}}`, sid, filepath.ToSlash(repo), promptText) + "\n"
		filler := fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":"2026-06-04T10:31:00Z","message":{"role":"assistant","content":%q}}`, sid, pad) + "\n"
		if err := os.WriteFile(transcript, []byte(line+filler), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, tok := maybeMidSessionRefreshForPrompt(dir, repo, sid, transcript, 0, promptText); got != "" || tok != "" {
			t.Fatalf("expected prompt echo refresh to be suppressed, got (%q, %q)", got, tok)
		}
		// With fail streak >= threshold and no rules, echoed prompt is still suppressed.
		if got, tok := maybeMidSessionRefreshForPrompt(dir, repo, sid, transcript, midSessionRefreshFailStreak, promptText); got != "" || tok != "" {
			t.Fatalf("expected echoed prompt refresh to stay silent without rules even during fail streak, got (%q, %q)", got, tok)
		}
		// With an active standing rule, rules are kept and echoed goal is omitted.
		appendLiveRuleWithRepo(filepath.Join(dir, "live_rules.jsonl"), sources.RepoEntry{
			ID: "r1", Kind: "rule", Text: "always run unit tests before committing", Files: []string{"worker_test.go"}, Date: "2026-06-04", From: sid,
		}, []string{"RunWorker"}, repo)
		got, _ := maybeMidSessionRefreshForPrompt(dir, repo, sid, transcript, 0, promptText)
		if !strings.Contains(got, "always run unit tests") {
			t.Fatalf("expected rule refresh to fire, got %q", got)
		}
		if strings.Contains(got, "- Goal:") {
			t.Fatalf("expected echoed prompt goal to be omitted alongside rules, got %q", got)
		}
		gotFail, _ := maybeMidSessionRefreshForPrompt(dir, repo, sid, transcript, midSessionRefreshFailStreak, promptText)
		if !strings.Contains(gotFail, "always run unit tests") {
			t.Fatalf("expected rule refresh during fail streak, got %q", gotFail)
		}
		if strings.Contains(gotFail, "- Goal:") {
			t.Fatalf("expected echoed prompt goal to be omitted alongside rules during fail streak, got %q", gotFail)
		}
	})

	t.Run("drops stale compaction goal older than 6h while keeping rules", func(t *testing.T) {
		dir := t.TempDir()
		repo := filepath.Join(t.TempDir(), "webapp")
		initTestGitRepo(t, repo)
		sid := "sid-stale-comp"
		oldTime := time.Now().UTC().Add(-8 * time.Hour)
		if _, err := index.PutCompaction(dir, index.CompactionState{
			SessionID:        sid,
			Harness:          "claude",
			Workspace:        compactionWorkspace(repo),
			Project:          "webapp",
			CapturedAt:       oldTime,
			CompactedThrough: oldTime,
			Revision:         1,
			Data: model.CompactionContext{
				Goal:  model.ContextFact{Text: "ancient finished goal from yesterday"},
				Rules: []model.ContextFact{{Text: "keep migrations reversible"}},
			},
		}); err != nil {
			t.Fatalf("PutCompaction: %v", err)
		}
		goal, rules, ok := lookupMidSessionCompaction(dir, repo, compactionWorkspace(repo), sid)
		if !ok || goal != "" || len(rules) != 1 || rules[0] != "keep migrations reversible" {
			t.Fatalf("lookupMidSessionCompaction(stale) = (%q, %#v, %v), want empty goal and 1 rule", goal, rules, ok)
		}
	})

	t.Run("drops fallback goal on revision > 1 when objective is empty", func(t *testing.T) {
		dir := t.TempDir()
		repo := filepath.Join(t.TempDir(), "webapp")
		initTestGitRepo(t, repo)
		sid := "sid-rev2-comp"
		fresh := time.Now().UTC().Add(-15 * time.Minute)
		if _, err := index.PutCompaction(dir, index.CompactionState{
			SessionID:        sid,
			Harness:          "claude",
			Workspace:        compactionWorkspace(repo),
			Project:          "webapp",
			SourceDigest:     "d1",
			CapturedAt:       fresh.Add(-10 * time.Minute),
			CompactedThrough: fresh.Add(-10 * time.Minute),
			Data: model.CompactionContext{
				Goal:  model.ContextFact{Text: "old opening goal"},
				Rules: []model.ContextFact{{Text: "do not touch billing schemas"}},
			},
		}); err != nil {
			t.Fatalf("PutCompaction(rev1): %v", err)
		}
		rev2, err := index.PutCompaction(dir, index.CompactionState{
			SessionID:        sid,
			Harness:          "claude",
			Workspace:        compactionWorkspace(repo),
			Project:          "webapp",
			SourceDigest:     "d2",
			CapturedAt:       fresh,
			CompactedThrough: fresh,
			Data: model.CompactionContext{
				Goal:  model.ContextFact{Text: "old opening goal"},
				Rules: []model.ContextFact{{Text: "do not touch billing schemas"}},
			},
		})
		if err != nil {
			t.Fatalf("PutCompaction(rev2): %v", err)
		}
		if rev2.Revision != 2 {
			t.Fatalf("PutCompaction(rev2) Revision = %d, want 2", rev2.Revision)
		}
		goal, rules, ok := lookupMidSessionCompaction(dir, repo, compactionWorkspace(repo), sid)
		if !ok || goal != "" || len(rules) != 1 {
			t.Fatalf("lookupMidSessionCompaction(rev2 no objective) = (%q, %#v, %v), want empty goal and 1 rule", goal, rules, ok)
		}
	})
}

func TestPromptTaskTargetsSilentOnConversationalAndForeignToolCritique(t *testing.T) {
	dir := t.TempDir()
	repo := filepath.Join(t.TempDir(), "webapp")
	initTestGitRepo(t, repo)
	files := map[string]string{
		"ui/status_test.js": "export function checkStatus() {}\n",
		"worker.go":         "package webapp\nfunc RunWorker() {}\n",
		"notifier.go":       "package webapp\nfunc NotifyDigest() {}\n",
	}
	for rel, body := range files {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, asked := range []string{
		"глянь лучше как сейчас стал работать deja, покритикуй еще, что он плохо делает и мешает и как улучшить еще",
		"critique how claude and codex behave today, what is noisy and annoying",
	} {
		if line, _ := promptTaskTargetsLine(dir, repo, asked, nil, nil); line != "" {
			t.Fatalf("promptTaskTargetsLine(%q) = %q, want empty", asked, line)
		}
	}
	// Concrete symbol anchor still localizes.
	if line, _ := promptTaskTargetsLine(dir, repo, "покритикуй NotifyDigest", nil, nil); !strings.Contains(line, "notifier.go") {
		t.Fatalf("expected promptTaskTargetsLine to localize notifier.go for NotifyDigest, got %q", line)
	}
}

func TestPromptTaskTargetsSuppressesForeignToolAndSessionBoostOnlyNoise(t *testing.T) {
	tmp := hermeticEnv(t)
	idxDir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")

	repo := filepath.Join(tmp, "work", "webapp")
	initTestGitRepo(t, repo)
	files := map[string]string{
		"go.mod":               "module example.com/webapp\n\ngo 1.24\n",
		"ui/dashboard_test.js": "export function checkDashboard() {}\n",
		"worker.go":            "package webapp\n\nfunc RunWorkerLoop() {}\n",
		"mail_router.go":       "package webapp\n\nfunc MailRouter() error { return errIMAPTimeout }\nvar errIMAPTimeout error\n",
	}
	for rel, body := range files {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	targetWorker := filepath.Join(repo, "worker.go")
	targetUI := filepath.Join(repo, "ui", "dashboard_test.js")
	for i, sid := range []string{"boost-1", "boost-2", "boost-3"} {
		writeClaudeFixture(t, filepath.Join(claudeRoot, "webapp", sid+".jsonl"), sid, []string{
			fmt.Sprintf(`{"type":"user","sessionId":%q,"cwd":%q,"timestamp":"2026-10-0%dT10:00:00Z","message":{"role":"user","content":"как стал работать сейчас с проблемными хуками сегодня и что вчера стоило поправить в целом"}}`, sid, repo, i+1),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"cwd":%q,"timestamp":"2026-10-0%dT10:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"e%d","name":"Edit","input":{"file_path":%q,"old_string":"RunWorkerLoop","new_string":"RunWorkerLoop"}},{"type":"tool_use","id":"u%d","name":"Edit","input":{"file_path":%q,"old_string":"checkDashboard","new_string":"checkDashboard"}}]}}`, sid, repo, i+1, i+1, targetWorker, i+1, targetUI),
		})
	}
	if err := index.Ensure(idxDir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	for _, noisy := range []string{
		"глянь как стал работать deja с проблемными хуками сегодня",
		"что вчера и сегодня стоило поправить в целом?",
		"critique how deja behaves with noisy alerts today",
	} {
		if line, _ := promptTaskTargetsLine(idxDir, repo, noisy, nil, nil); line != "" {
			t.Fatalf("promptTaskTargetsLine(%q) = %q, want empty", noisy, line)
		}
	}
	if line, _ := promptTaskTargetsLine(idxDir, repo, "fix MailRouter retry backoff when IMAP timeout fires", nil, nil); !strings.Contains(line, "mail_router.go") {
		t.Fatalf("expected mail_router.go for concrete symbol prompt, got %q", line)
	}
}

func TestSessionRecallDisclaimerEmittedOnceAndResetOnCompaction(t *testing.T) {
	dir := t.TempDir()
	sid := "sess-disclaimer"
	first := sealRecallForSession(dir, sid, "likely target: pkg/router.go")
	if !strings.HasPrefix(first, recallFrameHeader) {
		t.Fatalf("1st emission must carry full FrameHeader, got %q", first)
	}
	second := sealRecallForSession(dir, sid, "Active constraints refresh:\n- Rule: keep tests fast")
	if !strings.HasPrefix(second, recallCompactFrameHeader) || strings.Contains(second, "Reference data") {
		t.Fatalf("2nd emission must carry compact header without disclaimer, got %q", second)
	}
	// A later block carrying a User said (this project) rule upgrades once to RuleFrameHeader.
	ruleBlock := sealRecallForSession(dir, sid, "User said (this project): run go test -race")
	if !strings.HasPrefix(ruleBlock, recallRuleFrameHeader) {
		t.Fatalf("first user-rule emission must carry RuleFrameHeader, got %q", ruleBlock)
	}
	ruleAgain := sealRecallForSession(dir, sid, "User said (this project): run go vet")
	if !strings.HasPrefix(ruleAgain, recallCompactFrameHeader) || strings.Contains(ruleAgain, "Reference data") {
		t.Fatalf("subsequent user-rule emission must use compact header, got %q", ruleAgain)
	}
	// Full compaction recovery frame always emits the full disclaimer.
	recovery := frameRecall("Compaction recovery packet")
	if !strings.HasPrefix(recovery, recallFrameHeader) {
		t.Fatalf("compaction recovery must carry full FrameHeader, got %q", recovery)
	}
	// Subsequent emission after compaction resumes compact mode.
	after := sealRecallForSession(dir, sid, "post-compaction whisper")
	if !strings.HasPrefix(after, recallCompactFrameHeader) || strings.Contains(after, "Reference data") {
		t.Fatalf("post-compaction whisper must use compact header, got %q", after)
	}
	markSessionLive(dir, sid)
	mcpFollowUp := sealRecallForMCP(dir, frameRecall("mcp follow-up"))
	if !strings.HasPrefix(mcpFollowUp, recallCompactFrameHeader) || strings.Contains(mcpFollowUp, "Reference data") {
		t.Fatalf("MCP follow-up for live session must use compact header, got %q", mcpFollowUp)
	}
	hooklessDir := t.TempDir()
	withMCPClientSession(newMCPClientSession("mcp:hookless-test"), func() {
		m1 := sealRecallForMCP(hooklessDir, frameRecall("hookless first"))
		if !strings.HasPrefix(m1, recallFrameHeader) {
			t.Fatalf("1st hookless MCP frame must carry FrameHeader, got %q", m1)
		}
		m2 := sealRecallForMCP(hooklessDir, frameRecall("hookless second"))
		if !strings.HasPrefix(m2, recallCompactFrameHeader) || strings.Contains(m2, "Reference data") {
			t.Fatalf("2nd hookless MCP frame must compact without disclaimer, got %q", m2)
		}
	})
	if _, err := os.Stat(hookseenPath(hooklessDir)); !os.IsNotExist(err) {
		t.Fatalf("hookless MCP disclaimer tracking must not create .hookseen, stat err = %v", err)
	}
}

func TestMalformedStandingRuleRejectsSeveredInfinitive(t *testing.T) {
	if !isMalformedStandingRuleText("не вызывать на каждый поиск по коду (плюс не возвращать закрытые записи без свежей привязки).") {
		t.Fatal("expected severed lowercase Russian infinitive clause to be rejected")
	}
	for _, valid := range []string{
		"не трогай legacy и не коммить без проверки",
		"никогда не отправлять коммиты без подтверждения",
	} {
		if isMalformedStandingRuleText(valid) {
			t.Fatalf("valid rule %q was falsely rejected as malformed", valid)
		}
	}
}

func TestMidSessionRefreshContentDedupeAndCompactionSuppression(t *testing.T) {
	dir := t.TempDir()
	ws := filepath.Join(t.TempDir(), "payments-api")
	initTestGitRepo(t, ws)
	sid := "sid-dedupe"
	transcript := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(transcript, make([]byte, midSessionRefreshBytes+32), 0o644); err != nil {
		t.Fatal(err)
	}
	storePath := filepath.Join(dir, "live_rules.jsonl")
	appendLiveRuleWithRepo(storePath, sources.RepoEntry{
		ID: "r1", Kind: "rule", Text: "Rule: never touch billing/legacy.go without tests", Files: []string{"billing/legacy.go"}, Date: "2026-06-04", From: sid,
	}, []string{"Charge"}, ws)

	got1, toks1 := maybeMidSessionRefreshTokensForPrompt(dir, ws, sid, transcript, 0, "")
	if got1 == "" || len(toks1) == 0 {
		t.Fatalf("expected initial refresh, got (%q, %v)", got1, toks1)
	}
	if strings.Contains(got1, "Rule: Rule:") {
		t.Fatalf("refresh double-prefixed Rule:: %q", got1)
	}
	hookengine.NewLedger(dir).RecordIDs(sid, toks1...)

	// Grow transcript into next 256KB bucket with identical rules; must stay silent.
	if err := os.WriteFile(transcript, make([]byte, 2*midSessionRefreshBytes+32), 0o644); err != nil {
		t.Fatal(err)
	}
	if got2, _ := maybeMidSessionRefreshTokensForPrompt(dir, ws, sid, transcript, 0, ""); got2 != "" {
		t.Fatalf("expected cross-bucket content dedupe to silence identical refresh, got %q", got2)
	}

	// Changing active rules must fire once in the new bucket.
	appendLiveRuleWithRepo(storePath, sources.RepoEntry{
		ID: "r2", Kind: "rule", Text: "always run go test -race before merge", Files: []string{"billing/legacy.go"}, Date: "2026-06-04", From: sid,
	}, []string{"Charge"}, ws)
	got3, toks3 := maybeMidSessionRefreshTokensForPrompt(dir, ws, sid, transcript, 0, "")
	if got3 == "" || !strings.Contains(got3, "go test -race") {
		t.Fatalf("expected refresh after rule change, got (%q, %v)", got3, toks3)
	}

	// Compaction recovery tokens suppress an immediate identical refresh.
	sidComp := "sid-comp-dedupe"
	wsComp := filepath.Join(t.TempDir(), "migrations-svc")
	initTestGitRepo(t, wsComp)
	compData := model.CompactionContext{
		Rules: []model.ContextFact{{Text: "keep migrations reversible"}},
	}
	hookengine.NewLedger(dir).RecordIDs(sidComp, midSessionCompactionSeenTokens(compData)...)
	appendLiveRuleWithRepo(storePath, sources.RepoEntry{
		ID: "r3", Kind: "rule", Text: "keep migrations reversible", Files: []string{"migrations/001.sql"}, Date: "2026-06-04", From: sidComp,
	}, []string{"Migrate"}, wsComp)
	if gotComp, _ := maybeMidSessionRefreshTokensForPrompt(dir, wsComp, sidComp, transcript, 0, ""); gotComp != "" {
		t.Fatalf("expected compaction seen tokens to suppress immediate identical refresh, got %q", gotComp)
	}

	// Polluted live rule already on disk is purged on read.
	wsNoise := filepath.Join(t.TempDir(), "noise-svc")
	initTestGitRepo(t, wsNoise)
	appendLiveRuleWithRepo(storePath, sources.RepoEntry{
		ID: "r-noise", Kind: "rule", Text: "давай, ты не забывай про квартальный KPI", Files: []string{"billing/legacy.go"}, Date: "2026-06-04", From: "sid-noise",
	}, []string{"KPI"}, wsNoise)
	if rules := activeMidSessionRules(dir, wsNoise, "sid-noise"); len(rules) != 0 {
		t.Fatalf("expected polluted live rule purged on read, got %v", rules)
	}
}

func TestToolGateAndCoordOnceDedupe(t *testing.T) {
	dir := t.TempDir()
	sid := "sid-tool-dedupe"
	fileKey := "/work/payments-api/internal/router.go"

	toks1 := toolGateTokens(fileKey, "router.go has been worked on in 4 sessions, last 2026-06-01 — usually edited with handler.go")
	toks2 := toolGateTokens(fileKey, "router.go has been worked on in 5 sessions, last 2026-06-02 — tests: router_test.go")
	hookengine.NewLedger(dir).RecordIDs(sid, toks1...)
	seen := alreadyInjected(dir, sid)
	matched := false
	for _, tok := range toks2 {
		if seen[tok] {
			matched = true
			break
		}
	}
	if !matched {
		t.Fatalf("expected filehist token dedupe across volatile session counts: toks1=%v toks2=%v", toks1, toks2)
	}

	w1 := filterCoordLineOnce(dir, sid, "git radar: origin/main is 3 commits ahead (2m old) before git fetch origin")
	w2 := filterCoordLineOnce(dir, sid, "git radar: origin/main is 3 commits ahead (5m old) before git pull origin")
	if w1 == "" {
		t.Fatal("expected first git radar warning to pass")
	}
	if w2 != "" {
		t.Fatalf("expected repeated git radar warning to be suppressed, got %q", w2)
	}
}

func TestSelfEchoExclusionAcrossHooksAndOrient(t *testing.T) {
	// 1. experienceItemExcluded checks SessionKeys (all-excluded vs mixed).
	itemAllExcluded := index.ExperienceItem{
		Kind:        index.ExperienceAbandoned,
		Subject:     "old-cache",
		SessionID:   "other-unrelated",
		SessionKeys: []string{"claude:live111111", "codex:active222222"},
	}
	if !experienceItemExcluded(itemAllExcluded, []string{"live111111", "active222222"}) {
		t.Fatal("expected item with all SessionKeys excluded to be excluded")
	}
	itemMixed := index.ExperienceItem{
		Kind:        index.ExperienceAbandoned,
		Subject:     "old-cache",
		SessionKeys: []string{"claude:live111111", "claude:past999999"},
	}
	if experienceItemExcluded(itemMixed, []string{"live111111"}) {
		t.Fatal("expected item with a non-excluded session key to remain visible")
	}

	// 2. orientDigestBlock excludes known traps and user corrections from excluded sessions.
	hermeticEnv(t)
	prevTempRoots := candidateTempRoots
	candidateTempRoots = func() []string { return nil }
	t.Cleanup(func() { candidateTempRoots = prevTempRoots })

	const repoCWD = "/work/payments-api"
	root := os.Getenv("DEJA_CLAUDE_ROOT")
	now := time.Now().UTC()
	writeSession := func(id string, offset time.Duration, failCmd, errMsg, remedyCmd, correction string) {
		t0 := now.Add(-offset)
		ts := func(d time.Duration) string { return t0.Add(d).Format(time.RFC3339) }
		rows := []string{
			fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":%q,"cwd":%q,"message":{"role":"user","content":"update currency rounding in charge.go"}}`, id, ts(0), repoCWD),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":%q,"cwd":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":"e1_%s","name":"Edit","input":{"file_path":%q,"old_string":"a","new_string":"b"}}]}}`, id, ts(time.Second), repoCWD, id, repoCWD+"/charge.go"),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":%q,"cwd":%q,"message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash","id":"b0_%s","input":{"command":"go test ./internal/billing/..."}}]}}`, id, ts(2*time.Second), repoCWD, id),
			fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":%q,"cwd":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"b0_%s","content":"ok\nExit code 0","is_error":false}]}}`, id, ts(3*time.Second), repoCWD, id),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":%q,"cwd":%q,"message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash","id":"b1_%s","input":{"command":%q}}]}}`, id, ts(4*time.Second), repoCWD, id, failCmd),
			fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":%q,"cwd":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"b1_%s","is_error":true,"content":%q}]}}`, id, ts(5*time.Second), repoCWD, id, errMsg+"\nExit code 1"),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":%q,"cwd":%q,"message":{"role":"assistant","content":%q}}`, id, ts(6*time.Second), repoCWD, "ran it and got:\n"+errMsg),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":%q,"cwd":%q,"message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash","id":"b2_%s","input":{"command":%q}}]}}`, id, ts(7*time.Second), repoCWD, id, remedyCmd),
			fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":%q,"cwd":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"b2_%s","content":"ok\nExit code 0","is_error":false}]}}`, id, ts(8*time.Second), repoCWD, id),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":%q,"cwd":%q,"message":{"role":"assistant","content":"that did it, the build is green now"}}`, id, ts(9*time.Second), repoCWD),
			fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":%q,"cwd":%q,"message":{"role":"user","content":%q}}`, id, ts(10*time.Second), repoCWD, correction),
		}
		writeClaudeFixture(t, filepath.Join(root, "-work-payments-api", id+".jsonl"), id, rows)
	}
	writeSession("live111111", 10*time.Minute, "make migrate-self", "panic: self trap db closed", "make clean-self", "no, always use payments mock in tests instead of real db")
	writeSession("live222222", 12*time.Minute, "make migrate-self", "panic: self trap db closed", "make clean-self", "no, never call legacy router directly in tests")
	writeSession("past999999", 2*time.Hour, "make migrate-past", "panic: past trap db closed", "make clean-past", "no, always keep billing timeout config at 5s")
	writeSession("past888888", 3*time.Hour, "make migrate-past", "panic: past trap db closed", "make clean-past", "no, always run router unit tests first")

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	block := orientDigestBlock(dir, repoCWD, []string{"payments-api"}, policy.ActivationAuto, "live111111", "live222222")
	if strings.Contains(block, "self trap") || strings.Contains(block, "payments mock") || strings.Contains(block, "legacy router") {
		t.Fatalf("orientDigestBlock leaked self-echo content:\n%s", block)
	}
	if !strings.Contains(block, "past trap") {
		t.Fatalf("orientDigestBlock dropped non-excluded past trap:\n%s", block)
	}
	if !strings.Contains(block, "billing timeout") && !strings.Contains(block, "router unit tests") {
		t.Fatalf("orientDigestBlock dropped non-excluded past user correction:\n%s", block)
	}

	// 3. fixPairLineForStreakExcluding skips pairs from excluded sessions.
	if got := fixPairLineForStreakExcluding(dir, repoCWD, "make migrate-self", "panic: self trap db closed", 2, nil); got == "" {
		t.Fatal("expected non-excluded self trap fix pair to resolve when exclude list is empty")
	}
	if got := fixPairLineForStreakExcluding(dir, repoCWD, "make migrate-self", "panic: self trap db closed", 2, []string{"live111111", "live222222"}); got != "" {
		t.Fatalf("fixPairLineForStreakExcluding leaked excluded session fix pair: %q", got)
	}
}

func TestLiveSessionExcludeHelpers(t *testing.T) {
	hermeticEnv(t)
	dir := t.TempDir()
	writeLiveSessions(dir, map[string]time.Time{"live-session-1": time.Now().UTC()})

	if got := activeExcludeIDs(dir, "  sess-123456  "); !slices.Equal(got, []string{"sess-123456"}) {
		t.Fatalf("activeExcludeIDs explicit = %#v, want [sess-123456]", got)
	}
	if got := activeExcludeIDs(dir, "   "); !slices.Equal(got, []string{"live-session-1"}) {
		t.Fatalf("activeExcludeIDs fallback = %#v, want [live-session-1]", got)
	}
	if got := mergeExcludeIDs(nil, nil); got != nil {
		t.Fatalf("mergeExcludeIDs(nil, nil) = %#v, want nil", got)
	}
	if got := mergeExcludeIDs([]string{" b ", "", "a", "b"}, map[string]bool{"c": true, "a": true, " ": true}); !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("mergeExcludeIDs = %#v, want [a b c]", got)
	}
	for _, tc := range []struct {
		in, raw, suffix string
	}{
		{"", "", ""},
		{"codex:abcdef123", "codex:abcdef123", "abcdef123"},
		{"abcdef123", "abcdef123", ""},
	} {
		raw, suf := sessionIDVariants(tc.in)
		if raw != tc.raw || suf != tc.suffix {
			t.Fatalf("sessionIDVariants(%q) = (%q, %q), want (%q, %q)", tc.in, raw, suf, tc.raw, tc.suffix)
		}
	}
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"", "abcdef", false},
		{"abcdef", "", false},
		{"abc", "abc", true},
		{"abcde", "abcdef123", false},
		{"a1b2c3d4", "a1b2c3d4-e5f6-7890", true},
		{"a1b2c3d4-e5f6-7890", "a1b2c3d4", true},
		{"a1b2c3d4", "z9y8x7w6", false},
	} {
		if got := sessionIDPairMatches(tc.a, tc.b); got != tc.want {
			t.Fatalf("sessionIDPairMatches(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}
	if sessionKeyExcluded("", []string{"a1b2c3d4"}) || sessionKeyExcluded("antigravity:a1b2c3d4", nil) {
		t.Fatal("sessionKeyExcluded matched empty input")
	}
	for _, ex := range []string{"a1b2c3d4", "a1b2c3d4-e5f6-7890", "antigravity:a1b2c3d4"} {
		if !sessionKeyExcluded("antigravity:a1b2c3d4-e5f6-7890", []string{ex}) {
			t.Fatalf("sessionKeyExcluded missed match for exclude %q", ex)
		}
	}
	if sessionKeyExcluded("antigravity:a1b2c3d4-e5f6-7890", []string{"codex:zzzzzz999"}) {
		t.Fatal("sessionKeyExcluded matched unrelated ID")
	}
}

func TestRadarDeduplicatesAcrossCompactionsAndSessionStart(t *testing.T) {
	tmp := hermeticEnv(t)
	hostsNoWarmup(t)
	claudeRoot := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	t.Setenv("DEJA_CODEX_DIR", filepath.Join(tmp, "codex"))
	t.Setenv("DEJA_CURSOR_DIR", filepath.Join(tmp, "cursor"))

	repoRoot := filepath.Join(tmp, "radar-dedup-proj")
	initTestGitRepo(t, repoRoot)
	cwdJSON := testJSONQuote(t, repoRoot)

	writeClaudeFixture(t, filepath.Join(benchClaudeFolder(claudeRoot, repoRoot), "seedrad1-1111.jsonl"), "seedrad1-1111", []string{
		`{"type":"user","sessionId":"seedrad1-1111","cwd":` + cwdJSON + `,"timestamp":"2026-10-08T09:00:00Z","message":{"role":"user","content":"pick queue driver"}}`,
		`{"type":"assistant","sessionId":"seedrad1-1111","cwd":` + cwdJSON + `,"timestamp":"2026-10-08T09:01:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Abandoned ` + "`legacy_poller`" + ` and switched to ` + "`bounded_worker`" + ` because polling stalled under burst load."}]}}`,
	})
	writeClaudeFixture(t, filepath.Join(benchClaudeFolder(claudeRoot, repoRoot), "seedrad2-2222.jsonl"), "seedrad2-2222", []string{
		`{"type":"user","sessionId":"seedrad2-2222","cwd":` + cwdJSON + `,"timestamp":"2026-10-08T09:10:00Z","message":{"role":"user","content":"confirm queue driver"}}`,
		`{"type":"assistant","sessionId":"seedrad2-2222","cwd":` + cwdJSON + `,"timestamp":"2026-10-08T09:11:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Abandoned ` + "`legacy_poller`" + ` and switched to ` + "`bounded_worker`" + ` because polling stalled under burst load."}]}}`,
	})

	idxDir := index.DefaultDir()
	if err := index.Ensure(idxDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}
	ws := compactionWorkspace(repoRoot)
	fresh := compactionFreshness(ws)
	sid := "sess-radar-1"
	t1 := time.Date(2026, 10, 7, 10, 0, 0, 0, time.UTC)

	putRev := func(digestTag string, at time.Time) {
		if _, err := index.PutCompaction(idxDir, index.CompactionState{
			SessionID:    sid,
			Harness:      "claude",
			Workspace:    ws,
			Project:      filepath.Base(ws),
			SourceDigest: digestTag,
			CapturedAt:   at,
			Data: model.CompactionContext{
				Objective: model.ContextFact{Text: "fix queue backoff"},
				Freshness: fresh,
			},
		}); err != nil {
			t.Fatalf("PutCompaction(%s): %v", digestTag, err)
		}
	}

	putRev("rev-1", t1)
	var out1 bytes.Buffer
	delivered, err := emitCompactionRecovery(idxDir, sid, ws, "SessionStart", hookToolPlain, &out1)
	if err != nil || !delivered {
		t.Fatalf("first emitCompactionRecovery = (%v, %v), want (true, nil)", delivered, err)
	}
	if !strings.Contains(out1.String(), "recall radar:") || !strings.Contains(out1.String(), "legacy_poller") {
		t.Fatalf("first compaction recovery missing expected radar card:\n%s", out1.String())
	}

	// Simulate a second compaction after ForgetCheckpoint wipes normal session seen tokens.
	forgetOnCheckpoint(idxDir, sid, "2026-10-07T11:00:00Z")
	putRev("rev-2", t1.Add(time.Hour))
	var out2 bytes.Buffer
	delivered, err = emitCompactionRecovery(idxDir, sid, ws, "SessionStart", hookToolPlain, &out2)
	if err != nil || !delivered {
		t.Fatalf("second emitCompactionRecovery = (%v, %v), want (true, nil)", delivered, err)
	}
	if !strings.Contains(out2.String(), "Compaction context") {
		t.Fatalf("second compaction recovery missing packet:\n%s", out2.String())
	}
	if strings.Contains(out2.String(), "legacy_poller") || strings.Contains(out2.String(), "recall radar:") {
		t.Fatalf("second compaction recovery repeated already-shown radar card:\n%s", out2.String())
	}

	// SessionStart claim helper strips already-shown radar bullets even after ForgetCheckpoint.
	rawDigest := "header\n\nrecall radar:\n- [experience] abandoned foo -> bar (deja:abc12345)"
	firstClaim := claimUnseenRadarFromDigest(idxDir, "sess-radar-2", rawDigest)
	if !strings.Contains(firstClaim, "recall radar:") || !strings.Contains(firstClaim, "abandoned foo") {
		t.Fatalf("first claimUnseenRadarFromDigest dropped unseen radar:\n%q", firstClaim)
	}
	forgetOnCheckpoint(idxDir, "sess-radar-2", "ckpt-1")
	secondClaim := claimUnseenRadarFromDigest(idxDir, "sess-radar-2", rawDigest)
	if strings.Contains(secondClaim, "recall radar:") || strings.Contains(secondClaim, "abandoned foo") {
		t.Fatalf("second claimUnseenRadarFromDigest repeated radar after checkpoint:\n%q", secondClaim)
	}
	if strings.TrimSpace(secondClaim) != "header" {
		t.Fatalf("second claimUnseenRadarFromDigest = %q, want %q", secondClaim, "header")
	}
}

func TestAntigravityInvocationZeroAfterCheckpointDoesNotDoubleInjectSessionStartDigest(t *testing.T) {
	hermeticEnv(t)
	hostsNoWarmup(t)
	workspace := compactionGitRepo(t)
	claudeRoot := filepath.Join(t.TempDir(), "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	cwdJSON := testJSONQuote(t, workspace)
	writeClaudeFixture(t, filepath.Join(benchClaudeFolder(claudeRoot, workspace), "hist0001-1111.jsonl"), "hist0001-1111", []string{
		`{"type":"user","sessionId":"hist0001-1111","cwd":` + cwdJSON + `,"timestamp":"2026-10-06T09:00:00Z","message":{"role":"user","content":"adjust parser seed validation"}}`,
		`{"type":"assistant","sessionId":"hist0001-1111","cwd":` + cwdJSON + `,"timestamp":"2026-10-06T09:01:00Z","message":{"role":"assistant","content":"Decided to keep parser seed checks strict and reject empty tokens."}}`,
	})
	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	logs := filepath.Join(t.TempDir(), "brain", "agy-dbl", ".system_generated", "logs")
	if err := os.MkdirAll(logs, 0o755); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(logs, "transcript.jsonl")
	baseSteps := []string{
		`{"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"2026-10-07T10:00:00Z","content":"<USER_REQUEST>fix the parser test</USER_REQUEST>"}`,
		`{"source":"MODEL","type":"RUN_COMMAND","created_at":"2026-10-07T10:00:01Z","content":"Task Description: go test ./parser/...\nOutput:\n--- FAIL: TestParseSeed\nwant 3, got 4\nFAIL"}`,
		`{"source":"MODEL","type":"PLANNER_RESPONSE","created_at":"2026-10-07T10:00:02Z","content":"The parser test fails: want 3, got 4. I decided to fix parse.go next."}`,
	}
	write := func(extra ...string) {
		if err := os.WriteFile(transcript, []byte(strings.Join(append(append([]string{}, baseSteps...), extra...), "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	call := func(n int) string {
		payload := mustMarshal(t, map[string]any{
			"invocationNum": n, "workspacePaths": []string{workspace},
			"transcriptPath": transcript, "conversationId": "agy-dbl",
		})
		var out bytes.Buffer
		if err := runHookAntigravity(dir, bytes.NewReader(payload), &out); err != nil {
			t.Fatal(err)
		}
		var resp antigravityHookResponse
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
			t.Fatalf("decode response %q: %v", out.String(), err)
		}
		msgs := make([]string, 0, len(resp.InjectSteps))
		for _, s := range resp.InjectSteps {
			msgs = append(msgs, s.EphemeralMessage)
		}
		return strings.Join(msgs, "\n")
	}

	write()
	if first := call(0); !strings.Contains(first, antigravityLead) {
		t.Fatalf("expected initial invocation 0 to emit SessionStart digest, got:\n%s", first)
	}

	write(
		`{"source":"SYSTEM","type":"CHECKPOINT","created_at":"2026-10-07T10:05:00Z","content":"summary of the work so far"}`,
		`{"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"2026-10-07T10:05:01Z","content":"<USER_REQUEST>continue parser fix</USER_REQUEST>"}`,
	)
	after := call(0)
	if !strings.Contains(after, "Compaction context") {
		t.Fatalf("expected post-checkpoint invocation 0 to emit Compaction context, got:\n%s", after)
	}
	if strings.Contains(after, antigravityLead) {
		t.Fatalf("post-checkpoint invocation 0 double-injected SessionStart digest alongside Compaction context:\n%s", after)
	}
}

func TestSingleSessionMarkdownConceptAndUnanchoredAbandonedFiltered(t *testing.T) {
	mdConcept := index.ExperienceItem{
		Kind:      index.ExperienceConcept,
		Subject:   "hook-router",
		Files:     []string{"ROADMAP-NOTES.md"},
		Sessions:  1,
		Why:       "draft notes about routing",
		SessionID: "sess-notes-1",
	}
	if got := formatExperienceRadarBlock([]index.ExperienceItem{mdConcept}); got != "" {
		t.Fatalf("formatExperienceRadarBlock leaked single-session markdown concept:\n%s", got)
	}

	tmp := hermeticEnv(t)
	hostsNoWarmup(t)
	repoRoot := filepath.Join(tmp, "concept-filter-proj")
	initTestGitRepo(t, repoRoot)
	dir := index.DefaultDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := index.Ensure(dir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}
	pol := policy.Load()
	projs := experienceAllowedProjects(repoRoot, pol)
	stamp := index.ExperienceHookStamp(dir)
	entry := hookExpCacheEntry{
		Stamp:    stamp,
		Policy:   pol.Describe(policy.ActivationAuto),
		Projects: projs,
		Items:    []index.ExperienceItem{mdConcept},
	}
	raw, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hookExpCachePath(dir, projs), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	clearHookExpMemo()

	noFileData := model.CompactionContext{
		Objective:   model.ContextFact{Text: "update hook-router behavior"},
		Conclusions: []model.ContextFact{{Text: "reviewed hook-router draft"}},
	}
	if got := compactionExperienceRadarBlock(dir, projs, noFileData); got != "" {
		t.Fatalf("compactionExperienceRadarBlock leaked unanchored markdown concept:\n%s", got)
	}
	if compactionExperienceAnchored(mdConcept, noFileData) {
		t.Fatal("compactionExperienceAnchored matched unanchored markdown concept via prose words")
	}
	withFileData := model.CompactionContext{
		Modified: []model.ContextFact{{Text: "ROADMAP-NOTES.md"}},
	}
	if !compactionExperienceAnchored(mdConcept, withFileData) {
		t.Fatal("compactionExperienceAnchored should still match when Modified touches ROADMAP-NOTES.md")
	}

	if got := promptExperienceAdvisories(dir, repoRoot, "", "check hook-router behavior", true, nil, nil); len(got) != 0 {
		t.Fatalf("promptExperienceAdvisories leaked unanchored markdown concept: %+v", got)
	}

	genericAbandoned := index.ExperienceItem{
		Kind:        index.ExperienceAbandoned,
		Subject:     "memory",
		Replacement: "hook-router",
		Files:       []string{"pkg/worker.go"},
		Sessions:    1,
		SessionID:   "sess-ab-1",
	}
	if got := filterStrongActionableExperience([]index.ExperienceItem{genericAbandoned}); len(got) != 0 {
		t.Fatalf("filterStrongActionableExperience leaked unanchored generic-stop abandoned item: %+v", got)
	}
}

func TestResolveQueryScopeExcludesCompactedLiveSessionByDefault(t *testing.T) {
	dir := t.TempDir()
	ws := filepath.Join(t.TempDir(), "alpha")
	initTestGitRepo(t, ws)
	t2 := time.Date(2026, 5, 1, 10, 30, 0, 0, time.UTC)

	markSessionLive(dir, "sess-live-compacted")
	if _, err := index.PutCompaction(dir, index.CompactionState{
		SessionID:        "sess-live-compacted",
		Harness:          "antigravity",
		Workspace:        ws,
		Project:          "alpha",
		SourceDigest:     "d1",
		CapturedAt:       t2.Add(time.Minute),
		CompactedThrough: t2,
	}); err != nil {
		t.Fatalf("PutCompaction: %v", err)
	}

	sc, err := resolveQueryScope(QueryScopeInput{
		IndexDir:           dir,
		CWD:                ws,
		IncludeLiveLineage: true,
	})
	if err != nil {
		t.Fatalf("resolveQueryScope: %v", err)
	}
	if !sc.ExcludeIDs["sess-live-compacted"] {
		t.Fatalf("ExcludeIDs = %v; want sess-live-compacted excluded by default", sc.ExcludeIDs)
	}
	if len(sc.ExcludeFrom) != 0 {
		t.Fatalf("ExcludeFrom = %v; want empty map by default", sc.ExcludeFrom)
	}

	if !variantCitesExcluded(hookDigestVariant{IDs: []string{"antigravity:sess-live-1"}}, []string{"sess-live-1"}) {
		t.Fatal("variantCitesExcluded missed bare exclude ID matching harnessed variant ID")
	}
	if !variantCitesExcluded(hookDigestVariant{IDs: []string{"sess-live-1"}}, []string{"antigravity:sess-live-1"}) {
		t.Fatal("variantCitesExcluded missed harnessed exclude ID matching bare variant ID")
	}
}

func TestMidSessionRefreshUnchangedRulesDeduplicatedAcrossBuckets(t *testing.T) {
	dir := t.TempDir()
	ws := filepath.Join(t.TempDir(), "alpha")
	initTestGitRepo(t, ws)
	transcript := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(transcript, make([]byte, midSessionRefreshBytes+16), 0o644); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	rule := []model.ContextFact{{Text: "Never commit broken fixtures in payments-api."}}
	if _, err := index.PutCompaction(dir, index.CompactionState{
		SessionID:    "sid-dedup",
		Harness:      "claude",
		Workspace:    ws,
		Project:      "alpha",
		SourceDigest: "d1",
		CapturedAt:   now,
		Data: model.CompactionContext{
			Objective: model.ContextFact{Text: "Implement retry backoff cap for billing sync worker."},
			Rules:     rule,
		},
	}); err != nil {
		t.Fatalf("PutCompaction bucket 1: %v", err)
	}

	got1, toks1 := maybeMidSessionRefreshTokensForPrompt(dir, ws, "sid-dedup", transcript, 0, "")
	if got1 == "" || !strings.Contains(got1, "- Rule:") || !strings.Contains(got1, "retry backoff cap") {
		t.Fatalf("bucket 1 refresh = (%q, %v); want goal and - Rule:", got1, toks1)
	}
	hookengine.NewLedger(dir).RecordIDs("sid-dedup", toks1...)

	if err := os.WriteFile(transcript, make([]byte, 2*midSessionRefreshBytes+16), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := index.PutCompaction(dir, index.CompactionState{
		SessionID:    "sid-dedup",
		Harness:      "claude",
		Workspace:    ws,
		Project:      "alpha",
		SourceDigest: "d2",
		CapturedAt:   now.Add(time.Minute),
		Data: model.CompactionContext{
			Objective: model.ContextFact{Text: "Wire circuit breaker metrics into worker health endpoint."},
			Rules:     rule,
		},
	}); err != nil {
		t.Fatalf("PutCompaction bucket 2: %v", err)
	}

	if got2, _ := maybeMidSessionRefreshTokensForPrompt(dir, ws, "sid-dedup", transcript, 0, ""); got2 != "" {
		t.Fatalf("bucket 2 re-emitted unchanged rules with new goal at failStreak=0:\n%s", got2)
	}
	if gotFail, _ := maybeMidSessionRefreshTokensForPrompt(dir, ws, "sid-dedup", transcript, midSessionRefreshFailStreak, ""); gotFail == "" {
		t.Fatal("expected failStreak refresh to still fire when rules are unchanged")
	}
}

func TestMidSessionRefreshSuppressesRecentTailGoalOnlyAndCapsVariants(t *testing.T) {
	dir := t.TempDir()
	ws := filepath.Join(t.TempDir(), "alpha")
	initTestGitRepo(t, ws)
	transcript := filepath.Join(t.TempDir(), "recent.jsonl")
	pad := strings.Repeat("x", midSessionRefreshBytes)
	filler := `{"type":"assistant","sessionId":"sid-recent","timestamp":"2026-06-01T10:00:00Z","message":{"role":"assistant","content":"` + pad + `"}}` + "\n"
	line := `{"type":"user","sessionId":"sid-recent","timestamp":"2026-06-01T10:01:00Z","cwd":"` + filepath.ToSlash(ws) + `","message":{"role":"user","content":"Implement retry backoff cap for billing sync worker."}}` + "\n"
	if err := os.WriteFile(transcript, []byte(filler+line), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, _ := maybeMidSessionRefreshTokensForPrompt(dir, ws, "sid-recent", transcript, 0, ""); got != "" {
		t.Fatalf("expected goal-only refresh to stay silent when goal is in recent tail, got %q", got)
	}

	variants := make([]string, 0, 20)
	for i := range 20 {
		variants = append(variants, strings.Repeat("a", i+1)+"tok")
	}
	res := index.SearchResult{
		Variants:  map[string][]string{"k": variants},
		Directory: "pkg/worker",
	}
	terms := relevanceMatchTermsFor("retry", res)
	if len(terms) > maxRelevanceMatchTerms+1 {
		t.Fatalf("relevanceMatchTermsFor returned %d terms, exceed cap", len(terms))
	}
	foundShort := false
	foundLong := false
	for _, term := range terms {
		if term == "atok" {
			foundShort = true
		}
		if term == strings.Repeat("a", 20)+"tok" {
			foundLong = true
		}
	}
	if !foundShort || foundLong {
		t.Fatalf("expected shortest variants kept and longest dropped: terms=%v", terms)
	}
}

func TestMidSessionRefreshFailStreakEchoEmptyAndDedup(t *testing.T) {
	hermeticEnv(t)
	dir := filepath.Join(t.TempDir(), "index.db")
	ws := filepath.Join(t.TempDir(), "alpha")
	initTestGitRepo(t, ws)

	emptyTranscript := filepath.Join(t.TempDir(), "empty.jsonl")
	if err := os.WriteFile(emptyTranscript, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, _ := maybeMidSessionRefreshTokensForPrompt(dir, ws, "sid-empty", emptyTranscript, midSessionRefreshFailStreak, ""); got != "" {
		t.Fatalf("expected empty fail-streak refresh to stay silent, got %q", got)
	}

	echoPrompt := "Fix the retry timeout drift in billing worker"
	echoTranscript := filepath.Join(t.TempDir(), "echo.jsonl")
	echoLine := `{"type":"user","sessionId":"sid-echo","timestamp":"2026-06-01T10:00:00Z","cwd":"` + filepath.ToSlash(ws) + `","message":{"role":"user","content":"` + echoPrompt + `"}}` + "\n"
	if err := os.WriteFile(echoTranscript, []byte(echoLine), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, _ := maybeMidSessionRefreshTokensForPrompt(dir, ws, "sid-echo", echoTranscript, midSessionRefreshFailStreak, echoPrompt); got != "" {
		t.Fatalf("expected prompt-echo fail-streak refresh to stay silent, got %q", got)
	}

	ruleTranscript := filepath.Join(t.TempDir(), "rule.jsonl")
	pad := strings.Repeat("y", midSessionRefreshBytes)
	ruleLine := `{"type":"user","sessionId":"sid-faildedup","timestamp":"2026-06-01T10:00:00Z","cwd":"` + filepath.ToSlash(ws) + `","message":{"role":"user","content":"Always run go test before committing changes."}}` + "\n"
	filler := `{"type":"assistant","sessionId":"sid-faildedup","timestamp":"2026-06-01T10:01:00Z","message":{"role":"assistant","content":"` + pad + `"}}` + "\n"
	if err := os.WriteFile(ruleTranscript, []byte(ruleLine+filler), 0o644); err != nil {
		t.Fatal(err)
	}
	first, toks := maybeMidSessionRefreshTokensForPrompt(dir, ws, "sid-faildedup", ruleTranscript, midSessionRefreshFailStreak, "unrelated follow up")
	if first == "" {
		t.Fatal("expected first fail-streak refresh with rule to emit")
	}
	hasFailBody := false
	for _, tok := range toks {
		if strings.HasPrefix(tok, "midrefresh:failbody:") {
			hasFailBody = true
			break
		}
	}
	if !hasFailBody {
		t.Fatalf("expected midrefresh:failbody token in %v", toks)
	}
	rememberInjectedIDs(dir, "sid-faildedup", toks...)
	if second, _ := maybeMidSessionRefreshTokensForPrompt(dir, ws, "sid-faildedup", ruleTranscript, midSessionRefreshFailStreak+1, "another follow up"); second != "" {
		t.Fatalf("expected repeated fail-streak refresh to be suppressed by failbody token, got %q", second)
	}
}

func TestThrashExcludedPathsAndSingleShotDedup(t *testing.T) {
	ws := filepath.Join(t.TempDir(), "alpha")
	if err := os.MkdirAll(filepath.Join(ws, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !isThrashExcludedPath(ws, "/Users/alex/.gemini/antigravity-cli/brain/conv-1/plan.md") {
		t.Error("expected .gemini/antigravity-cli/brain path excluded from thrash")
	}
	if !isThrashExcludedPath(ws, "/tmp/scratch_script.py") {
		t.Error("expected external /tmp path excluded from thrash")
	}
	if !isThrashExcludedPath(ws, filepath.Join(os.TempDir(), "deja_external_scratch.py")) {
		t.Error("expected external os.TempDir path excluded from thrash")
	}
	if isThrashExcludedPath(ws, filepath.Join(ws, "worker.go")) {
		t.Error("expected repo file inside temp workspace not excluded from thrash")
	}

	dir := t.TempDir()
	coord := strings.Join([]string{
		"Active constraints refresh (repeated edits (4x) on worker.go — re-check constraints before patching again):",
		"- Goal: fix worker retry",
		"- Rule: keep backoff bounded",
		"git radar: .git/index.lock exists (2m old) before git status",
	}, "\n")
	first := filterCoordLineOnce(dir, "sid-coord", coord)
	if !strings.Contains(first, "repeated edits (4x)") || !strings.Contains(first, "- Rule: keep backoff bounded") || !strings.Contains(first, "git radar:") {
		t.Fatalf("expected first coord block intact, got %q", first)
	}
	coord8 := strings.ReplaceAll(strings.ReplaceAll(coord, "(4x)", "(8x)"), "(2m old) before git status", "(5m old) before git diff")
	if second := filterCoordLineOnce(dir, "sid-coord", coord8); second != "" {
		t.Fatalf("expected repeated thrash/git radar coord lines suppressed, got %q", second)
	}

	ruleTranscript := filepath.Join(t.TempDir(), "t.jsonl")
	if err := os.WriteFile(ruleTranscript, []byte(`{"type":"user","content":"remember to keep backoff bounded"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(ws, "worker.go")
	makeSteps := func(n int) []transcriptStep {
		calls := make([]any, 0, n)
		for range n {
			calls = append(calls, map[string]any{"name": "edit_file", "args": map[string]any{"Path": target}})
		}
		return []transcriptStep{{Type: "PLANNER_RESPONSE", ToolCalls: calls}}
	}
	step1, ok1 := antigravityRecoveryOrRefreshStep(dir, ws, "sid-ag-thrash", ruleTranscript, "", "other", makeSteps(4))
	if !ok1 || !strings.Contains(step1.EphemeralMessage, "repeated edits (4x)") {
		t.Fatalf("expected first antigravity thrash notice, got ok=%v msg=%q", ok1, step1.EphemeralMessage)
	}
	if step2, ok2 := antigravityRecoveryOrRefreshStep(dir, ws, "sid-ag-thrash", ruleTranscript, "", "other", makeSteps(8)); ok2 {
		t.Fatalf("expected second antigravity thrash notice suppressed, got %q", step2.EphemeralMessage)
	}
}

func TestDedupeFactAndToolGateTokensAcrossVolatileSuffixes(t *testing.T) {
	base := "worker.go — standing decision in this project: keep retry cap immutable"
	v1 := base + " — callers: retry.go"
	v2 := base + " — usually edited with backoff.go — sibling test: worker_test.go — ran: go test ./..."
	v3 := base + " — test target: worker_test.go — tests: TestRetry — verify: go test ./..."
	if dedupeFact(v1) != dedupeFact(v2) || dedupeFact(v1) != dedupeFact(v3) {
		t.Fatalf("expected volatile suffixes stripped identically:\n%q\n%q\n%q", dedupeFact(v1), dedupeFact(v2), dedupeFact(v3))
	}
	toks := toolGateTokens("/Users/alex/workspace/alpha/worker.go", v1)
	hasFileRule := false
	for _, tok := range toks {
		if strings.HasPrefix(tok, "filerule:") {
			hasFileRule = true
			break
		}
	}
	if !hasFileRule {
		t.Fatalf("expected filerule token on cold standing decision line, got %v", toks)
	}
}

func TestSelectAntigravityWorkspacesOverridesAndRejectsHomeBleed(t *testing.T) {
	root := t.TempDir()
	alpha := filepath.Join(root, "alpha")
	beta := filepath.Join(root, "nested", "beta")
	for _, repo := range []string{alpha, beta} {
		if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	betaFile := filepath.Join(beta, "handler.go")
	if err := os.WriteFile(betaFile, []byte("package beta\nfunc Handle() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	steps := []transcriptStep{
		{
			Type: "PLANNER_RESPONSE",
			ToolCalls: []any{
				map[string]any{"name": "read_file", "args": map[string]any{"Path": betaFile}},
			},
		},
		{Type: "USER_INPUT", Content: "check handler"},
	}
	ws, pws := selectAntigravityWorkspaces([]string{alpha}, "", steps)
	if filepath.Clean(ws) != filepath.Clean(beta) || filepath.Clean(pws) != filepath.Clean(beta) {
		t.Fatalf("expected active tool-call repo %q to override %q, got ws=%q pws=%q", beta, alpha, ws, pws)
	}
	freshTurn := []transcriptStep{{Type: "USER_INPUT", Content: "next question"}, steps[0]}
	ws2, pws2 := selectAntigravityWorkspaces([]string{alpha}, "", freshTurn)
	if filepath.Clean(ws2) != filepath.Clean(alpha) || filepath.Clean(pws2) != filepath.Clean(alpha) {
		t.Fatalf("expected fresh turn to stay in %q instead of previous turn's %q, got ws=%q pws=%q", alpha, beta, ws2, pws2)
	}
	if got := resolveRepoTouchedTargetsMemo(root, []string{betaFile}, nil); len(got) != 0 {
		t.Fatalf("expected non-git parent directory to reject nested repo file, got %v", got)
	}
}

func TestCoalesceAntigravityStepsDeduplicatesParagraphsAndLifetimeCards(t *testing.T) {
	hermeticEnv(t)
	dir := t.TempDir()
	sid := "conv-coalesce-dedup"
	body := strings.Join([]string{
		"likely target: worker.go",
		"standing decision on worker.go: keep retries bounded",
		"recorded note: run unit tests before committing",
		"Last time this project ran go test it ended with exit 1",
	}, "\n\n")
	steps := []antigravityInjectStep{{EphemeralMessage: frameRecall(body)}}
	first := coalesceAntigravityStepsForSession(dir, sid, steps)
	if len(first) != 1 {
		t.Fatalf("first coalesce returned %d steps, want 1", len(first))
	}
	for _, want := range []string{"likely target: worker.go", "standing decision on worker.go:", "recorded note:", "Last time this project ran"} {
		if !strings.Contains(first[0].EphemeralMessage, want) {
			t.Fatalf("first coalesce missing %q:\n%s", want, first[0].EphemeralMessage)
		}
	}
	if second := coalesceAntigravityStepsForSession(dir, sid, steps); len(second) != 0 {
		t.Fatalf("second coalesce repeated duplicate paragraphs: %+v", second)
	}
	forgetOnCheckpoint(dir, sid, "ckpt-1")
	afterCkptBody := strings.Join([]string{
		"Compaction context\nObjective: ship fix",
		"standing decision on worker.go: keep retries bounded",
		"recorded note: run unit tests before committing",
		"Last time this project ran go test it ended with exit 1",
	}, "\n\n")
	third := coalesceAntigravityStepsForSession(dir, sid, []antigravityInjectStep{{EphemeralMessage: frameRecall(afterCkptBody)}})
	if len(third) != 1 {
		t.Fatalf("post-checkpoint coalesce returned %d steps, want 1", len(third))
	}
	got := third[0].EphemeralMessage
	if !strings.Contains(got, "Compaction context") {
		t.Fatalf("post-checkpoint coalesce dropped Compaction context:\n%s", got)
	}
	for _, banned := range []string{"standing decision on worker.go:", "recorded note:", "Last time this project ran"} {
		if strings.Contains(got, banned) {
			t.Fatalf("post-checkpoint coalesce repeated lifetime card %q:\n%s", banned, got)
		}
	}
}

func TestAntigravityThrashExcludesBrainAndScratchPaths(t *testing.T) {
	ws := t.TempDir()
	planPath := "/Users/alex/.gemini/antigravity-cli/brain/conv-1/plan.md"
	scratchPath := "/Users/alex/.gemini/antigravity-cli/brain/conv-1/scratch/tmp.py"
	steps := make([]transcriptStep, 0, 4)
	for range 4 {
		steps = append(steps, transcriptStep{
			Type: "PLANNER_RESPONSE",
			ToolCalls: []any{
				map[string]any{"name": "edit_file", "args": map[string]any{"Path": planPath}},
				map[string]any{"name": "edit_file", "args": map[string]any{"Path": scratchPath}},
			},
		})
	}
	if file, count := antigravityThrashFile(ws, steps); file != "" || count != 0 {
		t.Fatalf("expected brain/scratch paths excluded from thrash, got (%q, %d)", file, count)
	}
}

func TestMidSessionRefreshFailStreakHonorsSeenTokens(t *testing.T) {
	hermeticEnv(t)
	dir := t.TempDir()
	ws := filepath.Join(t.TempDir(), "alpha")
	initTestGitRepo(t, ws)
	appendLiveRuleWithRepo(filepath.Join(dir, "live_rules.jsonl"), sources.RepoEntry{
		ID: "r1", Kind: "rule", Text: "always run unit tests before committing", Files: []string{"worker.go"}, Date: "2026-06-04", From: "sid-fail",
	}, nil, ws)
	transcript := filepath.Join(t.TempDir(), "small.jsonl")
	if err := os.WriteFile(transcript, []byte("small\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, toks := maybeMidSessionRefreshTokensForPrompt(dir, ws, "sid-fail", transcript, 3, "")
	if got == "" || len(toks) == 0 {
		t.Fatalf("first fail-streak call returned (%q, %v), want rule and tokens", got, toks)
	}
	// Simulate a higher fail streak bucket while keeping body/rules tokens seen.
	hookengine.NewLedger(dir).RecordIDs("sid-fail", toks...)
	if dup, dupToks := maybeMidSessionRefreshTokensForPrompt(dir, ws, "sid-fail", transcript, 6, ""); dup != "" || len(dupToks) != 0 {
		t.Fatalf("expected failStreak=6 to suppress already-seen rules, got (%q, %v)", dup, dupToks)
	}
}

func TestTransientGitNetworkFailuresSuppressedInCommandAdvisories(t *testing.T) {
	for _, line := range []string{
		"fatal: unable to access 'https://github.com/org/repo.git/': Failed to connect",
		"error: cannot lock ref 'refs/remotes/origin/main'",
		"dial tcp 203.0.113.10:443: i/o timeout",
	} {
		if !isTransientEnvFailureLine(line) {
			t.Fatalf("isTransientEnvFailureLine(%q) = false, want true", line)
		}
	}
}

func TestSingleSessionExperienceConceptDroppedFromUnanchoredRadar(t *testing.T) {
	it := index.ExperienceItem{
		Kind:     index.ExperienceConcept,
		Subject:  "session-files",
		Sessions: 1,
		Files:    []string{"docs/notes.md"},
	}
	if got := filterExperienceItemsForQuery([]index.ExperienceItem{it}, nil); len(got) != 0 {
		t.Fatalf("expected single-session concept dropped without query files, got %+v", got)
	}
	if got := filterExperienceItemsForQuery([]index.ExperienceItem{it}, []string{"docs/notes.md"}); len(got) != 1 {
		t.Fatalf("expected single-session concept kept when query touches its file, got %+v", got)
	}
	multi := it
	multi.Sessions = 2
	if got := filterExperienceItemsForQuery([]index.ExperienceItem{multi}, nil); len(got) != 1 {
		t.Fatalf("expected multi-session concept kept without query files, got %+v", got)
	}
}

func TestAntigravityCallPathsSplitsCommaWhereAndCommandRepoFlags(t *testing.T) {
	root := t.TempDir()
	alpha := filepath.Join(root, "alpha")
	beta := filepath.Join(root, "beta")
	for _, repo := range []string{alpha, beta} {
		if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	paths := antigravityCallPaths(map[string]any{"where": alpha + "," + beta})
	if len(paths) != 2 || paths[0] != alpha || paths[1] != beta {
		t.Fatalf("antigravityCallPaths(where) = %v, want [%q %q]", paths, alpha, beta)
	}
	cmdPaths := extractCommandAbsPaths("git -C " + beta + " status")
	if len(cmdPaths) != 1 || cmdPaths[0] != beta {
		t.Fatalf("extractCommandAbsPaths = %v, want [%q]", cmdPaths, beta)
	}
	steps := []transcriptStep{
		{
			Type: "PLANNER_RESPONSE",
			ToolCalls: []any{
				map[string]any{"name": "locate", "args": map[string]any{"where": beta + "," + alpha}},
			},
		},
		{Type: "USER_INPUT", Content: "check repo"},
	}
	ws, pws := selectAntigravityWorkspaces([]string{alpha}, "", steps)
	if filepath.Clean(ws) != filepath.Clean(beta) || filepath.Clean(pws) != filepath.Clean(beta) {
		t.Fatalf("selectAntigravityWorkspaces = (%q, %q), want (%q, %q)", ws, pws, beta, beta)
	}
}

func TestClaimInvariantLineDeduplicatesIndividualBulletsAcrossCalls(t *testing.T) {
	sess := newMCPClientSession("conn-1")
	dir := t.TempDir()
	for _, line := range []string{"- A", "- B", "- C"} {
		if !sess.claimInvariantLine(dir, line) {
			t.Fatalf("first claimInvariantLine(%q) = false, want true", line)
		}
	}
	var got []string
	for _, line := range []string{"- B", "- C", "- D"} {
		if sess.claimInvariantLine(dir, line) {
			got = append(got, line)
		}
	}
	if !slices.Equal(got, []string{"- D"}) {
		t.Fatalf("second claimInvariantLine batch kept %v, want [- D]", got)
	}
}
