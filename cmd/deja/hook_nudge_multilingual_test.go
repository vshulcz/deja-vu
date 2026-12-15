package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
)

func TestMultilingualHistoricalLocalizationWithoutASCIIOrCrossScript(t *testing.T) {
	tmp := hermeticEnv(t)
	idxDir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)
	t.Setenv("DEJA_REPO", "on")
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")

	proj := filepath.Join(tmp, "work", "walmgr")
	if err := os.MkdirAll(filepath.Join(proj, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"go.mod":            "module example.com/walmgr\n\ngo 1.24\n",
		"clearing_batch.go": "package walmgr\n\nfunc FinalizeBatch() {}\n",
		"alpha_worker.go":   "package walmgr\n\nfunc RunAlphaWorker() {}\n",
		"beta_worker.go":    "package walmgr\n\nfunc RunBetaWorker() {}\n",
		"gamma_worker.go":   "package walmgr\n\nfunc RunGammaWorker() {}\n",
		"delta_worker.go":   "package walmgr\n\nfunc RunDeltaWorker() {}\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(proj, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	targetFile := filepath.Join(proj, "clearing_batch.go")
	for i, sid := range []string{"ru-wal-1", "ru-wal-2"} {
		writeClaudeFixture(t, filepath.Join(claudeRoot, "walmgr", sid+".jsonl"), sid, []string{
			fmt.Sprintf(`{"type":"user","sessionId":%q,"cwd":%q,"timestamp":"2026-10-0%dT10:00:00Z","message":{"role":"user","content":"добавили пересчет штрафов за просрочку накладных"}}`, sid, proj, i+1),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"cwd":%q,"timestamp":"2026-10-0%dT10:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"e%d","name":"Edit","input":{"file_path":%q,"old_string":"FinalizeBatch() {}","new_string":"FinalizeBatch() { /* idempotent */ }"}}]}}`, sid, proj, i+1, i+1, targetFile),
		})
	}
	if err := index.Ensure(idxDir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	asked := "пересчет штрафов за просрочку накладных"
	if cs := extractPromptCrossScriptASCIIWords(asked); len(cs) != 0 {
		t.Fatalf("expected 0 cross-script words, got %v", cs)
	}

	got, _ := promptTaskTargetsLine(idxDir, proj, asked, nil, nil)
	if !strings.Contains(got, "clearing_batch.go") {
		t.Fatalf("promptTaskTargetsLine(%q) = %q, want clearing_batch.go", asked, got)
	}

	metas, err := index.AllMeta(idxDir)
	if err != nil {
		t.Fatal(err)
	}
	ranked := make([]model.Session, 0, len(metas))
	for _, m := range metas {
		ranked = append(ranked, model.Session{Harness: m.Harness, ID: m.ID, Project: m.Project, Title: m.Title})
	}
	cons, _ := rankedTouchedConsensusLineForPrompt(idxDir, proj, asked, ranked, []int{3, 3}, []int{2, 2}, nil, nil)
	if !strings.Contains(cons, "clearing_batch.go") {
		t.Fatalf("rankedTouchedConsensusLineForPrompt(%q) = %q, want clearing_batch.go", asked, cons)
	}

	if conv, _ := promptTaskTargetsLine(idxDir, proj, "давай по порядку", nil, nil); conv != "" {
		t.Fatalf("conversational Russian prompt unexpectedly localized: %q", conv)
	}
	if convCons, _ := rankedTouchedConsensusLineForPrompt(idxDir, proj, "хорошо, двигаемся шаг за шагом", ranked, []int{3, 3}, []int{1, 1}, nil, nil); convCons != "" {
		t.Fatalf("conversational Russian consensus unexpectedly localized: %q", convCons)
	}
}
