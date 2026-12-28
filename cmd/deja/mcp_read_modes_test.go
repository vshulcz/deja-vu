package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/usage"
)

func TestMCPReadModesDeclaredAndRestoreExcluded(t *testing.T) {
	hermeticEnv(t)

	declared := declaredModes()
	for _, want := range []string{"handoff", "review", "blame"} {
		if !slices.Contains(declared, want) {
			t.Errorf("declaredModes() = %v, missing %q", declared, want)
		}
	}
	for _, retired := range []string{"restore", "wip", "origin"} {
		if slices.Contains(declared, retired) {
			t.Errorf("declaredModes() unexpectedly exposes %q: %v", retired, declared)
		}
	}

	resp := driveMCP(t, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	res, _ := resp[0]["result"].(map[string]any)
	tools, _ := res["tools"].([]any)
	if len(tools) == 0 {
		t.Fatalf("tools/list returned no tools: %#v", resp[0])
	}
	tool, _ := tools[0].(map[string]any)
	schema, _ := tool["inputSchema"].(map[string]any)
	props, _ := schema["properties"].(map[string]any)
	modeProp, _ := props["mode"].(map[string]any)
	enumAny, _ := modeProp["enum"].([]any)
	var enum []string
	for _, v := range enumAny {
		if s, ok := v.(string); ok {
			enum = append(enum, s)
		}
	}
	for _, want := range []string{"handoff", "review", "blame"} {
		if !slices.Contains(enum, want) {
			t.Errorf("tools/list mode enum = %v, missing %q", enum, want)
		}
	}
	for _, retired := range []string{"restore", "wip", "origin"} {
		if slices.Contains(enum, retired) {
			t.Errorf("tools/list mode enum unexpectedly exposes %q: %v", retired, enum)
		}
	}

	dir := index.DefaultDir()
	if _, err := callMCPTool(dir, "deja", json.RawMessage(`{"mode":"restore"}`)); err == nil || !strings.Contains(err.Error(), "restore") {
		t.Errorf("mode=restore err = %v, want error naming restore", err)
	}
	if _, err := callMCPTool(dir, "deja", json.RawMessage(`{"mode":"origin"}`)); err == nil || !strings.Contains(err.Error(), "blame") {
		t.Errorf("mode=origin err = %v, want error naming blame", err)
	}
	if _, err := callMCPTool(dir, "deja", json.RawMessage(`{"mode":"wip"}`)); err == nil || !strings.Contains(err.Error(), "handoff") {
		t.Errorf("mode=wip err = %v, want error naming handoff", err)
	}
}

func TestMCPReadModesWipPolicyAndUsage(t *testing.T) {
	tmp := hermeticEnv(t)
	repo := t.TempDir()
	t.Chdir(repo)

	proj := nonAlnum.ReplaceAllString(repo, "-")
	sessPath := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), proj, "sess-wip-1.jsonl")
	writeClaudeFixture(t, sessPath, "sess-wip-1", []string{
		fixtureRow("sess-wip-1", "user", "2026-04-01T10:00:00Z", repo, "fix the backoff jitter in queue worker"),
		fixtureRow("sess-wip-1", "assistant", "2026-04-01T10:01:00Z", repo, []any{map[string]any{
			"type": "tool_use", "id": "w1", "name": "Edit",
			"input": map[string]any{"file_path": filepath.Join(repo, "worker.go"), "old_string": "a", "new_string": "b"},
		}}),
		fixtureToolResult("sess-wip-1", "2026-04-01T10:01:05Z", repo, "w1", "Edited.", false),
		fixtureRow("sess-wip-1", "assistant", "2026-04-01T10:02:00Z", repo, "Using capped exponential backoff with jitter in worker.go."),
	})

	cfg := filepath.Join(tmp, "config", "deja")
	if err := os.MkdirAll(cfg, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	writePolicy := func(mcpLocal bool) {
		val := "false"
		if mcpLocal {
			val = "true"
		}
		if err := os.WriteFile(filepath.Join(cfg, "policy.json"),
			[]byte(`{"activations":{"mcp":{"local":`+val+`},"search":{"local":true}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}

	writePolicy(false)
	deniedOut, err := callMCPTool(dir, "deja", json.RawMessage(`{"mode":"handoff"}`))
	if err != nil {
		t.Fatalf("handoff while policy denies: %v", err)
	}
	if strings.Contains(deniedOut, "backoff") || strings.Contains(deniedOut, "worker.go") {
		t.Fatalf("handoff leaked local session despite mcp policy deny:\n%s", deniedOut)
	}
	if strings.Contains(deniedOut, "no session") {
		t.Fatalf("handoff returned false negative while policy hid history:\n%s", deniedOut)
	}

	writePolicy(true)
	allowedOut, err := callMCPTool(dir, "deja", json.RawMessage(`{"mode":"handoff"}`))
	if err != nil {
		t.Fatalf("handoff while policy allows: %v", err)
	}
	for _, want := range []string{"<deja-recall>", "</deja-recall>", "backoff", "worker.go"} {
		if !strings.Contains(allowedOut, want) {
			t.Errorf("handoff output missing %q:\n%s", want, allowedOut)
		}
	}

	var sawHandoff bool
	for _, ev := range usage.Events(dir, 0) {
		if ev.Kind == usage.KindHandoff && !ev.Empty && ev.Bytes > 0 {
			sawHandoff = true
			break
		}
	}
	if !sawHandoff {
		t.Errorf("usage log missing non-empty %q event", usage.KindHandoff)
	}
}

func TestMCPReadModesReviewPolicyAndUsage(t *testing.T) {
	tmp := hermeticEnv(t)
	repo := initReviewRepo(t)
	t.Setenv("DEJA_REPO_DIR", repo)
	t.Chdir(repo)

	now := time.Date(2026, 3, 15, 10, 0, 0, 0, time.UTC)
	if err := sources.AppendNoteTagged("proj", "pool.go connections must close before retry", []string{"pool"}, now); err != nil {
		t.Fatal(err)
	}
	claudeFile := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), encodeClaudeDirForTest(repo), "sess-pool-review.jsonl")
	if err := os.MkdirAll(filepath.Dir(claudeFile), 0o755); err != nil {
		t.Fatal(err)
	}
	rec1 := `{"type":"user","sessionId":"sess-pool-review","cwd":` + `"` + filepath.ToSlash(repo) + `"` + `,"timestamp":"2026-03-14T10:00:00Z","message":{"role":"user","content":"fix pool.go connection leak"}}`
	rec2 := `{"type":"assistant","sessionId":"sess-pool-review","cwd":` + `"` + filepath.ToSlash(repo) + `"` + `,"timestamp":"2026-03-14T10:01:00Z","message":{"role":"assistant","content":"closed idle connections in pool.go before retry"}}`
	if err := os.WriteFile(claudeFile, []byte(rec1+"\n"+rec2+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "pool.go"), []byte("package main\nfunc pool() { /* changed */ }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}

	wtOut, err := callMCPTool(dir, "deja", json.RawMessage(`{"mode":"review"}`))
	if err != nil {
		t.Fatalf("review working-tree: %v", err)
	}
	for _, want := range []string{"<deja-recall>", "working-tree", "pool.go connections", "sess-poo"} {
		if !strings.Contains(wtOut, want) {
			t.Errorf("review working-tree output missing %q:\n%s", want, wtOut)
		}
	}

	headOut, err := callMCPTool(dir, "deja", json.RawMessage(`{"mode":"review","q":"HEAD","harness":"claude","limit":1}`))
	if err != nil {
		t.Fatalf("review HEAD: %v", err)
	}
	if !strings.Contains(headOut, "pool.go") {
		t.Errorf("review HEAD missing pool.go:\n%s", headOut)
	}

	var sawReview bool
	for _, ev := range usage.Events(dir, 0) {
		if ev.Kind == usage.KindReview && !ev.Empty && ev.Bytes > 0 {
			sawReview = true
			break
		}
	}
	if !sawReview {
		t.Errorf("usage log missing non-empty %q event", usage.KindReview)
	}

	cfg := filepath.Join(tmp, "config", "deja")
	if mkErr := os.MkdirAll(cfg, 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	if wErr := os.WriteFile(filepath.Join(cfg, "policy.json"),
		[]byte(`{"activations":{"mcp":{"local":false,"repo":false},"search":{"local":true,"repo":true}}}`), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	deniedOut, err := callMCPTool(dir, "deja", json.RawMessage(`{"mode":"review"}`))
	if err != nil {
		t.Fatalf("review while policy denies: %v", err)
	}
	if strings.Contains(deniedOut, "pool.go connections") || strings.Contains(deniedOut, "sess-poo") {
		t.Fatalf("review leaked data despite mcp policy deny:\n%s", deniedOut)
	}
	if strings.Contains(deniedOut, "no prior sessions or settled notes") {
		t.Fatalf("review gave false negative while policy hid history:\n%s", deniedOut)
	}
}

func TestMCPReadModesOriginPolicyAndUsage(t *testing.T) {
	tmp := hermeticEnv(t)
	repo, git := initOriginTestRepo(t)
	t.Chdir(repo)

	poolFile := filepath.Join(repo, "internal", "pool", "pool.go")
	line := "\tconn.drainInflightRequestsBeforeClose()\n"
	if err := os.WriteFile(poolFile, []byte("package pool\n\nfunc shutdown() {\n"+line+"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(nil, "add", ".")
	git([]string{"GIT_AUTHOR_DATE=2026-09-18T10:20:00Z", "GIT_COMMITTER_DATE=2026-09-18T10:20:00Z"}, "commit", "-qm", "fix(pool): drain requests")
	sha := strings.TrimSpace(git(nil, "rev-parse", "HEAD"))

	projDir := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), nonAlnum.ReplaceAllString(repo, "-"))
	writeClaudeFixture(t, filepath.Join(projDir, "sess-origin-1.jsonl"), "sess-origin-1", []string{
		fixtureRow("sess-origin-1", "user", "2026-09-18T10:10:00Z", repo, "drain requests before close"),
		fixtureRow("sess-origin-1", "assistant", "2026-09-18T10:15:00Z", repo, "Root cause: shutdown closed the socket early."),
		fixtureRow("sess-origin-1", "assistant", "2026-09-18T10:15:30Z", repo, []any{map[string]any{
			"type": "tool_use", "id": "w1", "name": "Write",
			"input": map[string]any{"file_path": poolFile, "content": "package pool\n\nfunc shutdown() {\n" + line + "}\n"},
		}}),
		fixtureToolResult("sess-origin-1", "2026-09-18T10:15:35Z", repo, "w1", "File created.", false),
	})

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}

	out, err := callMCPTool(dir, "deja", json.RawMessage(`{"mode":"blame","q":"`+sha+`","harness":"claude","limit":1}`))
	if err != nil {
		t.Fatalf("blame with commit q: %v", err)
	}
	for _, want := range []string{"<deja-recall>", "</deja-recall>", "drain requests before close", "sess-ori"} {
		if !strings.Contains(out, want) {
			t.Errorf("blame commit output missing %q:\n%s", want, out)
		}
	}

	var sawBlame bool
	for _, ev := range usage.Events(dir, 0) {
		if ev.Kind == usage.KindBlame && !ev.Empty && ev.Bytes > 0 {
			sawBlame = true
			break
		}
	}
	if !sawBlame {
		t.Errorf("usage log missing non-empty %q event", usage.KindBlame)
	}

	cfg := filepath.Join(tmp, "config", "deja")
	if mkErr := os.MkdirAll(cfg, 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	if wErr := os.WriteFile(filepath.Join(cfg, "policy.json"),
		[]byte(`{"activations":{"mcp":{"local":false},"search":{"local":true}}}`), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	deniedOut, err := callMCPTool(dir, "deja", json.RawMessage(`{"mode":"blame","q":"`+sha+`"}`))
	if err != nil {
		t.Fatalf("blame commit while policy denies: %v", err)
	}
	if strings.Contains(deniedOut, "sess-ori") || strings.Contains(deniedOut, "drain requests before close") {
		t.Fatalf("blame commit leaked session despite mcp policy deny:\n%s", deniedOut)
	}
	if strings.Contains(deniedOut, "no indexed session wrote the lines") {
		t.Fatalf("blame commit gave false negative while policy hid history:\n%s", deniedOut)
	}
}
