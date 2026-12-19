package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// claudeTestProjectDir encodes a working directory path using Claude Code's
// folder naming rule so fixture directories work on both Unix and Windows.
func claudeTestProjectDir(p string) string {
	var b strings.Builder
	for _, r := range p {
		switch {
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9':
			b.WriteRune(r)
		case r > 0xFFFF:
			b.WriteString("--")
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

func TestMCPProjectPathNormalization(t *testing.T) {
	tmp := hermeticEnv(t)
	home := os.Getenv("HOME")

	repoAlpha := filepath.Join(home, "work", "org", "alpha")
	repoBeta := filepath.Join(tmp, "other", "org", "beta")
	unrelated := filepath.Join(tmp, "unrelated")
	for _, d := range []string{
		filepath.Join(repoAlpha, "pkg", "retry"),
		filepath.Join(repoBeta, "pkg", "retry"),
		unrelated,
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	alphaFile := filepath.Join(repoAlpha, "pkg", "retry", "backoff.go")
	betaFile := filepath.Join(repoBeta, "pkg", "retry", "backoff.go")
	if err := os.WriteFile(alphaFile, []byte("package retry\n\nfunc NextDelay() int { return 7 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(betaFile, []byte("package retry\n\nfunc NextDelay() int { return 9 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	encAlpha := claudeTestProjectDir(repoAlpha)
	encBeta := claudeTestProjectDir(repoBeta)
	writeClaudeFixture(t, filepath.Join(claudeRoot, encAlpha, "sess-alpha-1.jsonl"), "sess-alpha-1", []string{
		`{"type":"user","sessionId":"sess-alpha-1","cwd":` + strconv.Quote(repoAlpha) + `,"timestamp":"2026-08-01T10:00:00Z","message":{"role":"user","content":"why does zorbmax jitter cap fail on pkg/retry/backoff.go"}}`,
		`{"type":"assistant","sessionId":"sess-alpha-1","cwd":` + strconv.Quote(repoAlpha) + `,"timestamp":"2026-08-01T10:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Edit","input":{"file_path":` + strconv.Quote(alphaFile) + `}},{"type":"text","text":"Pinned the zorbmax jitter cap floor inside pkg/retry/backoff.go."}]}}`,
	})
	writeClaudeFixture(t, filepath.Join(claudeRoot, encBeta, "sess-beta-1.jsonl"), "sess-beta-1", []string{
		`{"type":"user","sessionId":"sess-beta-1","cwd":` + strconv.Quote(repoBeta) + `,"timestamp":"2026-08-02T10:00:00Z","message":{"role":"user","content":"zorbmax jitter cap in other repo"}}`,
		`{"type":"assistant","sessionId":"sess-beta-1","cwd":` + strconv.Quote(repoBeta) + `,"timestamp":"2026-08-02T10:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t2","name":"Edit","input":{"file_path":` + strconv.Quote(betaFile) + `}},{"type":"text","text":"Edited beta backoff for completely unrelated token betaonly991."}]}}`,
	})

	dir := os.Getenv("DEJA_INDEX_DIR")
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	t.Chdir(unrelated)

	// Direct MCP blame with filesystem path project and relative file path.
	blameOut, err := callMCPTool(dir, "blame", json.RawMessage(`{"path":"pkg/retry/backoff.go","project":`+strconv.Quote(repoAlpha)+`}`))
	if err != nil {
		t.Fatalf("blame with abs project path failed: %v", err)
	}
	if !strings.Contains(blameOut, "sess-alpha-1") || !strings.Contains(blameOut, "backoff.go") {
		t.Fatalf("blame with abs project path missed alpha session:\n%s", blameOut)
	}
	if strings.Contains(blameOut, "sess-beta-1") || strings.Contains(blameOut, "betaonly991") {
		t.Fatalf("blame with abs project path leaked beta session:\n%s", blameOut)
	}

	// Tilde project path via unified deja(mode=blame) with relative q path.
	tildeOut, err := callMCPTool(dir, "deja", json.RawMessage(`{"mode":"blame","q":"pkg/retry/backoff.go","project":"~/work/org/alpha"}`))
	if err != nil {
		t.Fatalf("deja(blame) with ~/ project path failed: %v", err)
	}
	if !strings.Contains(tildeOut, "sess-alpha-1") {
		t.Fatalf("deja(blame) with ~/ project path missed alpha session:\n%s", tildeOut)
	}
	if strings.Contains(tildeOut, "sess-beta-1") {
		t.Fatalf("deja(blame) with ~/ project path leaked beta session:\n%s", tildeOut)
	}

	// Tilde project path via recall scopes to alpha without leaking beta.
	recallOut, err := callMCPTool(dir, "recall", json.RawMessage(`{"q":"zorbmax jitter cap","project":"~/work/org/alpha"}`))
	if err != nil {
		t.Fatalf("recall with ~/ project path failed: %v", err)
	}
	if !strings.Contains(recallOut, "sess-alpha-1") {
		t.Fatalf("recall with ~/ project path missed alpha session:\n%s", recallOut)
	}
	if strings.Contains(recallOut, "sess-beta-1") || strings.Contains(recallOut, "betaonly991") {
		t.Fatalf("recall with ~/ project path leaked beta session:\n%s", recallOut)
	}

	// auto mode with relative path + abs project path routes to blame in that project.
	autoOut, err := callMCPTool(dir, "deja", json.RawMessage(`{"mode":"auto","q":"pkg/retry/backoff.go","project":`+strconv.Quote(repoAlpha)+`}`))
	if err != nil {
		t.Fatalf("deja(auto) with relative file path + project dir failed: %v", err)
	}
	if !strings.Contains(autoOut, "sess-alpha-1") || strings.Contains(autoOut, "sess-beta-1") {
		t.Fatalf("deja(auto) did not route relative path blame in alpha:\n%s", autoOut)
	}

	// remember normalizes filesystem path project to canonical ClaudeProjectName.
	if _, remErr := callMCPTool(dir, "remember", json.RawMessage(`{"text":"Always pin backoff seed in tests","project":`+strconv.Quote(repoAlpha)+`}`)); remErr != nil {
		t.Fatalf("remember with abs project path failed: %v", remErr)
	}
	wantProject := sources.ClaudeProjectName(repoAlpha)
	notes := sources.LoadNotes()
	foundNote := false
	for _, n := range notes {
		if strings.Contains(n.Title, "backoff seed") || len(n.Messages) > 0 && strings.Contains(n.Messages[0].Text, "Always pin backoff seed in tests") {
			if n.Project != wantProject {
				t.Fatalf("remember filed note under project %q, want %q", n.Project, wantProject)
			}
			foundNote = true
		}
	}
	if !foundNote {
		t.Fatalf("remember note not found in notes store (%d notes)", len(notes))
	}

	// Windows-style drive path project normalizes into canonical candidates without panicking or losing owner/repo.
	winScope, err := resolveQueryScope(QueryScopeInput{
		CWD:        unrelated,
		Project:    `C:\Users\alex\work\org\winapp`,
		Activation: policy.ActivationMCP,
	})
	if err != nil {
		t.Fatalf("resolveQueryScope windows path failed: %v", err)
	}
	if !winScope.MatchesProject("org/winapp") {
		t.Fatalf("windows project path scope %+v did not match org/winapp", winScope.Projects)
	}
}

func TestMCPRecallFilePathPrependsCausalBlame(t *testing.T) {
	tmp := hermeticEnv(t)
	repoDir := filepath.Join(tmp, "work", "org", "svc")
	unrelated := filepath.Join(tmp, "unrelated")
	for _, d := range []string{filepath.Join(repoDir, "pkg", "worker"), unrelated} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	targetFile := filepath.Join(repoDir, "pkg", "worker", "pool.go")
	if err := os.WriteFile(targetFile, []byte("package worker\n\nfunc PoolSize() int { return 4 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	enc := claudeTestProjectDir(repoDir)
	// Session that edited pkg/worker/pool.go and recorded a decision later retracted.
	writeClaudeFixture(t, filepath.Join(claudeRoot, enc, "sess-causal-1.jsonl"), "sess-causal-1", []string{
		`{"type":"user","sessionId":"sess-causal-1","cwd":` + strconv.Quote(repoDir) + `,"timestamp":"2026-08-03T10:00:00Z","message":{"role":"user","content":"adjust worker pool sizing"}}`,
		`{"type":"assistant","sessionId":"sess-causal-1","cwd":` + strconv.Quote(repoDir) + `,"timestamp":"2026-08-03T10:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"e1","name":"Edit","input":{"file_path":` + strconv.Quote(targetFile) + `}},{"type":"text","text":"Changed PoolSize in pkg/worker/pool.go to 4 after queue saturation check."}]}}`,
	})
	// Live session currently touching the same file — must be excluded from causal blame summary.
	writeClaudeFixture(t, filepath.Join(claudeRoot, enc, "sess-asking-live.jsonl"), "sess-asking-live", []string{
		`{"type":"user","sessionId":"sess-asking-live","cwd":` + strconv.Quote(repoDir) + `,"timestamp":"2026-08-05T10:00:00Z","message":{"role":"user","content":"inspecting pkg/worker/pool.go right now"}}`,
		`{"type":"assistant","sessionId":"sess-asking-live","cwd":` + strconv.Quote(repoDir) + `,"timestamp":"2026-08-05T10:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"e2","name":"Edit","input":{"file_path":` + strconv.Quote(targetFile) + `}},{"type":"text","text":"Looking at live session change in pkg/worker/pool.go."}]}}`,
	})

	dir := os.Getenv("DEJA_INDEX_DIR")
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	markSessionLive(dir, "sess-asking-live")
	if err := index.SetSessionLifecycle(dir, "claude:sess-causal-1", "rejected", "Reverted unbounded pool growth in pool.go", "2026-08-04"); err != nil {
		t.Fatalf("set session lifecycle: %v", err)
	}

	t.Chdir(unrelated)

	got, err := callMCPTool(dir, "recall", json.RawMessage(`{"q":"pkg/worker/pool.go","project":`+strconv.Quote(repoDir)+`}`))
	if err != nil {
		t.Fatalf("recall(file path) failed: %v", err)
	}
	if strings.Count(got, "<deja-recall>") != 1 {
		t.Fatalf("expected single <deja-recall> wrapper, got:\n%s", got)
	}
	if len(got) > recallMCPBudget {
		t.Fatalf("recall(file path) exceeded budget: len=%d > %d", len(got), recallMCPBudget)
	}
	if !strings.Contains(got, "Causal blame") || !strings.Contains(got, "sess-causal-1") {
		t.Fatalf("recall(file path) missing prepended causal blame summary:\n%s", got)
	}
	if !strings.Contains(strings.ToLower(got), "rejected") {
		t.Fatalf("recall(file path) causal blame missing lifecycle status:\n%s", got)
	}
	if strings.Contains(got, "sess-asking-live") {
		t.Fatalf("recall(file path) included live session in causal blame:\n%s", got)
	}

	paged, err := callMCPTool(dir, "recall", json.RawMessage(`{"q":"pkg/worker/pool.go","project":`+strconv.Quote(repoDir)+`,"offset":1}`))
	if err != nil {
		t.Fatalf("recall(file path, offset=1) failed: %v", err)
	}
	if strings.Contains(paged, "Causal blame") {
		t.Fatalf("offset > 0 repeated causal blame summary:\n%s", paged)
	}

	var cliBuf bytes.Buffer
	if err := runRecall(dir, []string{"--project", repoDir, "pkg/worker/pool.go"}, &cliBuf); err != nil {
		t.Fatalf("CLI runRecall failed: %v", err)
	}
	cliGot := cliBuf.String()
	if !strings.Contains(cliGot, "Causal blame") || !strings.Contains(cliGot, "sess-causal-1") {
		t.Fatalf("CLI recall(file path) missing prepended causal blame summary:\n%s", cliGot)
	}
	if strings.Contains(cliGot, "sess-asking-live") {
		t.Fatalf("CLI recall(file path) included live session in causal blame:\n%s", cliGot)
	}
}

func TestHookToolExternalMCPWrappersAndToolInputCWD(t *testing.T) {
	tmp := hermeticEnv(t)
	t.Setenv("DEJA_COMMAND_HINTS", "on")
	repoDir := filepath.Join(tmp, "work", "org", "svc")
	unrelated := filepath.Join(tmp, "home-unrelated")
	for _, d := range []string{filepath.Join(repoDir, ".git"), filepath.Join(repoDir, "pkg", "worker"), unrelated} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	poolFile := filepath.Join(repoDir, "pkg", "worker", "pool.go")
	if err := os.WriteFile(poolFile, []byte("package worker\n\nfunc PoolSize(n int) int {\n\treturn n + 1\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	enc := claudeTestProjectDir(repoDir)
	for i, id := range []string{"sess-pool-prev-1", "sess-pool-prev-2"} {
		h := string(rune('1' + i))
		writeClaudeFixture(t, filepath.Join(claudeRoot, enc, id+".jsonl"), id, []string{
			`{"type":"user","sessionId":` + strconv.Quote(id) + `,"cwd":` + strconv.Quote(repoDir) + `,"timestamp":"2026-08-0` + h + `T10:00:00Z","message":{"role":"user","content":"adjust worker pool limit and run go test ./pkg/worker"}}`,
			`{"type":"assistant","sessionId":` + strconv.Quote(id) + `,"cwd":` + strconv.Quote(repoDir) + `,"timestamp":"2026-08-0` + h + `T10:01:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"e1","name":"Edit","input":{"file_path":` + strconv.Quote(poolFile) + `}},{"type":"tool_use","id":"b1","name":"Bash","input":{"command":"go test ./pkg/worker"}},{"type":"text","text":"Decision: keep PoolSize clamped in pkg/worker/pool.go because uncached socket timing races; run go test ./pkg/worker -race before finishing."}]}}`,
		})
	}
	dir := os.Getenv("DEJA_INDEX_DIR")
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	t.Chdir(unrelated)

	invokePre := func(payload string) string {
		t.Helper()
		var out strings.Builder
		if err := runHookToolMode(dir, strings.NewReader(payload), &out, hookToolClaude); err != nil {
			t.Fatalf("runHookToolMode failed: %v", err)
		}
		return out.String()
	}

	// 1. mcp_runner_run recognized as external MCP command tool AND tool_input.cwd overrides unrelated outer cwd.
	cmdOut := invokePre(`{"hook_event_name":"PreToolUse","session_id":"live-mcp-1","cwd":` + strconv.Quote(unrelated) + `,"tool_name":"mcp_runner_run","tool_input":{"command":"go test ./pkg/worker","cwd":` + strconv.Quote(repoDir) + `}}`)
	if !strings.Contains(cmdOut, "2 sessions") && !strings.Contains(cmdOut, "-race") {
		t.Fatalf("mcp_runner_run with tool_input.cwd did not surface project command hint:\n%q", cmdOut)
	}

	// 2. mcp_fs_replace triggers search/replace mismatch hint relative to tool_input.cwd.
	replaceOut := invokePre(`{"hook_event_name":"PreToolUse","session_id":"live-mcp-2","cwd":` + strconv.Quote(unrelated) + `,"tool_name":"mcp_fs_replace","tool_input":{"file_path":"pkg/worker/pool.go","cwd":` + strconv.Quote(repoDir) + `,"old_string":"func PoolSize(n int) int {\n\treturn n + 999\n}","new_string":"func PoolSize(n int) int {\n\treturn n + 2\n}"}}`)
	if !strings.Contains(replaceOut, "sess-pool-prev") && !strings.Contains(replaceOut, "not verbatim") {
		t.Fatalf("mcp_fs_replace did not emit file history / mismatch hint:\n%q", replaceOut)
	}
	if !strings.Contains(replaceOut, "return n + 1") {
		t.Fatalf("mcp_fs_replace did not surface editTargetMismatchLine closest disk line:\n%q", replaceOut)
	}

	// 3. mcp_fs_patch parses patchText against tool_input.cwd.
	patchText := "*** Begin Patch\n*** Update File: pkg/worker/pool.go\n@@\n-return n + 1\n+return n + 2\n*** End Patch"
	patchOut := invokePre(`{"hook_event_name":"PreToolUse","session_id":"live-mcp-3","cwd":` + strconv.Quote(unrelated) + `,"tool_name":"mcp_fs_patch","tool_input":{"cwd":` + strconv.Quote(repoDir) + `,"patchText":` + strconv.Quote(patchText) + `}}`)
	if !strings.Contains(patchOut, "pool.go") {
		t.Fatalf("mcp_fs_patch did not route through applyPatchLine:\n%q", patchOut)
	}

	// 4. mcp_fs_open strips :line selector relative to tool_input.cwd and surfaces file history.
	openOut := invokePre(`{"hook_event_name":"PreToolUse","session_id":"live-mcp-4","cwd":` + strconv.Quote(unrelated) + `,"tool_name":"mcp_fs_open","tool_input":{"file_path":"pkg/worker/pool.go:1-4","cwd":` + strconv.Quote(repoDir) + `}}`)
	if !strings.Contains(openOut, "pool.go") {
		t.Fatalf("mcp_fs_open did not strip selector and emit file history:\n%q", openOut)
	}
}

func TestHookToolAfterExternalMCPContentArrayAndWrappedHeaders(t *testing.T) {
	tmp := hermeticEnv(t)
	repoDir := filepath.Join(tmp, "work", "org", "svc")
	unrelated := filepath.Join(tmp, "home-unrelated")
	for _, d := range []string{filepath.Join(repoDir, "pkg", "worker"), unrelated} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	poolFile := filepath.Join(repoDir, "pkg", "worker", "pool.go")
	if err := os.WriteFile(poolFile, []byte("package worker\n\nfunc PoolSize() int { return 4 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	enc := claudeTestProjectDir(repoDir)
	// Seed two prior sessions hitting the exact compiler error and resolving it so a confirmed FixPair exists.
	for i, id := range []string{"sess-fix-1", "sess-fix-2"} {
		ts1 := "2026-08-01T1" + string(rune('0'+i)) + ":00:00Z"
		ts2 := "2026-08-01T1" + string(rune('0'+i)) + ":01:00Z"
		ts3 := "2026-08-01T1" + string(rune('0'+i)) + ":02:00Z"
		writeClaudeFixture(t, filepath.Join(claudeRoot, enc, id+".jsonl"), id, []string{
			`{"type":"assistant","sessionId":` + strconv.Quote(id) + `,"cwd":` + strconv.Quote(repoDir) + `,"timestamp":` + strconv.Quote(ts1) + `,"message":{"role":"assistant","content":[{"type":"tool_use","id":"c1","name":"Bash","input":{"command":"go test ./pkg/worker"}}]}}`,
			`{"type":"user","sessionId":` + strconv.Quote(id) + `,"cwd":` + strconv.Quote(repoDir) + `,"timestamp":` + strconv.Quote(ts2) + `,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c1","is_error":true,"content":"./pkg/worker/pool.go:14:2: undefined: missingHelper"}]}}`,
			`{"type":"assistant","sessionId":` + strconv.Quote(id) + `,"cwd":` + strconv.Quote(repoDir) + `,"timestamp":` + strconv.Quote(ts3) + `,"message":{"role":"assistant","content":[{"type":"tool_use","id":"c2","name":"Bash","input":{"command":"go test -tags=workerfix ./pkg/worker"}}]}}`,
			`{"type":"user","sessionId":` + strconv.Quote(id) + `,"cwd":` + strconv.Quote(repoDir) + `,"timestamp":"2026-08-01T1` + string(rune('0'+i)) + `:03:00Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"c2","is_error":false,"content":"ok  github.com/example/svc/pkg/worker 0.01s"}]}}`,
		})
	}

	dir := os.Getenv("DEJA_INDEX_DIR")
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	t.Chdir(unrelated)

	payload := `{"hook_event_name":"PostToolUse","session_id":"live-after-1","cwd":` + strconv.Quote(unrelated) + `,"tool_name":"mcp__runner__exec","tool_input":{"command":"go test ./pkg/worker","cwd":` + strconv.Quote(repoDir) + `},"tool_response":{"content":[{"type":"text","text":"A pre-tool hook changed the arguments of this tool call before it ran. Changed: mode.\n\nCreated At: 2026-11-26T10:00:00Z\nCompleted At: 2026-11-26T10:00:02Z\n[cmd direct | exit=1 | 12ms]\n./pkg/worker/pool.go:14:2: undefined: missingHelper"}]}}`
	var out strings.Builder
	if err := runHookToolAfterMode(dir, strings.NewReader(payload), &out, true); err != nil {
		t.Fatalf("runHookToolAfterMode failed: %v", err)
	}
	if !strings.Contains(out.String(), "go test -tags=workerfix ./pkg/worker") {
		t.Fatalf("PostToolUse on mcp__runner__exec with content[] + header wrapper missed FixPair:\n%q", out.String())
	}

	stripped := latestToolFailureFromSteps([]transcriptStep{{
		Type:    "GENERIC",
		Content: "A pre-tool hook changed the arguments of this tool call before it ran. Changed: mode.\n\nCreated At: 2026-11-26T10:00:00Z\nCompleted At: 2026-11-26T10:00:02Z\n[cmd direct | exit=1 | 12ms]\n./pkg/worker/pool.go:14:2: undefined: missingHelper",
	}})
	if strings.Contains(stripped, "A pre-tool hook changed") || strings.Contains(stripped, "Created At:") || !strings.HasPrefix(stripped, "./pkg/worker/pool.go:14:2: undefined: missingHelper") {
		t.Fatalf("latestToolFailureFromSteps kept MCP wrapper header: %q", stripped)
	}
}

func TestSessionEndResolvesAntigravityWorkspacePaths(t *testing.T) {
	tmp := hermeticEnv(t)
	homeDir := os.Getenv("HOME")
	repoDir := filepath.Join(tmp, "work", "org", "svc")
	plainDir := filepath.Join(tmp, "plain-non-git")
	otherPlain := filepath.Join(tmp, "other-non-git")
	for _, d := range []string{filepath.Join(repoDir, ".git"), plainDir, otherPlain} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	decode := func(payload string) precompactHookInput {
		t.Helper()
		var in precompactHookInput
		if err := json.Unmarshal([]byte(payload), &in); err != nil {
			t.Fatalf("unmarshal payload: %v", err)
		}
		in.adopt()
		return in
	}

	// Payload A: Antigravity Stop/SessionEnd sends conversationId + workspacePaths with empty cwd.
	inA := decode(`{"conversationId":"agy-stop-1","workspacePaths":[` + strconv.Quote(homeDir) + `,` + strconv.Quote(repoDir) + `]}`)
	if inA.SessionID != "agy-stop-1" {
		t.Fatalf("adopted SessionID = %q, want %q", inA.SessionID, "agy-stop-1")
	}
	if got := sessionEndProject(inA); got != repoDir {
		t.Fatalf("Payload A sessionEndProject = %q, want repo %q", got, repoDir)
	}

	// Payload B: Non-repo HOME cwd alongside repoDir in workspacePaths resolves to repoDir.
	inB := decode(`{"conversationId":"agy-stop-2","cwd":` + strconv.Quote(homeDir) + `,"workspacePaths":[` + strconv.Quote(homeDir) + `,` + strconv.Quote(repoDir) + `]}`)
	if got := sessionEndProject(inB); got != repoDir {
		t.Fatalf("Payload B sessionEndProject = %q, want repo %q", got, repoDir)
	}

	// Payload C: Explicit non-home cwd is preserved even when workspace_roots also has non-git dir.
	inC := decode(`{"session_id":"explicit-1","cwd":` + strconv.Quote(plainDir) + `,"workspace_roots":[` + strconv.Quote(otherPlain) + `]}`)
	if got := sessionEndProject(inC); got != plainDir {
		t.Fatalf("Payload C sessionEndProject = %q, want %q", got, plainDir)
	}
}

func TestRememberMCPHelperBranches(t *testing.T) {
	tmp := hermeticEnv(t)
	home := filepath.Join(tmp, "home-norm")
	repoDir := filepath.Join(home, "work", "org", "svc")
	workerDir := filepath.Join(repoDir, "pkg", "worker")
	if err := os.MkdirAll(workerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	if got := normalizeProjectName("", repoDir); got != "" {
		t.Fatalf("normalizeProjectName empty = %q, want empty", got)
	}
	if got := normalizeProjectName("org/svc", repoDir); got != "org/svc" {
		t.Fatalf("normalizeProjectName named = %q, want org/svc", got)
	}
	wantProj := sources.ClaudeProjectName(repoDir)
	if got := normalizeProjectName("~/work/org/svc", ""); got != wantProj {
		t.Fatalf("normalizeProjectName tilde = %q, want %q", got, wantProj)
	}

	if got := mcpContentArrayText("not-a-slice"); got != "" {
		t.Fatalf("mcpContentArrayText non-slice = %q, want empty", got)
	}
	mixed := []any{
		"ignore-non-map",
		map[string]any{"type": "image", "text": "skip"},
		map[string]any{"type": "text", "text": "   "},
		map[string]any{"type": "text", "text": "first line"},
		map[string]any{"type": "", "text": "second line"},
	}
	if got := mcpContentArrayText(mixed); got != "first line\nsecond line" {
		t.Fatalf("mcpContentArrayText mixed = %q, want two lines", got)
	}
}
