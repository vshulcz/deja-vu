package main

import (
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
