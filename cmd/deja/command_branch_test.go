package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/jsonout"
)

func TestShowAndHandoffPreserveCommandBranchContext(t *testing.T) {
	tmp := hermeticEnv(t)
	work := filepath.Join(tmp, "work", "atlas")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)

	codexStore := filepath.Join(os.Getenv("DEJA_CODEX_ROOT"), "sessions", "2026", "12", "01")
	if err := os.MkdirAll(codexStore, 0o755); err != nil {
		t.Fatal(err)
	}
	codexLines := []string{
		`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"atlas-1","cwd":` + mustJSONString(work) + `,"git":{"branch":"feat/auth-refresh"}}}`,
		`{"timestamp":"2026-12-01T10:00:00Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"text","text":"investigate auth refresh failure"}]}}`,
		`{"timestamp":"2026-12-01T10:00:01Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"a","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
		`{"timestamp":"2026-12-01T10:00:02Z","type":"response_item","payload":{"type":"function_call_output","call_id":"a","output":"Process exited with code 1\nOutput:\nFAILED"}}`,
		`{"timestamp":"2026-12-01T10:00:03Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"b","arguments":"{\"cmd\":\"git switch -q main\"}"}}`,
		`{"timestamp":"2026-12-01T10:00:04Z","type":"response_item","payload":{"type":"function_call_output","call_id":"b","output":"Process exited with code 0\nOutput:\n"}}`,
		`{"timestamp":"2026-12-01T10:00:05Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
		`{"timestamp":"2026-12-01T10:00:06Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"Process exited with code 0\nOutput:\n1 passed"}}`,
	}
	if err := os.WriteFile(filepath.Join(codexStore, "rollout-2026-12-01T10-00-00-atlas-1.jsonl"), []byte(strings.Join(codexLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	claudeStore := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-work-atlas")
	writeClaudeFixture(t, filepath.Join(claudeStore, "claude-atlas.jsonl"), "claude-atlas-1", []string{
		`{"type":"user","sessionId":"claude-atlas-1","cwd":` + mustJSONString(work) + `,"gitBranch":"feat/auth-refresh","timestamp":"2026-12-01T10:01:00Z","message":{"role":"user","content":"run pytest"}}`,
		`{"type":"assistant","sessionId":"claude-atlas-1","cwd":` + mustJSONString(work) + `,"gitBranch":"feat/auth-refresh","timestamp":"2026-12-01T10:01:01Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"pytest -q"}}]}}`,
		`{"type":"assistant","sessionId":"claude-atlas-1","cwd":` + mustJSONString(work) + `,"timestamp":"2026-12-01T10:01:02Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t2","name":"Bash","input":{"command":"pytest -q"}}]}}`,
	})

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	stdout, stderr, err := captureRunBoth(t, "show", "atlas-1", "--harness", "codex", "--json")
	if err != nil {
		t.Fatalf("deja show --json: %v\nstderr=%s", err, stderr)
	}
	if strings.Contains(stdout, `"branch":null`) {
		t.Fatalf("deja show --json emitted branch:null:\n%s", stdout)
	}
	var res sessionJSON
	if uErr := json.Unmarshal([]byte(stdout), &res); uErr != nil {
		t.Fatalf("json.Unmarshal: %v\n%s", uErr, stdout)
	}
	if res.SchemaVersion != jsonout.Version {
		t.Fatalf("schema_version = %d, want %d", res.SchemaVersion, jsonout.Version)
	}
	var codexCmdBranches []string
	var codexCmdTexts []string
	for _, m := range res.Session.Messages {
		if m.Role == "command" {
			codexCmdBranches = append(codexCmdBranches, m.Branch)
			codexCmdTexts = append(codexCmdTexts, m.Text)
		}
	}
	if len(codexCmdBranches) != 3 {
		t.Fatalf("got %d codex commands (%v), want 3", len(codexCmdBranches), codexCmdTexts)
	}
	if codexCmdBranches[0] != "feat/auth-refresh" || codexCmdBranches[1] != "" || codexCmdBranches[2] != "" {
		t.Fatalf("codex command branches = %v, want [feat/auth-refresh \"\" \"\"]", codexCmdBranches)
	}
	if !strings.Contains(codexCmdTexts[2], "→ exit 0") {
		t.Fatalf("codex command c lost exit 0: %q", codexCmdTexts[2])
	}

	clOut, clErr, err := captureRunBoth(t, "show", "claude-atlas-1", "--harness", "claude", "--json")
	if err != nil {
		t.Fatalf("deja show claude --json: %v\nstderr=%s", err, clErr)
	}
	var clRes sessionJSON
	if uErr := json.Unmarshal([]byte(clOut), &clRes); uErr != nil {
		t.Fatalf("claude json.Unmarshal: %v", uErr)
	}
	var clBranches []string
	for _, m := range clRes.Session.Messages {
		if m.Role == "command" {
			clBranches = append(clBranches, m.Branch)
		}
	}
	if len(clBranches) != 2 || clBranches[0] != "feat/auth-refresh" || clBranches[1] != "" {
		t.Fatalf("claude command branches = %v, want [feat/auth-refresh \"\"]", clBranches)
	}

	hOut, hErr, err := captureRunBoth(t, "handoff", "atlas-1")
	if err != nil {
		t.Fatalf("deja handoff: %v\nstderr=%s", err, hErr)
	}
	if !strings.Contains(hOut, "[failed] $ pytest -q  → exit 1 (branch feat/auth-refresh)") {
		t.Fatalf("handoff output missing failed run with branch:\n%s", hOut)
	}
	if !strings.Contains(hOut, "[passed] $ pytest -q  → exit 0 (branch unknown, after ref switch)") {
		t.Fatalf("handoff output missing passed run after ref switch:\n%s", hOut)
	}
}

func TestCommandBranchIncrementalRestartAndColdReindexParity(t *testing.T) {
	tmp := hermeticEnv(t)
	work := filepath.Join(tmp, "work", "atlas")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)

	codexStore := filepath.Join(os.Getenv("DEJA_CODEX_ROOT"), "sessions", "2026", "12", "01")
	if err := os.MkdirAll(codexStore, 0o755); err != nil {
		t.Fatal(err)
	}
	rollout := filepath.Join(codexStore, "rollout-2026-12-01T10-00-00-atlas-parity.jsonl")

	// Phase 1: initial run stops right after a compound switch function_call (before its output).
	part1 := strings.Join([]string{
		`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"atlas-parity","cwd":` + mustJSONString(work) + `,"git":{"branch":"feat/auth-refresh"}}}`,
		`{"timestamp":"2026-12-01T10:00:00Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"text","text":"verify auth refresh across branches"}]}}`,
		`{"timestamp":"2026-12-01T10:00:01Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"a","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
		`{"timestamp":"2026-12-01T10:00:02Z","type":"response_item","payload":{"type":"function_call_output","call_id":"a","output":"Process exited with code 0\nOutput:\n1 passed"}}`,
		`{"timestamp":"2026-12-01T10:00:03Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"b","arguments":"{\"cmd\":\"git switch -q main && false\"}"}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(rollout, []byte(part1), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure phase 1: %v", err)
	}

	// Phase 2: append exit 1 for compound switch + post-switch pytest + standalone switch call.
	part2 := strings.Join([]string{
		`{"timestamp":"2026-12-01T10:00:04Z","type":"response_item","payload":{"type":"function_call_output","call_id":"b","output":"Process exited with code 1\nOutput:\n"}}`,
		`{"timestamp":"2026-12-01T10:00:05Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
		`{"timestamp":"2026-12-01T10:00:06Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"Process exited with code 0\nOutput:\n1 passed"}}`,
		`{"timestamp":"2026-12-01T10:00:07Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"d","arguments":"{\"cmd\":\"git switch -q missing-branch\"}"}}`,
	}, "\n") + "\n"
	f, err := os.OpenFile(rollout, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, wErr := f.WriteString(part2); wErr != nil {
		_ = f.Close()
		t.Fatal(wErr)
	}
	if cErr := f.Close(); cErr != nil {
		t.Fatal(cErr)
	}
	if eErr := index.Ensure(dir, "", false, nil); eErr != nil {
		t.Fatalf("index.Ensure phase 2: %v", eErr)
	}

	// Phase 3: append exit 128 for standalone switch + subsequent check.
	part3 := strings.Join([]string{
		`{"timestamp":"2026-12-01T10:00:08Z","type":"response_item","payload":{"type":"function_call_output","call_id":"d","output":"Process exited with code 128\nOutput:\nfatal"}}`,
		`{"timestamp":"2026-12-01T10:00:09Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"e","arguments":"{\"cmd\":\"go test ./...\"}"}}`,
		`{"timestamp":"2026-12-01T10:00:10Z","type":"response_item","payload":{"type":"function_call_output","call_id":"e","output":"Process exited with code 0\nOutput:\nok"}}`,
	}, "\n") + "\n"
	f, err = os.OpenFile(rollout, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, wErr := f.WriteString(part3); wErr != nil {
		_ = f.Close()
		t.Fatal(wErr)
	}
	if cErr := f.Close(); cErr != nil {
		t.Fatal(cErr)
	}
	if eErr := index.Ensure(dir, "", false, nil); eErr != nil {
		t.Fatalf("index.Ensure phase 3: %v", eErr)
	}

	incShow, incShowErr, err := captureRunBoth(t, "show", "atlas-parity", "--harness", "codex", "--json")
	if err != nil {
		t.Fatalf("incremental show: %v\nstderr=%s", err, incShowErr)
	}
	incHandoff, incHandoffErr, err := captureRunBoth(t, "handoff", "atlas-parity")
	if err != nil {
		t.Fatalf("incremental handoff: %v\nstderr=%s", err, incHandoffErr)
	}

	if !strings.Contains(incHandoff, "[passed] $ pytest -q  → exit 0 (branch feat/auth-refresh)") {
		t.Fatalf("incremental handoff missing pre-switch run:\n%s", incHandoff)
	}
	if !strings.Contains(incHandoff, "[passed] $ pytest -q  → exit 0 (branch unknown, after ref switch)") {
		t.Fatalf("incremental handoff missing post-compound-switch run:\n%s", incHandoff)
	}

	// Cold reindex from scratch and compare show --json and handoff verbatim.
	if rErr := os.RemoveAll(dir); rErr != nil {
		t.Fatal(rErr)
	}
	if eErr := index.Ensure(dir, "", true, nil); eErr != nil {
		t.Fatalf("cold index.Ensure: %v", eErr)
	}

	coldShow, coldShowErr, err := captureRunBoth(t, "show", "atlas-parity", "--harness", "codex", "--json")
	if err != nil {
		t.Fatalf("cold show: %v\nstderr=%s", err, coldShowErr)
	}
	coldHandoff, coldHandoffErr, err := captureRunBoth(t, "handoff", "atlas-parity")
	if err != nil {
		t.Fatalf("cold handoff: %v\nstderr=%s", err, coldHandoffErr)
	}

	if incShow != coldShow {
		t.Fatalf("incremental show --json differs from cold reindex:\ninc:\n%s\ncold:\n%s", incShow, coldShow)
	}
	if incHandoff != coldHandoff {
		t.Fatalf("incremental handoff differs from cold reindex:\ninc:\n%s\ncold:\n%s", incHandoff, coldHandoff)
	}
}

func mustJSONString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
