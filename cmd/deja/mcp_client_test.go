package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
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
	t.Chdir(other)
	dir := index.DefaultDir()
	sess := newMCPClientSession("")
	withCwd, err := json.Marshal(map[string]any{
		"_meta": map[string]string{"dejaCwd": repo},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, code, msg := handleMCP(dir, rpcRequest{Method: "initialize", Params: withCwd, Scope: mcpSessionScope{sess: sess}}); code != 0 {
		t.Fatalf("initialize with dejaCwd failed: %d %s", code, msg)
	}
	if got := mcpWorkingDirFor(sess); got != filepath.Clean(repo) {
		t.Fatalf("session cwd = %q, want %q", got, filepath.Clean(repo))
	}
	withoutCwd, err := json.Marshal(map[string]any{
		"clientInfo": map[string]string{"name": "synthetic-client"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, code, msg := handleMCP(dir, rpcRequest{Method: "initialize", Params: withoutCwd, Scope: mcpSessionScope{sess: sess}}); code != 0 {
		t.Fatalf("re-initialize without dejaCwd failed: %d %s", code, msg)
	}
	if got := mcpWorkingDirFor(sess); got != "" {
		t.Fatalf("re-initialize without dejaCwd left stale session cwd %q", got)
	}
}

func TestMCPClientAcceptsDiscoverAndStateless2026(t *testing.T) {
	for _, frame := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"server/discover"}`,
	} {
		got, err := mcpClientInitialize([]byte(frame), "/synthetic/workspace", "synthetic-tok")
		if err != nil {
			t.Errorf("rejected valid 2026-07-28 first frame %s: %v", frame, err)
			continue
		}
		if !strings.Contains(string(got), `"/synthetic/workspace"`) || !strings.Contains(string(got), `"Bearer synthetic-tok"`) {
			t.Errorf("frame missing injected meta: %s", got)
		}
	}
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket transport")
	}
	hermeticEnv(t)
	t.Setenv("DEJA_NO_AUTO_INDEX", "1")
	dir := filepath.Join(t.TempDir(), "unused-index")
	socket := shortUnixSockPath(t, "mcp2026.sock")
	startTestUnixSocketServer(t, dir, socket, false)
	meta := `{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}`
	input := `{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":` + meta + `}}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{"_meta":` + meta + `}}` + "\n"
	var out bytes.Buffer
	if err := connectMCPUnixSocket(t.Context(), socket, strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], `"supportedVersions"`) || !strings.Contains(lines[1], `"resultType":"complete"`) {
		t.Fatalf("unexpected unix socket 2026-07-28 response:\n%s", out.String())
	}
}
