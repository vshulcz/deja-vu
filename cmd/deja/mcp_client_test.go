package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func TestMCPClientInitializePreservesFields(t *testing.T) {
	frame := []byte(`{"jsonrpc":"2.0","id":9007199254740993,"method":"initialize","params":{"capabilities":{"roots":{}},"_meta":{"clientToken":"synthetic-client-token","other":42}}}`)
	got, err := mcpClientInitialize(frame, "/synthetic/workspace", "synthetic-transport-token")
	if err != nil {
		t.Fatal(err)
	}
	var message map[string]json.RawMessage
	if err := json.Unmarshal(got, &message); err != nil {
		t.Fatal(err)
	}
	if string(message["id"]) != "9007199254740993" {
		t.Fatal("initialize lost the exact request id")
	}
	var params struct {
		Capabilities map[string]json.RawMessage `json:"capabilities"`
		Meta         map[string]json.RawMessage `json:"_meta"`
	}
	if err := json.Unmarshal(message["params"], &params); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"dejaCwd": `"/synthetic/workspace"`, "clientToken": `"synthetic-client-token"`,
		"authorization": `"Bearer synthetic-transport-token"`, "other": "42",
	} {
		if string(params.Meta[key]) != want {
			t.Errorf("metadata %s = %s, want %s", key, params.Meta[key], want)
		}
	}
	if _, ok := params.Capabilities["roots"]; !ok {
		t.Fatal("initialize lost host capabilities")
	}
}

func TestMCPClientInitializeValidation(t *testing.T) {
	for _, frame := range []string{
		`{"method":"initialize"}`, `{"method":"initialize","params":null}`,
		`{"method":"initialize","params":{"_meta":null}}`,
	} {
		if _, err := mcpClientInitialize([]byte(frame), "/synthetic/workspace", ""); err != nil {
			t.Errorf("%s: %v", frame, err)
		}
	}
	for _, frame := range []string{
		`{`, `null`, `{"method":"ping"}`, `{"method":"initialize","params":[]}`,
		`{"method":"initialize","params":{"_meta":[]}}`,
	} {
		if _, err := mcpClientInitialize([]byte(frame), "/synthetic/workspace", ""); err == nil {
			t.Errorf("accepted invalid initialize %s", frame)
		}
	}
}

func TestMCPConnectOptions(t *testing.T) {
	for _, flags := range [][]string{{"--connect", "socket"}, {"--connect=socket"}} {
		opts, err := parseMCPOptions(flags)
		if err != nil || opts.connect != "socket" {
			t.Errorf("%v = %+v, %v", flags, opts, err)
		}
	}
	for _, flags := range [][]string{
		{"--connect"}, {"--connect="}, {"--connect", " "}, {"--connect", "--http"},
		{"--connect=socket", "--http=localhost:8080"},
		{"--connect=socket", "--unix-socket=other"}, {"--connect=socket", "--context-search"},
	} {
		if _, err := parseMCPOptions(flags); err == nil {
			t.Errorf("accepted conflicting or invalid options: %v", flags)
		}
	}
}

func TestMCPConnectUnixSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket transport")
	}
	for _, token := range []string{"", "synthetic-transport-token"} {
		t.Run(token, func(t *testing.T) {
			hermeticEnv(t)
			t.Setenv("DEJA_MCP_TOKEN", token)
			t.Setenv("DEJA_NO_AUTO_INDEX", "1")
			dir := filepath.Join(t.TempDir(), "unused-index")
			socket := shortUnixSockPath(t, "mcp.sock")
			startTestUnixSocketServer(t, dir, socket, false)
			input := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n" +
				`{"jsonrpc":"2.0","id":2,"method":"ping"}` + "\n"
			var output bytes.Buffer
			if err := runMCP(dir, []string{"--connect", socket}, strings.NewReader(input), &output); err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(output.String()), "\n")
			if len(lines) != 2 || !strings.Contains(output.String(), `"serverInfo"`) || strings.Contains(output.String(), `"error"`) {
				t.Fatalf("unexpected proxy response: %s", output.String())
			}
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Errorf("client initialized an index: %v", err)
			}
		})
	}
}

func TestMCPConnectReadAndWriteFailures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket transport")
	}
	hermeticEnv(t)
	t.Setenv("DEJA_NO_AUTO_INDEX", "1")
	socket := shortUnixSockPath(t, "mcp.sock")
	startTestUnixSocketServer(t, t.TempDir(), socket, false)
	for _, frame := range []string{"not-json\n", strings.Repeat("x", mcpMaxFrame+1) + "\n"} {
		if err := connectMCPUnixSocket(t.Context(), socket, strings.NewReader(frame), &bytes.Buffer{}); err == nil {
			t.Fatal("accepted invalid first frame")
		}
	}
	frame := `{"id":1,"method":"initialize"}` + "\n"
	if err := connectMCPUnixSocket(t.Context(), socket, strings.NewReader(frame), failWriter{}); err == nil {
		t.Fatal("ignored stdout failure")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := connectMCPUnixSocket(ctx, socket, strings.NewReader(frame), &bytes.Buffer{}); err == nil {
		t.Fatal("ignored canceled dial")
	}
	if err := runMCP(t.TempDir(), []string{"--connect", socket + ".missing"}, strings.NewReader(frame), &bytes.Buffer{}); err == nil {
		t.Fatal("missing shared service started a server instead")
	}
}

func TestMCPConnectEmptyAndBlankInput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket transport")
	}
	hermeticEnv(t)
	t.Setenv("DEJA_NO_AUTO_INDEX", "1")
	missing := shortUnixSockPath(t, "missing.sock")
	for _, blank := range []string{"", "\n   \t\n"} {
		if err := connectMCPUnixSocket(t.Context(), missing, strings.NewReader(blank), &bytes.Buffer{}); err != nil {
			t.Fatalf("empty/blank connect input %q failed: %v", blank, err)
		}
	}
	socket := shortUnixSockPath(t, "mcp.sock")
	startTestUnixSocketServer(t, t.TempDir(), socket, false)
	input := "\n  \n" + `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"ping"}` + "\n"
	var out bytes.Buffer
	if err := connectMCPUnixSocket(t.Context(), socket, strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"serverInfo"`) {
		t.Fatalf("expected initialize response after leading blank lines, got %s", out.String())
	}
}

func TestMCPSharedInitializeRegistersRepoAndClearsStaleCwd(t *testing.T) {
	root := hermeticEnv(t)
	other := filepath.Join(root, "other")
	repo := filepath.Join(root, "repo-with-memory")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".deja"), 0o755); err != nil {
		t.Fatal(err)
	}
	memPath := filepath.Join(repo, ".deja", "memory.jsonl")
	if err := os.WriteFile(memPath, []byte(`{"id":"1","title":"synthetic rule","text":"use helper"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(other)
	dir := index.DefaultDir()
	sess := newMCPClientSession("")
	withCwd, err := json.Marshal(map[string]any{
		"_meta": map[string]string{"dejaCwd": repo},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, code, msg := handleMCP(dir, rpcRequest{Method: "initialize", Params: withCwd, session: sess}); code != 0 {
		t.Fatalf("initialize with dejaCwd failed: %d %s", code, msg)
	}
	if got := mcpWorkingDirFor(sess); got != filepath.Clean(repo) {
		t.Fatalf("session cwd = %q, want %q", got, filepath.Clean(repo))
	}
	absMem, err := filepath.Abs(memPath)
	if err != nil {
		t.Fatal(err)
	}
	if files := sources.RepoMemoryFiles(); !slices.Contains(files, absMem) {
		t.Fatalf("RepoMemoryFiles() = %v, missing registered %q", files, absMem)
	}
	withoutCwd, err := json.Marshal(map[string]any{
		"clientInfo": map[string]string{"name": "synthetic-client"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, code, msg := handleMCP(dir, rpcRequest{Method: "initialize", Params: withoutCwd, session: sess}); code != 0 {
		t.Fatalf("re-initialize without dejaCwd failed: %d %s", code, msg)
	}
	if got := mcpWorkingDirFor(sess); got != "" {
		t.Fatalf("re-initialize without dejaCwd left stale session cwd %q", got)
	}
}

func TestMCPCallKeyScopedByWorkspace(t *testing.T) {
	sessA := newMCPClientSession("shared-conn")
	sessB := newMCPClientSession("shared-conn")
	for _, s := range []*mcpClientSession{sessA, sessB} {
		s.setClientName("synthetic-client")
		s.setClientToken("synthetic-token")
	}
	sessA.mu.Lock()
	sessA.cwd = "/synthetic/workspace-a"
	sessA.mu.Unlock()
	sessB.mu.Lock()
	sessB.cwd = "/synthetic/workspace-b"
	sessB.mu.Unlock()
	params := json.RawMessage(`{"name":"deja","arguments":{"mode":"recall","query":"auth"}}`)
	keyA := mcpCallKey(rpcRequest{ID: json.RawMessage("1"), Method: "tools/call", Params: params, session: sessA})
	keyB := mcpCallKey(rpcRequest{ID: json.RawMessage("1"), Method: "tools/call", Params: params, session: sessB})
	if keyA == keyB {
		t.Fatal("mcpCallKey collided across sessions with different workspaces")
	}
	scopeA, restA, okA := mcpSplitCallKey(keyA)
	scopeB, restB, okB := mcpSplitCallKey(keyB)
	if !okA || !okB || scopeA == scopeB || restA != restB || !strings.HasPrefix(restA, "tools/call\x00") {
		t.Fatalf("unexpected split results: (%q,%q,%v) vs (%q,%q,%v)", scopeA, restA, okA, scopeB, restB, okB)
	}
}
