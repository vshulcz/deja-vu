package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
)

func TestStandingRulePreventsUnanchoredPrevAssistantMisfireAndFormatsProvenance(t *testing.T) {
	tmp := hermeticEnv(t)
	idxDir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)
	t.Setenv("DEJA_REPO", "on")
	t.Setenv("DEJA_LIVE_RULES", "")

	repo := filepath.Join(tmp, "work", "payments")
	if err := os.MkdirAll(filepath.Join(repo, "pkg", "auth"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "pkg", "auth", "verifier.go"), []byte("package auth\nfunc VerifySignature() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".deja"), 0o755); err != nil {
		t.Fatal(err)
	}

	rulesJSON, err := json.Marshal(map[string]any{
		"id":      "lr-verifier",
		"kind":    "rule",
		"text":    "Never bypass VerifySignature checks in pkg/auth/verifier.go",
		"files":   []string{"pkg/auth/verifier.go"},
		"symbols": []string{"VerifySignature", "verifier"},
		"from":    "sess-alpha1234",
		"date":    "2026-10-01",
	})
	if err != nil {
		t.Fatal(err)
	}
	scratchJSON, err := json.Marshal(map[string]any{
		"id":      "lr-scratch",
		"kind":    "rule",
		"text":    "Never inspect /tmp/scratch-unrelated/note.txt without token",
		"files":   []string{"/tmp/scratch-unrelated/note.txt"},
		"symbols": []string{"VerifySignature"},
		"from":    "sess-scratch999",
		"date":    "2026-10-01",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".deja", "live_rules.jsonl"), append(append(rulesJSON, '\n'), append(scratchJSON, '\n')...), 0o644); err != nil {
		t.Fatal(err)
	}

	// Short conversational replies with zero anchor must NOT fire merely because prevAssistant mentioned VerifySignature.
	for _, conv := range []string{
		"sounds good, go ahead",
		"понял, продолжаем дальше",
		"好的，继续吧",
		"わかりました、進めてください",
		"좋아요, 계속 진행해주세요",
	} {
		line, _ := sessionStandingRuleLine(idxDir, repo, "sess-beta9999", conv, nil, "Checked pkg/auth/verifier.go and VerifySignature already.")
		if line != "" {
			t.Fatalf("conversational reply %q unexpectedly fired standing rule via prevAssistant: %q", conv, line)
		}
	}

	// Ephemeral /tmp rule in another session should not hijack unrelated VerifySignature work.
	line, _ := sessionStandingRuleLine(idxDir, repo, "sess-beta9999", "update VerifySignature error handling", nil)
	if strings.Contains(line, "/tmp/scratch-unrelated") {
		t.Fatalf("ephemeral /tmp rule leaked into repo prompt: %q", line)
	}
	if !strings.Contains(line, "Never bypass VerifySignature") {
		t.Fatalf("expected VerifySignature rule to match technical prompt, got %q", line)
	}
	wantProv := "(deja:" + shortID("sess-alpha1234") + ")"
	if !strings.Contains(line, wantProv) {
		t.Fatalf("standing rule missing provenance %q: %q", wantProv, line)
	}
}

func TestTouchedConsensusSuppressesShortConversationalPrompts(t *testing.T) {
	base := repoStandBase(t)
	home := repoPerson(t, base, "alex")
	root := filepath.Join(base, "alex", "ledger")
	repoGit(t, base, "init", "-q", root)

	ledgerFile := filepath.Join(root, "internal", "billing", "ledger.go")
	if err := os.MkdirAll(filepath.Dir(ledgerFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ledgerFile, []byte("package billing\nfunc ReconcileLedger() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	repoGit(t, root, "add", "internal/billing/ledger.go")
	repoGit(t, root, "commit", "-qm", "add ledger")

	folder := benchClaudeFolder(filepath.Join(home, "claude"), root)
	cwdJSON := testJSONQuote(t, root)
	ledgerJSON := testJSONQuote(t, ledgerFile)
	for _, sid := range []string{"s1", "s2"} {
		lines := []string{
			`{"type":"user","sessionId":"` + sid + `","cwd":` + cwdJSON + `,"timestamp":"2026-08-01T10:00:00Z","message":{"role":"user","content":"давай делать по порядку ReconcileLedger double charge sounds good step by step"}}`,
			`{"type":"assistant","sessionId":"` + sid + `","cwd":` + cwdJSON + `,"timestamp":"2026-08-01T10:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"e1","name":"Edit","input":{"file_path":` + ledgerJSON + `,"old_string":"func ReconcileLedger() {}","new_string":"func ReconcileLedger() { /* fix */ }"}}]}}`,
			`{"type":"user","sessionId":"` + sid + `","cwd":` + cwdJSON + `,"timestamp":"2026-08-01T10:02:00Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"e1","content":"ok"}]}}`,
		}
		writeClaudeFixture(t, filepath.Join(folder, sid+".jsonl"), sid, lines)
	}

	idxDir := os.Getenv("DEJA_INDEX_DIR")
	if err := index.Ensure(idxDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	metas, err := index.AllMeta(idxDir)
	if err != nil {
		t.Fatal(err)
	}
	ranked := make([]model.Session, 0, len(metas))
	for _, m := range metas {
		ranked = append(ranked, model.Session{Harness: m.Harness, ID: m.ID, Project: m.Project, Title: m.Title})
	}

	for _, meta := range []string{
		"ok sounds good, go step by step",
		"хорошо, двигаемся шаг за шагом",
		"好的，按步骤继续",
		"了解、順番に進めてください",
		"네, 순서대로 진행해 주세요",
	} {
		line, _ := rankedTouchedConsensusLineForPrompt(idxDir, root, meta, ranked, []int{3, 3}, []int{1, 1}, nil, nil)
		if line != "" {
			t.Fatalf("conversational prompt %q unexpectedly emitted file localization: %q", meta, line)
		}
	}

	realLine, _ := rankedTouchedConsensusLineForPrompt(idxDir, root, "fix double charge in ReconcileLedger", ranked, []int{3, 3}, []int{2, 2}, nil, nil)
	if !strings.Contains(realLine, "ledger.go") {
		t.Fatalf("expected technical prompt to localize ledger.go, got %q", realLine)
	}
}

func TestFileDecisionLineRejectsEphemeralRolloutBullets(t *testing.T) {
	base := repoStandBase(t)
	home := repoPerson(t, base, "alex")
	root := filepath.Join(base, "alex", "workersvc")
	repoGit(t, base, "init", "-q", root)

	poolFile := filepath.Join(root, "pkg", "worker", "pool.go")
	if err := os.MkdirAll(filepath.Dir(poolFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(poolFile, []byte("package worker\nfunc PoolRunner() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	repoGit(t, root, "add", "pkg/worker/pool.go")
	repoGit(t, root, "commit", "-qm", "add pool")

	folder := benchClaudeFolder(filepath.Join(home, "claude"), root)
	cwdJSON := testJSONQuote(t, root)
	poolJSON := testJSONQuote(t, poolFile)
	lines := []string{
		`{"type":"user","sessionId":"s-rollout","cwd":` + cwdJSON + `,"timestamp":"2026-08-01T10:00:00Z","message":{"role":"user","content":"wire PoolRunner metrics"}}`,
		`{"type":"assistant","sessionId":"s-rollout","cwd":` + cwdJSON + `,"timestamp":"2026-08-01T10:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"e1","name":"Edit","input":{"file_path":` + poolJSON + `,"old_string":"func PoolRunner() {}","new_string":"func PoolRunner() { /* v2 */ }"}}]}}`,
		`{"type":"user","sessionId":"s-rollout","cwd":` + cwdJSON + `,"timestamp":"2026-08-01T10:02:00Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"e1","content":"ok"}]}}`,
		`{"type":"assistant","sessionId":"s-rollout","cwd":` + cwdJSON + `,"timestamp":"2026-08-01T10:03:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Decided on PoolRunner in pkg/worker/pool.go — implemented rollout metrics, binary rebuilt, 4/4 checks pass."}]}}`,
	}
	writeClaudeFixture(t, filepath.Join(folder, "s-rollout.jsonl"), "s-rollout", lines)

	idxDir := os.Getenv("DEJA_INDEX_DIR")
	if err := index.Ensure(idxDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	metas, err := index.AllMeta(idxDir)
	if err != nil {
		t.Fatal(err)
	}
	line, _ := fileDecisionLineWithSymbolsAndTime(idxDir, "pkg/worker/pool.go", []string{"PoolRunner"}, []string{"PoolRunner"}, metas)
	if line != "" {
		t.Fatalf("ephemeral rollout/completion report should be filtered out of fileDecisionLineWithSymbolsAndTime, got %q", line)
	}
}

func TestMultilingualStandingRulesTopicAndShortSymbols(t *testing.T) {
	// Short technical tokens across EN and CJK must survive ruleTopicWords.
	got := ruleTopicWords("检查wal缓存ロック캐시策略")
	wantSet := map[string]bool{}
	for _, w := range got {
		wantSet[w] = true
	}
	for _, want := range []string{"wal", "缓存", "ロック", "캐시"} {
		if !wantSet[want] {
			t.Fatalf("ruleTopicWords dropped %q; got=%v", want, got)
		}
	}

	// Cross-script Traditional <-> Simplified matching and UTF-8 safe prefix handling.
	if !rulePromptSharesTopic("请启用缓存预热避免击穿", "启动时必须预热緩存", []string{"緩存", "預熱"}, nil) {
		t.Fatalf("expected Traditional/Simplified topic match for 缓存 / 緩存")
	}
	if !rulePromptSharesTopic("ロック競合を防ぐ", "ロック順序を固定する", []string{"ロック"}, nil) {
		t.Fatalf("expected Japanese katakana topic match for ロック")
	}
	if !rulePromptSharesTopic("분산 캐시 무효화 순서", "캐시 무효화 규칙", []string{"캐시"}, nil) {
		t.Fatalf("expected Korean hangul topic match for 캐시")
	}
	// Non-ASCII prefix matching must never split multi-byte UTF-8 runes mid-character.
	if !rulePromptSharesTopic("проверка подписи verifier_func", "не отключать проверку подписей", []string{"подписей"}, nil) {
		t.Fatalf("expected inflected Cyrillic stem match without UTF-8 slicing corruption")
	}

	// Script-transition splitting must isolate paths inside unspaced CJK text.
	paths, _ := extractLiveRulePathsAndSymbols("", "检查pkg/auth/verifier.go里的超时")
	foundPath := false
	for _, p := range paths {
		if p == "pkg/auth/verifier.go" {
			foundPath = true
		}
	}
	if !foundPath {
		t.Fatalf("expected pkg/auth/verifier.go extracted from unspaced CJK text, got %v", paths)
	}
}

func TestExplicitFileRefBasenamesSplitsUnspacedCJK(t *testing.T) {
	cases := []struct {
		prompt   string
		basename string
	}{
		{"检查pkg/proxy/health.go的健康检查超时", "health.go"},
		{"pkg/proxy/health.goを確認して", "health.go"},
		{"src/cache.rs:42에서 발생한 에러", "cache.rs"},
	}
	for _, tc := range cases {
		got := explicitFileRefBasenames(tc.prompt)
		if !got[tc.basename] {
			t.Fatalf("explicitFileRefBasenames(%q) missing %q: %v", tc.prompt, tc.basename, got)
		}
	}
}
