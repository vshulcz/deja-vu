package sources

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// grok-dev stores a turn as AI SDK content blocks: the assistant's calls are
// tool-call parts, each result a tool-result part. The reader turned those into
// work records but never counted them, so every grok.db session reported
// ToolCalls and ToolErrors as zero (#6701).
func TestGrokDBWorkCountsCallsAndFailures(t *testing.T) {
	body := `{"role":"assistant","content":[` +
		`{"type":"tool-call","toolName":"bash","input":{"command":"go test ./..."}},` +
		`{"type":"tool-call","toolName":"read_file","input":{"path":"api/main.go"}},` +
		// A call whose input cannot be read is still a call: the name is what
		// the count is made of, and dropping it would undercount the session.
		`{"type":"tool-call","toolName":"write_file","input":"not-a-map"},` +
		// A part with no tool name names nothing, so it counts nothing.
		`{"type":"tool-call","toolName":"","input":{"path":"api/x.go"}},` +
		`{"type":"tool-result","toolName":"bash","output":{"type":"json","value":{"success":false,"error":"exit status 1"}}},` +
		`{"type":"tool-result","toolName":"read_file","output":{"type":"text","value":"package main\n"}},` +
		`{"type":"tool-result","toolName":"bash","output":{"success":true,"output":"ok"}}` +
		`]}`
	_, calls := grokDBWork(body, "/work/api", time.Now())
	var names []string
	failed := 0
	for _, c := range calls {
		if c.failed {
			failed++
		}
		if c.name != "" {
			names = append(names, c.name)
		}
	}
	if got := strings.Join(names, ","); got != "bash,read_file,write_file" {
		t.Errorf("counted calls %q, want bash,read_file,write_file", got)
	}
	if failed != 1 {
		t.Errorf("counted %d failed calls, want 1", failed)
	}
}

// grok-dev's tool-result carries {success, output, error}, sometimes wrapped in
// the AI SDK's {type, value}. Keeping only the first non-empty field threw the
// printed text away whenever a call both printed something and failed (#6701).
func TestGrokDBResultTextKeepsOutputAndError(t *testing.T) {
	for _, tc := range []struct {
		name string
		out  any
		want string
	}{
		{
			name: "wrapped output and error",
			out: map[string]any{"type": "json", "value": map[string]any{
				"success": false, "output": "2 of 9 tests failed", "error": "exit status 1",
			}},
			want: "2 of 9 tests failed\nexit status 1",
		},
		{
			name: "wrapped output only",
			out: map[string]any{"type": "json", "value": map[string]any{
				"success": true, "output": "ok\n",
			}},
			want: "ok",
		},
		{
			name: "wrapped error only",
			out: map[string]any{"type": "json", "value": map[string]any{
				"success": false, "error": "permission denied",
			}},
			want: "permission denied",
		},
		{
			name: "wrapped text value",
			// A plain string value is handed back as the tool wrote it; the
			// caller trims it before it becomes a record.
			out:  map[string]any{"type": "text", "value": "go.mod\n"},
			want: "go.mod\n",
		},
		{
			// An unwrapped result map is the same record without the wrapper.
			name: "unwrapped output",
			out:  map[string]any{"success": true, "output": "main.go\napi.go"},
			want: "main.go\napi.go",
		},
		{
			name: "unwrapped error",
			out:  map[string]any{"success": false, "error": "no such file"},
			want: "no such file",
		},
		{
			name: "content fallback",
			out:  map[string]any{"content": "plain content"},
			want: "plain content",
		},
		{
			name: "nothing to say",
			out:  map[string]any{"success": true},
			want: "",
		},
		{
			name: "not a map",
			out:  "raw string",
			want: "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := grokDBResultText(tc.out); got != tc.want {
				t.Errorf("grokDBResultText(%v) = %q, want %q", tc.out, got, tc.want)
			}
		})
	}
}

// A tool-result records a failure three ways: success false, a non-zero exit
// code, or an error string. All three have to raise ToolErrors, and a clean
// result must not.
func TestGrokDBResultFailed(t *testing.T) {
	for _, tc := range []struct {
		name string
		out  any
		want bool
	}{
		{"success false", map[string]any{"value": map[string]any{"success": false}}, true},
		{"success true", map[string]any{"value": map[string]any{"success": true, "output": "ok"}}, false},
		{"exit code", map[string]any{"value": map[string]any{"exit_code": 2}}, true},
		{"camel exit code", map[string]any{"exitCode": 1}, true},
		{"exit zero", map[string]any{"value": map[string]any{"exit_code": 0, "output": "ok"}}, false},
		{"error string", map[string]any{"success": false, "error": "boom"}, true},
		{"unwrapped failure", map[string]any{"success": false, "output": "partial"}, true},
		{"plain string result", "package main", false},
		{"absent", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := grokDBResultFailed(tc.out); got != tc.want {
				t.Errorf("grokDBResultFailed(%v) = %v, want %v", tc.out, got, tc.want)
			}
		})
	}
}

// The counting has to survive the trip through a real store: what ParseGrokDBSince
// hands back is what recall and the session list show.
func TestGrokDBStoredToolCallsReachTheSession(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not installed")
	}
	db := filepath.Join(t.TempDir(), "grok.db")
	schema := `
CREATE TABLE workspaces (id TEXT PRIMARY KEY, canonical_path TEXT);
CREATE TABLE sessions (id TEXT PRIMARY KEY, workspace_id TEXT, title TEXT, cwd_last TEXT, created_at TEXT);
CREATE TABLE messages (session_id TEXT, seq INTEGER, role TEXT, message_json TEXT, created_at TEXT);
INSERT INTO sessions VALUES ('s1','w1','fix the flaky test','/work/api','2026-07-27T10:00:00.0000000Z');
INSERT INTO messages VALUES ('s1',0,'user','{"role":"user","content":"why does the retry test flake"}','2026-07-27T10:00:00.0000000Z');
INSERT INTO messages VALUES ('s1',1,'assistant','{"role":"assistant","content":[{"type":"text","text":"running the suite"},{"type":"tool-call","toolName":"bash","input":{"command":"go test ./..."}}]}','2026-07-27T10:00:05.0000000Z');
INSERT INTO messages VALUES ('s1',2,'tool','{"role":"tool","content":[{"type":"tool-result","toolName":"bash","output":{"type":"json","value":{"success":false,"output":"--- FAIL: TestRetry","error":"exit status 1"}}}]}','2026-07-27T10:00:09.0000000Z');
INSERT INTO messages VALUES ('s1',3,'assistant','{"role":"assistant","content":[{"type":"tool-call","toolName":"read_file","input":{"path":"api/retry.go"}},{"type":"tool-call","toolName":"bash","input":{"command":"sed -n 1,40p api/retry.go"}}]}','2026-07-27T10:00:12.0000000Z');
INSERT INTO messages VALUES ('s1',4,'tool','{"role":"tool","content":[{"type":"tool-result","toolName":"bash","output":{"type":"json","value":{"success":true,"output":"ok"}}}]}','2026-07-27T10:00:15.0000000Z');
`
	cmd := exec.CommandContext(t.Context(), "sqlite3", db)
	cmd.Stdin = strings.NewReader(schema)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("seed: %v: %s", err, out)
	}

	ss, err := ParseGrokDBSince(db, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 1 {
		t.Fatalf("got %d sessions, want 1", len(ss))
	}
	s := ss[0]
	if got := s.ToolCalls["bash"]; got != 2 {
		t.Errorf("ToolCalls[bash] = %d, want 2 (one failing, one clean)", got)
	}
	if got := s.ToolCalls["read_file"]; got != 1 {
		t.Errorf("ToolCalls[read_file] = %d, want 1", got)
	}
	if s.ToolErrors != 1 {
		t.Errorf("ToolErrors = %d, want 1", s.ToolErrors)
	}
	// The failure's own text has to keep both halves: the tests that failed and
	// the status that said so.
	var output string
	for _, m := range s.Messages {
		if m.Role == RoleToolOutput && strings.Contains(m.Text, "TestRetry") {
			output = m.Text
		}
	}
	if !strings.Contains(output, "--- FAIL: TestRetry") || !strings.Contains(output, "exit status 1") {
		t.Errorf("tool output %q does not carry both the printed text and the error", output)
	}
}
