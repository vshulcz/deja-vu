package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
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
