package main

import (
	"bytes"
	"encoding/gob"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/hookengine"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func TestPromptTaskTargetsSkipsConversationalCyrillicWithoutCorroboration(t *testing.T) {
	tmp := hermeticEnv(t)
	idxDir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)
	t.Setenv("DEJA_REPO", "on")
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")

	proj := filepath.Join(tmp, "work", "app")
	if err := os.MkdirAll(filepath.Join(proj, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"go.mod":             "module example.com/app\n\ngo 1.24\n",
		"order_flow.go":      "package app\n\nfunc RunOrderFlow() {}\n",
		"localize_filter.go": "package app\n\nfunc FilterLocalizedSnippets() {}\n",
		"alpha_worker.go":    "package app\n\nfunc RunAlphaWorker() {}\n",
		"beta_worker.go":     "package app\n\nfunc RunBetaWorker() {}\n",
		"gamma_worker.go":    "package app\n\nfunc RunGammaWorker() {}\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(proj, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	targetOrder := filepath.Join(proj, "order_flow.go")
	for i, sid := range []string{"ru-hist-1", "ru-hist-2"} {
		writeClaudeFixture(t, filepath.Join(claudeRoot, "app", sid+".jsonl"), sid, []string{
			fmt.Sprintf(`{"type":"user","sessionId":%q,"cwd":%q,"timestamp":"2026-09-0%dT10:00:00Z","message":{"role":"user","content":"разберём по порядку что у нас дальше"}}`, sid, proj, i+1),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"cwd":%q,"timestamp":"2026-09-0%dT10:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"e%d","name":"Edit","input":{"file_path":%q,"old_string":"RunOrderFlow()","new_string":"RunOrderFlow()"}}]}}`, sid, proj, i+1, i+1, targetOrder),
		})
	}
	if err := index.Ensure(idxDir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	for _, conversational := range []string{
		"давай по порядку",
		"что у нас дальше по плану?",
	} {
		if got, _ := promptTaskTargetsLine(idxDir, proj, conversational, nil, nil); got != "" {
			t.Fatalf("promptTaskTargetsLine(%q) = %q, want empty without corroboration", conversational, got)
		}
	}

	if got, _ := promptTaskTargetsLine(idxDir, proj, "поправь локализацию и фильтрацию сниппетов", nil, nil); !strings.Contains(got, "localize_filter.go") {
		t.Fatalf("expected localize_filter.go for technical Cyrillic prompt, got %q", got)
	}
}

func TestLiveRulesSkipSubagentTranscriptsAndProbePrompts(t *testing.T) {
	if !isSubagentTranscriptPath("/work/app/.claude/projects/p/subagents/agent-1.jsonl") {
		t.Fatal("expected /subagents/ transcript path to be rejected")
	}
	if !isSubagentTranscriptPath("/tmp/agent-xyz.jsonl") {
		t.Fatal("expected agent-*.jsonl transcript path to be rejected")
	}
	if isSubagentTranscriptPath("/work/app/.claude/projects/p/main.jsonl") {
		t.Fatal("main transcript path should not be treated as subagent")
	}

	probes := []string{
		"<system_message>check</system_message>",
		"You are a code reviewer. Output only JSON.",
		"Subagent brief: investigate without editing any files.",
	}
	for _, p := range probes {
		if !isSubagentOrProbePrompt(p) {
			t.Errorf("isSubagentOrProbePrompt(%q) = false, want true", p)
		}
	}
	if isSubagentOrProbePrompt("Never run integration tests against live tokens in pkg/auth/client.go.") {
		t.Fatal("real standing rule misclassified as probe prompt")
	}

	tmp := hermeticEnv(t)
	idxDir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)
	t.Setenv("DEJA_REPO", "on")
	repo := filepath.Join(tmp, "work", "app")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	maybePinLiveUserRule(idxDir, repo, "probe-1", "You are a reviewer. Never modify cmd/deja/repo.go.")
	syncLiveSessionRules(idxDir, repo, promptHookInput{
		SessionID:       "sub-1",
		ParentSessionID: "parent-1",
		Harness:         "claude",
	}, "Never suggest --force in cmd/deja/repo.go.")
	syncLiveSessionRules(idxDir, repo, promptHookInput{
		SessionID:      "sub-2",
		TranscriptPath: filepath.Join(tmp, "claude", "p", "subagents", "agent-2.jsonl"),
		Harness:        "claude",
	}, "Never suggest --force in cmd/deja/repo.go.")

	agySubTranscript := filepath.Join(tmp, "brain", "conv-sub", "subagents", "agent-9.jsonl")
	if err := os.MkdirAll(filepath.Dir(agySubTranscript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agySubTranscript, []byte(`{"step_index":0,"type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>\nNever use global locks in pkg/store/db.go.\n</USER_REQUEST>"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		inv  int
		conv string
	}{
		{inv: 0, conv: "conv-sub-0"},
		{inv: 1, conv: "conv-sub-1"},
	} {
		payload, err := json.Marshal(antigravityHookInput{
			InvocationNum:  tc.inv,
			WorkspacePaths: []string{repo},
			TranscriptPath: agySubTranscript,
			ConversationID: tc.conv,
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := runHookAntigravity(idxDir, bytes.NewReader(payload), &out); err != nil {
			t.Fatal(err)
		}
	}

	if entries := readLiveRulesFile(filepath.Join(repo, ".deja", "live_rules.jsonl")); len(entries) != 0 {
		t.Fatalf("expected subagent/probe hooks to write 0 live rules, got %+v", entries)
	}

	syncLiveSessionRules(idxDir, repo, promptHookInput{
		SessionID: "main-1",
		Harness:   "claude",
	}, "Always run go test before editing internal/auth/service.go.")
	if entries := readLiveRulesFile(filepath.Join(repo, ".deja", "live_rules.jsonl")); len(entries) != 1 || len(entries[0].Files) == 0 || entries[0].Files[0] != "internal/auth/service.go" {
		t.Fatalf("expected real user standing rule to be pinned once with file scope, got %+v", entries)
	}
}

func TestIsCodeFilePathRejectsProseSlashesKeepsRepoPaths(t *testing.T) {
	notPaths := []string{
		"CI/CD",
		"да/нет",
		"чтение/запись",
		"hooks/mcp",
		"https://example.com/pkg/a.go",
		"file:///work/app/a.go",
		"foo...bar/baz",
		"12/34",
	}
	for _, s := range notPaths {
		if isCodeFilePath(s) {
			t.Errorf("isCodeFilePath(%q) = true, want false", s)
		}
	}

	valid := []string{
		"cmd/deja/repo.go",
		"cmd/deja",
		"internal/index/giveup.go",
		"Makefile",
	}
	for _, s := range valid {
		if !isCodeFilePath(s) {
			t.Errorf("isCodeFilePath(%q) = false, want true", s)
		}
	}
}

func TestAppendLiveRuleDedupesParaphrasesPreservesOppositePolarity(t *testing.T) {
	target := filepath.Join(t.TempDir(), "live_rules.jsonl")
	r1 := sources.RepoEntry{
		ID:    "r-1",
		Kind:  "rule",
		Text:  "Never use legacy retry loop in pkg/worker/runner.go",
		Files: []string{"pkg/worker/runner.go"},
		Date:  "2026-09-10",
		From:  "s1",
	}
	r2 := sources.RepoEntry{
		ID:    "r-2",
		Kind:  "rule",
		Text:  "Never keep legacy retry loop in pkg/worker/runner.go",
		Files: []string{"pkg/worker/runner.go"},
		Date:  "2026-09-11",
		From:  "s2",
	}
	r3 := sources.RepoEntry{
		ID:    "r-3",
		Kind:  "rule",
		Text:  "Always use legacy retry loop in pkg/worker/runner.go",
		Files: []string{"pkg/worker/runner.go"},
		Date:  "2026-09-12",
		From:  "s3",
	}

	appendLiveRule(target, r1, []string{"runner"})
	appendLiveRule(target, r2, []string{"runner"})
	appendLiveRule(target, r3, []string{"runner"})

	got := readLiveRuleRecords(target)
	if len(got) != 2 {
		t.Fatalf("len(readLiveRuleRecords) = %d, want 2 (got %+v)", len(got), got)
	}
	if got[0].ID != "r-2" || got[1].ID != "r-3" {
		t.Fatalf("kept records = %+v, want [r-2, r-3]", got)
	}
}

func TestInferRepoKindIgnoresQuotedMarkers(t *testing.T) {
	if got := inferRepoKind("Documented `* reverted:` marker in README."); got != "decision" {
		t.Fatalf("inferRepoKind(backticked marker) = %q, want decision", got)
	}
	if got := inferRepoKind(`They asked about "откатили обратно" in docs.`); got != "decision" {
		t.Fatalf("inferRepoKind(quoted marker) = %q, want decision", got)
	}
	if got := inferRepoKind("We reverted the pooling patch after timeouts."); got != "rejected" {
		t.Fatalf("inferRepoKind(unquoted reversal) = %q, want rejected", got)
	}
	if got := inferRepoKind("Never run migrations without a lock timeout."); got != "gotcha" {
		t.Fatalf("inferRepoKind(gotcha) = %q, want gotcha", got)
	}
}

func TestOrientProjectFixesSkipsViewerPairs(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	pairs := []index.FixPair{
		{
			Sig:     1,
			Failed:  "$ rg -n connection internal/",
			Error:   "dial tcp 127.0.0.1:5432: connect: connection refused",
			Command: "$ docker compose up -d postgres",
			Project: "app",
			When:    now,
		},
		{
			Sig:     2,
			Failed:  "$ go test ./internal/checkout/...",
			Error:   "dial tcp 127.0.0.1:5432: connect: connection refused",
			Command: "$ docker compose up -d postgres",
			Project: "app",
			When:    now.Add(-time.Minute),
		},
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(pairs); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fixes.gob"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	got := orientProjectFixes(dir, []string{"app"}, "/work/app", "")
	if len(got) != 1 || !strings.Contains(got[0], "docker compose up -d postgres") {
		t.Fatalf("orientProjectFixes = %v, want only docker compose remedy pair", got)
	}
}

func TestOrientProjectFixesSkipsLineNumberedBuildFailedAndTestFailEdits(t *testing.T) {
	if !orientSkipFixError("26: FAIL\tgithub.com/acme/proj/pkg [build failed]") {
		t.Fatal("orientSkipFixError should skip line-numbered tab build-failed line")
	}
	if !orientSkipFixError("1: FAIL github.com/acme/proj/pkg [build failed]") {
		t.Fatal("orientSkipFixError should skip line-numbered space build-failed line")
	}
	if orientSkipFixError("502: Bad Gateway from upstream proxy") {
		t.Fatal("orientSkipFixError must not skip non-build-failed numbered HTTP error")
	}

	dir := t.TempDir()
	now := time.Now().UTC()
	pairs := []index.FixPair{
		{
			Sig:     1,
			Failed:  "$ go test ./internal/auth/...",
			Error:   "--- FAIL: TestPlainHelper (0.01s)",
			Edit:    "/work/app/internal/auth/plain.go",
			Project: "app",
			When:    now,
		},
		{
			Sig:     2,
			Failed:  "$ go build ./...",
			Error:   "26: FAIL\tgithub.com/acme/proj/pkg [build failed]",
			Command: "$ go mod tidy",
			Project: "app",
			When:    now.Add(-time.Minute),
		},
		{
			Sig:     3,
			Failed:  "$ go test ./internal/store/...",
			Error:   "dial tcp 127.0.0.1:5432: connect: connection refused",
			Command: "$ docker compose up -d postgres",
			Project: "app",
			When:    now.Add(-2 * time.Minute),
		},
	}
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(pairs); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fixes.gob"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	got := orientProjectFixes(dir, []string{"app"}, "/work/app", "")
	if len(got) != 1 || !strings.Contains(got[0], "docker compose up -d postgres") {
		t.Fatalf("orientProjectFixes = %v, want only docker compose pair (test fail edits and line-numbered build failed must be filtered)", got)
	}
}

func TestResolveRecallCausalPathAndBriefHelpers(t *testing.T) {
	tmp := hermeticEnv(t)
	idxDir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)
	t.Setenv("DEJA_REPO", "on")
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")

	realRepo := filepath.Join(tmp, "work", "app")
	pkgDir := filepath.Join(realRepo, "pkg")
	if err := os.MkdirAll(filepath.Join(realRepo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	workerFile := filepath.Join(pkgDir, "worker.go")
	if err := os.WriteFile(workerFile, []byte("package pkg\n\nfunc RunWorker() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outsideFile := filepath.Join(tmp, "outside.go")
	if err := os.WriteFile(outsideFile, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := resolveRecallCausalPath("", "pkg/worker.go"); got != "" {
		t.Fatalf("resolveRecallCausalPath(empty cwd) = %q, want empty", got)
	}
	scratch := filepath.Join(tmp, ".gemini", "antigravity", "brain", "conv-1", "scratch", "notes.md")
	if got := resolveRecallCausalPath(realRepo, scratch); got != "" {
		t.Fatalf("resolveRecallCausalPath(scratch) = %q, want empty", got)
	}
	if got := resolveRecallCausalPath(realRepo, "pkg/worker.go:42"); got != workerFile {
		t.Fatalf("resolveRecallCausalPath(rel:line) = %q, want %q", got, workerFile)
	}
	if got := resolveRecallCausalPath(realRepo, "worker.go"); got != workerFile {
		t.Fatalf("resolveRecallCausalPath(basename) = %q, want %q", got, workerFile)
	}
	if got := resolveRecallCausalPath(realRepo, workerFile); got != workerFile {
		t.Fatalf("resolveRecallCausalPath(abs inside) = %q, want %q", got, workerFile)
	}
	if got := resolveRecallCausalPath(realRepo, outsideFile); got != "" {
		t.Fatalf("resolveRecallCausalPath(abs outside) = %q, want empty", got)
	}

	symRepo := filepath.Join(tmp, "work", "app-link")
	if err := os.Symlink(realRepo, symRepo); err != nil {
		t.Fatal(err)
	}
	if !recallPathWithinRoot(symRepo, workerFile) {
		t.Fatal("recallPathWithinRoot(symlink, realTarget) = false, want true")
	}
	if recallPathWithinRoot(symRepo, outsideFile) {
		t.Fatal("recallPathWithinRoot(symlink, outside) = true, want false")
	}

	if got := capRecallCausalLine("deja: привет мир", 0); got != "" {
		t.Fatalf("capRecallCausalLine(maxBytes=0) = %q, want empty", got)
	}
	capped := capRecallCausalLine("deja: привет мир из воркера", 14)
	if len(capped) > 14 || !utf8.ValidString(capped) || strings.HasPrefix(capped, "deja:") {
		t.Fatalf("capRecallCausalLine = %q (len=%d, validUTF8=%v)", capped, len(capped), utf8.ValidString(capped))
	}

	if !sameRecallBriefLine("a — same summary", "b — same summary extended") {
		t.Fatal("expected sameRecallBriefLine to match shared tail prefix")
	}
	if sameRecallBriefLine("a — first topic", "b — second topic") {
		t.Fatal("did not expect sameRecallBriefLine on distinct tails")
	}

	for i, sid := range []string{"w1", "w2"} {
		writeClaudeFixture(t, filepath.Join(claudeRoot, "app", sid+".jsonl"), sid, []string{
			fmt.Sprintf(`{"type":"user","sessionId":%q,"cwd":%q,"timestamp":"2026-09-0%dT10:00:00Z","message":{"role":"user","content":"update pkg/worker.go retry backoff"}}`, sid, realRepo, i+1),
			fmt.Sprintf(`{"type":"assistant","sessionId":%q,"cwd":%q,"timestamp":"2026-09-0%dT10:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"e%d","name":"Edit","input":{"file_path":%q,"old_string":"RunWorker()","new_string":"RunWorker()"}},{"type":"text","text":"Decision: keep pkg/worker.go backoff bounded to 30s."}]}}`, sid, realRepo, i+1, i+1, workerFile),
		})
	}
	if err := index.Ensure(idxDir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	if brief := liveRecallBriefScoped(idxDir, realRepo, "app", 1, "pkg/worker.go"); brief != "" {
		t.Fatalf("liveRecallBriefScoped(offset=1) = %q, want empty", brief)
	}
	brief := liveRecallBriefScoped(idxDir, realRepo, "app", 0, "pkg/worker.go")
	if !strings.HasPrefix(brief, "live repo brief: ") || !strings.Contains(brief, "worker.go") {
		t.Fatalf("liveRecallBriefScoped(offset=0) = %q, want live repo brief mentioning worker.go", brief)
	}
}

func runHookPromptWithStdin(t *testing.T, payload []byte) error {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, writeErr := w.Write(payload); writeErr != nil {
		t.Fatal(writeErr)
	}
	_ = w.Close()
	oldStdin := os.Stdin
	os.Stdin = r
	defer func() {
		os.Stdin = oldStdin
		_ = r.Close()
	}()
	_, err = captureRun(t, "hook-prompt", "--plain")
	return err
}

func TestLiveRulesRespectRepoAutoDisabled(t *testing.T) {
	if !launcherEnvSettings["DEJA_LIVE_RULES"] {
		t.Fatal("DEJA_LIVE_RULES missing from launcherEnvSettings")
	}

	tmp := hermeticEnv(t)
	idxDir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)
	t.Setenv("DEJA_REPO", "on")
	t.Setenv("DEJA_LIVE_RULES", "")

	repo := filepath.Join(tmp, "work", "repo-off-check")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	rulePrompt := "Always run go test before editing internal/auth/service.go."
	repoLivePath := filepath.Join(repo, ".deja", "live_rules.jsonl")
	idxLivePath := filepath.Join(idxDir, "live_rules.jsonl")

	// 0. An untouched repo (no DEJA_REPO=on and no .deja/memory.jsonl) never gets
	// <repo>/.deja/live_rules.jsonl created or read, while the index-dir copy still
	// serves same-session rules.
	t.Setenv("DEJA_REPO", "")
	syncLiveSessionRules(idxDir, repo, promptHookInput{
		SessionID: "untouched-repo",
		Harness:   "claude",
	}, rulePrompt)
	if _, err := os.Stat(filepath.Join(repo, ".deja")); !os.IsNotExist(err) {
		t.Fatalf("untouched repo created %s (err=%v)", filepath.Join(repo, ".deja"), err)
	}
	if line, _ := sessionStandingRuleLine(idxDir, repo, "untouched-repo", "edit internal/auth/service.go", nil); !strings.Contains(line, "Always run go test") {
		t.Fatalf("same-session standing rule missing for untouched repo: %q", line)
	}
	if line, _ := sessionStandingRuleLine(idxDir, repo, "other-session", "edit internal/auth/service.go", nil); line != "" {
		t.Fatalf("unrelated session leaked index-dir rule for untouched repo: %q", line)
	}

	// 1. DEJA_REPO=off suppresses <repo>/.deja/live_rules.jsonl while keeping the index-dir copy.
	t.Setenv("DEJA_REPO", "off")
	syncLiveSessionRules(idxDir, repo, promptHookInput{
		SessionID: "repo-env-off",
		Harness:   "claude",
	}, rulePrompt)
	if _, err := os.Stat(filepath.Join(repo, ".deja")); !os.IsNotExist(err) {
		t.Fatalf("DEJA_REPO=off created %s (err=%v)", filepath.Join(repo, ".deja"), err)
	}
	if entries := readLiveRulesFile(idxLivePath); len(entries) != 1 || entries[0].From != "repo-env-off" {
		t.Fatalf("expected index-dir live rule with DEJA_REPO=off, got %+v", entries)
	}
	if line, _ := sessionStandingRuleLine(idxDir, repo, "repo-env-off", "edit internal/auth/service.go", nil); !strings.Contains(line, "Always run go test") {
		t.Fatalf("same-session standing rule missing under DEJA_REPO=off: %q", line)
	}
	if line, _ := sessionStandingRuleLine(idxDir, repo, "other-session", "edit internal/auth/service.go", nil); line != "" {
		t.Fatalf("unrelated session leaked index-dir rule under DEJA_REPO=off: %q", line)
	}

	// Opt the repo in via .deja/memory.jsonl, then verify `deja repo off` suppresses
	// both writes and reads of <repo>/.deja/live_rules.jsonl while `deja repo on`
	// re-enables them.
	if _, err := sources.AddRepoEntries(repo, []sources.RepoEntry{{
		ID:   "opt-in-seed",
		Kind: "decision",
		Text: "Opt repo in for memory",
		Date: "2026-12-01",
	}}); err != nil {
		t.Fatal(err)
	}

	// 2. Per-repo `deja repo off` (repo-off.txt) prevents <repo>/.deja/live_rules.jsonl writes and reads.
	t.Setenv("DEJA_REPO", "")
	t.Chdir(repo)
	if out, err := captureRun(t, "repo", "off"); err != nil {
		t.Fatalf("deja repo off failed: %v\n%s", err, out)
	}
	payload, err := json.Marshal(map[string]string{
		"prompt":     "Never bypass token checks in internal/auth/token.go.",
		"session_id": "repo-toggle-off",
		"cwd":        repo,
	})
	if err != nil {
		t.Fatal(err)
	}
	if runErr := runHookPromptWithStdin(t, payload); runErr != nil {
		t.Fatalf("hook-prompt under repo off failed: %v", runErr)
	}
	if entries := readLiveRulesFile(repoLivePath); len(entries) != 0 {
		t.Fatalf("deja repo off wrote %s: %+v", repoLivePath, entries)
	}
	syncAntigravitySessionRules(idxDir, repo, "agy-repo-off", []transcriptStep{
		{Type: "USER_INPUT", Content: "<USER_REQUEST>\nNever touch pkg/db/migrate.go directly.\n</USER_REQUEST>"},
	})
	if entries := readLiveRulesFile(repoLivePath); len(entries) != 0 {
		t.Fatalf("syncAntigravitySessionRules wrote %s with repo off: %+v", repoLivePath, entries)
	}

	// 3. Re-enabling via `deja repo on` allows <repo>/.deja/live_rules.jsonl writes and reads again.
	if out, err := captureRun(t, "repo", "on"); err != nil {
		t.Fatalf("deja repo on failed: %v\n%s", err, out)
	}
	syncLiveSessionRules(idxDir, repo, promptHookInput{
		SessionID: "repo-toggle-on",
		Harness:   "claude",
	}, rulePrompt)
	if entries := readLiveRulesFile(repoLivePath); len(entries) != 1 || entries[0].From != "repo-toggle-on" {
		t.Fatalf("expected repo live_rules.jsonl after repo on, got %+v", entries)
	}
	if line, _ := sessionStandingRuleLine(idxDir, repo, "other-session", "edit internal/auth/service.go", nil); !strings.Contains(line, "Always run go test") {
		t.Fatalf("expected repo live_rules.jsonl read after repo on, got %q", line)
	}
	// Turning repo off again also gates reads of the existing <repo>/.deja/live_rules.jsonl.
	if out, err := captureRun(t, "repo", "off"); err != nil {
		t.Fatalf("deja repo off (read gate) failed: %v\n%s", err, out)
	}
	if line, _ := sessionStandingRuleLine(idxDir, repo, "other-session", "edit internal/auth/service.go", nil); line != "" {
		t.Fatalf("expected repo off to gate <repo>/.deja/live_rules.jsonl reads, got %q", line)
	}
}

func TestLiveRulesDisabledViaEnvAndUserConfig(t *testing.T) {
	tmp := hermeticEnv(t)
	idxDir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)
	t.Setenv("DEJA_REPO", "on")
	t.Setenv("DEJA_REPO", "")

	repo := filepath.Join(tmp, "work", "live-off-check")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(tmp, "config.toml")
	t.Setenv("DEJA_CONFIG_FILE", cfgPath)

	rulePrompt := "Never skip schema validation in pkg/api/handler.go."
	repoLivePath := filepath.Join(repo, ".deja", "live_rules.jsonl")
	idxLivePath := filepath.Join(idxDir, "live_rules.jsonl")

	// 1. Explicit DEJA_LIVE_RULES=off/0/false disables both repo and index-dir writes.
	for _, val := range []string{"off", "0", "false", "no"} {
		t.Setenv("DEJA_LIVE_RULES", val)
		syncLiveSessionRules(idxDir, repo, promptHookInput{
			SessionID: "env-" + val,
			Harness:   "claude",
		}, rulePrompt)
		maybePinLiveUserRule(idxDir, repo, "env-"+val, rulePrompt)
		syncAntigravitySessionRules(idxDir, repo, "agy-"+val, []transcriptStep{
			{Type: "USER_INPUT", Content: "<USER_REQUEST>\n" + rulePrompt + "\n</USER_REQUEST>"},
		})
		if _, err := os.Stat(repoLivePath); !os.IsNotExist(err) {
			t.Fatalf("DEJA_LIVE_RULES=%s wrote %s", val, repoLivePath)
		}
		if _, err := os.Stat(idxLivePath); !os.IsNotExist(err) {
			t.Fatalf("DEJA_LIVE_RULES=%s wrote %s", val, idxLivePath)
		}
	}

	// 2. [hooks] live_rules = false in config.toml disables writes on `hook-prompt`.
	t.Setenv("DEJA_LIVE_RULES", "")
	_ = os.Unsetenv("DEJA_LIVE_RULES")
	if err := os.WriteFile(cfgPath, []byte("[hooks]\nlive_rules = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(map[string]string{
		"prompt":     rulePrompt,
		"session_id": "cfg-off",
		"cwd":        repo,
	})
	if err != nil {
		t.Fatal(err)
	}
	if runErr := runHookPromptWithStdin(t, payload); runErr != nil {
		t.Fatalf("hook-prompt with [hooks] live_rules = false failed: %v", runErr)
	}
	if _, statErr := os.Stat(filepath.Join(repo, ".deja")); !os.IsNotExist(statErr) {
		t.Fatalf("[hooks] live_rules = false created %s (err=%v)", filepath.Join(repo, ".deja"), statErr)
	}
	if _, statErr := os.Stat(idxLivePath); !os.IsNotExist(statErr) {
		t.Fatalf("[hooks] live_rules = false wrote %s (err=%v)", idxLivePath, statErr)
	}

	// 3. Explicit DEJA_LIVE_RULES=1 overrides [hooks] live_rules = false, and disabling
	// afterwards also suppresses reading any pre-existing live_rules.jsonl.
	t.Setenv("DEJA_REPO", "on")
	t.Setenv("DEJA_LIVE_RULES", "1")
	if runErr := runHookPromptWithStdin(t, payload); runErr != nil {
		t.Fatalf("hook-prompt with DEJA_LIVE_RULES=1 override failed: %v", runErr)
	}
	if entries := readLiveRulesFile(repoLivePath); len(entries) != 1 {
		t.Fatalf("expected DEJA_LIVE_RULES=1 override to write repo live_rules.jsonl, got %+v", entries)
	}
	t.Setenv("DEJA_LIVE_RULES", "off")
	if line, _ := sessionStandingRuleLine(idxDir, repo, "cfg-off", "edit pkg/api/handler.go", nil); line != "" {
		t.Fatalf("DEJA_LIVE_RULES=off still surfaced pre-existing rule: %q", line)
	}
	setActiveDejaDir(idxDir)
	t.Cleanup(func() { setActiveDejaDir("") })
	entries, _, readErr := readRepoMemoryAndNotes(repo)
	if readErr != nil {
		t.Fatalf("readRepoMemoryAndNotes failed: %v", readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("readRepoMemoryAndNotes surfaced live rules with DEJA_LIVE_RULES=off: %+v", entries)
	}
}

func TestLiveRulesSkipCodexAndCoordSubagents(t *testing.T) {
	tmp := hermeticEnv(t)
	idxDir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)
	t.Setenv("DEJA_REPO", "on")
	t.Setenv("DEJA_REPO", "")
	t.Setenv("DEJA_LIVE_RULES", "")

	repo := filepath.Join(tmp, "work", "subagent-guard")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "pkg", "store"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "pkg", "store", "db.go"), []byte("package store\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Pre-create .deja/memory.jsonl so we also verify subagents don't trigger autoRecordPromptCorrection.
	if _, err := sources.AddRepoEntries(repo, []sources.RepoEntry{{
		ID:   "seed-entry",
		Kind: "decision",
		Text: "Keep WAL sync enabled in pkg/store/db.go",
		Date: "2026-11-01",
	}}); err != nil {
		t.Fatal(err)
	}

	// 1. Codex subagent rollout (session_meta.source.subagent.thread_spawn.parent_thread_id),
	// with no parent_session_id in hook payload and no /subagents/ segment in path.
	codexRoot := filepath.Join(tmp, "codex")
	t.Setenv("CODEX_HOME", codexRoot)
	t.Setenv("DEJA_CODEX_ROOT", codexRoot)
	codexDayDir := filepath.Join(codexRoot, "sessions", "2026", "11", "30")
	if err := os.MkdirAll(codexDayDir, 0o755); err != nil {
		t.Fatal(err)
	}
	codexSubID := "019d6234-sub0-4000-8000-000000000001"
	codexParentID := "019d6234-main-4000-8000-000000000000"
	codexSubPath := filepath.Join(codexDayDir, "rollout-2026-11-30T10-00-00-"+codexSubID+".jsonl")
	codexSubBody := fmt.Sprintf(
		`{"timestamp":"2026-11-30T10:00:00Z","type":"session_meta","payload":{"id":%q,"cwd":%q,"timestamp":"2026-11-30T10:00:00Z","source":{"subagent":{"thread_spawn":{"parent_thread_id":%q,"depth":1}}}}}`,
		codexSubID, repo, codexParentID,
	) + "\n" + `{"timestamp":"2026-11-30T10:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Never touch pkg/store/db.go while auditing"}]}}` + "\n"
	if err := os.WriteFile(codexSubPath, []byte(codexSubBody), 0o600); err != nil {
		t.Fatal(err)
	}

	payloadSub, err := json.Marshal(map[string]string{
		"prompt":          "Never touch pkg/store/db.go while auditing",
		"session_id":      codexSubID,
		"transcript_path": codexSubPath,
		"cwd":             repo,
	})
	if err != nil {
		t.Fatal(err)
	}
	if runErr := runHookPromptWithStdin(t, payloadSub); runErr != nil {
		t.Fatalf("hook-prompt for Codex subagent failed: %v", runErr)
	}

	// 2. Spawned reader session ID and coord-tracked child session without transcript_path.
	coordSt := loadCoordState(idxDir)
	childCoord := ensureCoordSession(&coordSt, "coord-child-1", time.Now().UTC().Unix())
	childCoord.ParentID = codexParentID
	childCoord.Harness = "claude"
	saveCoordState(idxDir, coordSt)
	for _, sid := range []string{hookengine.SpawnReaderPrefix + "main:1", "coord-child-1"} {
		syncLiveSessionRules(idxDir, repo, promptHookInput{
			SessionID: sid,
			Harness:   "claude",
		}, "Never modify pkg/store/db.go in this child run")
	}

	repoLivePath := filepath.Join(repo, ".deja", "live_rules.jsonl")
	if entries := readLiveRulesFile(repoLivePath); len(entries) != 0 {
		t.Fatalf("subagent/spawned runs wrote repo live_rules.jsonl: %+v", entries)
	}
	if entries := readLiveRulesFile(filepath.Join(idxDir, "live_rules.jsonl")); len(entries) != 0 {
		t.Fatalf("subagent/spawned runs wrote index live_rules.jsonl: %+v", entries)
	}
	memEntries, _, memErr := sources.ReadRepoMemory(sources.RepoMemoryPath(repo))
	if memErr != nil {
		t.Fatalf("ReadRepoMemory failed: %v", memErr)
	}
	if len(memEntries) != 1 || memEntries[0].ID != "seed-entry" {
		t.Fatalf("subagent prompt mutated .deja/memory.jsonl: %+v", memEntries)
	}

	// 3. A user-forked Codex session (forked_from_id, Kind=="fork") is NOT a subagent
	// and still pins an explicit standing rule.
	codexForkID := "019d6234-fork-4000-8000-000000000002"
	codexForkPath := filepath.Join(codexDayDir, "rollout-2026-11-30T10-05-00-"+codexForkID+".jsonl")
	codexForkBody := fmt.Sprintf(
		`{"timestamp":"2026-11-30T10:05:00Z","type":"session_meta","payload":{"id":%q,"forked_from_id":%q,"cwd":%q,"timestamp":"2026-11-30T10:05:00Z"}}`,
		codexForkID, codexParentID, repo,
	) + "\n" +
		`{"timestamp":"2026-11-30T10:05:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Never bypass fsync in pkg/store/db.go"}]}}` + "\n"
	if err := os.WriteFile(codexForkPath, []byte(codexForkBody), 0o600); err != nil {
		t.Fatal(err)
	}
	syncLiveSessionRules(idxDir, repo, promptHookInput{
		SessionID:      codexForkID,
		TranscriptPath: codexForkPath,
	}, "Never bypass fsync in pkg/store/db.go")
	if entries := readLiveRulesFile(repoLivePath); len(entries) != 1 || entries[0].From != codexForkID {
		t.Fatalf("expected user-forked Codex session to pin live rule, got %+v", entries)
	}
}

func TestSessionStandingRuleRequiresTopicOverlapAndRejectsBareRefusals(t *testing.T) {
	tmp := hermeticEnv(t)
	idxDir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)
	t.Setenv("DEJA_REPO", "")
	t.Setenv("DEJA_LIVE_RULES", "")

	repo := filepath.Join(tmp, "work", "srule-topic")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	livePath := filepath.Join(idxDir, "live_rules.jsonl")
	today := time.Now().UTC().Format("2006-01-02")

	appendLiveRule(livePath, sources.RepoEntry{
		ID:   "rule-compact",
		Kind: "rule",
		Text: "Do not suggest /compact: компакт я делать не буду, он итак автоматический на 262к",
		Date: today,
		From: "sess-1",
	}, []string{"/compact", "compact"})
	pinExtractedLiveRule(idxDir, repo, "sess-1", "Do not suggest docker compose down -v: удалит локальную базу")
	appendLiveRule(livePath, sources.RepoEntry{
		ID:    "rule-malformed-bare",
		Kind:  "rule",
		Text:  "Do not suggest cmd/deja/star_tip.go: 2. нет",
		Files: []string{"cmd/deja/star_tip.go"},
		Date:  today,
		From:  "sess-1",
	}, []string{"cmd/deja/star_tip.go"})

	for _, unrelated := range []string{
		"какой дальше план?",
		"check why unit tests are flaky",
		"scroll down to the bottom",
	} {
		if line, _ := sessionStandingRuleLine(idxDir, repo, "sess-1", unrelated, nil); line != "" {
			t.Fatalf("sessionStandingRuleLine(%q) = %q, want empty on unrelated prompt", unrelated, line)
		}
	}

	for _, compactPrompt := range []string{
		"как идет экономия лимитов?",
		"how is token quota and context budget going?",
		"现在的额度节省和上下文优化效果怎么样？",
		"トークン節約とコンテキスト圧縮の効果はどうですか？",
	} {
		line, _ := sessionStandingRuleLine(idxDir, repo, "sess-1", compactPrompt, nil)
		if !strings.Contains(line, "Do not suggest /compact") {
			t.Fatalf("sessionStandingRuleLine(%q) = %q, want /compact rule", compactPrompt, line)
		}
	}

	for _, dockerPrompt := range []string{
		"reset docker compose database",
		"перезапусти docker compose",
		"это удалит локальную базу",
	} {
		line, _ := sessionStandingRuleLine(idxDir, repo, "sess-1", dockerPrompt, nil)
		if !strings.Contains(line, "Do not suggest docker compose down -v") {
			t.Fatalf("sessionStandingRuleLine(%q) = %q, want docker compose rule", dockerPrompt, line)
		}
	}

	if !isMalformedStandingRuleText("Do not suggest cmd/deja/star_tip.go: 2. нет") {
		t.Fatal("expected bare numbered refusal rule to be treated as malformed")
	}
	if !isMalformedStandingRuleText("Do not suggest docker compose down -v: 2. нет, давай потом") {
		t.Fatal("expected bare deferral refusal rule to be treated as malformed")
	}
	if isMalformedStandingRuleText("Do not suggest docker compose down -v: 2. нет, удалит базу") {
		t.Fatal("expected substantive refusal rule not to be treated as malformed")
	}
	if line, _ := sessionStandingRuleLine(idxDir, repo, "sess-1", "check cmd/deja/star_tip.go", nil); line != "" {
		t.Fatalf("malformed bare refusal rule still injected for star_tip.go: %q", line)
	}

	// Topic overlap branches: exact target substring, stripped slash/flag prefix, CJK run, 5-rune stem prefix, and misses.
	overlapCases := []struct {
		rule    string
		symbols []string
		asked   string
		want    bool
	}{
		{"Do not suggest --dry-run: skips apply", nil, "use --dry-run before deploy", true},
		{"Do not suggest /review: burns tokens", nil, "run review on the diff", true},
		{"Do not suggest pkg/store/db.go: 破坏本地缓存", nil, "为什么会破坏本地缓存呢", true},
		{"Do not suggest pkg/migrate.go: alters schema", []string{"migration"}, "check migrating order", true},
		{"Do not suggest /plan: skip", nil, "123 456", false},
	}
	for _, tc := range overlapCases {
		if got := standingRuleTopicOverlap(tc.rule, tc.symbols, tc.asked); got != tc.want {
			t.Errorf("standingRuleTopicOverlap(%q, %v, %q) = %v, want %v", tc.rule, tc.symbols, tc.asked, got, tc.want)
		}
	}

	// Target extraction branches: single symbol with bare stripping, non-technical word, multi-word CLI/path/flag/symbol.
	var paths, syms []string
	collect := func(target string) (string, string) {
		paths, syms = nil, nil
		extractDoNotSuggestTarget(target, func(p string) { paths = append(paths, p) }, func(s string) { syms = append(syms, s) })
		return strings.Join(paths, ","), strings.Join(syms, ",")
	}
	if _, gotSyms := collect("--dry-run"); gotSyms != "--dry-run" {
		t.Errorf("extractDoNotSuggestTarget(--dry-run) syms = %q, want --dry-run", gotSyms)
	}
	if _, gotSyms := collect("--dry_run"); gotSyms != "--dry_run,dry_run" {
		t.Errorf("extractDoNotSuggestTarget(--dry_run) syms = %q, want --dry_run,dry_run", gotSyms)
	}
	if gotPaths, gotSyms := collect("later"); gotPaths != "" || gotSyms != "" {
		t.Errorf("extractDoNotSuggestTarget(later) = (%q, %q), want empty", gotPaths, gotSyms)
	}
	gotPaths, gotSyms := collect("git , scripts/migrate.go --dry-run parseConfig")
	if gotPaths != "scripts/migrate.go" {
		t.Errorf("extractDoNotSuggestTarget(multi) paths = %q, want scripts/migrate.go", gotPaths)
	}
	if gotSyms != "git,--dry-run,parseConfig" {
		t.Errorf("extractDoNotSuggestTarget(multi) syms = %q, want git,--dry-run,parseConfig", gotSyms)
	}

	// turnPairContextTerms pulls Do not suggest target terms plus backticked symbols from the pair.
	terms := turnPairContextTerms([]model.Message{
		{Role: "assistant", Text: "Should I run `git rebase --onto` on `releaseBranch`?"},
		{Role: "user", Text: "No, it rewrites shared commits"},
	}, "Do not suggest git rebase --onto: it rewrites shared commits")
	joinedTerms := strings.Join(terms, ",")
	for _, want := range []string{"git", "rebase", "--onto", "releaseBranch"} {
		if !strings.Contains(joinedTerms, want) {
			t.Errorf("turnPairContextTerms missing %q in %v", want, terms)
		}
	}
}

func TestOrientHygieneCompactionRadarAndCleanTreeMemoryBudget(t *testing.T) {
	tmp := hermeticEnv(t)
	dir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", dir)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")

	proj := filepath.Join(tmp, "work", "app")
	if err := os.MkdirAll(filepath.Join(proj, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(proj, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "pkg", "target.go"), []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. orientProjectFixes rejects ephemeral git state traps and stateful VCS mutations.
	now := time.Now().UTC()
	pairs := []index.FixPair{
		{
			Sig:     1,
			Failed:  "$ git merge feature",
			Error:   "fatal: You have not concluded your merge (MERGE_HEAD exists)",
			Command: `$ git commit -m "local test merge" && git merge --no-commit --no-ff feature`,
			Project: "app",
			When:    now,
		},
		{
			Sig:     2,
			Failed:  "$ git status",
			Error:   "fatal: Unable to create '/work/app/.git/index.lock': File exists.",
			Command: "$ rm -f .git/index.lock",
			Project: "app",
			When:    now.Add(-time.Minute),
		},
		{
			Sig:     3,
			Failed:  "$ git pull",
			Error:   "error: Your local changes to the following files would be overwritten by merge:",
			Command: `$ git commit -am "wip"`,
			Project: "app",
			When:    now.Add(-2 * time.Minute),
		},
		{
			Sig:     4,
			Failed:  "$ go test ./internal/checkout/...",
			Error:   "dial tcp 127.0.0.1:5432: connect: connection refused",
			Command: "$ docker compose up -d postgres",
			Project: "app",
			When:    now.Add(-3 * time.Minute),
		},
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(pairs); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fixes.gob"), buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	gotFixes := orientProjectFixes(dir, []string{"app"}, proj, "")
	if len(gotFixes) != 1 || !strings.Contains(gotFixes[0], "docker compose up -d postgres") {
		t.Fatalf("orientProjectFixes = %v, want only docker compose remedy", gotFixes)
	}

	// 2. compactionRecovery preserves recall radar on post-compaction resume within budget.
	writeClaudeFixture(t, filepath.Join(claudeRoot, "app", "prior-exp.jsonl"), "prior-exp", []string{
		fmt.Sprintf(`{"type":"user","sessionId":"prior-exp","cwd":%q,"timestamp":"2026-03-01T10:00:00Z","message":{"role":"user","content":"wire retry queue worker in pkg/target.go"}}`, proj),
		fmt.Sprintf(`{"type":"assistant","sessionId":"prior-exp","cwd":%q,"timestamp":"2026-03-01T10:01:00Z","message":{"role":"assistant","content":"Replaced bullmq with pg_outbox because failover dropped delayed jobs."}}`, proj),
	})
	if err := index.Ensure(dir, "", true, os.Stderr); err != nil {
		t.Fatal(err)
	}
	_, err := index.PutCompaction(dir, index.CompactionState{
		SessionID:    "compact-live",
		Harness:      "claude",
		Workspace:    compactionWorkspace(proj),
		Project:      "app",
		SourceDigest: "digest-1",
		CapturedAt:   now,
		Data: model.CompactionContext{
			Objective: model.ContextFact{Text: "Fix worker retry handling"},
			Conclusions: []model.ContextFact{
				{Text: "Need idempotent dispatch in pkg/target.go"},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, packet := compactionRecovery(dir, "compact-live", proj)
	if !strings.Contains(packet, "recall radar:") || !strings.Contains(strings.ToLower(packet), "bullmq") {
		t.Fatalf("compactionRecovery missing recall radar / bullmq:\n%s", packet)
	}
	if len(packet) > compactionRecoveryBytes || strings.Count(packet, "</deja-recall>") != 1 {
		t.Fatalf("compactionRecovery broke budget/frame (len=%d):\n%s", len(packet), packet)
	}

	// 3. repoMemoryBlock tightens untargeted clean-tree injection while preserving targeted rows.
	var entries []sources.RepoEntry
	for i := 1; i <= 8; i++ {
		targetNote := fmt.Sprintf("Architectural note number %d explaining general repository workflow conventions and style guidelines across packages for reviewers.", i)
		if i == 8 {
			targetNote = "Rule 8 applies to pkg/target.go and verifies targeted ranking still keeps matched file rules."
		}
		entries = append(entries, sources.RepoEntry{
			ID:       fmt.Sprintf("e00000000%d", i),
			Kind:     "rejected",
			Text:     targetNote,
			From:     "deja 2026-03-01",
			Sessions: i,
		})
	}
	if _, err := sources.AddRepoEntries(proj, entries); err != nil {
		t.Fatal(err)
	}
	cleanBlock := repoMemoryBlock(proj, policy.Load())
	if gotRows := strings.Count(cleanBlock, "  · ["); gotRows > 3 {
		t.Fatalf("clean-tree repoMemoryBlock emitted %d rows, want <= 3:\n%s", gotRows, cleanBlock)
	}
	if gotRunes := utf8.RuneCountInString(cleanBlock); gotRunes > 680 {
		t.Fatalf("clean-tree repoMemoryBlock runes = %d, want <= 680:\n%s", gotRunes, cleanBlock)
	}
	targetedBlock := repoMemoryBlock(proj, policy.Load(), "pkg/target.go")
	if !strings.Contains(targetedBlock, "pkg/target.go") {
		t.Fatalf("targeted repoMemoryBlock dropped matched pkg/target.go entry:\n%s", targetedBlock)
	}
}

func TestConversationalMetaPromptSilenceAndSingleSessionFileGuard(t *testing.T) {
	tmp := hermeticEnv(t)
	dir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", dir)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")

	proj := filepath.Join(tmp, "work", "svc")
	if err := os.MkdirAll(filepath.Join(proj, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	workerFiles := []string{"dispatch.go", "queue.go", "retry.go", "metrics.go", "config.go", "types.go", "errors.go"}
	if err := os.MkdirAll(filepath.Join(proj, "internal", "worker"), 0o755); err != nil {
		t.Fatal(err)
	}
	sessionALines := make([]string, 0, 3+len(workerFiles))
	sessionALines = append(sessionALines,
		fmt.Sprintf(`{"type":"user","sessionId":"meta-noise-a","cwd":%q,"timestamp":"2026-03-10T10:00:00Z","message":{"role":"user","content":"проверим тесты и сделаем инструмент умнее на следующем этапе"}}`, proj),
		fmt.Sprintf(`{"type":"user","sessionId":"meta-noise-a","cwd":%q,"timestamp":"2026-03-10T10:01:00Z","message":{"role":"user","content":"let's continue testing the next phase of the module and run the unit tests"}}`, proj),
		fmt.Sprintf(`{"type":"user","sessionId":"meta-noise-a","cwd":%q,"timestamp":"2026-03-10T10:02:00Z","message":{"role":"user","content":"请继续推进下一阶段的优化并运行测试 / 次のステップに進んでテストを確認しましょう / 다음 단계로 계속 진행해서 테스트를 확인해 주세요"}}`, proj),
	)
	for i, name := range workerFiles {
		p := filepath.Join(proj, "internal", "worker", name)
		content := fmt.Sprintf("package worker\n\nfunc Step%d() {}\n", i)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		sessionALines = append(sessionALines,
			fmt.Sprintf(`{"type":"assistant","sessionId":"meta-noise-a","cwd":%q,"timestamp":"2026-03-10T10:03:%02dZ","message":{"role":"assistant","content":[{"type":"tool_use","id":"w%d","name":"Edit","input":{"file_path":%q,"old_string":"func Step%d() {}","new_string":"func Step%d() { return }"}}]}}`, proj, i+1, i, p, i, i),
		)
	}
	writeClaudeFixture(t, filepath.Join(claudeRoot, "svc", "meta-noise-a.jsonl"), "meta-noise-a", sessionALines)

	if err := os.MkdirAll(filepath.Join(proj, "internal", "auth"), 0o755); err != nil {
		t.Fatal(err)
	}
	hmacFile := filepath.Join(proj, "internal", "auth", "hmac.go")
	if err := os.WriteFile(hmacFile, []byte("package auth\n\nfunc VerifyWebhookHMAC(sig string) bool { return sig != \"\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeClaudeFixture(t, filepath.Join(claudeRoot, "svc", "auth-fix-b.jsonl"), "auth-fix-b", []string{
		fmt.Sprintf(`{"type":"user","sessionId":"auth-fix-b","cwd":%q,"timestamp":"2026-03-11T10:00:00Z","message":{"role":"user","content":"fix webhook hmac replay check in internal/auth/hmac.go"}}`, proj),
		fmt.Sprintf(`{"type":"assistant","sessionId":"auth-fix-b","cwd":%q,"timestamp":"2026-03-11T10:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"h1","name":"Edit","input":{"file_path":%q,"old_string":"return sig != \"\"","new_string":"return VerifyWebhookHMACStrict(sig)"}}]}}`, proj, hmacFile),
		fmt.Sprintf(`{"type":"assistant","sessionId":"auth-fix-b","cwd":%q,"timestamp":"2026-03-11T10:02:00Z","message":{"role":"assistant","content":"Fixed webhook hmac replay check."}}`, proj),
	})
	if err := index.Ensure(dir, "", true, os.Stderr); err != nil {
		t.Fatal(err)
	}

	metaPrompts := []string{
		"let's continue working on the next phase and run the unit tests",
		"понимаешь мы же начали изучать вопрос как сделать умнее и лучше наш инструмент, давай активно развивать эту тему дальше",
		"请继续推进下一阶段的优化并运行测试",
		"次のステップに進んでテストを確認しましょう",
		"다음 단계로 계속 진행해서 테스트를 확인해 주세요",
	}
	for i, mp := range metaPrompts {
		if loc, _ := promptTaskTargetsLine(dir, proj, mp, nil, nil); loc != "" {
			t.Fatalf("meta[%d] promptTaskTargetsLine(%q) = %q, want empty", i, mp, loc)
		}
		payload, err := json.Marshal(map[string]string{
			"prompt":     mp,
			"session_id": fmt.Sprintf("live-meta-%d", i),
			"cwd":        proj,
		})
		if err != nil {
			t.Fatal(err)
		}
		var out strings.Builder
		if err := runHookPromptMode(dir, strings.NewReader(string(payload)), &out, true); err != nil {
			t.Fatal(err)
		}
		if got := strings.TrimSpace(out.String()); got != "" {
			t.Fatalf("meta[%d] hook-prompt(%q) leaked recall:\n%s", i, mp, got)
		}
	}

	posPayload, err := json.Marshal(map[string]string{
		"prompt":     "fix webhook hmac replay check",
		"session_id": "live-auth-pos",
		"cwd":        proj,
	})
	if err != nil {
		t.Fatal(err)
	}
	var posOut strings.Builder
	if err := runHookPromptMode(dir, strings.NewReader(string(posPayload)), &posOut, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(posOut.String(), "hmac.go") {
		t.Fatalf("positive webhook hmac recall missed hmac.go:\n%s", posOut.String())
	}
}

func TestReadOnlyShellCommandCompoundAndDejaGuard(t *testing.T) {
	tmp := hermeticEnv(t)
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".deja"), 0o755); err != nil {
		t.Fatal(err)
	}
	entry := `{"kind":"rejected","text":"Never edit .deja/memory.jsonl by hand.","files":[".deja/memory.jsonl"],"date":"2026-11-01"}` + "\n"
	if err := os.WriteFile(filepath.Join(repo, ".deja", "memory.jsonl"), []byte(entry), 0o644); err != nil {
		t.Fatal(err)
	}
	pol := policy.Load()

	readOnlyCmds := []string{
		"DEJA_NO_AUTO_INDEX=1 ls -la .deja/memory.jsonl; ps -ef",
		"if ps -p 123 >/dev/null 2>&1; then wc -l .deja/memory.jsonl; fi",
		"stat .deja/memory.jsonl && head -n 5 .deja/memory.jsonl",
		"(ls -la .deja/memory.jsonl && stat .deja/memory.jsonl)",
		"rg '$(keep)' .deja/memory.jsonl",
	}
	for _, cmd := range readOnlyCmds {
		if !isReadOnlyShellCommand(cmd) {
			t.Errorf("isReadOnlyShellCommand(%q) = false, want true", cmd)
		}
		if got := repoMemoryDecisionForCommand(repo, cmd, pol); got != "" {
			t.Errorf("repoMemoryDecisionForCommand(%q) = %q, want empty suppression", cmd, got)
		}
	}

	mutatingCmds := []struct {
		cmd       string
		wantGuard bool
	}{
		{"if true; then rm .deja/memory.jsonl; fi", true},
		{"cp a .deja/memory.jsonl", true},
		{"echo '{}' >> .deja/memory.jsonl", true},
		{"ls $(rm .deja/memory.jsonl)", true},
		{"find .deja -name 'memory.jsonl' -delete", false},
	}
	for _, tc := range mutatingCmds {
		if isReadOnlyShellCommand(tc.cmd) {
			t.Errorf("isReadOnlyShellCommand(%q) = true, want false", tc.cmd)
		}
		got := repoMemoryDecisionForCommand(repo, tc.cmd, pol)
		if tc.wantGuard && !strings.Contains(got, "Never edit .deja/memory.jsonl") {
			t.Errorf("repoMemoryDecisionForCommand(%q) = %q, want .deja guard", tc.cmd, got)
		}
	}
}

func TestCLIReadCommandsDoNotBlockOnHeldIndexLock(t *testing.T) {
	tmp := hermeticEnv(t)
	proj := filepath.Join(tmp, "work", "app")
	if err := os.MkdirAll(filepath.Join(proj, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(proj)

	claudeStore := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-work-app")
	if err := os.MkdirAll(claudeStore, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	lines := strings.Join([]string{
		`{"type":"user","sessionId":"cli-lock-1","cwd":` + fmt.Sprintf("%q", proj) + `,"timestamp":"` + now.Add(-10*time.Minute).Format(time.RFC3339) + `","message":{"role":"user","content":"run tests and fix foo"}}`,
		`{"type":"assistant","sessionId":"cli-lock-1","cwd":` + fmt.Sprintf("%q", proj) + `,"timestamp":"` + now.Add(-9*time.Minute).Format(time.RFC3339) + `","message":{"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"Bash","input":{"command":"go test ./..."}}]}}`,
		`{"type":"user","sessionId":"cli-lock-1","cwd":` + fmt.Sprintf("%q", proj) + `,"timestamp":"` + now.Add(-8*time.Minute).Format(time.RFC3339) + `","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","content":"FAIL: undefined: foo\nFAIL\texample.com/app\t0.10s"}]}}`,
		`{"type":"assistant","sessionId":"cli-lock-1","cwd":` + fmt.Sprintf("%q", proj) + `,"timestamp":"` + now.Add(-7*time.Minute).Format(time.RFC3339) + `","message":{"role":"assistant","content":[{"type":"tool_use","id":"c2","name":"Bash","input":{"command":"go test ./pkg/foo"}}]}}`,
		`{"type":"user","sessionId":"cli-lock-1","cwd":` + fmt.Sprintf("%q", proj) + `,"timestamp":"` + now.Add(-6*time.Minute).Format(time.RFC3339) + `","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c2","content":"ok  \texample.com/app/pkg/foo\t0.02s\nPASS"}]}}`,
		`{"type":"assistant","sessionId":"cli-lock-1","cwd":` + fmt.Sprintf("%q", proj) + `,"timestamp":"` + now.Add(-5*time.Minute).Format(time.RFC3339) + `","message":{"role":"assistant","content":"Decided to keep table-driven tests after fixing foo."}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(claudeStore, "cli-lock-1.jsonl"), []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := os.Getenv("DEJA_INDEX_DIR")
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}

	// Add a newer session so any blocking index.Ensure call tries to take the
	// index lock rather than short-circuiting on CheckUpToDate.
	newer := `{"type":"user","sessionId":"cli-lock-2","cwd":` + fmt.Sprintf("%q", proj) + `,"timestamp":"` + now.Add(-time.Minute).Format(time.RFC3339) + `","message":{"role":"user","content":"pending session"}}` + "\n"
	if err := os.WriteFile(filepath.Join(claudeStore, "cli-lock-2.jsonl"), []byte(newer), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		run  func(*bytes.Buffer) error
		want string
	}{
		{"how", func(buf *bytes.Buffer) error { return runHow(dir, []string{"test"}, buf) }, "go test"},
		{"fix", func(buf *bytes.Buffer) error { return runFix(dir, []string{"undefined: foo"}, buf) }, "go test ./pkg/foo"},
		{"tests", func(buf *bytes.Buffer) error { return runTests(dir, nil, buf) }, "run"},
		{"recap", func(buf *bytes.Buffer) error { return runRecap(dir, nil, buf) }, "table-driven"},
		{"wip", func(buf *bytes.Buffer) error { return runWIP(dir, nil, buf) }, "go test"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			unlock := holdIndexLock(t, dir)
			var once sync.Once
			release := func() { once.Do(unlock) }
			stop := make(chan struct{})
			done := make(chan struct{})
			go func() {
				defer close(done)
				select {
				case <-time.After(600 * time.Millisecond):
					release()
				case <-stop:
				}
			}()
			t.Cleanup(func() {
				close(stop)
				release()
				<-done
			})

			var buf bytes.Buffer
			start := time.Now()
			err := tc.run(&buf)
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("%s returned error under held lock: %v", tc.name, err)
			}
			if elapsed >= 350*time.Millisecond {
				t.Fatalf("%s blocked on held index lock for %v (want <350ms); out=%q", tc.name, elapsed, buf.String())
			}
			if !strings.Contains(buf.String(), tc.want) {
				t.Fatalf("%s output = %q, want substring %q", tc.name, buf.String(), tc.want)
			}
		})
	}
}
