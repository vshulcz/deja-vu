package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/app"
	"github.com/vshulcz/deja-vu/internal/hookengine"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/prompt"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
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
	got, tok := maybeMidSessionRefresh(dir, ws, "sid-1", transcript, 3)
	if got == "" || tok != "midrefresh:fail:1" {
		t.Fatalf("maybeMidSessionRefresh(fail=3) = (%q, %q); want non-empty midrefresh:fail:1", got, tok)
	}
	if len(got) > midSessionRefreshMaxBytes {
		t.Fatalf("refresh block %d bytes exceeds %d", len(got), midSessionRefreshMaxBytes)
	}
	hookengine.NewLedger(dir).RecordIDs("sid-1", tok)
	if dup, _ := maybeMidSessionRefresh(dir, ws, "sid-1", transcript, 3); dup != "" {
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
