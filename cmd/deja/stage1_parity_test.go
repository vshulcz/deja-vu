package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/hookengine"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/jsonout"
)

func TestStage1BlameOriginHandoffWipAndMCPModes(t *testing.T) {
	hermeticEnv(t)

	// 1. CLI retired commands redirect to blame and handoff.
	for _, tc := range []struct {
		cmd  string
		want string
	}{
		{"origin", "blame"},
		{"wip", "handoff"},
	} {
		_, err := captureRun(t, tc.cmd)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("deja %s error = %v, want error naming %q", tc.cmd, err, tc.want)
		}
	}

	// 2. MCP retired modes redirect cleanly on both dispatcher and legacy direct calls.
	emptyDir := index.DefaultDir()
	for _, tc := range []struct {
		mode string
		want string
	}{
		{"origin", "blame"},
		{"wip", "handoff"},
	} {
		if _, err := callMCPTool(emptyDir, "deja", json.RawMessage(`{"mode":"`+tc.mode+`"}`)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("MCP deja mode=%q error = %v, want error naming %q", tc.mode, err, tc.want)
		}
		if _, err := callMCPTool(emptyDir, tc.mode, json.RawMessage(`{}`)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("MCP direct %q error = %v, want error naming %q", tc.mode, err, tc.want)
		}
	}

	// 3. The single MCP tool exposes the public modes within its byte budget.
	wantModes := []string{"blame", "context", "fix", "handoff", "how", "orient", "recall", "remember", "review", "show"}
	gotModes := append([]string(nil), declaredModes()...)
	sort.Strings(gotModes)
	if !slices.Equal(gotModes, wantModes) {
		t.Errorf("declaredModes() sorted = %v, want %v", gotModes, wantModes)
	}
	toolJSON, err := json.Marshal(dejaTool())
	if err != nil {
		t.Fatal(err)
	}
	if len(toolJSON) > mcpToolsListCharBudget {
		t.Errorf("dejaTool() marshaled size = %d bytes, want <= %d:\n%s", len(toolJSON), mcpToolsListCharBudget, toolJSON)
	}

	// 4. Git commit + range attribution via deja blame (CLI + MCP) and handoff --json / argumentless fallback.
	repo, git := initOriginTestRepo(t)
	t.Chdir(repo)

	poolFile := filepath.Join(repo, "internal", "pool", "pool.go")
	oldLine := "\tconn.closeWithoutDrainingInflightRequests()\n"
	newLine := "\tconn.drainInflightRequestsBeforeClose()\n"
	if wErr := os.WriteFile(poolFile, []byte("package pool\nfunc shutdown() {\n"+oldLine+"}\n"), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	git(nil, "add", ".")
	git([]string{"GIT_AUTHOR_DATE=2026-09-18T10:05:00Z", "GIT_COMMITTER_DATE=2026-09-18T10:05:00Z"}, "commit", "-qm", "feat: initial pool")
	sha1 := strings.TrimSpace(git(nil, "rev-parse", "HEAD"))

	if wErr := os.WriteFile(poolFile, []byte("package pool\nfunc shutdown() {\n"+newLine+"}\n"), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	git(nil, "add", ".")
	git([]string{"GIT_AUTHOR_DATE=2026-09-18T10:20:00Z", "GIT_COMMITTER_DATE=2026-09-18T10:20:00Z"}, "commit", "-qm", "fix: drain pool safely")
	sha2 := strings.TrimSpace(git(nil, "rev-parse", "HEAD"))

	projDir := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), nonAlnum.ReplaceAllString(repo, "-"))
	writeClaudeFixture(t, filepath.Join(projDir, "sess-pool-1.jsonl"), "sess-pool-1", []string{
		fixtureRow("sess-pool-1", "user", "2026-09-18T10:10:00Z", repo, "drain inflight connections safely before closing"),
		fixtureRow("sess-pool-1", "assistant", "2026-09-18T10:15:00Z", repo, "Decided to drain requests before closing sockets in pool.go."),
		fixtureRow("sess-pool-1", "assistant", "2026-09-18T10:15:30Z", repo, []any{map[string]any{
			"type": "tool_use", "id": "e1", "name": "Edit",
			"input": map[string]any{"file_path": poolFile, "old_string": strings.TrimSpace(oldLine), "new_string": strings.TrimSpace(newLine)},
		}}),
		fixtureToolResult("sess-pool-1", "2026-09-18T10:15:35Z", repo, "e1", "Updated.", false),
		fixtureRow("sess-pool-1", "assistant", "2026-09-18T10:16:00Z", repo, []any{map[string]any{
			"type": "tool_use", "id": "b1", "name": "Bash",
			"input": map[string]any{"command": "go test ./internal/pool"},
		}}),
		fixtureToolResult("sess-pool-1", "2026-09-18T10:16:05Z", repo, "b1", "ok pool 0.01s", false),
	})

	dir := index.DefaultDir()
	if eErr := index.Ensure(dir, "", true, nil); eErr != nil {
		t.Fatalf("index.Ensure: %v", eErr)
	}

	// Single commit JSON via deja blame.
	out, err := captureRun(t, "blame", sha2, "--json")
	if err != nil {
		t.Fatalf("deja blame %s --json: %v", sha2, err)
	}
	var env originEnvelopeJSON
	if uErr := json.Unmarshal([]byte(out), &env); uErr != nil {
		t.Fatalf("unmarshal blame commit json: %v\n%s", uErr, out)
	}
	if env.SchemaVersion != jsonout.Version || len(env.Commits) != 1 || !env.Commits[0].Attributed || env.Commits[0].Session == nil || env.Commits[0].Session.ID != "sess-pool-1" {
		t.Fatalf("unexpected blame commit json: %+v", env)
	}

	// Range JSON via deja blame.
	rangeOut, err := captureRun(t, "blame", sha1+"..HEAD", "--json")
	if err != nil {
		t.Fatalf("deja blame %s..HEAD --json: %v", sha1, err)
	}
	var rangeEnv originEnvelopeJSON
	if uErr := json.Unmarshal([]byte(rangeOut), &rangeEnv); uErr != nil {
		t.Fatalf("unmarshal range json: %v\n%s", uErr, rangeOut)
	}
	if len(rangeEnv.Commits) != 1 { // sha1..HEAD excludes sha1, includes sha2
		t.Fatalf("range commits = %d, want 1 (%+v)", len(rangeEnv.Commits), rangeEnv.Commits)
	}

	// Framed output on commit blame.
	framedOut, err := captureRun(t, "--framed", "blame", sha2)
	if err != nil {
		t.Fatalf("deja --framed blame %s: %v", sha2, err)
	}
	if !hookengine.IsSingleRecallFrame(strings.TrimSpace(framedOut)) || !strings.Contains(framedOut, "sess-poo") {
		t.Errorf("framed blame commit output unexpected:\n%s", framedOut)
	}

	// --attribution rejected cleanly on commit target.
	if _, attrErr := captureRun(t, "blame", "--attribution", sha2); attrErr == nil {
		t.Errorf("deja blame --attribution %s unexpectedly succeeded", sha2)
	}

	// File path existing on disk wins over commit check.
	fileOut, err := captureRun(t, "blame", "internal/pool/pool.go", "--json")
	if err != nil {
		t.Fatalf("deja blame file --json: %v", err)
	}
	if !strings.Contains(fileOut, `"sess-pool-1"`) || strings.Contains(fileOut, `"commits"`) {
		t.Errorf("deja blame file path did not run file blame:\n%s", fileOut)
	}

	// MCP mode="blame" handles commit SHA cleanly.
	mcpOut, err := callMCPTool(dir, "deja", json.RawMessage(`{"mode":"blame","q":"`+sha2+`"}`))
	if err != nil {
		t.Fatalf("MCP blame commit: %v", err)
	}
	if !hookengine.IsSingleRecallFrame(strings.TrimSpace(mcpOut)) || !strings.Contains(mcpOut, "sess-poo") {
		t.Errorf("MCP blame commit output unexpected:\n%s", mcpOut)
	}

	// Invalid handoff --json flag combinations fail cleanly.
	for _, args := range [][]string{
		{"handoff", "--json", "sess-pool-1"},
		{"handoff", "--json", "--to", "claude"},
		{"handoff", "--json", "--exec", "--to", "claude"},
	} {
		if _, hErr := captureRun(t, args...); hErr == nil {
			t.Errorf("deja %v unexpectedly succeeded", args)
		}
	}

	// Valid handoff --json returns wipJSON stop point.
	wipOut, err := captureRun(t, "handoff", "--json")
	if err != nil {
		t.Fatalf("deja handoff --json: %v", err)
	}
	var w wipJSON
	if uErr := json.Unmarshal([]byte(wipOut), &w); uErr != nil {
		t.Fatalf("unmarshal handoff --json: %v\n%s", uErr, wipOut)
	}
	if w.SchemaVersion != jsonout.Version || w.Session != "sess-pool-1" || w.Command != "go test ./internal/pool" || len(w.Lines) == 0 {
		t.Errorf("unexpected handoff --json: %+v", w)
	}

	// Argumentless handoff returns stop-point digest on CLI and MCP.
	cliHandoff, err := captureRun(t, "handoff")
	if err != nil || !strings.Contains(cliHandoff, "picking up work handed off") {
		t.Errorf("deja handoff = (%q, %v), want digest", cliHandoff, err)
	}
	mcpHandoffOut, err := callMCPTool(dir, "deja", json.RawMessage(`{"mode":"handoff"}`))
	if err != nil || !strings.Contains(mcpHandoffOut, "picking up work handed off") {
		t.Errorf("MCP handoff (empty q) = (%q, %v), want digest", mcpHandoffOut, err)
	}
}

func TestStage1OrientAndContextCLIParity(t *testing.T) {
	origLocal := time.Local
	time.Local = time.FixedZone("UTC+14", 14*3600)
	t.Cleanup(func() { time.Local = origLocal })

	hermeticEnv(t)
	repo, git := initOriginTestRepo(t)
	t.Chdir(repo)

	mainFile := filepath.Join(repo, "main.go")
	line1 := "\treturn serveHTTPGracefully(ctx, listener)\n"
	line2 := "\treturn drainConnectionsBeforeExit(ctx, listener)\n"
	if err := os.WriteFile(mainFile, []byte("package main\nfunc run() error {\n"+line1+"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(nil, "add", ".")
	git([]string{"GIT_AUTHOR_DATE=2026-09-18T22:00:00Z", "GIT_COMMITTER_DATE=2026-09-18T22:00:00Z"}, "commit", "-qm", "feat: initial server")

	// Leave an uncommitted modification so `deja review` sees changed_files in working tree.
	if err := os.WriteFile(mainFile, []byte("package main\nfunc run() error {\n"+line2+"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	projDir := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), nonAlnum.ReplaceAllString(repo, "-"))
	writeClaudeFixture(t, filepath.Join(projDir, "sess-ori-1.jsonl"), "sess-ori-1", []string{
		fixtureRow("sess-ori-1", "user", "2026-09-18T22:25:00Z", repo, "fix the failing build in main.go and run tests"),
		fixtureRow("sess-ori-1", "assistant", "2026-09-18T22:28:00Z", repo, []any{map[string]any{
			"type": "tool_use", "id": "b1", "name": "Bash",
			"input": map[string]any{"command": "go test ./pkg/api"},
		}}),
		fixtureToolResult("sess-ori-1", "2026-09-18T22:28:10Z", repo, "b1", "FAIL: undefined: drainConnectionsBeforeExit", true),
		fixtureRow("sess-ori-1", "assistant", "2026-09-18T22:29:00Z", repo, []any{map[string]any{
			"type": "tool_use", "id": "e1", "name": "Edit",
			"input": map[string]any{"file_path": mainFile, "old_string": strings.TrimSpace(line1), "new_string": strings.TrimSpace(line2)},
		}}),
		fixtureToolResult("sess-ori-1", "2026-09-18T22:29:10Z", repo, "e1", "Updated main.go.", false),
		fixtureRow("sess-ori-1", "assistant", "2026-09-18T22:30:00Z", repo, []any{map[string]any{
			"type": "tool_use", "id": "b2", "name": "Bash",
			"input": map[string]any{"command": "go test ./..."},
		}}),
		fixtureToolResult("sess-ori-1", "2026-09-18T22:30:10Z", repo, "b2", "ok myapp 0.12s", false),
	})

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	// 1. deja orient defaults to unframed prose with time.Local dates (UTC 22:30 -> UTC+14 Sep 19).
	orientOut, err := captureRun(t, "orient")
	if err != nil {
		t.Fatalf("deja orient: %v", err)
	}
	if hookengine.IsSingleRecallFrame(strings.TrimSpace(orientOut)) {
		t.Errorf("deja orient should be unframed by default:\n%s", orientOut)
	}
	if !strings.Contains(orientOut, "go test ./...") || !strings.Contains(orientOut, "Sep 19") {
		t.Errorf("deja orient missing expected command or time.Local date Sep 19:\n%s", orientOut)
	}

	// 2. deja orient --project and --limit and --json.
	projOut, err := captureRun(t, "orient", "--project", filepath.Base(repo), "--limit", "1")
	if err != nil {
		t.Fatalf("deja orient --project --limit: %v", err)
	}
	if !strings.Contains(projOut, "main.go") && !strings.Contains(projOut, "go test") {
		t.Errorf("deja orient --project unexpected output:\n%s", projOut)
	}
	jsonOutStr, err := captureRun(t, "orient", "--json", "--limit", "2")
	if err != nil {
		t.Fatalf("deja orient --json: %v", err)
	}
	var env struct {
		SchemaVersion int    `json:"schema_version"`
		Project       string `json:"project"`
		Count         int    `json:"count"`
		Text          string `json:"text"`
	}
	if uErr := json.Unmarshal([]byte(jsonOutStr), &env); uErr != nil {
		t.Fatalf("unmarshal orient json: %v\n%s", uErr, jsonOutStr)
	}
	if env.SchemaVersion != jsonout.Version || env.Project == "" || env.Count <= 0 || !strings.Contains(env.Text, "go test ./...") {
		t.Errorf("unexpected orient json: %+v", env)
	}
	if hookengine.IsSingleRecallFrame(strings.TrimSpace(env.Text)) {
		t.Errorf("orient json text should be unframed:\n%s", env.Text)
	}

	// 3. deja orient error paths.
	for _, bad := range [][]string{
		{"orient", "extra-arg"},
		{"orient", "--unknown"},
		{"orient", "--limit", "0"},
		{"orient", "--limit", "999"},
	} {
		if _, badErr := captureRun(t, bad...); badErr == nil {
			t.Errorf("deja %v unexpectedly succeeded", bad)
		}
	}
	t.Run("missing_HOME", func(t *testing.T) {
		for _, k := range []string{
			"HOME", "USERPROFILE",
			"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME",
			"APPDATA", "LOCALAPPDATA",
			"DEJA_DATA_DIR", "DEJA_INDEX_DIR",
		} {
			t.Setenv(k, "")
		}
		if _, missErr := captureRun(t, "orient"); missErr == nil {
			t.Errorf("deja orient without HOME unexpectedly succeeded")
		}
	})

	// 4. deja context matches deja ctx.
	ctxOut, err := captureRun(t, "ctx", "sess-ori-1")
	if err != nil {
		t.Fatalf("deja ctx: %v", err)
	}
	contextOut, err := captureRun(t, "context", "sess-ori-1")
	if err != nil {
		t.Fatalf("deja context: %v", err)
	}
	if contextOut != ctxOut {
		t.Errorf("deja context output != deja ctx output:\ncontext:\n%s\nctx:\n%s", contextOut, ctxOut)
	}

	// 5. deja --framed wraps all 11 parity read commands in a single recall frame.
	framedCmds := [][]string{
		{"--framed", "search", "drainConnectionsBeforeExit"},
		{"--framed", "recall", "drainConnectionsBeforeExit"},
		{"--framed", "ctx", "sess-ori-1"},
		{"--framed", "context", "sess-ori-1"},
		{"--framed", "show", "sess-ori-1", "--harness", "claude"},
		{"--framed", "fix", "FAIL: undefined: drainConnectionsBeforeExit"},
		{"--framed", "how", "go", "test"},
		{"--framed", "blame", "main.go"},
		{"--framed", "orient"},
		{"orient", "--framed"},
		{"--framed", "handoff"},
		{"--framed", "review"},
	}
	for _, args := range framedCmds {
		out, err := captureRun(t, args...)
		if err != nil {
			t.Errorf("deja %v error = %v", args, err)
			continue
		}
		if !hookengine.IsSingleRecallFrame(strings.TrimSpace(out)) {
			t.Errorf("deja %v not single-framed:\n%s", args, out)
		}
	}
}
