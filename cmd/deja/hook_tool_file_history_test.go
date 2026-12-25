package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
)

func TestFileEpisodeDecisionLineUsesFileSymbolsAndRecordsBinStamp(t *testing.T) {
	tmp := hermeticEnv(t)
	idxDir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")

	proj := filepath.Join(tmp, "work", "howsvc")
	if err := os.MkdirAll(filepath.Join(proj, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	howPath := filepath.Join(proj, "cmd", "worker", "how.go")
	otherPath := filepath.Join(proj, "cmd", "worker", "other.go")
	if err := os.MkdirAll(filepath.Dir(howPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "go.mod"), []byte("module example.com/howsvc\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(howPath, []byte("package worker\n\nfunc CollapseScreenCommandRows() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(otherPath, []byte("package worker\n\nfunc OtherWork() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	baseTS := time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)
	lines := make([]string, 0, 169)
	lines = append(lines,
		fmt.Sprintf(`{"type":"user","sessionId":"how-ep-1","cwd":%q,"timestamp":%q,"message":{"role":"user","content":"adjust CollapseScreenCommandRows rendering"}}`, proj, baseTS.Format(time.RFC3339)),
		fmt.Sprintf(`{"type":"assistant","sessionId":"how-ep-1","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":"e0","name":"Edit","input":{"file_path":%q,"old_string":"CollapseScreenCommandRows() {}","new_string":"CollapseScreenCommandRows() { /* dedup */ }"}}]}}`, proj, baseTS.Add(time.Minute).Format(time.RFC3339), howPath),
		fmt.Sprintf(`{"type":"user","sessionId":"how-ep-1","cwd":%q,"timestamp":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"e0","content":"ok"}]}}`, proj, baseTS.Add(2*time.Minute).Format(time.RFC3339)),
		fmt.Sprintf(`{"type":"assistant","sessionId":"how-ep-1","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"text","text":"Decided on keeping CollapseScreenCommandRows idempotent because duplicate rows break cap notes."}]}}`, proj, baseTS.Add(3*time.Minute).Format(time.RFC3339)),
	)
	// Push the episode decision before toolHookMsgTail (150) so tail scanning misses it.
	for i := range 165 {
		ts := baseTS.Add(time.Duration(i+10) * time.Minute).Format(time.RFC3339)
		lines = append(lines,
			fmt.Sprintf(`{"type":"assistant","sessionId":"how-ep-1","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":"f%d","name":"Edit","input":{"file_path":%q,"old_string":"OtherWork","new_string":"OtherWork"}}]}}`, proj, ts, i, otherPath),
		)
	}
	writeClaudeFixture(t, filepath.Join(claudeRoot, "howsvc", "how-ep-1.jsonl"), "how-ep-1", lines)

	if err := index.Ensure(idxDir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	metas, err := index.AllMeta(idxDir)
	if err != nil {
		t.Fatal(err)
	}

	tailDecisionMemoMu.Lock()
	clear(tailDecisionMemo)
	tailDecisionMemoMu.Unlock()

	got, _ := fileDecisionLineWithSymbolsAndTime(idxDir, "cmd/worker/how.go", nil, []string{"CollapseScreenCommandRows"}, metas)
	if !strings.Contains(got, "CollapseScreenCommandRows") {
		t.Fatalf("expected fileEpisodeDecisionLine to recover CollapseScreenCommandRows decision for 3-char stem how.go, got %q", got)
	}

	tailDecisionMemoMu.Lock()
	firstKeys := len(tailDecisionMemo)
	tailDecisionMemoMu.Unlock()
	if firstKeys != 1 {
		t.Fatalf("expected 1 tailDecisionMemo entry before records.bin mtime update, got %d", firstKeys)
	}

	future := time.Now().Add(2 * time.Minute)
	if err := os.Chtimes(filepath.Join(idxDir, "records.bin"), future, future); err != nil {
		t.Fatal(err)
	}
	_, _ = fileDecisionLineWithSymbolsAndTime(idxDir, "cmd/worker/how.go", nil, []string{"CollapseScreenCommandRows"}, metas)

	tailDecisionMemoMu.Lock()
	afterKeys := len(tailDecisionMemo)
	tailDecisionMemoMu.Unlock()
	if afterKeys != 2 {
		t.Fatalf("expected tailDecisionMemo key count to become 2 after records.bin mtime update (using records.bin in tailStamp), got %d", afterKeys)
	}
}

func TestFileReversalSkipsOutOfScopeGiveUpRecordsAndCachesOnDisk(t *testing.T) {
	tmp := hermeticEnv(t)
	idxDir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")

	webapp := filepath.Join(tmp, "work", "webapp")
	otherapp := filepath.Join(tmp, "work", "otherapp")
	for _, repo := range []string{webapp, otherapp} {
		if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(repo, "pkg"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	routerPath := filepath.Join(webapp, "pkg", "router.go")
	if err := os.WriteFile(routerPath, []byte("package pkg\nfunc Route() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherapp, "pkg", "other.go"), []byte("package pkg\nfunc Other() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	baseTS := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	writeClaudeFixture(t, filepath.Join(claudeRoot, "otherapp", "other-gaveup.jsonl"), "other-gaveup", []string{
		fmt.Sprintf(`{"type":"user","sessionId":"other-gaveup","cwd":%q,"timestamp":%q,"message":{"role":"user","content":"investigate pkg/router.go retry wrapper"}}`, otherapp, baseTS.Format(time.RFC3339)),
		fmt.Sprintf(`{"type":"assistant","sessionId":"other-gaveup","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"text","text":"We gave up on pkg/router.go retry wrapper because it looped forever under timeouts."}]}}`, otherapp, baseTS.Add(time.Minute).Format(time.RFC3339)),
	})
	writeClaudeFixture(t, filepath.Join(claudeRoot, "webapp", "webapp-gaveup.jsonl"), "webapp-gaveup", []string{
		fmt.Sprintf(`{"type":"user","sessionId":"webapp-gaveup","cwd":%q,"timestamp":%q,"message":{"role":"user","content":"investigate pkg/router.go fallback cache"}}`, webapp, baseTS.Add(2*time.Minute).Format(time.RFC3339)),
		fmt.Sprintf(`{"type":"assistant","sessionId":"webapp-gaveup","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"text","text":"We gave up on pkg/router.go fallback cache because stale entries broke redirects."}]}}`, webapp, baseTS.Add(3*time.Minute).Format(time.RFC3339)),
	})
	if err := index.Ensure(idxDir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	clearMemos := func() {
		clearFileHookProjMemo()
		untouchedGaveUpMemoMu.Lock()
		clear(untouchedGaveUpMemo)
		untouchedGaveUpMemoMu.Unlock()
		untouchedGiveUpTurnsMemoMu.Lock()
		clear(untouchedGiveUpTurnsMemo)
		untouchedGiveUpTurnsMemoMu.Unlock()
	}
	clearMemos()
	t.Cleanup(clearMemos)

	projects := func() []string { return []string{"webapp"} }
	got, _ := fileReversalLineForWithTime(idxDir, webapp, routerPath, nil, nil, nil, projects, policy.Load(), nil)
	if !strings.Contains(got, "fallback cache") || strings.Contains(got, "retry wrapper") {
		t.Fatalf("fileReversalLineForWithTime = %q, want webapp fallback cache only", got)
	}

	matches, err := filepath.Glob(idxDir + ".hookcache-giveup-*")
	if err != nil || len(matches) != 1 {
		t.Fatalf("expected 1 giveup disk cache file matching %s.hookcache-giveup-*, got %v (err=%v)", idxDir, matches, err)
	}
	cacheFile := matches[0]

	// Clearing in-memory memos should hit the disk cache without opening records.bin.
	recPath := filepath.Join(idxDir, "records.bin")
	origMode := os.FileMode(0o600)
	if fi, statErr := os.Stat(recPath); statErr == nil {
		origMode = fi.Mode().Perm()
	}
	if err := os.Chmod(recPath, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(recPath, origMode) })
	clearMemos()
	gotCached, _ := fileReversalLineForWithTime(idxDir, webapp, routerPath, nil, nil, nil, projects, policy.Load(), nil)
	if !strings.Contains(gotCached, "fallback cache") {
		t.Fatalf("expected disk cache hit without reading records.bin, got %q", gotCached)
	}
	if err := os.Chmod(recPath, origMode); err != nil {
		t.Fatal(err)
	}

	// Read-only eval must not write a new disk cache file.
	if err := os.Remove(cacheFile); err != nil {
		t.Fatal(err)
	}
	clearMemos()
	readOnlyEvalDepth.Add(1)
	_, _ = fileReversalLineForWithTime(idxDir, webapp, routerPath, nil, nil, nil, projects, policy.Load(), nil)
	readOnlyEvalDepth.Add(-1)
	if _, err := os.Stat(cacheFile); !os.IsNotExist(err) {
		t.Fatalf("expected no disk cache write during inReadOnlyEval(), stat err = %v", err)
	}

	// Cache invalidates when policy.json changes.
	clearMemos()
	_, _ = fileReversalLineForWithTime(idxDir, webapp, routerPath, nil, nil, nil, projects, policy.Load(), nil)
	polPath := policy.Path()
	if err := os.MkdirAll(filepath.Dir(polPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(polPath, []byte("{\"ignore\":[\"webapp\"]}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	clearMemos()
	gotIgnored, _ := fileReversalLineForWithTime(idxDir, webapp, routerPath, nil, nil, nil, projects, policy.Load(), nil)
	if gotIgnored != "" {
		t.Fatalf("expected policy change to invalidate giveup cache, got %q", gotIgnored)
	}
}
