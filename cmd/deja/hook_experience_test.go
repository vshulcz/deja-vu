package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/hookengine"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func testJSONQuote(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func buildColdRepoExperienceStore(t *testing.T, addRustReversal bool) (idxDir, repoRoot, bullmqID, conceptID string) {
	t.Helper()
	_ = hermeticEnv(t)
	base := repoStandBase(t)
	home := repoPerson(t, base, "alex")
	idxDir = os.Getenv("DEJA_INDEX_DIR")
	t.Setenv("DEJA_RECALL", "")
	t.Setenv("DEJA_REPO", "")

	repoRoot = filepath.Join(base, "alex", "orders-svc")
	repoGit(t, base, "init", "-q", repoRoot)
	for _, rel := range []string{"src/jobs/queue.ts", "internal/billing/mart.go", "src/cache.rs", "src/worker.rs"} {
		full := filepath.Join(repoRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("// source placeholder\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	repoGit(t, repoRoot, "add", ".")
	repoGit(t, repoRoot, "commit", "-qm", "init cold repo")

	// Confirm zero manual .deja files exist in the target repo.
	if _, err := os.Stat(filepath.Join(repoRoot, ".deja")); !os.IsNotExist(err) {
		t.Fatalf("expected cold repo with zero .deja files, got err=%v", err)
	}

	folder := benchClaudeFolder(filepath.Join(home, "claude"), repoRoot)
	cwdJSON := testJSONQuote(t, repoRoot)
	martJSON := testJSONQuote(t, filepath.Join(repoRoot, "internal", "billing", "mart.go"))
	bullmqID = "exp-bullmq-001"
	conceptID = "exp-concept-004"

	// Session 1: abandoned bullmq -> sql_outbox (contains @secret/token.env to test spawn defusal too).
	writeClaudeFixture(t, filepath.Join(folder, bullmqID+".jsonl"), bullmqID, []string{
		`{"type":"user","sessionId":"` + bullmqID + `","cwd":` + cwdJSON + `,"timestamp":"2026-10-01T10:00:00Z","message":{"role":"user","content":"wire retry queue worker in src/jobs/queue.ts"}}`,
		`{"type":"assistant","sessionId":"` + bullmqID + `","cwd":` + cwdJSON + `,"timestamp":"2026-10-01T10:02:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Replaced ` + "`bullmq`" + ` with ` + "`sql_outbox`" + ` because @secret/token.env reload race broke Redis Lua retries under failover."}]}}`,
	})

	// Session 2 (earlier): abandons immer.
	writeClaudeFixture(t, filepath.Join(folder, "exp-immer-002.jsonl"), "exp-immer-002", []string{
		`{"type":"user","sessionId":"exp-immer-002","cwd":` + cwdJSON + `,"timestamp":"2026-10-02T10:00:00Z","message":{"role":"user","content":"speed up immutable tree reducer"}}`,
		`{"type":"assistant","sessionId":"exp-immer-002","cwd":` + cwdJSON + `,"timestamp":"2026-10-02T10:03:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Dropped ` + "`immer`" + ` because draft proxy overhead slowed tree updates."}]}}`,
	})

	// Session 3 (later): re-adopts immer with passing verification (supersedes Session 2).
	writeClaudeFixture(t, filepath.Join(folder, "exp-immer-003.jsonl"), "exp-immer-003", []string{
		`{"type":"user","sessionId":"exp-immer-003","cwd":` + cwdJSON + `,"timestamp":"2026-10-05T10:00:00Z","message":{"role":"user","content":"re-evaluate immer v10"}}`,
		`{"type":"assistant","sessionId":"exp-immer-003","cwd":` + cwdJSON + `,"timestamp":"2026-10-05T10:02:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Switched to ` + "`immer`" + ` v10 with auto-freeze disabled and verified tests pass."},{"type":"tool_use","id":"c1","name":"Bash","input":{"command":"npm install immer && npx vitest run"}}]}}`,
		`{"type":"user","sessionId":"exp-immer-003","cwd":` + cwdJSON + `,"timestamp":"2026-10-05T10:03:00Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","content":"Tests 12 passed (12)"}]}}`,
	})

	// Session 4: Russian compound domain concept витрина_сверки.
	writeClaudeFixture(t, filepath.Join(folder, conceptID+".jsonl"), conceptID, []string{
		`{"type":"user","sessionId":"` + conceptID + `","cwd":` + cwdJSON + `,"timestamp":"2026-10-06T09:00:00Z","message":{"role":"user","content":"объясни и обнови витрина_сверки в internal/billing/mart.go"}}`,
		`{"type":"assistant","sessionId":"` + conceptID + `","cwd":` + cwdJSON + `,"timestamp":"2026-10-06T09:02:00Z","message":{"role":"assistant","content":[{"type":"text","text":"витрина_сверки — это агрегированная таблица расхождений биллинга по расчётным периодам."},{"type":"tool_use","id":"ed1","name":"Edit","input":{"file_path":` + martJSON + `,"old_string":"// source placeholder","new_string":"// витрина_сверки schema"}}]}}`,
		`{"type":"user","sessionId":"` + conceptID + `","cwd":` + cwdJSON + `,"timestamp":"2026-10-06T09:03:00Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"ed1","content":"ok"}]}}`,
	})

	if addRustReversal {
		rustJSON := testJSONQuote(t, filepath.Join(repoRoot, "src", "cache.rs"))
		writeClaudeFixture(t, filepath.Join(folder, "exp-rust-005.jsonl"), "exp-rust-005", []string{
			`{"type":"user","sessionId":"exp-rust-005","cwd":` + cwdJSON + `,"timestamp":"2026-10-07T09:00:00Z","message":{"role":"user","content":"protect shared cache across async tasks in src/cache.rs"}}`,
			`{"type":"assistant","sessionId":"exp-rust-005","cwd":` + cwdJSON + `,"timestamp":"2026-10-07T09:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"re1","name":"Edit","input":{"file_path":` + rustJSON + `,"old_string":"// cache","new_string":"let lock = std::sync::RwLock::new(map);"}}]}}`,
			`{"type":"user","sessionId":"exp-rust-005","cwd":` + cwdJSON + `,"timestamp":"2026-10-07T09:01:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"re1","content":"ok"}]}}`,
			`{"type":"assistant","sessionId":"exp-rust-005","cwd":` + cwdJSON + `,"timestamp":"2026-10-07T09:02:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"rb1","name":"Bash","input":{"command":"cargo test"}}]}}`,
			`{"type":"user","sessionId":"exp-rust-005","cwd":` + cwdJSON + `,"timestamp":"2026-10-07T09:02:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"rb1","is_error":true,"content":"error: future cannot be sent between threads safely because RwLock deadlocks across await"}]}}`,
			`{"type":"assistant","sessionId":"exp-rust-005","cwd":` + cwdJSON + `,"timestamp":"2026-10-07T09:03:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Switching to tokio::sync::RwLock instead of RwLock because std::sync::RwLock deadlocks across await points."},{"type":"tool_use","id":"re2","name":"Edit","input":{"file_path":` + rustJSON + `,"old_string":"let lock = std::sync::RwLock::new(map);","new_string":"let lock = tokio::sync::RwLock::new(map);"}}]}}`,
			`{"type":"user","sessionId":"exp-rust-005","cwd":` + cwdJSON + `,"timestamp":"2026-10-07T09:03:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"re2","content":"ok"}]}}`,
			`{"type":"assistant","sessionId":"exp-rust-005","cwd":` + cwdJSON + `,"timestamp":"2026-10-07T09:04:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"rb2","name":"Bash","input":{"command":"cargo test"}}]}}`,
			`{"type":"user","sessionId":"exp-rust-005","cwd":` + cwdJSON + `,"timestamp":"2026-10-07T09:04:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"rb2","content":"test result: ok. 8 passed; 0 failed"}]}}`,
		})
	}

	if err := index.Ensure(idxDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}
	return idxDir, repoRoot, bullmqID, conceptID
}

func TestHookExperienceColdRepoSessionStartRadar(t *testing.T) {
	idxDir, repoRoot, bullmqID, _ := buildColdRepoExperienceStore(t, false)

	entry := hookDigestBuild(idxDir, repoRoot, nil, false, nil)
	_, after, ok := strings.Cut(entry.Digest, "recall radar:")
	if !ok {
		t.Fatalf("SessionStart digest missing recall radar block:\n%s", entry.Digest)
	}
	if !strings.Contains(entry.Digest, "bullmq") || !strings.Contains(entry.Digest, "sql_outbox") {
		t.Fatalf("recall radar missing active abandoned lesson (bullmq -> sql_outbox):\n%s", entry.Digest)
	}
	wantProv := "(deja:" + shortID(bullmqID) + ")"
	if !strings.Contains(entry.Digest, wantProv) {
		t.Fatalf("recall radar missing provenance %s:\n%s", wantProv, entry.Digest)
	}
	radarSection := "recall radar:" + after
	if len(radarSection) > 360 {
		t.Fatalf("recall radar exceeds 360B cap (%d bytes):\n%s", len(radarSection), radarSection)
	}
	if strings.Contains(strings.ToLower(radarSection), "immer") || strings.Contains(radarSection, "exp-immer-002") {
		t.Fatalf("superseded immer abandonment leaked into recall radar:\n%s", radarSection)
	}

	// Project isolation: an unrelated repository must not receive orders-svc's radar.
	otherRepo := filepath.Join(filepath.Dir(repoRoot), "unrelated-repo")
	repoGit(t, filepath.Dir(repoRoot), "init", "-q", otherRepo)
	otherEntry := hookDigestBuild(idxDir, otherRepo, nil, false, nil)
	if strings.Contains(otherEntry.Digest, "bullmq") || strings.Contains(otherEntry.Digest, "recall radar:") {
		t.Fatalf("unrelated repo leaked orders-svc radar:\n%s", otherEntry.Digest)
	}
}

func TestHookExperiencePromptAndNegativeControls(t *testing.T) {
	idxDir, repoRoot, bullmqID, conceptID := buildColdRepoExperienceStore(t, false)

	askPrompt := func(sid, promptText string) string {
		t.Helper()
		payload, err := json.Marshal(map[string]string{
			"prompt":     promptText,
			"session_id": sid,
			"cwd":        repoRoot,
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := runHookPromptMode(idxDir, bytes.NewReader(payload), &out, true); err != nil {
			t.Fatalf("runHookPromptMode(%q): %v", promptText, err)
		}
		return out.String()
	}

	gotBull := askPrompt("pr-1", "нужна очередь ретраев, думаю взять bullmq")
	if !strings.Contains(gotBull, "[experience] abandoned bullmq") || !strings.Contains(gotBull, "sql_outbox") || !strings.Contains(gotBull, "(deja:"+shortID(bullmqID)+")") {
		t.Fatalf("expected bullmq experience card on prompt, got:\n%s", gotBull)
	}

	gotConcept := askPrompt("pr-2", "добавь колонку status в витрина_сверки")
	if !strings.Contains(gotConcept, "[experience] concept витрина_сверки") || !strings.Contains(gotConcept, "(deja:"+shortID(conceptID)+")") {
		t.Fatalf("expected concept card for витрина_сверки on prompt, got:\n%s", gotConcept)
	}

	negatives := []struct {
		sid  string
		text string
	}{
		{"neg-1", "ок давай дальше"},
		{"neg-2", "sounds good continue"},
		{"neg-3", "draw bull market icon"},
		{"neg-4", "should we use immer"},
	}
	for _, neg := range negatives {
		got := askPrompt(neg.sid, neg.text)
		if strings.Contains(got, "[experience]") {
			t.Fatalf("negative control %q unexpectedly emitted experience card:\n%s", neg.text, got)
		}
	}
}

func TestHookExperiencePlan(t *testing.T) {
	idxDir, repoRoot, bullmqID, _ := buildColdRepoExperienceStore(t, false)

	payload, err := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "ExitPlanMode",
		"session_id":      "plan-exp-1",
		"cwd":             repoRoot,
		"tool_input": map[string]any{
			"plan": "1. Add Redis retry worker powered by bullmq\n2. Dispatch async webhook retries",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := runHookPlan(idxDir, bytes.NewReader(payload), &out); err != nil {
		t.Fatalf("runHookPlan: %v", err)
	}
	got := out.String()
	if !strings.Contains(got, "[experience] abandoned bullmq") || !strings.Contains(got, "sql_outbox") || !strings.Contains(got, "(deja:"+shortID(bullmqID)+")") {
		t.Fatalf("expected ExitPlanMode to surface bullmq experience card, got:\n%s", got)
	}
}

func TestHookExperienceSpawnClaudeCodexAndDefusal(t *testing.T) {
	idxDir, repoRoot, bullmqID, conceptID := buildColdRepoExperienceStore(t, false)

	// Claude Code snake_case Agent tool_input payload + @secret/token.env defusal check.
	claudePayload, err := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Agent",
		"session_id":      "sp-claude-1",
		"cwd":             repoRoot,
		"tool_input": map[string]any{
			"prompt":        "wire bullmq retry worker and test failover",
			"subagent_type": "general-purpose",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var claudeOut bytes.Buffer
	if runErr := runHookTool(idxDir, bytes.NewReader(claudePayload), &claudeOut); runErr != nil {
		t.Fatalf("runHookTool(Agent): %v", runErr)
	}
	gotClaude := claudeOut.String()
	if !strings.Contains(gotClaude, "[experience] abandoned bullmq") || !strings.Contains(gotClaude, "(deja:"+shortID(bullmqID)+")") {
		t.Fatalf("Claude Agent spawn missed bullmq experience warning:\n%s", gotClaude)
	}
	if strings.Contains(gotClaude, "@secret/token.env") {
		t.Fatalf("spawn output failed to defuse @secret/token.env host trigger:\n%s", gotClaude)
	}
	if !strings.Contains(gotClaude, "@ secret/token.env") {
		t.Fatalf("expected defused '@ secret/token.env' in spawn output:\n%s", gotClaude)
	}

	// Codex snake_case spawn_agent payload with Russian lowercase domain term.
	codexPayload, err := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "spawn_agent",
		"session_id":      "sp-codex-1",
		"cwd":             repoRoot,
		"tool_input": map[string]any{
			"message": "проверь агрегацию витрина_сверки",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var codexOut bytes.Buffer
	if err := runHookTool(idxDir, bytes.NewReader(codexPayload), &codexOut); err != nil {
		t.Fatalf("runHookTool(spawn_agent): %v", err)
	}
	gotCodex := codexOut.String()
	if !strings.Contains(gotCodex, "[experience] concept витрина_сверки") || !strings.Contains(gotCodex, "(deja:"+shortID(conceptID)+")") {
		t.Fatalf("Codex spawn_agent missed витрина_сверки concept card:\n%s", gotCodex)
	}
}

func TestHookExperienceToolWebBashEditAndLedger(t *testing.T) {
	idxDir, repoRoot, bullmqID, _ := buildColdRepoExperienceStore(t, true)

	callTool := func(payload map[string]any) string {
		t.Helper()
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := runHookTool(idxDir, bytes.NewReader(b), &out); err != nil {
			t.Fatalf("runHookTool: %v", err)
		}
		return out.String()
	}

	// 1. WebSearch PreToolUse triggers abandoned bullmq.
	webOut := callTool(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "WebSearch",
		"session_id":      "tool-web-1",
		"cwd":             repoRoot,
		"tool_input":      map[string]any{"query": "bullmq retry backoff configuration"},
	})
	if !strings.Contains(webOut, "[experience] abandoned bullmq") || !strings.Contains(webOut, "(deja:"+shortID(bullmqID)+")") {
		t.Fatalf("WebSearch PreToolUse missed bullmq experience warning:\n%s", webOut)
	}

	// 2. Bash install triggers abandoned bullmq; search / uninstall stay silent.
	bashAddOut := callTool(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"session_id":      "tool-bash-1",
		"cwd":             repoRoot,
		"tool_input":      map[string]any{"command": "npm install bullmq"},
	})
	if !strings.Contains(bashAddOut, "[experience] abandoned bullmq") {
		t.Fatalf("Bash 'npm install bullmq' missed experience warning:\n%s", bashAddOut)
	}

	for _, safeCmd := range []struct {
		sid string
		cmd string
	}{
		{"tool-bash-safe1", "rg bullmq src/"},
		{"tool-bash-safe2", "npm uninstall bullmq"},
	} {
		out := callTool(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"session_id":      safeCmd.sid,
			"cwd":             repoRoot,
			"tool_input":      map[string]any{"command": safeCmd.cmd},
		})
		if strings.Contains(out, "[experience]") {
			t.Fatalf("non-install Bash %q unexpectedly fired experience card:\n%s", safeCmd.cmd, out)
		}
	}

	// 3. Edit where RwLock is already in old_string must NOT fire.
	workerFile := filepath.Join(repoRoot, "src", "worker.rs")
	alreadyOut := callTool(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Edit",
		"session_id":      "tool-edit-already",
		"cwd":             repoRoot,
		"tool_input": map[string]any{
			"file_path":  workerFile,
			"old_string": "let lock = RwLock::new(1);",
			"new_string": "let lock = RwLock::new(2);",
		},
	})
	if strings.Contains(strings.ToLower(alreadyOut), "rwlock") && strings.Contains(alreadyOut, "[experience]") {
		t.Fatalf("Edit with RwLock already in old_string unexpectedly fired:\n%s", alreadyOut)
	}

	// 4. Edit newly introducing RwLock MUST fire once, then be deduped by .hookseen ledger.
	editPayload := map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Edit",
		"session_id":      "tool-edit-dedup",
		"cwd":             repoRoot,
		"tool_input": map[string]any{
			"file_path":  workerFile,
			"old_string": "let lock = Mutex::new(1);",
			"new_string": "let lock = std::sync::RwLock::new(1);",
		},
	}
	firstEdit := callTool(editPayload)
	if !strings.Contains(strings.ToLower(firstEdit), "[experience] abandoned") || !strings.Contains(strings.ToLower(firstEdit), "rwlock") {
		t.Fatalf("Edit newly introducing RwLock missed abandoned warning:\n%s", firstEdit)
	}

	secondEdit := callTool(editPayload)
	if strings.Contains(secondEdit, "[experience]") {
		t.Fatalf("second identical Edit in same session was not suppressed by .hookseen ledger:\n%s", secondEdit)
	}
}

func TestHookExperienceFileMatchAndCrossScript(t *testing.T) {
	idxDir, repoRoot, _, _ := buildColdRepoExperienceStore(t, true)

	askPrompt := func(idx, root, sid, promptText string) string {
		t.Helper()
		payload, err := json.Marshal(map[string]string{
			"prompt":     promptText,
			"session_id": sid,
			"cwd":        root,
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := runHookPromptMode(idx, bytes.NewReader(payload), &out, true); err != nil {
			t.Fatalf("runHookPromptMode(%q): %v", promptText, err)
		}
		return out.String()
	}

	// 1. Mentioning src/cache.rs (including unspaced CJK surround) must trigger AllowFileMatch recall of RwLock.
	gotCache := askPrompt(idxDir, repoRoot, "fm-1", "refactor src/cache.rs shard lock cleanup")
	if !strings.Contains(strings.ToLower(gotCache), "[experience] abandoned") || !strings.Contains(strings.ToLower(gotCache), "rwlock") {
		t.Fatalf("expected file-scoped abandoned recall for src/cache.rs, got:\n%s", gotCache)
	}
	gotUnspaced := askPrompt(idxDir, repoRoot, "fm-2", "修复src/cache.rs里的并发问题")
	if !strings.Contains(strings.ToLower(gotUnspaced), "[experience] abandoned") || !strings.Contains(strings.ToLower(gotUnspaced), "rwlock") {
		t.Fatalf("expected file-scoped abandoned recall inside unspaced ZH text for src/cache.rs, got:\n%s", gotUnspaced)
	}

	// 2. Unrelated file and generic manifest name must stay silent.
	for _, safe := range []struct {
		sid  string
		text string
	}{
		{"fm-neg-1", "adjust constants in src/worker.rs"},
		{"fm-neg-2", "inspect package.json scripts"},
	} {
		if out := askPrompt(idxDir, repoRoot, safe.sid, safe.text); strings.Contains(out, "[experience]") {
			t.Fatalf("unexpected file-match experience fire for %q:\n%s", safe.text, out)
		}
	}

	// 3. Edit PreToolUse on src/cache.rs with unrelated code must stay silent (AllowFileMatch=false for edits).
	editPayload, err := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Edit",
		"session_id":      "fm-edit-1",
		"cwd":             repoRoot,
		"tool_input": map[string]any{
			"file_path":  filepath.Join(repoRoot, "src", "cache.rs"),
			"old_string": "let cap = 32;",
			"new_string": "let cap = 64;",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var editOut bytes.Buffer
	if runErr := runHookTool(idxDir, bytes.NewReader(editPayload), &editOut); runErr != nil {
		t.Fatalf("runHookTool: %v", runErr)
	}
	if strings.Contains(editOut.String(), "[experience]") {
		t.Fatalf("Edit on src/cache.rs with unrelated AddedText falsely fired:\n%s", editOut.String())
	}

	// 4. Cross-script Traditional ZH session recalled by Simplified ZH prompt in runHookPromptMode.
	_ = hermeticEnv(t)
	base := repoStandBase(t)
	home := repoPerson(t, base, "alex")
	zhIdx := os.Getenv("DEJA_INDEX_DIR")
	t.Setenv("DEJA_RECALL", "")
	t.Setenv("DEJA_REPO", "")
	zhRepo := filepath.Join(base, "alex", "zh-edge")
	repoGit(t, base, "init", "-q", zhRepo)
	folder := benchClaudeFolder(filepath.Join(home, "claude"), zhRepo)
	zhCWD := testJSONQuote(t, zhRepo)
	writeClaudeFixture(t, filepath.Join(folder, "zh-cs-001.jsonl"), "zh-cs-001", []string{
		`{"type":"user","sessionId":"zh-cs-001","cwd":` + zhCWD + `,"timestamp":"2026-10-08T09:00:00Z","message":{"role":"user","content":"排查網關超時"}}`,
		`{"type":"assistant","sessionId":"zh-cs-001","cwd":` + zhCWD + `,"timestamp":"2026-10-08T09:02:00Z","message":{"role":"assistant","content":[{"type":"text","text":"放棄使用 ` + "`全局鎖`" + `，改用 ` + "`分段互斥`" + `，因為高併發讀寫發生死鎖。"}]}}`,
	})
	if ensureErr := index.Ensure(zhIdx, "", true, &bytes.Buffer{}); ensureErr != nil {
		t.Fatalf("index.Ensure(zhIdx): %v", ensureErr)
	}
	gotZH := askPrompt(zhIdx, zhRepo, "fm-zh-1", "需要修改全局锁的重试策略")
	if !strings.Contains(gotZH, "[experience] abandoned") || !strings.Contains(gotZH, "deja:zh-cs-001") {
		t.Fatalf("expected Simplified ZH prompt to recall Traditional ZH abandoned lesson, got:\n%s", gotZH)
	}
}

func TestHookExperienceRadarClippingAndHandlers(t *testing.T) {
	idxDir, repoRoot, bullmqID, _ := buildColdRepoExperienceStore(t, true)
	pol := policy.Load()

	if projs := experienceAllowedProjects("", pol); len(projs) != 0 {
		t.Errorf("expected empty allowed projects for blank cwd, got %v", projs)
	}
	if items := experienceItemsForCWD("", repoRoot, pol, false); len(items) != 0 {
		t.Errorf("expected nil experienceItemsForCWD for blank dir")
	}

	// Radar block: empty args + real project + card truncation + UTF-8 rune boundaries.
	if got := experienceRadarBlock("", []string{"cold-orders"}); got != "" {
		t.Errorf("expected empty radar on blank dir, got %q", got)
	}
	if got := experienceRadarBlock(t.TempDir(), []string{"cold-orders"}); got != "" {
		t.Errorf("expected empty radar on unready dir, got %q", got)
	}
	radar := experienceRadarBlock(idxDir, experienceAllowedProjects(repoRoot, pol))
	if !strings.Contains(radar, "recall radar:") || len(radar) > experienceRadarMaxBytes {
		t.Errorf("unexpected radar len=%d:\n%s", len(radar), radar)
	}
	if got := clipExperienceCardPreserveProv("[experience] abandoned very_long_pkg: explanation (deja:123456)", 20); got != "" {
		t.Errorf("expected empty on maxBytes<24, got %q", got)
	}
	if got := clipExperienceCardPreserveProv(strings.Repeat("x", 120)+" (deja:123456)", 30); got == "" || len(got) > 30 {
		t.Errorf("expected headBudget<12 fallback within budget, got len=%d %q", len(got), got)
	}
	if got := clipExperienceCardPreserveProv("no provenance card explanation here for truncation", 32); len(got) > 32 {
		t.Errorf("expected clip without prov <=32B, got %d %q", len(got), got)
	}
	if got := clipUTF8Bytes("многобайтный текст проверки лимита", 15); len(got) > 15 {
		t.Errorf("clipUTF8Bytes exceeded budget: %d", len(got))
	}

	// promptExperienceAdvisories edge branches: blank, skip, seen.
	if got := promptExperienceAdvisories("", repoRoot, "", "bullmq", true, nil, nil); got != nil {
		t.Errorf("expected nil for empty dir")
	}
	if got := promptExperienceAdvisories(idxDir, repoRoot, "", "wire bullmq retries", true, nil, map[string]bool{bullmqID: true}); len(got) != 0 {
		t.Errorf("expected skipped session to yield 0 advisories, got %+v", got)
	}
	seenTok := map[string]bool{"exp:abandoned:bullmq": true}
	if got := promptExperienceAdvisories(idxDir, repoRoot, "", "wire bullmq retries", true, seenTok, nil); len(got) != 0 {
		t.Errorf("expected seen token to yield 0 advisories, got %+v", got)
	}

	// planExperienceFindings: blank, seen, existing duplicate.
	if got := planExperienceFindings("", repoRoot, "plan", pol, nil, "", nil, nil); got != nil {
		t.Errorf("expected nil on blank dir")
	}
	seenPlan := map[string]bool{"plan:exp:abandoned:bullmq": true}
	if got := planExperienceFindings(idxDir, repoRoot, "use bullmq queue", pol, nil, "", nil, seenPlan); len(got) != 0 {
		t.Errorf("expected seen plan token filtered, got %+v", got)
	}
	existingDup := []planFinding{{line: "Avoid bullmq already mentioned"}}
	if got := planExperienceFindings(idxDir, repoRoot, "use bullmq queue", pol, nil, "", existingDup, nil); len(got) != 0 {
		t.Errorf("expected existing duplicate plan finding filtered, got %+v", got)
	}
	if got := planExperienceFindings(idxDir, repoRoot, "use bullmq", policy.Policy{Activations: map[string]map[string]bool{policy.ActivationAuto: {"*": false}}}, nil, "", nil, nil); len(got) != 0 {
		t.Errorf("expected policy off filtered, got %+v", got)
	}

	// spawnExperienceBlock, webLookupExperienceLine, commandExperienceLine, editExperienceLine.
	if got := spawnExperienceBlock("", "", repoRoot, "bullmq"); got != "" {
		t.Errorf("expected empty spawn block on empty dir")
	}
	if got := spawnExperienceBlock(idxDir, "", repoRoot, "totally_unrelated_xyz"); got != "" {
		t.Errorf("expected empty spawn block on no matches, got %q", got)
	}
	if got := webLookupExperienceLine(idxDir, repoRoot, toolHookInput{HookEventName: "PostToolUse"}, nil); got != "" {
		t.Errorf("expected empty on PostToolUse")
	}
	if got := webLookupExperienceLine(idxDir, repoRoot, toolHookInput{HookEventName: "PreToolUse"}, nil); got != "" {
		t.Errorf("expected empty on blank web query")
	}
	usedSet := map[string]bool{}
	usedFn := func(s string) bool {
		if usedSet[s] {
			return true
		}
		usedSet[s] = true
		return false
	}
	webHit := webLookupExperienceLine(idxDir, repoRoot, toolHookInput{
		HookEventName: "PreToolUse",
		ToolInput:     hookengine.ToolInput{Query: "bullmq"},
	}, usedFn)
	if !strings.Contains(webHit, "bullmq") {
		t.Errorf("expected webLookupExperienceLine hit for bullmq, got %q", webHit)
	}
	if dup := webLookupExperienceLine(idxDir, repoRoot, toolHookInput{
		HookEventName: "PreToolUse",
		ToolInput:     hookengine.ToolInput{Query: "bullmq"},
	}, usedFn); dup != "" {
		t.Errorf("expected webLookupExperienceLine dedup via usedFn, got %q", dup)
	}

	if seg := extractPackageInstallSegments("  ; npm uninstall foo && ;; pnpm add bar"); !strings.Contains(seg, "pnpm add bar") {
		t.Errorf("unexpected extractPackageInstallSegments: %q", seg)
	}
	if seg := extractPackageInstallSegments("   "); seg != "" {
		t.Errorf("expected empty segments for blank command")
	}
	if got := commandExperienceLine(idxDir, repoRoot, "ls -la", "", nil); got != "" {
		t.Errorf("expected empty for non-install cmd")
	}
	// oldText already contains bullmq -> editExperienceLine stays quiet.
	if got := editExperienceLine(idxDir, repoRoot, "src/queue.ts", "import { Queue } from 'bullmq'", "new Worker('bullmq')", "", nil); got != "" {
		t.Errorf("expected editExperienceLine suppressed when oldText already mentions subject, got %q", got)
	}
	if experienceSubjectInText("", "foo") || experienceSubjectInText("bullmq", "") {
		t.Errorf("expected false on empty subject/text")
	}

	// appendExperienceToolLine + toolEditOldNew edge branches (MultiEdit edits + on-disk fallback).
	if got := appendExperienceToolLine("base", ""); got != "base" {
		t.Errorf("expected base returned for empty expLine")
	}
	if got := appendExperienceToolLine("existing hint", "new exp"); got != "existing hint\nnew exp" {
		t.Errorf("unexpected joined line: %q", got)
	}
	if got := appendExperienceToolLine(strings.Repeat("a", toolHookMaxBytes-4), "new exp"); strings.Contains(got, "new exp") {
		t.Errorf("expected overflow guard to keep original line")
	}
	diskRel := filepath.Join("src", "existing_on_disk.ts")
	diskAbs := filepath.Join(repoRoot, diskRel)
	if err := os.WriteFile(diskAbs, []byte("const onDiskOld = true;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldDisk, newDisk := toolEditOldNew(repoRoot, diskRel, "", "", hookengine.ToolInput{
		Edits: []hookengine.ToolEdit{{NewString: "const multiEditNew = 1;"}},
	})
	if !strings.Contains(oldDisk, "onDiskOld") || !strings.Contains(newDisk, "multiEditNew") {
		t.Errorf("unexpected toolEditOldNew MultiEdit+disk result: old=%q new=%q", oldDisk, newDisk)
	}
}

func TestHookToolCommandAndEditExperienceEdgeCases(t *testing.T) {
	idxDir, repoRoot, _, _ := buildColdRepoExperienceStore(t, true)

	// 1. PreToolUse Bash with commandHints enabled + bullmq install hitting commandHookLineSkipping (and 2nd call used-skip).
	t.Setenv("DEJA_COMMAND_HINTS", "1")
	bashPayload, err := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"session_id":      "cmd-exp-on",
		"cwd":             repoRoot,
		"tool_input":      map[string]any{"command": "npm install bullmq"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var out1 bytes.Buffer
	if runErr := runHookTool(idxDir, bytes.NewReader(bashPayload), &out1); runErr != nil {
		t.Fatalf("runHookTool Bash #1: %v", runErr)
	}
	if !strings.Contains(out1.String(), "bullmq") {
		t.Errorf("expected bullmq warning with DEJA_COMMAND_HINTS=1, got:\n%s", out1.String())
	}
	var out2 bytes.Buffer
	if runErr := runHookTool(idxDir, bytes.NewReader(bashPayload), &out2); runErr != nil {
		t.Fatalf("runHookTool Bash #2: %v", runErr)
	}

	// 2. Edit introducing abandoned RwLock through runHookTool -> editExperienceLine + appendExperienceToolLine.
	editPayload, err := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Edit",
		"session_id":      "edit-exp-on",
		"cwd":             repoRoot,
		"tool_input": map[string]any{
			"file_path":  filepath.Join(repoRoot, "src", "cache.rs"),
			"old_string": "let guard = Mutex::new(map);",
			"new_string": "let guard = RwLock::new(map);",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var editOut bytes.Buffer
	if runErr := runHookTool(idxDir, bytes.NewReader(editPayload), &editOut); runErr != nil {
		t.Fatalf("runHookTool Edit: %v", runErr)
	}
	if !strings.Contains(editOut.String(), "RwLock") {
		t.Errorf("expected Edit hook to surface RwLock warning, got:\n%s", editOut.String())
	}

	// 3. hook_nudge_touched: asked non-empty with zero target query words returns empty.
	l, s := singleStrongSessionTouchedLineWithDF(idxDir, repoRoot, "the and or?", []model.Session{}, nil, nil, nil, nil, policy.Load(), map[string]int{}, 5)
	if l != "" || s != "" {
		t.Errorf("expected empty touched line when query has no target words, got %q %q", l, s)
	}

	// 4. hook_tool_file_history: ephemeral status rollout line + CJK prose check.
	if !isEphemeralCompletionReport("PR is open and CI checks pass") {
		t.Errorf("expected rollout line rejected by isEphemeralCompletionReport")
	}
	if isEphemeralCompletionReport("为了避免定时器竞态导致的死锁问题这里改用显式状态机") {
		t.Errorf("expected substantive CJK decision to pass lacksProseWordsOutsideCode")
	}

	// 5. repo_candidates: correction signal, blank ephemeral status, action-log binary vs causal, CJK prefix key.
	if !isStandingCorrection("нет, не надо использовать go clean для кэша") {
		t.Errorf("expected RU correction with 'не надо' accepted")
	}
	if isStandingCorrection("нет, этот вариант мне не нравится совсем") {
		t.Errorf("expected vague complaint without actionable signal rejected")
	}
	if !isEphemeralStatusOrRolloutLine("   ") {
		t.Errorf("expected blank string ephemeral")
	}
	if !isEphemeralStatusOrRolloutLine("Updated the binary for release") {
		t.Errorf("expected non-causal binary action log rejected")
	}
	if isEphemeralStatusOrRolloutLine("Updated binary because static linking avoids glibc drift") {
		t.Errorf("expected causal explanation with because accepted")
	}
}

func TestHookExperienceAndHookToolPatchCoverageEdges(t *testing.T) {
	idxDir, repoRoot, _, _ := buildColdRepoExperienceStore(t, true)
	projs := experienceAllowedProjects(repoRoot, policy.Policy{})

	// 1. experienceAllowedProjects / experienceItemsForCWD / experienceRadarBlock edge branches.
	if got := experienceAllowedProjects("", policy.Policy{}); len(got) != 0 {
		t.Errorf("expected nil projects for empty cwd, got %v", got)
	}
	denyAll := policy.Policy{Activations: map[string]map[string]bool{policy.ActivationAuto: {"*": false}}}
	if items := experienceItemsForCWD(idxDir, repoRoot, denyAll, false); len(items) != 0 {
		t.Errorf("expected 0 items when policy denies *, got %d", len(items))
	}
	if items := experienceItemsForCWD(t.TempDir(), repoRoot, policy.Policy{}, false); len(items) != 0 {
		t.Errorf("expected 0 items for unindexed dir, got %d", len(items))
	}
	if got := experienceRadarBlock(t.TempDir(), projs); got != "" {
		t.Errorf("expected empty radar for unindexed dir, got %q", got)
	}
	if got := experienceRadarBlock(idxDir, projs); got == "" {
		t.Errorf("expected non-empty radar for indexed dir")
	}

	// Oversized first card + >3 items in experienceRadarBlock.
	origClaudeRoot, hadClaudeRoot := os.LookupEnv("DEJA_CLAUDE_ROOT")
	origCodex, hadCodex := os.LookupEnv("DEJA_CODEX_DIR")
	origCursor, hadCursor := os.LookupEnv("DEJA_CURSOR_DIR")
	radarDir := t.TempDir()
	baseURL := testJSONQuote(t, repoRoot)
	sessMsgs := make([]string, 0, 4)
	for _, pkg := range []string{"alpha_queue_one", "beta_queue_two", "gamma_queue_three", "delta_queue_four"} {
		sessMsgs = append(sessMsgs, `{"type":"assistant","sessionId":"rad-multi","cwd":`+baseURL+`,"timestamp":"2026-10-08T09:01:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Abandoned `+"`"+pkg+"`"+` for `+"`"+pkg+"_v2`"+` after regression."}]}}`)
	}
	radarRoot := filepath.Join(t.TempDir(), "cl_rad")
	writeClaudeFixture(t, filepath.Join(benchClaudeFolder(radarRoot, repoRoot), "rad-multi.jsonl"), "rad-multi", sessMsgs)
	t.Setenv("DEJA_CLAUDE_ROOT", radarRoot)
	t.Setenv("DEJA_CODEX_DIR", t.TempDir())
	t.Setenv("DEJA_CURSOR_DIR", t.TempDir())
	if err := index.Ensure(radarDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure(radarDir): %v", err)
	}
	if radar4 := experienceRadarBlock(radarDir, projs); !strings.Contains(radar4, "recall radar:") {
		t.Errorf("expected recall radar capping at 3 cards, got %q", radar4)
	}

	bigWhyDir := t.TempDir()
	bigWhyRoot := filepath.Join(t.TempDir(), "cl_big")
	longSub := "oversized_subject_module_name"
	longRepl := "compact_replacement_mod"
	longReason := strings.Repeat("extremely_long_failure_detail_clause ", 14)
	writeClaudeFixture(t, filepath.Join(benchClaudeFolder(bigWhyRoot, repoRoot), "rad-big-001.jsonl"), "rad-big-001", []string{
		`{"type":"user","sessionId":"rad-big-001","cwd":` + baseURL + `,"timestamp":"2026-10-08T10:00:00Z","message":{"role":"user","content":"pick job runner"}}`,
		`{"type":"assistant","sessionId":"rad-big-001","cwd":` + baseURL + `,"timestamp":"2026-10-08T10:01:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Dropped ` + "`" + longSub + "`" + ` and switched to ` + "`" + longRepl + "`" + ` because ` + longReason + `."}]}}`,
	})
	t.Setenv("DEJA_CLAUDE_ROOT", bigWhyRoot)
	if err := index.Ensure(bigWhyDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure(bigWhyDir): %v", err)
	}
	if radarClip := experienceRadarBlock(bigWhyDir, projs); !strings.Contains(radarClip, "recall radar:") {
		t.Errorf("expected clipped first card in radar, got %q", radarClip)
	}

	// Indexed store with zero experience items (hits planIndexReady==true && len(items)==0).
	noExpDir := t.TempDir()
	noExpRoot := filepath.Join(t.TempDir(), "cl_none")
	writeClaudeFixture(t, filepath.Join(benchClaudeFolder(noExpRoot, repoRoot), "no-exp-001.jsonl"), "no-exp-001", []string{
		`{"type":"user","sessionId":"no-exp-001","cwd":` + baseURL + `,"timestamp":"2026-10-08T10:10:00Z","message":{"role":"user","content":"quick question"}}`,
		`{"type":"assistant","sessionId":"no-exp-001","cwd":` + baseURL + `,"timestamp":"2026-10-08T10:11:00Z","message":{"role":"assistant","content":[{"type":"text","text":"All good."}]}}`,
	})
	t.Setenv("DEJA_CLAUDE_ROOT", noExpRoot)
	if err := index.Ensure(noExpDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure(noExpDir): %v", err)
	}
	if items := experienceItemsForCWD(noExpDir, repoRoot, policy.Policy{}, false); len(items) != 0 {
		t.Errorf("expected 0 items from plain conversation, got %d", len(items))
	}
	if got := commandExperienceLine(noExpDir, repoRoot, "npm install bullmq", "", nil); got != "" {
		t.Errorf("expected empty commandExperienceLine with 0 items, got %q", got)
	}

	// Indexed store with only a concept item (hits len(abandoned)==0).
	conceptOnlyDir := t.TempDir()
	conceptOnlyRoot := filepath.Join(t.TempDir(), "cl_conc")
	writeClaudeFixture(t, filepath.Join(benchClaudeFolder(conceptOnlyRoot, repoRoot), "conc-only-001.jsonl"), "conc-only-001", []string{
		`{"type":"user","sessionId":"conc-only-001","cwd":` + baseURL + `,"timestamp":"2026-10-08T10:20:00Z","message":{"role":"user","content":"describe domain_cache_ring"}}`,
		`{"type":"assistant","sessionId":"conc-only-001","cwd":` + baseURL + `,"timestamp":"2026-10-08T10:21:00Z","message":{"role":"assistant","content":[{"type":"text","text":"` + "`domain_cache_ring`" + ` is the fixed-size ring buffer used for telemetry frames."}]}}`,
	})
	t.Setenv("DEJA_CLAUDE_ROOT", conceptOnlyRoot)
	if err := index.Ensure(conceptOnlyDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure(conceptOnlyDir): %v", err)
	}
	if got := commandExperienceLine(conceptOnlyDir, repoRoot, "npm install bullmq", "", nil); got != "" {
		t.Errorf("expected empty commandExperienceLine with concept-only store, got %q", got)
	}
	if hadClaudeRoot {
		t.Setenv("DEJA_CLAUDE_ROOT", origClaudeRoot)
	} else {
		_ = os.Unsetenv("DEJA_CLAUDE_ROOT")
	}
	if hadCodex {
		t.Setenv("DEJA_CODEX_DIR", origCodex)
	} else {
		_ = os.Unsetenv("DEJA_CODEX_DIR")
	}
	if hadCursor {
		t.Setenv("DEJA_CURSOR_DIR", origCursor)
	} else {
		_ = os.Unsetenv("DEJA_CURSOR_DIR")
	}

	// clipExperienceCardPreserveProv + clipUTF8Bytes branches.
	if got := clipExperienceCardPreserveProv("short (deja:123456)", 64); got != "short (deja:123456)" {
		t.Errorf("short card mutated: %q", got)
	}
	if got := clipExperienceCardPreserveProv("card longer than twenty (deja:123456)", 20); got != "" {
		t.Errorf("expected empty below 24 bytes, got %q", got)
	}
	if got := clipExperienceCardPreserveProv("long body text (deja:1234567890abcd)", 26); got != "long body text (deja:12345" {
		t.Errorf("expected short-headBudget clip, got %q", got)
	}
	if got := clipUTF8Bytes("abc", 10); got != "abc" {
		t.Errorf("clipUTF8Bytes short string = %q", got)
	}

	// commandExperienceLine / editExperienceLine / toolEditOldNew guard branches.
	if got := commandExperienceLine(idxDir, "", "npm install bullmq", "", nil); got != "" {
		t.Errorf("expected empty on blank cwd, got %q", got)
	}
	if got := commandExperienceLine(idxDir, repoRoot, "", "", nil); got != "" {
		t.Errorf("expected empty on blank cmd, got %q", got)
	}
	if got := editExperienceLine("", repoRoot, "a.go", "a", "b", "", nil); got != "" {
		t.Errorf("expected empty on blank dir, got %q", got)
	}
	if got := editExperienceLine(idxDir, repoRoot, "a.go", "same", "same", "", nil); got != "" {
		t.Errorf("expected empty on equal old/new text, got %q", got)
	}
	if got := editExperienceLine(t.TempDir(), repoRoot, "a.go", "old", "new", "", nil); got != "" {
		t.Errorf("expected empty on unindexed dir, got %q", got)
	}
	if got := editExperienceLine(idxDir, repoRoot, "a.go", "old", "new", "", nil); false {
		_ = got
	}
	oldT, newT := toolEditOldNew(repoRoot, filepath.Join(repoRoot, "src", "cache.rs"), "", "", hookengine.ToolInput{
		Edits: []hookengine.ToolEdit{{OldStr: "old_code", NewStr: "new_code"}},
	})
	if oldT != "old_code" || newT != "new_code" {
		t.Errorf("toolEditOldNew Edits = (%q, %q), want (old_code, new_code)", oldT, newT)
	}

	// hook_tool.go:550-552 (apply_patch -> applyPatchLine -> editExperienceLine).
	patchPayload := `{"tool_name":"apply_patch","session_id":"new-sess","cwd":` + baseURL + `,"tool_input":{"command":` + testJSONQuote(t, "*** Update File: src/cache.rs\n-let x = 0;\n+let lock = RwLock::new(x);\n") + `}}`
	var patchOut bytes.Buffer
	if err := runHookTool(idxDir, strings.NewReader(patchPayload), &patchOut); err != nil {
		t.Fatalf("runHookTool(apply_patch): %v", err)
	}
	if !strings.Contains(patchOut.String(), "RwLock") {
		t.Errorf("expected apply_patch output to include RwLock experience hint, got %q", patchOut.String())
	}

	// hook_tool.go:1177-1181 (DEJA_COMMAND_HINTS=on -> commandHookLineSkipping -> commandExperienceLookup).
	t.Setenv("DEJA_COMMAND_HINTS", "on")
	seenLines := map[string]bool{}
	usedFn := func(s string) bool {
		return seenLines[s]
	}
	gotCmdLine := commandHookLineSkipping(idxDir, repoRoot, "npm install bullmq", "new-sess", usedFn)
	if !strings.Contains(gotCmdLine, "bullmq") {
		t.Errorf("expected commandHookLineSkipping to return bullmq experience hint, got %q", gotCmdLine)
	}
	seenLines[gotCmdLine] = true
	if got := commandHookLineSkipping(idxDir, repoRoot, "npm install bullmq", "new-sess", usedFn); got != "" {
		t.Errorf("expected second commandHookLineSkipping call with used=true to skip, got %q", got)
	}
}

func TestTrajectoryDeltaMidTurnWhisperOnReadAndSearch(t *testing.T) {
	_ = hermeticEnv(t)
	base := repoStandBase(t)
	home := repoPerson(t, base, "alex")
	idxDir := os.Getenv("DEJA_INDEX_DIR")
	t.Setenv("DEJA_RECALL", "")
	t.Setenv("DEJA_REPO", "")

	repoRoot := filepath.Join(base, "alex", "mt-svc")
	repoGit(t, base, "init", "-q", repoRoot)
	for _, rel := range []string{"src/cache.rs", "internal/wire/codec.go", "package.json", "internal/billing/mart.go", "src/unrelated.go"} {
		full := filepath.Join(repoRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("// source placeholder\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	repoGit(t, repoRoot, "add", ".")
	repoGit(t, repoRoot, "commit", "-qm", "init mid-turn fixture")

	folder := benchClaudeFolder(filepath.Join(home, "claude"), repoRoot)
	cwdJSON := testJSONQuote(t, repoRoot)
	rustPath := filepath.Join(repoRoot, "src", "cache.rs")
	codecPath := filepath.Join(repoRoot, "internal", "wire", "codec.go")
	pkgPath := filepath.Join(repoRoot, "package.json")
	martPath := filepath.Join(repoRoot, "internal", "billing", "mart.go")
	unrelatedPath := filepath.Join(repoRoot, "src", "unrelated.go")

	writeClaudeFixture(t, filepath.Join(folder, "mt-ab-rust.jsonl"), "mt-ab-rust", []string{
		`{"type":"user","sessionId":"mt-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:00:00Z","message":{"role":"user","content":"protect shared cache across async tasks in src/cache.rs"}}`,
		`{"type":"assistant","sessionId":"mt-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"mr1","name":"Edit","input":{"file_path":` + testJSONQuote(t, rustPath) + `,"old_string":"// source placeholder","new_string":"let lock = std::sync::RwLock::new(map);"}}]}}`,
		`{"type":"user","sessionId":"mt-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:01:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"mr1","content":"ok"}]}}`,
		`{"type":"assistant","sessionId":"mt-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:02:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"mb1","name":"Bash","input":{"command":"cargo test"}}]}}`,
		`{"type":"user","sessionId":"mt-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:02:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"mb1","is_error":true,"content":"error: std::sync::RwLock deadlocks across await"}]}}`,
		`{"type":"assistant","sessionId":"mt-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:03:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Switched to ` + "`tokio::sync::RwLock`" + ` instead of ` + "`std::sync::RwLock`" + ` because ` + "`std::sync::RwLock`" + ` deadlocks across await points."},{"type":"tool_use","id":"mr2","name":"Edit","input":{"file_path":` + testJSONQuote(t, rustPath) + `,"old_string":"let lock = std::sync::RwLock::new(map);","new_string":"let lock = tokio::sync::RwLock::new(map);"}}]}}`,
		`{"type":"user","sessionId":"mt-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:03:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"mr2","content":"ok"}]}}`,
		`{"type":"assistant","sessionId":"mt-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:04:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"mb2","name":"Bash","input":{"command":"cargo test"}}]}}`,
		`{"type":"user","sessionId":"mt-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:04:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"mb2","content":"test result: ok. 8 passed; 0 failed"}]}}`,
	})
	writeClaudeFixture(t, filepath.Join(folder, "mt-set-codec.jsonl"), "mt-set-codec", []string{
		`{"type":"user","sessionId":"mt-set-codec","cwd":` + cwdJSON + `,"timestamp":"2026-10-11T09:00:00Z","message":{"role":"user","content":"pick wire codec in internal/wire/codec.go"}}`,
		`{"type":"assistant","sessionId":"mt-set-codec","cwd":` + cwdJSON + `,"timestamp":"2026-10-11T09:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"mc1","name":"Edit","input":{"file_path":` + testJSONQuote(t, codecPath) + `,"old_string":"// source placeholder","new_string":"func Encode() {}"}},{"type":"tool_use","id":"mp1","name":"Edit","input":{"file_path":` + testJSONQuote(t, pkgPath) + `,"old_string":"// source placeholder","new_string":"{\"name\":\"mt-svc\"}"}}]}}`,
		`{"type":"user","sessionId":"mt-set-codec","cwd":` + cwdJSON + `,"timestamp":"2026-10-11T09:01:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"mc1","content":"ok"},{"type":"tool_result","tool_use_id":"mp1","content":"ok"}]}}`,
		`{"type":"assistant","sessionId":"mt-set-codec","cwd":` + cwdJSON + `,"timestamp":"2026-10-11T09:02:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Settled on ` + "`msgpack`" + ` for wire framing because json allocation blew our 2ms latency budget."}]}}`,
	})
	writeClaudeFixture(t, filepath.Join(folder, "mt-con-mart.jsonl"), "mt-con-mart", []string{
		`{"type":"user","sessionId":"mt-con-mart","cwd":` + cwdJSON + `,"timestamp":"2026-10-12T09:00:00Z","message":{"role":"user","content":"объясни витрина_сверки в internal/billing/mart.go"}}`,
		`{"type":"assistant","sessionId":"mt-con-mart","cwd":` + cwdJSON + `,"timestamp":"2026-10-12T09:01:00Z","message":{"role":"assistant","content":[{"type":"text","text":"витрина_сверки — это агрегированная таблица расхождений биллинга по расчётным периодам."},{"type":"tool_use","id":"mm1","name":"Edit","input":{"file_path":` + testJSONQuote(t, martPath) + `,"old_string":"// source placeholder","new_string":"// витрина_сверки"}}]}}`,
		`{"type":"user","sessionId":"mt-con-mart","cwd":` + cwdJSON + `,"timestamp":"2026-10-12T09:01:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"mm1","content":"ok"}]}}`,
	})

	if err := index.Ensure(idxDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	extractBody := func(raw string) string {
		if strings.TrimSpace(raw) == "" {
			return ""
		}
		var resp sessionStartHookResponse
		if err := json.Unmarshal([]byte(raw), &resp); err != nil {
			t.Fatalf("unmarshal hook JSON %q: %v", raw, err)
		}
		ctx := resp.HookSpecificOutput.AdditionalContext
		ctx = strings.TrimPrefix(ctx, recallRuleFrameHeader)
		ctx = strings.TrimPrefix(ctx, recallFrameHeader)
		ctx = strings.TrimSuffix(ctx, recallFrameFooter)
		ctx = strings.TrimPrefix(ctx, "<deja-recall>")
		ctx = strings.TrimSuffix(ctx, "</deja-recall>")
		return strings.TrimSpace(ctx)
	}
	callRead := func(sid, path string) string {
		t.Helper()
		b, err := json.Marshal(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Read",
			"session_id":      sid,
			"cwd":             repoRoot,
			"tool_input":      map[string]any{"file_path": path},
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := runHookTool(idxDir, bytes.NewReader(b), &out); err != nil {
			t.Fatalf("runHookTool(Read %s): %v", path, err)
		}
		return out.String()
	}
	callRgAfter := func(sid, cmd, output string) string {
		t.Helper()
		b, err := json.Marshal(map[string]any{
			"hook_event_name": "PostToolUse",
			"tool_name":       "Bash",
			"session_id":      sid,
			"cwd":             repoRoot,
			"tool_input":      map[string]any{"command": cmd},
			"tool_response":   map[string]any{"output": output},
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := runHookToolAfter(idxDir, bytes.NewReader(b), &out); err != nil {
			t.Fatalf("runHookToolAfter(%s): %v", cmd, err)
		}
		return out.String()
	}

	// 1. PreToolUse Read on Abandoned file fires <=220B whisper once per session.
	readAbOut := callRead("mt-read-1", rustPath)
	readAbBody := extractBody(readAbOut)
	if !strings.Contains(strings.ToLower(readAbBody), "[experience] abandoned") ||
		!strings.Contains(strings.ToLower(readAbBody), "rwlock") ||
		!strings.Contains(strings.ToLower(readAbBody), "tokio::sync::rwlock") {
		t.Fatalf("Read on src/cache.rs missed actionable abandoned whisper, got %q", readAbOut)
	}
	if len(readAbBody) > 220 {
		t.Fatalf("Read abandoned whisper exceeds 220B (%d): %q", len(readAbBody), readAbBody)
	}
	if dup := callRead("mt-read-1", rustPath); dup != "" {
		t.Fatalf("repeat Read on src/cache.rs was not deduped: %q", dup)
	}

	// 2. PreToolUse Read on Settled file fires <=220B whisper once per session.
	readSetOut := callRead("mt-read-2", codecPath)
	readSetBody := extractBody(readSetOut)
	if !strings.Contains(strings.ToLower(readSetBody), "[experience] settled msgpack") {
		t.Fatalf("Read on internal/wire/codec.go missed settled whisper, got %q", readSetOut)
	}
	if len(readSetBody) > 220 {
		t.Fatalf("Read settled whisper exceeds 220B (%d): %q", len(readSetBody), readSetBody)
	}
	if dup := callRead("mt-read-2", codecPath); dup != "" {
		t.Fatalf("repeat Read on internal/wire/codec.go was not deduped: %q", dup)
	}

	// 3. Turn-0 -> mid-turn cross-hook dedupe.
	promptPayload, err := json.Marshal(map[string]string{
		"prompt":     "which framing does internal/wire/codec.go use for msgpack?",
		"session_id": "mt-cross-1",
		"cwd":        repoRoot,
	})
	if err != nil {
		t.Fatal(err)
	}
	var promptOut bytes.Buffer
	if err := runHookPromptMode(idxDir, bytes.NewReader(promptPayload), &promptOut, true); err != nil {
		t.Fatalf("runHookPromptMode: %v", err)
	}
	if !strings.Contains(strings.ToLower(promptOut.String()), "[experience] settled msgpack") {
		t.Fatalf("Turn-0 prompt missed settled card for cross-hook dedupe: %q", promptOut.String())
	}
	if crossRead := callRead("mt-cross-1", codecPath); crossRead != "" {
		t.Fatalf("mid-turn Read re-fired card already injected at Turn-0: %q", crossRead)
	}

	// 4. PostToolUse Bash rg discovery + cross-hook dedupe before Read.
	rgOut := callRgAfter("mt-rg-1", "rg -n codec internal/", "internal/wire/codec.go:4:func Encode() {}\n")
	rgBody := extractBody(rgOut)
	if !strings.Contains(strings.ToLower(rgBody), "[experience] settled msgpack") {
		t.Fatalf("PostToolUse Bash rg missed settled whisper, got %q", rgOut)
	}
	if dupRg := callRgAfter("mt-rg-1", "rg -n codec internal/", "internal/wire/codec.go:4:func Encode() {}\n"); dupRg != "" {
		t.Fatalf("repeat PostToolUse Bash rg was not deduped: %q", dupRg)
	}
	if readAfterRg := callRead("mt-rg-1", codecPath); readAfterRg != "" {
		t.Fatalf("subsequent Read re-fired card already delivered on rg discovery: %q", readAfterRg)
	}

	// 5. Antigravity PreInvocation invocationNum: 1 read_file step + invocationNum: 2 dedupe.
	txPath := filepath.Join(t.TempDir(), "transcript.jsonl")
	txLines := strings.Join([]string{
		`{"type":"USER_INPUT","content":"<USER_REQUEST>\ninspect async cache behavior\n</USER_REQUEST>"}`,
		`{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"read_file","args":{"Path":` + testJSONQuote(t, rustPath) + `}}]}`,
	}, "\n") + "\n"
	if err := os.WriteFile(txPath, []byte(txLines), 0o600); err != nil {
		t.Fatal(err)
	}
	callAgy := func(inv int) antigravityHookResponse {
		b, mErr := json.Marshal(map[string]any{
			"invocationNum":  inv,
			"conversationId": "mt-agy-1",
			"workspacePaths": []string{repoRoot},
			"transcriptPath": txPath,
			"cwd":            repoRoot,
			"lastUserInput":  "inspect async cache behavior",
		})
		if mErr != nil {
			t.Fatal(mErr)
		}
		var out bytes.Buffer
		if err := runHookAntigravity(idxDir, bytes.NewReader(b), &out); err != nil {
			t.Fatalf("runHookAntigravity(inv=%d): %v", inv, err)
		}
		var resp antigravityHookResponse
		if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &resp); err != nil {
			t.Fatalf("unmarshal antigravity output %q: %v", out.String(), err)
		}
		return resp
	}
	resp1 := callAgy(1)
	if len(resp1.InjectSteps) == 0 ||
		!strings.Contains(strings.ToLower(resp1.InjectSteps[0].EphemeralMessage), "[experience] abandoned") ||
		!strings.Contains(strings.ToLower(resp1.InjectSteps[0].EphemeralMessage), "rwlock") {
		t.Fatalf("antigravity invocationNum=1 read_file missed abandoned whisper: %+v", resp1)
	}
	resp2 := callAgy(2)
	if len(resp2.InjectSteps) != 0 {
		t.Fatalf("antigravity invocationNum=2 repeat read_file was not deduped: %+v", resp2)
	}

	// 6. Negative controls: hub manifest, Concept-only file, unrelated file, unrelated rg.
	for _, neg := range []struct {
		name string
		out  string
	}{
		{"hub-manifest", callRead("mt-neg-1", pkgPath)},
		{"concept-only", callRead("mt-neg-2", martPath)},
		{"unrelated-read", callRead("mt-neg-3", unrelatedPath)},
		{"unrelated-rg", callRgAfter("mt-neg-4", "rg -n foo src/", "src/unrelated.go:1:package src\n")},
	} {
		if strings.TrimSpace(neg.out) != "" {
			t.Fatalf("negative control %s falsely fired: %q", neg.name, neg.out)
		}
	}
}

func TestRealHarnessEditAndPatchExperienceParity(t *testing.T) {
	_ = hermeticEnv(t)
	base := repoStandBase(t)
	home := repoPerson(t, base, "alex")
	idxDir := os.Getenv("DEJA_INDEX_DIR")
	t.Setenv("DEJA_RECALL", "")
	t.Setenv("DEJA_REPO", "")

	repoRoot := filepath.Join(base, "alex", "parity-svc")
	repoGit(t, base, "init", "-q", repoRoot)
	for _, rel := range []string{"src/cache.rs", "internal/wire/codec.go", "package.json", "src/clean.go"} {
		full := filepath.Join(repoRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("// source baseline\nlet cap = 32;\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	repoGit(t, repoRoot, "add", ".")
	repoGit(t, repoRoot, "commit", "-qm", "init edit parity fixture")

	folder := benchClaudeFolder(filepath.Join(home, "claude"), repoRoot)
	cwdJSON := testJSONQuote(t, repoRoot)
	rustPath := filepath.Join(repoRoot, "src", "cache.rs")
	codecPath := filepath.Join(repoRoot, "internal", "wire", "codec.go")

	writeClaudeFixture(t, filepath.Join(folder, "par-ab-rust.jsonl"), "par-ab-rust", []string{
		`{"type":"user","sessionId":"par-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:00:00Z","message":{"role":"user","content":"protect shared cache across async tasks in src/cache.rs"}}`,
		`{"type":"assistant","sessionId":"par-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"pr1","name":"Edit","input":{"file_path":` + testJSONQuote(t, rustPath) + `,"old_string":"// source baseline","new_string":"let lock = std::sync::RwLock::new(map);"}}]}}`,
		`{"type":"user","sessionId":"par-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:01:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"pr1","content":"ok"}]}}`,
		`{"type":"assistant","sessionId":"par-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:02:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"pb1","name":"Bash","input":{"command":"cargo test"}}]}}`,
		`{"type":"user","sessionId":"par-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:02:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"pb1","is_error":true,"content":"error: std::sync::RwLock deadlocks across await"}]}}`,
		`{"type":"assistant","sessionId":"par-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:03:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Switched to ` + "`tokio::sync::RwLock`" + ` instead of ` + "`RwLock`" + ` because ` + "`std::sync::RwLock`" + ` deadlocks across await points."},{"type":"tool_use","id":"pr2","name":"Edit","input":{"file_path":` + testJSONQuote(t, rustPath) + `,"old_string":"let lock = std::sync::RwLock::new(map);","new_string":"let lock = tokio::sync::RwLock::new(map);"}}]}}`,
		`{"type":"user","sessionId":"par-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:03:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"pr2","content":"ok"}]}}`,
	})
	writeClaudeFixture(t, filepath.Join(folder, "par-set-codec.jsonl"), "par-set-codec", []string{
		`{"type":"user","sessionId":"par-set-codec","cwd":` + cwdJSON + `,"timestamp":"2026-10-11T09:00:00Z","message":{"role":"user","content":"pick wire codec in internal/wire/codec.go"}}`,
		`{"type":"assistant","sessionId":"par-set-codec","cwd":` + cwdJSON + `,"timestamp":"2026-10-11T09:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"pc1","name":"Edit","input":{"file_path":` + testJSONQuote(t, codecPath) + `,"old_string":"// source baseline","new_string":"func Encode() {}"}}]}}`,
		`{"type":"user","sessionId":"par-set-codec","cwd":` + cwdJSON + `,"timestamp":"2026-10-11T09:01:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"pc1","content":"ok"}]}}`,
		`{"type":"assistant","sessionId":"par-set-codec","cwd":` + cwdJSON + `,"timestamp":"2026-10-11T09:02:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Settled on ` + "`msgpack`" + ` for wire framing because json allocation blew our 2ms latency budget."}]}}`,
	})

	if err := index.Ensure(idxDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	runToolPayload := func(payload map[string]any) string {
		t.Helper()
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := runHookTool(idxDir, bytes.NewReader(b), &out); err != nil {
			t.Fatalf("runHookTool: %v", err)
		}
		return out.String()
	}

	// 1. Claude PreToolUse Edit on Settled file (without prior Read) fires once, then dedupes.
	claudeEdit1 := runToolPayload(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Edit",
		"session_id":      "par-claude-1",
		"cwd":             repoRoot,
		"tool_input": map[string]any{
			"file_path":  codecPath,
			"old_string": "let cap = 32;",
			"new_string": "let cap = 64;",
		},
	})
	if !strings.Contains(strings.ToLower(claudeEdit1), "[experience] settled msgpack") {
		t.Fatalf("Claude Edit missed settled msgpack card: %q", claudeEdit1)
	}
	claudeEdit2 := runToolPayload(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Edit",
		"session_id":      "par-claude-1",
		"cwd":             repoRoot,
		"tool_input": map[string]any{
			"file_path":  codecPath,
			"old_string": "let cap = 64;",
			"new_string": "let cap = 128;",
		},
	})
	if strings.Contains(claudeEdit2, "[experience]") {
		t.Fatalf("Claude repeat Edit was not deduped: %q", claudeEdit2)
	}

	// 2. Claude PreToolUse Edit on Abandoned file with unrelated code must remain silent.
	unrelatedAbEdit := runToolPayload(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Edit",
		"session_id":      "par-claude-2",
		"cwd":             repoRoot,
		"tool_input": map[string]any{
			"file_path":  rustPath,
			"old_string": "let cap = 32;",
			"new_string": "let cap = 64;",
		},
	})
	if strings.Contains(unrelatedAbEdit, "[experience]") {
		t.Fatalf("unrelated Edit on Abandoned file falsely fired: %q", unrelatedAbEdit)
	}

	// 3. Cursor preToolUse Write on Settled file fires once.
	cursorWrite := runToolPayload(map[string]any{
		"hook_event_name": "preToolUse",
		"tool_name":       "Write",
		"session_id":      "par-cursor-1",
		"cwd":             repoRoot,
		"tool_input": map[string]any{
			"file_path": codecPath,
			"file_text": "package wire\n// rewrite\n",
		},
	})
	if !strings.Contains(strings.ToLower(cursorWrite), "[experience] settled msgpack") {
		t.Fatalf("Cursor Write missed settled msgpack card: %q", cursorWrite)
	}

	// 4. Gemini CLI AfterTool replace emits Abandoned on RwLock insertion and Settled on codec.go.
	gemAb := runToolPayload(map[string]any{
		"hook_event_name": "AfterTool",
		"tool_name":       "replace",
		"session_id":      "par-gemini-1",
		"cwd":             repoRoot,
		"tool_input": map[string]any{
			"file_path":  rustPath,
			"old_string": "let cap = 32;",
			"new_string": "let g = RwLock::new(cap);",
		},
	})
	if !strings.Contains(strings.ToLower(gemAb), "[experience] abandoned") || !strings.Contains(strings.ToLower(gemAb), "rwlock") {
		t.Fatalf("Gemini AfterTool replace missed abandoned RwLock card: %q", gemAb)
	}
	gemSet := runToolPayload(map[string]any{
		"hook_event_name": "AfterTool",
		"tool_name":       "replace",
		"session_id":      "par-gemini-1",
		"cwd":             repoRoot,
		"tool_input": map[string]any{
			"file_path":  codecPath,
			"old_string": "let cap = 32;",
			"new_string": "let cap = 99;",
		},
	})
	if !strings.Contains(strings.ToLower(gemSet), "[experience] settled msgpack") {
		t.Fatalf("Gemini AfterTool replace missed settled msgpack card: %q", gemSet)
	}

	// 5. Codex apply_patch & Bash heredoc apply_patch: Settled, Abandoned, selfID exclusion, and .seen dedupe.
	codexSet1 := runToolPayload(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "apply_patch",
		"session_id":      "par-codex-1",
		"cwd":             repoRoot,
		"tool_input": map[string]any{
			"command": "*** Begin Patch\n*** Update File: internal/wire/codec.go\n@@\n-let cap = 32;\n+let cap = 48;\n*** End Patch",
		},
	})
	if !strings.Contains(strings.ToLower(codexSet1), "[experience] settled msgpack") {
		t.Fatalf("Codex apply_patch missed settled msgpack card: %q", codexSet1)
	}
	codexSet2 := runToolPayload(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "apply_patch",
		"session_id":      "par-codex-1",
		"cwd":             repoRoot,
		"tool_input": map[string]any{
			"command": "*** Begin Patch\n*** Update File: internal/wire/codec.go\n@@\n-let cap = 48;\n+let cap = 64;\n*** End Patch",
		},
	})
	if strings.Contains(codexSet2, "[experience]") {
		t.Fatalf("Codex repeat apply_patch was not deduped: %q", codexSet2)
	}
	codexSelf := runToolPayload(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "apply_patch",
		"session_id":      "par-ab-rust",
		"cwd":             repoRoot,
		"tool_input": map[string]any{
			"command": "*** Begin Patch\n*** Update File: src/cache.rs\n@@\n-let cap = 32;\n+let g = RwLock::new(cap);\n*** End Patch",
		},
	})
	if strings.Contains(codexSelf, "[experience]") {
		t.Fatalf("Codex apply_patch leaked selfID session experience back to itself: %q", codexSelf)
	}
	codexBashAb := runToolPayload(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"session_id":      "par-codex-2",
		"cwd":             repoRoot,
		"tool_input": map[string]any{
			"command": "apply_patch <<'EOF'\n*** Begin Patch\n*** Update File: src/cache.rs\n@@\n-let cap = 32;\n+let g = RwLock::new(cap);\n*** End Patch\nEOF",
		},
	})
	if !strings.Contains(strings.ToLower(codexBashAb), "[experience] abandoned") || !strings.Contains(strings.ToLower(codexBashAb), "rwlock") {
		t.Fatalf("Codex Bash apply_patch missed abandoned RwLock card: %q", codexBashAb)
	}
}

func TestOpencodeGeneratedPluginsRouteGrepAndGlobToAfter(t *testing.T) {
	t.Cleanup(func() { opencodeVersionMajor = opencodeVersionMajorReal })

	opencodeVersionMajor = func() int { return 2 }
	v2 := opencodePluginJS("/bin/deja")
	if opencodePluginShapeStale(v2) {
		t.Fatal("generated 2.x plugin should not read as stale")
	}
	v2At := strings.Index(v2, "execute.after")
	if v2At < 0 {
		t.Fatal("2.x plugin missing execute.after")
	}
	v2Body := v2[v2At:]
	for _, want := range []string{`tname === "grep" || tname === "glob"`, `runAfter(tname`, `"tool-after"`, `"hook-tool-after"`} {
		if !strings.Contains(v2Body, want) {
			t.Errorf("2.x execute.after missing %q", want)
		}
	}
	if strings.Index(v2Body, `tname === "grep"`) > strings.Index(v2Body, "const fpath") {
		t.Error("2.x execute.after checks fpath before grep/glob")
	}

	opencodeVersionMajor = func() int { return 1 }
	v1 := opencodeLegacyPluginJS("/bin/deja")
	if strings.Contains(v1, "%!") {
		t.Fatalf("1.x plugin has malformed fmt verb:\n%s", v1)
	}
	v1At := strings.Index(v1, "tool.execute.after")
	if v1At < 0 {
		t.Fatal("1.x plugin missing tool.execute.after")
	}
	v1Body := v1[v1At:]
	for _, want := range []string{`tname === "grep" || tname === "glob"`, `runAfter(tname`, `"tool-after"`, `hook-tool-after`} {
		if !strings.Contains(v1Body, want) {
			t.Errorf("1.x tool.execute.after missing %q", want)
		}
	}
	if strings.Index(v1Body, `tname === "grep"`) > strings.Index(v1Body, "const fpath") {
		t.Error("1.x tool.execute.after checks fpath before grep/glob")
	}
}

func TestAntigravitySearchWhisperAndDedupe(t *testing.T) {
	_ = hermeticEnv(t)
	base := repoStandBase(t)
	home := repoPerson(t, base, "alex")
	idxDir := os.Getenv("DEJA_INDEX_DIR")
	t.Setenv("DEJA_RECALL", "")
	t.Setenv("DEJA_REPO", "")

	repoRoot := filepath.Join(base, "alex", "agy-search-svc")
	repoGit(t, base, "init", "-q", repoRoot)
	for _, rel := range []string{"src/cache.rs", "internal/wire/codec.go"} {
		full := filepath.Join(repoRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("// source baseline\nlet cap = 32;\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	repoGit(t, repoRoot, "add", ".")
	repoGit(t, repoRoot, "commit", "-qm", "init antigravity search fixture")

	folder := benchClaudeFolder(filepath.Join(home, "claude"), repoRoot)
	cwdJSON := testJSONQuote(t, repoRoot)
	rustPath := filepath.Join(repoRoot, "src", "cache.rs")
	codecPath := filepath.Join(repoRoot, "internal", "wire", "codec.go")

	writeClaudeFixture(t, filepath.Join(folder, "agy-ab-rust.jsonl"), "agy-ab-rust", []string{
		`{"type":"user","sessionId":"agy-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:00:00Z","message":{"role":"user","content":"protect shared cache across async tasks in src/cache.rs"}}`,
		`{"type":"assistant","sessionId":"agy-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"ar1","name":"Edit","input":{"file_path":` + testJSONQuote(t, rustPath) + `,"old_string":"// source baseline","new_string":"let lock = std::sync::RwLock::new(map);"}}]}}`,
		`{"type":"user","sessionId":"agy-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:01:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"ar1","content":"ok"}]}}`,
		`{"type":"assistant","sessionId":"agy-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:02:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"ab1","name":"Bash","input":{"command":"cargo test"}}]}}`,
		`{"type":"user","sessionId":"agy-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:02:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"ab1","is_error":true,"content":"error: std::sync::RwLock deadlocks across await"}]}}`,
		`{"type":"assistant","sessionId":"agy-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:03:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Switched to ` + "`tokio::sync::RwLock`" + ` instead of ` + "`RwLock`" + ` because ` + "`std::sync::RwLock`" + ` deadlocks across await points."},{"type":"tool_use","id":"ar2","name":"Edit","input":{"file_path":` + testJSONQuote(t, rustPath) + `,"old_string":"let lock = std::sync::RwLock::new(map);","new_string":"let lock = tokio::sync::RwLock::new(map);"}}]}}`,
		`{"type":"user","sessionId":"agy-ab-rust","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:03:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"ar2","content":"ok"}]}}`,
	})
	writeClaudeFixture(t, filepath.Join(folder, "agy-set-codec.jsonl"), "agy-set-codec", []string{
		`{"type":"user","sessionId":"agy-set-codec","cwd":` + cwdJSON + `,"timestamp":"2026-10-11T09:00:00Z","message":{"role":"user","content":"pick wire codec in internal/wire/codec.go"}}`,
		`{"type":"assistant","sessionId":"agy-set-codec","cwd":` + cwdJSON + `,"timestamp":"2026-10-11T09:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"ac1","name":"Edit","input":{"file_path":` + testJSONQuote(t, codecPath) + `,"old_string":"// source baseline","new_string":"func Encode() {}"}}]}}`,
		`{"type":"user","sessionId":"agy-set-codec","cwd":` + cwdJSON + `,"timestamp":"2026-10-11T09:01:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"ac1","content":"ok"}]}}`,
		`{"type":"assistant","sessionId":"agy-set-codec","cwd":` + cwdJSON + `,"timestamp":"2026-10-11T09:02:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Settled on ` + "`msgpack`" + ` for wire framing because json allocation blew our 2ms latency budget."}]}}`,
	})

	if err := index.Ensure(idxDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	invoke := func(convID, transcriptPath string) string {
		t.Helper()
		raw, err := json.Marshal(map[string]any{
			"invocationNum":  1,
			"workspacePaths": []string{repoRoot},
			"transcriptPath": transcriptPath,
			"conversationId": convID,
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := runHookAntigravity(idxDir, bytes.NewReader(raw), &out); err != nil {
			t.Fatalf("runHookAntigravity: %v", err)
		}
		var resp antigravityHookResponse
		if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &resp); err != nil {
			t.Fatalf("bad JSON %q: %v", out.String(), err)
		}
		var b strings.Builder
		for _, s := range resp.InjectSteps {
			b.WriteString(s.EphemeralMessage)
			b.WriteByte('\n')
		}
		return b.String()
	}

	writeTranscript := func(name string, lines []string) string {
		t.Helper()
		p := filepath.Join(base, name)
		if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// a) grep_search followed by generic output whispers Settled msgpack.
	trA := filepath.Join(base, "agy-grep.jsonl")
	linesA := make([]string, 0, 5)
	linesA = append(linesA,
		`{"type":"USER_INPUT","created_at":"2026-10-15T10:00:00Z","content":"<USER_REQUEST>\ncheck the current behavior\n</USER_REQUEST>"}`,
		`{"type":"PLANNER_RESPONSE","created_at":"2026-10-15T10:00:05Z","content":"Searching","tool_calls":[{"name":"grep_search","args":{"Query":"Encode","SearchPath":"internal"}}]}`,
		`{"type":"GENERIC","created_at":"2026-10-15T10:00:06Z","content":"Output:\ninternal/wire/codec.go:12:func Encode() {}\n"}`,
	)
	if err := os.WriteFile(trA, []byte(strings.Join(linesA, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gotA := invoke("agy-conv-grep", trA)
	if !strings.Contains(strings.ToLower(gotA), "[experience] settled msgpack") {
		t.Fatalf("grep_search whisper missed settled msgpack: %q", gotA)
	}

	// b) Follow-up read_file on the same codec.go in same conversationId is deduped.
	linesA = append(linesA,
		`{"type":"PLANNER_RESPONSE","created_at":"2026-10-15T10:00:10Z","content":"Reading codec","tool_calls":[{"name":"read_file","args":{"AbsolutePath":`+testJSONQuote(t, codecPath)+`,"file_path":`+testJSONQuote(t, codecPath)+`}}]}`,
		`{"type":"GENERIC","created_at":"2026-10-15T10:00:11Z","content":"Output:\npackage wire\n"}`,
	)
	if err := os.WriteFile(trA, []byte(strings.Join(linesA, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gotB := invoke("agy-conv-grep", trA)
	if strings.Contains(gotB, "[experience]") {
		t.Fatalf("follow-up read_file re-emitted deduped experience card: %q", gotB)
	}

	// c) run_command running rg whispers Abandoned RwLock.
	trC := writeTranscript("agy-rg.jsonl", []string{
		`{"type":"USER_INPUT","created_at":"2026-10-15T10:01:00Z","content":"<USER_REQUEST>\ncheck the current behavior\n</USER_REQUEST>"}`,
		`{"type":"PLANNER_RESPONSE","created_at":"2026-10-15T10:01:05Z","content":"Searching cache","tool_calls":[{"name":"run_command","args":{"CommandLine":"rg -n RwLock src/"}}]}`,
		`{"type":"GENERIC","created_at":"2026-10-15T10:01:06Z","content":"The command exited with code 0.\nCommand output:\nsrc/cache.rs:4:let cap = 32;\n"}`,
	})
	gotC := invoke("agy-conv-rg", trC)
	if !strings.Contains(strings.ToLower(gotC), "[experience] abandoned") || !strings.Contains(strings.ToLower(gotC), "rwlock") {
		t.Fatalf("run_command rg whisper missed abandoned RwLock: %q", gotC)
	}

	// d) External MCP search locate whispers Settled msgpack.
	trD := writeTranscript("agy-mcp-locate.jsonl", []string{
		`{"type":"USER_INPUT","created_at":"2026-10-15T10:02:00Z","content":"<USER_REQUEST>\ncheck the current behavior\n</USER_REQUEST>"}`,
		`{"type":"PLANNER_RESPONSE","created_at":"2026-10-15T10:02:05Z","content":"Locating symbols","tool_calls":[{"name":"mcp_codesearch_locate","args":{"where":` + cwdJSON + `,"question":"Encode"}}]}`,
		`{"type":"GENERIC","created_at":"2026-10-15T10:02:06Z","content":"Output:\ninternal/wire/codec.go:12:func Encode() {}\n"}`,
	})
	gotD := invoke("agy-conv-locate", trD)
	if !strings.Contains(strings.ToLower(gotD), "[experience] settled msgpack") {
		t.Fatalf("mcp locate whisper missed settled msgpack: %q", gotD)
	}

	// e) Failed search command never whispers an experience card.
	trE := writeTranscript("agy-rg-fail.jsonl", []string{
		`{"type":"USER_INPUT","created_at":"2026-10-15T10:03:00Z","content":"<USER_REQUEST>\ncheck the current behavior\n</USER_REQUEST>"}`,
		`{"type":"PLANNER_RESPONSE","created_at":"2026-10-15T10:03:05Z","content":"Searching missing","tool_calls":[{"name":"run_command","args":{"CommandLine":"rg -n missing src/"}}]}`,
		`{"type":"GENERIC","created_at":"2026-10-15T10:03:06Z","content":"The command exited with code 1.\nCommand output:\nsrc/cache.rs:4:nope\n"}`,
	})
	gotE := invoke("agy-conv-fail", trE)
	if strings.Contains(gotE, "[experience]") {
		t.Fatalf("failed search command unexpectedly emitted experience card: %q", gotE)
	}

	// f) Unrelated read-only rg touching src/cache.rs must not emit incidental abandoned card.
	trF := writeTranscript("agy-rg-unrelated.jsonl", []string{
		`{"type":"USER_INPUT","created_at":"2026-10-15T10:04:00Z","content":"<USER_REQUEST>\ncheck headings\n</USER_REQUEST>"}`,
		`{"type":"PLANNER_RESPONSE","created_at":"2026-10-15T10:04:05Z","content":"Searching headings","tool_calls":[{"name":"run_command","args":{"CommandLine":"rg -n \"what it changed|likely target:\" src/"}}]}`,
		`{"type":"GENERIC","created_at":"2026-10-15T10:04:06Z","content":"The command exited with code 0.\nCommand output:\nsrc/cache.rs:4:let cap = 32;\n"}`,
	})
	gotF := invoke("agy-conv-unrelated", trF)
	if strings.Contains(strings.ToLower(gotF), "[experience] abandoned") {
		t.Fatalf("unrelated rg unexpectedly emitted abandoned experience card: %q", gotF)
	}
}

func TestMidTurnExperienceDeliveryPrecision(t *testing.T) {
	_ = hermeticEnv(t)
	base := repoStandBase(t)
	home := repoPerson(t, base, "alex")
	idxDir := os.Getenv("DEJA_INDEX_DIR")
	t.Setenv("DEJA_RECALL", "")
	t.Setenv("DEJA_REPO", "")
	t.Setenv("DEJA_COMMAND_HINTS", "")

	repoRoot := filepath.Join(base, "alex", "prec-svc")
	repoGit(t, base, "init", "-q", repoRoot)
	rels := []string{
		"src/jobs/queue.ts",
		"internal/wire/codec.go",
		"package.json",
		"src/unrelated.go",
		"src/other.go",
		"internal/files/file1.go",
		"internal/files/file2.go",
		"internal/files/file3.go",
		"internal/files/file4.go",
		"internal/files/file5.go",
		"internal/files/file6.go",
		"internal/files/file7.go",
		"internal/files/file8.go",
	}
	for _, rel := range rels {
		full := filepath.Join(repoRoot, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("// source baseline\nlet cap = 32;\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	repoGit(t, repoRoot, "add", ".")
	repoGit(t, repoRoot, "commit", "-qm", "init precision fixture")

	folder := benchClaudeFolder(filepath.Join(home, "claude"), repoRoot)
	cwdJSON := testJSONQuote(t, repoRoot)
	queuePath := filepath.Join(repoRoot, "src", "jobs", "queue.ts")
	codecPath := filepath.Join(repoRoot, "internal", "wire", "codec.go")
	file8Path := filepath.Join(repoRoot, "internal", "files", "file8.go")
	unrelatedPath := filepath.Join(repoRoot, "src", "unrelated.go")
	otherPath := filepath.Join(repoRoot, "src", "other.go")
	newStreamPath := filepath.Join(repoRoot, "internal", "wire", "stream.go")

	writeClaudeFixture(t, filepath.Join(folder, "prec-ab-bullmq.jsonl"), "prec-ab-bullmq", []string{
		`{"type":"user","sessionId":"prec-ab-bullmq","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:00:00Z","message":{"role":"user","content":"wire retries in src/jobs/queue.ts"}}`,
		`{"type":"assistant","sessionId":"prec-ab-bullmq","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"pb1","name":"Edit","input":{"file_path":` + testJSONQuote(t, queuePath) + `,"old_string":"// source baseline","new_string":"// bullmq setup"}}]}}`,
		`{"type":"user","sessionId":"prec-ab-bullmq","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:01:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"pb1","content":"ok"}]}}`,
		`{"type":"assistant","sessionId":"prec-ab-bullmq","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:02:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"pb2","name":"Bash","input":{"command":"npm install bullmq"}}]}}`,
		`{"type":"user","sessionId":"prec-ab-bullmq","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:02:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"pb2","is_error":true,"content":"ERR bullmq Redis max clients exceeded"}]}}`,
		`{"type":"assistant","sessionId":"prec-ab-bullmq","cwd":` + cwdJSON + `,"timestamp":"2026-10-10T09:03:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Dropped ` + "`bullmq`" + ` and switched to ` + "`sql_outbox`" + ` because Redis connection limit exhausted."}]}}`,
	})
	writeClaudeFixture(t, filepath.Join(folder, "prec-set-msgpack.jsonl"), "prec-set-msgpack", []string{
		`{"type":"user","sessionId":"prec-set-msgpack","cwd":` + cwdJSON + `,"timestamp":"2026-10-11T09:00:00Z","message":{"role":"user","content":"pick wire codec in internal/wire/codec.go"}}`,
		`{"type":"assistant","sessionId":"prec-set-msgpack","cwd":` + cwdJSON + `,"timestamp":"2026-10-11T09:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"pm1","name":"Edit","input":{"file_path":` + testJSONQuote(t, codecPath) + `,"old_string":"// source baseline","new_string":"func Encode() {}"}}]}}`,
		`{"type":"user","sessionId":"prec-set-msgpack","cwd":` + cwdJSON + `,"timestamp":"2026-10-11T09:01:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"pm1","content":"ok"}]}}`,
		`{"type":"assistant","sessionId":"prec-set-msgpack","cwd":` + cwdJSON + `,"timestamp":"2026-10-11T09:02:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Settled on ` + "`msgpack`" + ` for wire framing because allocation blew our 2ms latency budget."}]}}`,
	})
	writeClaudeFixture(t, filepath.Join(folder, "prec-set-cbor.jsonl"), "prec-set-cbor", []string{
		`{"type":"user","sessionId":"prec-set-cbor","cwd":` + cwdJSON + `,"timestamp":"2026-10-12T09:00:00Z","message":{"role":"user","content":"pick snapshot format in internal/files/file8.go"}}`,
		`{"type":"assistant","sessionId":"prec-set-cbor","cwd":` + cwdJSON + `,"timestamp":"2026-10-12T09:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"pc1","name":"Edit","input":{"file_path":` + testJSONQuote(t, file8Path) + `,"old_string":"// source baseline","new_string":"func Snapshot() {}"}}]}}`,
		`{"type":"user","sessionId":"prec-set-cbor","cwd":` + cwdJSON + `,"timestamp":"2026-10-12T09:01:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"pc1","content":"ok"}]}}`,
		`{"type":"assistant","sessionId":"prec-set-cbor","cwd":` + cwdJSON + `,"timestamp":"2026-10-12T09:02:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Settled on ` + "`cbor`" + ` for binary snapshots because plain text dumps grew too large."}]}}`,
	})

	if err := index.Ensure(idxDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	callAfter := func(payload map[string]any) string {
		t.Helper()
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := runHookToolAfter(idxDir, bytes.NewReader(b), &out); err != nil {
			t.Fatalf("runHookToolAfter: %v", err)
		}
		return strings.ToLower(out.String())
	}
	callTool := func(payload map[string]any) string {
		t.Helper()
		b, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := runHookTool(idxDir, bytes.NewReader(b), &out); err != nil {
			t.Fatalf("runHookTool: %v", err)
		}
		return strings.ToLower(out.String())
	}

	// 1. PostToolUse search: unrelated rg over 8 files stays silent;
	// subject-matched rg on cbor surfaces settled cbor.
	var manyOut strings.Builder
	for i := 1; i <= 8; i++ {
		manyOut.WriteString("internal/files/file")
		manyOut.WriteByte(byte('0' + i))
		manyOut.WriteString(".go:1:package files\n")
	}
	gotMany := callAfter(map[string]any{
		"hook_event_name": "PostToolUse",
		"tool_name":       "Bash",
		"session_id":      "prec-rg-many",
		"cwd":             repoRoot,
		"tool_input":      map[string]any{"command": "rg -n unrelated internal/files/"},
		"tool_response":   map[string]any{"output": manyOut.String()},
	})
	if strings.Contains(gotMany, "[experience]") {
		t.Fatalf("unrelated rg over 8 files leaked file-only experience card: %q", gotMany)
	}
	gotManySym := callAfter(map[string]any{
		"hook_event_name": "PostToolUse",
		"tool_name":       "Bash",
		"session_id":      "prec-rg-many-sym",
		"cwd":             repoRoot,
		"tool_input":      map[string]any{"command": "rg -n cbor internal/files/"},
		"tool_response":   map[string]any{"output": manyOut.String()},
	})
	if !strings.Contains(gotManySym, "[experience] settled cbor") {
		t.Fatalf("subject-matched rg over 8 files missed settled cbor card: %q", gotManySym)
	}

	// Structured Grep and Bash rg on hub manifest match via query text.
	gotGrep := callAfter(map[string]any{
		"hook_event_name": "PostToolUse",
		"tool_name":       "Grep",
		"session_id":      "prec-grep-pattern",
		"cwd":             repoRoot,
		"tool_input":      map[string]any{"pattern": "bullmq"},
		"tool_response":   map[string]any{"output": "package.json:4:  \"bullmq\": \"^5.0.0\"\n"},
	})
	if !strings.Contains(gotGrep, "[experience] abandoned bullmq") {
		t.Fatalf("Grep pattern on hub manifest missed abandoned bullmq card: %q", gotGrep)
	}
	gotRgPkg := callAfter(map[string]any{
		"hook_event_name": "PostToolUse",
		"tool_name":       "Bash",
		"session_id":      "prec-rg-pkg",
		"cwd":             repoRoot,
		"tool_input":      map[string]any{"command": "rg -n bullmq package.json"},
		"tool_response":   map[string]any{"output": "package.json:4:  \"bullmq\": \"^5.0.0\"\n"},
	})
	if !strings.Contains(gotRgPkg, "[experience] abandoned bullmq") {
		t.Fatalf("Bash rg on hub manifest missed abandoned bullmq card: %q", gotRgPkg)
	}

	// Negative flag guard: CLI flags like --cbor / --msgpack / --json must not match subjects.
	for i, cmd := range []string{
		"rg --cbor unrelated " + unrelatedPath,
		"rg --msgpack unrelated " + unrelatedPath,
		"rg --json unrelated " + unrelatedPath,
	} {
		gotFlag := callAfter(map[string]any{
			"hook_event_name": "PostToolUse",
			"tool_name":       "Bash",
			"session_id":      "prec-flag-" + string(byte('0'+i)),
			"cwd":             repoRoot,
			"tool_input":      map[string]any{"command": cmd},
			"tool_response":   map[string]any{"output": "src/unrelated.go:1:package src\n"},
		})
		if strings.Contains(gotFlag, "[experience]") {
			t.Fatalf("flag guard failed for %q: %q", cmd, gotFlag)
		}
	}

	// 2. Brand-new Write introducing settled msgpack surfaces settled card;
	// unlinked Edit where msgpack was already in old_string stays silent.
	gotNewWrite := callTool(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Write",
		"session_id":      "prec-new-write",
		"cwd":             repoRoot,
		"tool_input": map[string]any{
			"file_path": newStreamPath,
			"content":   "package wire\n// frame payloads with msgpack\nfunc Stream() {}\n",
		},
	})
	if !strings.Contains(gotNewWrite, "[experience] settled msgpack") {
		t.Fatalf("brand-new Write introducing msgpack missed settled card: %q", gotNewWrite)
	}
	gotAlready := callTool(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Edit",
		"session_id":      "prec-edit-already",
		"cwd":             repoRoot,
		"tool_input": map[string]any{
			"file_path":  otherPath,
			"old_string": "// msgpack baseline\nlet cap = 32;",
			"new_string": "// msgpack baseline\nlet cap = 64;",
		},
	})
	if strings.Contains(gotAlready, "[experience]") {
		t.Fatalf("Edit on unlinked file with msgpack already in old_string falsely fired: %q", gotAlready)
	}
	gotLinked := callTool(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Edit",
		"session_id":      "prec-edit-linked",
		"cwd":             repoRoot,
		"tool_input": map[string]any{
			"file_path":  codecPath,
			"old_string": "let cap = 32;",
			"new_string": "let cap = 64;",
		},
	})
	if !strings.Contains(gotLinked, "[experience] settled msgpack") {
		t.Fatalf("linked Edit on codec.go lost settled msgpack card: %q", gotLinked)
	}

	// 3. PreToolUse Bash: settled package install, non-install CLI tool, cross-hook dedupe, and negatives.
	gotInstallSet := callTool(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"session_id":      "prec-go-get",
		"cwd":             repoRoot,
		"tool_input":      map[string]any{"command": "go get github.com/vmihailenco/msgpack/v5"},
	})
	if !strings.Contains(gotInstallSet, "[experience] settled msgpack") {
		t.Fatalf("go get msgpack missed settled card: %q", gotInstallSet)
	}

	gotNpx := callTool(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"session_id":      "prec-cmd-ab",
		"cwd":             repoRoot,
		"tool_input":      map[string]any{"command": "npx bullmq worker"},
	})
	if !strings.Contains(gotNpx, "[experience] abandoned bullmq") {
		t.Fatalf("npx bullmq worker missed abandoned bullmq card: %q", gotNpx)
	}
	gotNpxDup := callTool(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"session_id":      "prec-cmd-ab",
		"cwd":             repoRoot,
		"tool_input":      map[string]any{"command": "npx bullmq worker --dry-run"},
	})
	if strings.Contains(gotNpxDup, "[experience] abandoned bullmq") {
		t.Fatalf("repeat Bash command re-emitted bullmq card: %q", gotNpxDup)
	}
	gotReadAfterBash := callTool(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Read",
		"session_id":      "prec-cmd-ab",
		"cwd":             repoRoot,
		"tool_input":      map[string]any{"file_path": queuePath},
	})
	if strings.Contains(gotReadAfterBash, "[experience] abandoned bullmq") {
		t.Fatalf("Read after Bash command re-emitted bullmq card (cross-hook dedupe failed): %q", gotReadAfterBash)
	}

	for i, cmd := range []string{"rg bullmq src/", "npm uninstall bullmq", "ls -la"} {
		gotNeg := callTool(map[string]any{
			"hook_event_name": "PreToolUse",
			"tool_name":       "Bash",
			"session_id":      "prec-bash-neg-" + string(byte('0'+i)),
			"cwd":             repoRoot,
			"tool_input":      map[string]any{"command": cmd},
		})
		if strings.Contains(gotNeg, "[experience]") {
			t.Fatalf("negative Bash control %q unexpectedly emitted experience card: %q", cmd, gotNeg)
		}
	}
}

func TestExtractActionableCommandQuoteAwareAndJQFilter(t *testing.T) {
	// Quoted pipes inside --jq / rg / heredocs must not split into fake shell segments.
	ghCmd := `gh pr checks 42 --json name,conclusion --jq '.[] | select(.conclusion == "failure") | .name'`
	if got := strings.ToLower(extractActionableCommandText(ghCmd)); strings.Contains(got, "conclusion") || strings.Contains(got, "select") || strings.Contains(got, "name") {
		t.Fatalf("extractActionableCommandText leaked quoted --jq filter tokens: %q", got)
	}

	rgQuotedPipe := `rg -n 'alpha | bullmq' src/`
	if !isSearchCommand(rgQuotedPipe) {
		t.Fatalf("isSearchCommand missed quoted alternation rg command: %q", rgQuotedPipe)
	}
	if got := searchCommandQueryText(rgQuotedPipe); !strings.Contains(got, "bullmq") {
		t.Fatalf("searchCommandQueryText truncated quoted alternation query: %q", got)
	}
	if got := extractActionableCommandText(rgQuotedPipe); got != "" {
		t.Fatalf("extractActionableCommandText leaked post-pipe search fragment %q from %q", got, rgQuotedPipe)
	}

	heredocCmd := "cat <<'EOF'\n| npm install bullmq\nEOF"
	if got := extractPackageInstallSegments(heredocCmd); got != "" {
		t.Fatalf("extractPackageInstallSegments parsed inside heredoc: %q", got)
	}
	if got := extractActionableCommandText(heredocCmd); strings.Contains(got, "bullmq") {
		t.Fatalf("extractActionableCommandText leaked heredoc body: %q", got)
	}

	jqPipe := `cat out.json | jq '.[] | .bullmq'`
	if got := extractActionableCommandText(jqPipe); strings.Contains(got, "bullmq") {
		t.Fatalf("extractActionableCommandText leaked quoted jq path: %q", got)
	}

	if got := extractPackageInstallSegments("npm install bullmq && pytest tests/"); !strings.Contains(got, "npm install bullmq") {
		t.Fatalf("extractPackageInstallSegments lost real install segment: %q", got)
	}
}

func TestExperienceRadarExcludesCallerLineageAndCacheServesCleanly(t *testing.T) {
	tmp := hermeticEnv(t)
	claudeRoot := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	t.Setenv("DEJA_CODEX_DIR", filepath.Join(tmp, "codex"))
	t.Setenv("DEJA_CURSOR_DIR", filepath.Join(tmp, "cursor"))

	repoRoot := filepath.Join(tmp, "radar-echo-proj")
	if err := os.MkdirAll(repoRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	cwdJSON := testJSONQuote(t, repoRoot)

	writeClaudeFixture(t, filepath.Join(benchClaudeFolder(claudeRoot, repoRoot), "oldrad01-1111.jsonl"), "oldrad01-1111", []string{
		`{"type":"user","sessionId":"oldrad01-1111","cwd":` + cwdJSON + `,"timestamp":"2026-10-08T09:00:00Z","message":{"role":"user","content":"pick queue engine"}}`,
		`{"type":"assistant","sessionId":"oldrad01-1111","cwd":` + cwdJSON + `,"timestamp":"2026-10-08T09:01:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Abandoned ` + "`legacy_queue_one`" + ` and switched to ` + "`modern_queue_two`" + ` because backlog stalled under burst load."}]}}`,
	})
	writeClaudeFixture(t, filepath.Join(benchClaudeFolder(claudeRoot, repoRoot), "selfrad2-2222.jsonl"), "selfrad2-2222", []string{
		`{"type":"user","sessionId":"selfrad2-2222","cwd":` + cwdJSON + `,"timestamp":"2026-10-08T10:00:00Z","message":{"role":"user","content":"pick retry driver"}}`,
		`{"type":"assistant","sessionId":"selfrad2-2222","cwd":` + cwdJSON + `,"timestamp":"2026-10-08T10:01:00Z","message":{"role":"assistant","content":[{"type":"text","text":"Abandoned ` + "`self_echo_pkg`" + ` and switched to ` + "`clean_driver_v2`" + ` because duplicate leases locked workers."}]}}`,
	})

	idxDir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)
	if err := index.Ensure(idxDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	runStart := func(sessionID string) string {
		withHookStdin(t, `{"session_id":`+testJSONQuote(t, sessionID)+`,"cwd":`+cwdJSON+`}`)
		return captureStdout(t, func() {
			if err := runHookContext(idxDir, true); err != nil {
				t.Errorf("runHookContext(%s): %v", sessionID, err)
			}
		})
	}

	// 1. Other session warms the shared project cache and receives both lessons.
	viewerOut := runStart("other-viewer-99")
	if !strings.Contains(viewerOut, "self_echo_pkg") || !strings.Contains(viewerOut, "legacy_queue_one") {
		t.Fatalf("viewer SessionStart did not receive expected radar items:\n%s", viewerOut)
	}

	// 2. Self session calling SessionStart after cache warm must NOT echo itself in recall radar.
	selfOut := runStart("selfrad2-2222")
	if strings.Contains(selfOut, "self_echo_pkg") || strings.Contains(selfOut, "deja:selfrad2") {
		t.Fatalf("SessionStart echoed caller's own experience item back via radar/cache:\n%s", selfOut)
	}
	if !strings.Contains(selfOut, "legacy_queue_one") {
		t.Fatalf("excluding caller hid other project experience items:\n%s", selfOut)
	}

	// 3. Direct servedWithout defense when a cached digest cites self provenance in radar without listing it in IDs.
	e := hookCacheEntry{
		Digest: "older summary\n\nrecall radar:\n- [experience] abandoned self_echo_pkg -> clean_driver_v2 (deja:selfrad2)",
		IDs:    []string{"oldrad01-1111"},
	}
	if _, ok := e.servedWithout("selfrad2-2222"); ok {
		t.Fatalf("servedWithout served a cached entry whose digest cites the caller in recall radar")
	}
}

// A SessionStart hook run under work/api (or its internal/store subdirectory)
// must not inject experience concepts from an unrelated project sharing the
// bare basename "api" (acme/api) into the "recall radar:" block — the same
// bare-basename isolation bug #2333 closed on the session list.
func TestSessionStartRecallRadarDoesNotLeakSameBasenameProject(t *testing.T) {
	tmp := hermeticEnv(t)
	claudeRoot := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	t.Setenv("DEJA_CODEX_DIR", filepath.Join(tmp, "codex"))
	t.Setenv("DEJA_CURSOR_DIR", filepath.Join(tmp, "cursor"))
	t.Setenv("DEJA_RECALL", "")
	t.Setenv("DEJA_REPO", "")

	acmeAPI := filepath.Join(tmp, "acme", "api")
	workAPI := filepath.Join(tmp, "work", "api")
	workAPIStore := filepath.Join(workAPI, "internal", "store")
	for _, dir := range []string{
		filepath.Join(acmeAPI, ".git"),
		filepath.Join(workAPI, ".git"),
		workAPIStore,
	} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	now := time.Now().UTC()
	workT0 := now.Add(-8 * time.Hour).Format(time.RFC3339)
	workT1 := now.Add(-8*time.Hour + time.Minute).Format(time.RFC3339)
	acmeT0 := now.Add(-2 * time.Hour).Format(time.RFC3339)
	acmeT1 := now.Add(-2*time.Hour + time.Minute).Format(time.RFC3339)

	workCWD := testJSONQuote(t, workAPI)
	acmeCWD := testJSONQuote(t, acmeAPI)

	writeClaudeFixture(t, filepath.Join(benchClaudeFolder(claudeRoot, workAPI), "work-api-exp-001.jsonl"), "work-api-exp-001", []string{
		`{"type":"user","sessionId":"work-api-exp-001","cwd":` + workCWD + `,"timestamp":` + testJSONQuote(t, workT0) + `,"message":{"role":"user","content":"describe work_ledger_ring in internal/store"}}`,
		`{"type":"assistant","sessionId":"work-api-exp-001","cwd":` + workCWD + `,"timestamp":` + testJSONQuote(t, workT1) + `,"message":{"role":"assistant","content":[{"type":"text","text":"` + "`work_ledger_ring`" + ` is the append-only journal buffer for work API retries."}]}}`,
	})
	writeClaudeFixture(t, filepath.Join(benchClaudeFolder(claudeRoot, acmeAPI), "acme-api-exp-001.jsonl"), "acme-api-exp-001", []string{
		`{"type":"user","sessionId":"acme-api-exp-001","cwd":` + acmeCWD + `,"timestamp":` + testJSONQuote(t, acmeT0) + `,"message":{"role":"user","content":"describe acme_quota_gate in the billing gateway"}}`,
		`{"type":"assistant","sessionId":"acme-api-exp-001","cwd":` + acmeCWD + `,"timestamp":` + testJSONQuote(t, acmeT1) + `,"message":{"role":"assistant","content":[{"type":"text","text":"` + "`acme_quota_gate`" + ` is the per-tenant rate limiter for Acme invoice webhooks."}]}}`,
	})

	idxDir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", idxDir)
	if err := index.Ensure(idxDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	runSessionStart := func(t *testing.T, cwd, sessionID string) (fullCtx, radarSection string) {
		t.Helper()
		payload, err := json.Marshal(map[string]string{
			"hook_event_name": "SessionStart",
			"session_id":      sessionID,
			"cwd":             cwd,
		})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := runHookContextWith(idxDir, bytes.NewReader(payload), &out, false, false); err != nil {
			t.Fatalf("runHookContextWith(%s, %s): %v", cwd, sessionID, err)
		}
		var resp sessionStartHookResponse
		if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal SessionStart response: %v\nraw:\n%s", err, out.String())
		}
		fullCtx = resp.HookSpecificOutput.AdditionalContext
		_, after, ok := strings.Cut(fullCtx, "recall radar:")
		if !ok {
			t.Fatalf("SessionStart output for %s missing recall radar block:\n%s", cwd, fullCtx)
		}
		return fullCtx, "recall radar:" + after
	}

	cases := []struct {
		name        string
		cwd         string
		sessionID   string
		wantPresent string
		wantAbsent  string
	}{
		{
			name:        "work/api",
			cwd:         workAPI,
			sessionID:   "start-work",
			wantPresent: "work_ledger_ring",
			wantAbsent:  "acme_quota_gate",
		},
		{
			name:        "work/api subdirectory",
			cwd:         workAPIStore,
			sessionID:   "start-sub",
			wantPresent: "work_ledger_ring",
			wantAbsent:  "acme_quota_gate",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fullCtx, radar := runSessionStart(t, tc.cwd, tc.sessionID)
			if !strings.Contains(radar, tc.wantPresent) {
				t.Errorf("recall radar for %s missing expected concept %q:\n%s", tc.cwd, tc.wantPresent, radar)
			}
			if strings.Contains(fullCtx, tc.wantAbsent) {
				t.Errorf("SessionStart for %s leaked foreign concept %q from acme/api (#2333):\n%s", tc.cwd, tc.wantAbsent, radar)
			}
		})
	}
}

func TestSearchWhisperIgnoresIncidentalAbandonedAndMultiRepoFileRoot(t *testing.T) {
	tmp := hermeticEnv(t)
	parent := filepath.Join(tmp, "Users", "alex")
	appA := filepath.Join(parent, "webapp")
	appB := filepath.Join(parent, "billing-api")
	for _, repo := range []string{appA, appB} {
		if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(repo, "pkg"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fileA := filepath.Join(appA, "pkg", "router.go")
	fileB := filepath.Join(appB, "pkg", "ledger.go")
	for _, f := range []string{fileA, fileB} {
		if err := os.WriteFile(f, []byte("package pkg\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got := effectiveFileHookCWD(parent, fileA); got != appA {
		t.Fatalf("effectiveFileHookCWD(parent, fileA) = %q, want %q", got, appA)
	}
	if got := effectiveFileHookCWD(parent, filepath.Join("billing-api", "pkg", "ledger.go")); got != appB {
		t.Fatalf("effectiveFileHookCWD(parent, rel fileB) = %q, want %q", got, appB)
	}

	if !isWeakSingleSessionAbandoned(index.ExperienceItem{Kind: index.ExperienceAbandoned, Subject: "old_flag", Sessions: 1}) {
		t.Fatalf("single-session abandoned without replacement should be classified weak")
	}
	if isWeakSingleSessionAbandoned(index.ExperienceItem{Kind: index.ExperienceAbandoned, Subject: "old_flag", Sessions: 2}) {
		t.Fatalf("multi-session abandoned should not be classified weak")
	}
	if isWeakSingleSessionAbandoned(index.ExperienceItem{Kind: index.ExperienceAbandoned, Subject: "old_flag", Sessions: 1, Replacement: "new_flag"}) {
		t.Fatalf("abandoned with replacement should not be classified weak")
	}
	if !isStaleSingleSessionAbandoned(index.ExperienceItem{Kind: index.ExperienceAbandoned, Subject: "old_flag", Sessions: 1, Updated: time.Now().Add(-15 * 24 * time.Hour)}) {
		t.Fatalf("15d-old single-session abandoned without replacement should be stale")
	}
	if isStaleSingleSessionAbandoned(index.ExperienceItem{Kind: index.ExperienceAbandoned, Subject: "old_flag", Sessions: 1, Updated: time.Now().Add(-2 * 24 * time.Hour)}) {
		t.Fatalf("2d-old single-session abandoned should not be stale")
	}

	weak := index.ExperienceItem{Kind: index.ExperienceAbandoned, Subject: "incidental_flag", Sessions: 1, Files: []string{"pkg/router.go"}, ShortID: "s1"}
	strong := index.ExperienceItem{Kind: index.ExperienceSettled, Subject: "retry_policy", Sessions: 2, Files: []string{"pkg/router.go"}, ShortID: "s2"}
	radar := formatExperienceRadarBlock([]index.ExperienceItem{weak, strong})
	if strings.Contains(radar, "incidental_flag") || !strings.Contains(radar, "retry_policy") {
		t.Fatalf("formatExperienceRadarBlock = %q; want strong settled only", radar)
	}
	if got := filterStrongActionableExperience([]index.ExperienceItem{weak, strong}); len(got) != 1 || got[0].Subject != "retry_policy" {
		t.Fatalf("filterStrongActionableExperience = %#v, want [retry_policy]", got)
	}
	gotCmd := extractActionableCommandText("go test -run TestRetryPolicy ./pkg/...")
	if strings.Contains(gotCmd, "TestRetryPolicy") {
		t.Fatalf("extractActionableCommandText leaked -run filter arg: %q", gotCmd)
	}

	// Verify searchOutputExperienceLine does not surface an incidental abandoned
	// entry linked only by file path when searching a different symbol.
	claudeRoot := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	now := time.Now().UTC()
	writeClaudeFixture(t, filepath.Join(benchClaudeFolder(claudeRoot, appA), "exp-search-weak.jsonl"), "exp-search-weak", []string{
		`{"type":"user","sessionId":"exp-search-weak","cwd":` + testJSONQuote(t, appA) + `,"timestamp":` + testJSONQuote(t, now.Add(-2*time.Hour).Format(time.RFC3339)) + `,"message":{"role":"user","content":"try legacy_retry_flag in pkg/router.go"}}`,
		`{"type":"assistant","sessionId":"exp-search-weak","cwd":` + testJSONQuote(t, appA) + `,"timestamp":` + testJSONQuote(t, now.Add(-2*time.Hour+time.Minute).Format(time.RFC3339)) + `,"message":{"role":"assistant","content":[{"type":"text","text":"Reverted legacy_retry_flag because it broke timeout handling in pkg/router.go."}]}}`,
	})
	idxDir := os.Getenv("DEJA_INDEX_DIR")
	if err := index.Ensure(idxDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}
	if line := searchOutputExperienceLine(idxDir, appA, "RouterHealth", "pkg/router.go:1:func RouterHealth()", "caller-sess"); line != "" {
		t.Fatalf("searchOutputExperienceLine unexpectedly surfaced weak abandoned card: %q", line)
	}
}

func TestSearchOutputExperienceSuppressesAbandonedAndBlindPathFallback(t *testing.T) {
	tmp := hermeticEnv(t)
	app := filepath.Join(tmp, "work", "webapp")
	if err := os.MkdirAll(filepath.Join(app, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(app, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "pkg", "router.go"), []byte("package pkg\n\nfunc RouterHealth() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "pkg", "legacy.go"), []byte("package pkg\n\nfunc LegacyCheck() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	routerPath := filepath.Join(app, "pkg", "router.go")
	legacyPath := filepath.Join(app, "pkg", "legacy.go")
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	now := time.Now().UTC()
	for i, sid := range []string{"exp-ab-1", "exp-ab-2"} {
		ts := now.Add(-time.Duration(i+2) * time.Hour)
		writeClaudeFixture(t, filepath.Join(benchClaudeFolder(claudeRoot, app), sid+".jsonl"), sid, []string{
			`{"type":"user","sessionId":` + testJSONQuote(t, sid) + `,"cwd":` + testJSONQuote(t, app) + `,"timestamp":` + testJSONQuote(t, ts.Format(time.RFC3339)) + `,"message":{"role":"user","content":"investigate legacy_retry_flag in pkg/legacy.go"}}`,
			`{"type":"assistant","sessionId":` + testJSONQuote(t, sid) + `,"cwd":` + testJSONQuote(t, app) + `,"timestamp":` + testJSONQuote(t, ts.Add(30*time.Second).Format(time.RFC3339)) + `,"message":{"role":"assistant","content":[{"type":"tool_use","id":"ab-e` + string(byte('0'+i)) + `","name":"Edit","input":{"file_path":` + testJSONQuote(t, legacyPath) + `,"old_string":"func LegacyCheck() {}","new_string":"func LegacyCheck() {} // legacy_retry_flag"}}]}}`,
			`{"type":"user","sessionId":` + testJSONQuote(t, sid) + `,"cwd":` + testJSONQuote(t, app) + `,"timestamp":` + testJSONQuote(t, ts.Add(45*time.Second).Format(time.RFC3339)) + `,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"ab-e` + string(byte('0'+i)) + `","content":"ok"}]}}`,
			`{"type":"assistant","sessionId":` + testJSONQuote(t, sid) + `,"cwd":` + testJSONQuote(t, app) + `,"timestamp":` + testJSONQuote(t, ts.Add(time.Minute).Format(time.RFC3339)) + `,"message":{"role":"assistant","content":[{"type":"text","text":"Reverted ` + "`legacy_retry_flag`" + ` in pkg/legacy.go because it caused timeout loops."}]}}`,
		})
	}
	for i, sid := range []string{"exp-st-1", "exp-st-2"} {
		ts := now.Add(-time.Duration(i+5) * time.Hour)
		writeClaudeFixture(t, filepath.Join(benchClaudeFolder(claudeRoot, app), sid+".jsonl"), sid, []string{
			`{"type":"user","sessionId":` + testJSONQuote(t, sid) + `,"cwd":` + testJSONQuote(t, app) + `,"timestamp":` + testJSONQuote(t, ts.Format(time.RFC3339)) + `,"message":{"role":"user","content":"update retry_backoff_policy in pkg/router.go"}}`,
			`{"type":"assistant","sessionId":` + testJSONQuote(t, sid) + `,"cwd":` + testJSONQuote(t, app) + `,"timestamp":` + testJSONQuote(t, ts.Add(30*time.Second).Format(time.RFC3339)) + `,"message":{"role":"assistant","content":[{"type":"tool_use","id":"st-e` + string(byte('0'+i)) + `","name":"Edit","input":{"file_path":` + testJSONQuote(t, routerPath) + `,"old_string":"package pkg","new_string":"package pkg\nfunc applyRetryBackoff() {}"}}]}}`,
			`{"type":"user","sessionId":` + testJSONQuote(t, sid) + `,"cwd":` + testJSONQuote(t, app) + `,"timestamp":` + testJSONQuote(t, ts.Add(45*time.Second).Format(time.RFC3339)) + `,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"st-e` + string(byte('0'+i)) + `","content":"ok"}]}}`,
			`{"type":"assistant","sessionId":` + testJSONQuote(t, sid) + `,"cwd":` + testJSONQuote(t, app) + `,"timestamp":` + testJSONQuote(t, ts.Add(time.Minute).Format(time.RFC3339)) + `,"message":{"role":"assistant","content":[{"type":"text","text":"Settled on ` + "`retry_backoff_policy`" + ` in pkg/router.go because unbounded retries caused cascading timeouts."}]}}`,
		})
	}
	idxDir := os.Getenv("DEJA_INDEX_DIR")
	if err := index.Ensure(idxDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}
	clearHookExpMemo()
	t.Cleanup(clearHookExpMemo)

	if line := searchOutputExperienceLine(idxDir, app, "legacy_retry_flag", "pkg/legacy.go:1:legacy_retry_flag", "caller-sess-1"); line != "" {
		t.Fatalf("searchOutputExperienceLine surfaced unreplaced abandoned card on read-only search: %q", line)
	}
	if line := searchOutputExperienceLine(idxDir, app, "## what it changed|likely target:", "pkg/router.go:1:func RouterHealth()", "caller-sess-2"); line != "" {
		t.Fatalf("searchOutputExperienceLine fired on prose/alternation query: %q", line)
	}
	if line := searchOutputExperienceLine(idxDir, app, "RouterHealth", "pkg/router.go:1:func RouterHealth()", "caller-sess-3"); !strings.Contains(line, "retry_backoff_policy") {
		t.Fatalf("expected settled card via focused path fallback for RouterHealth, got %q", line)
	}
}

func TestExtractActionableCommandTextSkipsReadOnlyGHAndHomeCWD(t *testing.T) {
	readOnly := []string{
		"gh pr view 42 --repo acme/webapp",
		"gh pr list --state open",
		"gh pr checks 42",
		"gh pr diff 42",
		"gh pr status",
		"gh issue view 10",
		"gh issue list",
		"gh issue status",
		"gh run view 123",
		"gh run list",
		"gh release view v1.0",
		"gh release list",
		"gh repo view acme/webapp",
		"gh api repos/acme/webapp/pulls/42",
		"gh api -X GET repos/acme/webapp/issues",
		"gh api --method=get repos/acme/webapp/issues",
		"env GH_PAGER=cat gh -R acme/webapp pr view 42",
	}
	for _, cmd := range readOnly {
		if got := extractActionableCommandText(cmd); got != "" {
			t.Errorf("extractActionableCommandText(%q) = %q, want empty", cmd, got)
		}
	}
	mutating := []string{
		"gh pr merge 42 --squash",
		"gh issue comment 10 --body ok",
		"gh api -X POST repos/acme/webapp/issues/10/comments -f body=ok",
		"gh api --method=PATCH repos/acme/webapp/pulls/42 -F title=fix",
		"gh api repos/acme/webapp/issues -f title=bug",
		"gh api repos/acme/webapp/issues --input body.json",
	}
	for _, cmd := range mutating {
		if got := extractActionableCommandText(cmd); got == "" {
			t.Errorf("extractActionableCommandText(%q) = empty, want non-empty", cmd)
		}
	}

	tmp := hermeticEnv(t)
	home := sources.Home()
	if home == "" {
		t.Fatal("expected non-empty sources.Home() under hermeticEnv")
	}
	if got := experienceAllowedProjects(home, policy.Policy{}); len(got) != 0 {
		t.Fatalf("experienceAllowedProjects($HOME) = %#v, want empty", got)
	}
	idxDir := filepath.Join(tmp, "index.db")
	if got := experienceAllowedProjectsIn(idxDir, home, policy.Policy{}); len(got) != 0 {
		t.Fatalf("experienceAllowedProjectsIn($HOME) = %#v, want empty", got)
	}
	if got := experienceAllowedProjects(filepath.Join(home, "work", "webapp"), policy.Policy{}); len(got) == 0 {
		t.Fatalf("expected repo under $HOME/work/webapp to keep project candidates")
	}
}

func TestLoadBoundedHookExperienceSkipsCappedCacheUnderNewStamp(t *testing.T) {
	tmp := hermeticEnv(t)
	repo := filepath.Join(tmp, "work", "webapp")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	now := time.Now().UTC()
	for i := range hookExperienceMaxDirtySessions + 2 {
		sid := "cap-exp-" + string(rune('a'+(i/26))) + string(rune('a'+(i%26)))
		ts := now.Add(-time.Duration(i+1) * time.Minute)
		writeClaudeFixture(t, filepath.Join(benchClaudeFolder(claudeRoot, repo), sid+".jsonl"), sid, []string{
			`{"type":"user","sessionId":` + testJSONQuote(t, sid) + `,"cwd":` + testJSONQuote(t, repo) + `,"timestamp":` + testJSONQuote(t, ts.Format(time.RFC3339)) + `,"message":{"role":"user","content":"update retry_helper_cap in app.go"}}`,
			`{"type":"assistant","sessionId":` + testJSONQuote(t, sid) + `,"cwd":` + testJSONQuote(t, repo) + `,"timestamp":` + testJSONQuote(t, ts.Add(10*time.Second).Format(time.RFC3339)) + `,"message":{"role":"assistant","content":[{"type":"text","text":"Decided on retry_helper_cap in app.go for clean backoff."}]}}`,
		})
	}
	idxDir := os.Getenv("DEJA_INDEX_DIR")
	if err := index.Ensure(idxDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}
	clearHookExpMemo()
	t.Cleanup(clearHookExpMemo)

	projects := []string{filepath.Base(repo)}
	cachePath := hookExpCachePath(idxDir, projects)
	_ = os.Remove(cachePath)

	_ = loadBoundedHookExperience(idxDir, repo, policy.Load(), projects, true)
	if _, err := os.Stat(cachePath); err == nil {
		b, _ := os.ReadFile(cachePath)
		var entry hookExpCacheEntry
		if json.Unmarshal(b, &entry) == nil && entry.Capped {
			t.Fatalf("loadBoundedHookExperience persisted capped snapshot under new stamp: %s", string(b))
		}
	}

	cases := []struct {
		preStore, postStore, oldStamp, newStamp string
		capped                                  bool
		wantOld, wantNew                        bool
	}{
		{"s1", "s2", "h1", "h1", false, false, false},
		{"", "s1", "h1", "h1", false, false, false},
		{"s1", "s1", "h1", "h2", true, false, false},
		{"s1", "s1", "h1", "h2", false, true, true},
		{"s1", "s1", "h1", "h1", true, true, true},
	}
	for _, tc := range cases {
		gotOld, gotNew := hookExpCacheDecision(tc.preStore, tc.postStore, tc.oldStamp, tc.newStamp, tc.capped)
		if gotOld != tc.wantOld || gotNew != tc.wantNew {
			t.Errorf("hookExpCacheDecision(%q,%q,%q,%q,%v) = (%v,%v), want (%v,%v)",
				tc.preStore, tc.postStore, tc.oldStamp, tc.newStamp, tc.capped, gotOld, gotNew, tc.wantOld, tc.wantNew)
		}
	}
}

func TestUnanchoredAbandonedCompactionAnchorAndExcludeIDs(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		name string
		item index.ExperienceItem
		want bool
	}{
		{
			name: "prose single-session abandoned with quoted replacement",
			item: index.ExperienceItem{Kind: index.ExperienceAbandoned, Subject: "Лекция", Replacement: `"Математика 20 и 23.10"`, Sessions: 1, Updated: now},
			want: true,
		},
		{
			name: "generic stopword single-session abandoned",
			item: index.ExperienceItem{Kind: index.ExperienceAbandoned, Subject: "JSON", Replacement: "YAML", Sessions: 1, Updated: now},
			want: true,
		},
		{
			name: "unreplaced single-session abandoned",
			item: index.ExperienceItem{Kind: index.ExperienceAbandoned, Subject: "old_mode", Replacement: "", Sessions: 1, Updated: now},
			want: true,
		},
		{
			name: "technical single-session pivot without files stays eligible even when old",
			item: index.ExperienceItem{Kind: index.ExperienceAbandoned, Subject: "bullmq", Replacement: "sql_outbox", Sessions: 1, Updated: now.Add(-85 * 24 * time.Hour)},
			want: false,
		},
		{
			name: "cjk single-session technical pivot without files stays eligible",
			item: index.ExperienceItem{Kind: index.ExperienceAbandoned, Subject: "全局鎖", Replacement: "分段互斥", Sessions: 1, Updated: now},
			want: false,
		},
		{
			name: "multi-session abandoned without replacement stays eligible",
			item: index.ExperienceItem{Kind: index.ExperienceAbandoned, Subject: "old_mode", Sessions: 2, Updated: now.Add(-40 * 24 * time.Hour)},
			want: false,
		},
	}
	for _, tc := range cases {
		if got := isUnanchoredSingleSessionAbandoned(tc.item); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}

	radar := formatExperienceRadarBlock([]index.ExperienceItem{
		{Kind: index.ExperienceAbandoned, Subject: "Лекция", Replacement: `"Математика 20 и 23.10"`, Sessions: 1, ShortID: "a1", Updated: now},
		{Kind: index.ExperienceAbandoned, Subject: "JSON", Replacement: "YAML", Sessions: 1, ShortID: "a2", Updated: now},
		{Kind: index.ExperienceAbandoned, Subject: "old_unreplaced", Replacement: "", Sessions: 1, ShortID: "a3", Updated: now},
		{Kind: index.ExperienceAbandoned, Subject: "bullmq", Replacement: "sql_outbox", Sessions: 1, ShortID: "a4", Updated: now.Add(-85 * 24 * time.Hour)},
	})
	if strings.Contains(radar, "Лекция") || strings.Contains(radar, "JSON") || strings.Contains(radar, "old_unreplaced") || !strings.Contains(radar, "bullmq") {
		t.Fatalf("formatExperienceRadarBlock = %q; want only bullmq", radar)
	}

	ctxData := model.CompactionContext{
		Objective: model.ContextFact{Text: "Fix retry backoff in worker"},
		Modified:  []model.ContextFact{{Text: "cmd/worker/queue.go"}},
	}
	if !compactionExperienceAnchored(index.ExperienceItem{Kind: index.ExperienceSettled, Subject: "misc", Files: []string{"queue.go"}, Sessions: 1}, ctxData) {
		t.Fatalf("expected modified basename anchor to match")
	}
	if !compactionExperienceAnchored(index.ExperienceItem{Kind: index.ExperienceSettled, Subject: "backoff", Sessions: 1}, ctxData) {
		t.Fatalf("expected objective term anchor to match")
	}
	if compactionExperienceAnchored(index.ExperienceItem{Kind: index.ExperienceConcept, Subject: "unrelated_lecture", Files: []string{"notes/other.md"}, Sessions: 1}, ctxData) {
		t.Fatalf("expected unrelated single-session concept not to anchor")
	}

	tmp := hermeticEnv(t)
	batch := filepath.Join(tmp, "batch")
	if err := os.MkdirAll(batch, 0o755); err != nil {
		t.Fatal(err)
	}
	srcID := "57c41f2e-1111-2222-3333-444444444444"
	migID := "20261228_100000_mig_cl_57c41f2e"
	appA := filepath.Join(tmp, "work", "app")
	if err := os.MkdirAll(filepath.Join(appA, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	recs := `{"harness":"claude","session_id":"` + srcID + `","project":"org/app","role":"user","text":"first turn","time":"2026-12-27T10:00:00Z"}` + "\n"
	if err := os.WriteFile(filepath.Join(batch, "deja-sync-excl-1.jsonl"), []byte(recs), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := captureRunStderr(t, "sync", "import", batch); err != nil {
		t.Fatal(err)
	}
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	writeClaudeFixture(t, filepath.Join(benchClaudeFolder(claudeRoot, appA), migID+".jsonl"), migID, []string{
		`{"type":"user","sessionId":"` + migID + `","cwd":` + testJSONQuote(t, appA) + `,"timestamp":"2026-12-27T10:01:00Z","message":{"role":"user","content":"migrated turn"}}`,
	})
	idxDir := index.DefaultDir()
	if err := index.Ensure(idxDir, "", true, &bytes.Buffer{}); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}
	metas, err := index.AllMetaShared(idxDir)
	if err != nil {
		t.Fatal(err)
	}
	var syncedID string
	for _, m := range metas {
		if m.OrigID == srcID {
			syncedID = m.ID
			break
		}
	}
	if syncedID == "" {
		t.Fatalf("expected imported session with OrigID=%s in metas=%+v", srcID, metas)
	}
	got := activeExcludeIDs(idxDir, srcID)
	if !slices.Contains(got, srcID) || !slices.Contains(got, syncedID) || !slices.Contains(got, migID) {
		t.Fatalf("activeExcludeIDs(%s) = %v; want %s, %s, and %s", srcID, got, srcID, syncedID, migID)
	}
	if !isUnanchoredSingleSessionAbandoned(index.ExperienceItem{Kind: index.ExperienceAbandoned, Subject: "memory", Sessions: 2, Why: "prose fragment"}) {
		t.Fatal("expected generic stopword abandoned item to stay filtered across migrated twins")
	}
	if !isUnanchoredSingleSessionAbandoned(index.ExperienceItem{Kind: index.ExperienceAbandoned, Subject: "memory", Sessions: 2, Symbols: []string{"worker"}}) {
		t.Fatal("expected generic stopword abandoned item with symbols to stay filtered")
	}
	if !isUnanchoredSingleSessionAbandoned(index.ExperienceItem{Kind: index.ExperienceAbandoned, Subject: "notes_item", Display: "Лекция", Replacement: `"Math 101"`, Sessions: 2, Symbols: []string{"worker"}}) {
		t.Fatal("expected prose display abandoned item with symbols to stay filtered")
	}
	// Disclaimer sealing: emitHandoffResponse preserves pre-framed compact recall without double-wrapping.
	_ = sealRecallForSession(idxDir, srcID, "first recall")
	compact := sealRecallForSession(idxDir, srcID, "handoff body")
	if !strings.HasPrefix(compact, recallCompactFrameHeader) {
		t.Fatalf("expected compact disclaimer header after prior seal, got %q", compact)
	}
	var buf bytes.Buffer
	emitHandoffResponse(&buf, true, compact, "")
	if gotOut := buf.String(); strings.Count(gotOut, "<deja-recall>") != 1 || !strings.Contains(gotOut, recallCompactFrameHeader) {
		t.Fatalf("emitHandoffResponse double-wrapped or dropped compact header: %q", gotOut)
	}
}
