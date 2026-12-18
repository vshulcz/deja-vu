package sources

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/model"
)

// parseCopilotAgentOne parses events as one transcript and wants one session.
func parseCopilotAgentOne(tb testing.TB, events string) model.Session {
	tb.Helper()
	p := filepath.Join(tb.TempDir(), "GitHub.copilot-chat", "transcripts", "run.jsonl")
	ss, err := parseCopilotAgentTranscript(p, []byte(events))
	if err != nil || len(ss) != 1 {
		tb.Fatalf("parse: %v, %d sessions, want one", err, len(ss))
	}
	return ss[0]
}

// copilotAgentTexts is the text of every message of role, in order.
func copilotAgentTexts(s model.Session, role string) []string {
	var out []string
	for _, m := range s.Messages {
		if m.Role == role {
			out = append(out, m.Text)
		}
	}
	return out
}

// A call's arguments are read whether the event carries them as an object or
// as a JSON-encoded string, in a reply's tool requests and in an execution
// start alike. A field typed for one encoding failed the whole event on the
// other, and the reply's text went with it.
func TestCopilotAgentToolArgumentsObjectOrString(t *testing.T) {
	const events = `{"type":"assistant.message","timestamp":"2026-12-16T10:00:00Z","data":{"content":"Running the tests.","toolRequests":[{"toolCallId":"t1","name":"run_in_terminal","arguments":{"command":"go test ./..."}}]}}
{"type":"assistant.message","timestamp":"2026-12-16T10:00:01Z","data":{"content":"Vetting.","toolRequests":[{"toolCallId":"t2","name":"run_in_terminal","arguments":"{\"command\":\"go vet ./...\"}"}]}}
{"type":"tool.execution_start","timestamp":"2026-12-16T10:00:02Z","data":{"toolCallId":"t3","toolName":"run_in_terminal","arguments":"{\"command\":\"make lint\"}"}}
{"type":"tool.execution_start","timestamp":"2026-12-16T10:00:03Z","data":{"toolCallId":"e1","toolName":"replace_string_in_file","arguments":"{\"filePath\":\"fixture/string.go\",\"oldString\":\"var stringFixtureFlag = false\",\"newString\":\"var stringFixtureFlag = true\"}"}}
{"type":"tool.execution_start","timestamp":"2026-12-16T10:00:04Z","data":{"toolCallId":"e2","toolName":"replace_string_in_file","arguments":{"filePath":"fixture/object.go","oldString":"var objectFixtureFlag = false","newString":"var objectFixtureFlag = true"}}}
{"type":"tool.execution_complete","timestamp":"2026-12-16T10:00:05Z","data":{"toolCallId":"e1","success":true}}
{"type":"tool.execution_complete","timestamp":"2026-12-16T10:00:06Z","data":{"toolCallId":"e2","success":true}}
{"type":"assistant.message","timestamp":"2026-12-16T10:00:07Z","data":{"content":"Odd arguments.","toolRequests":[{"toolCallId":"o1","name":"run_in_terminal","arguments":null},{"toolCallId":"o2","name":"run_in_terminal","arguments":42},{"toolCallId":"o3","name":"run_in_terminal","arguments":"not json"},{"toolCallId":"o4","name":"run_in_terminal","arguments":[{"command":"ls"}]}]}}
`
	s := parseCopilotAgentOne(t, events)
	// Arguments of any other shape are no arguments, and the reply is kept.
	if got := copilotAgentTexts(s, "assistant"); !slices.Equal(got, []string{"Running the tests.", "Vetting.", "Odd arguments."}) {
		t.Errorf("assistant messages = %q, want every reply", got)
	}
	if got := copilotAgentTexts(s, RoleCommand); !slices.Equal(got, []string{"$ go test ./...", "$ go vet ./...", "$ make lint"}) {
		t.Errorf("commands = %q, want one per call in either encoding", got)
	}
	edits := copilotAgentTexts(s, RoleEdit)
	if len(edits) != 2 || !strings.Contains(edits[0], "string.go") || !strings.Contains(edits[1], "object.go") {
		t.Errorf("edit records = %q, want the string- and object-encoded edits", edits)
	}
}

// A session.start with no startTime of its own starts the session at the time
// the event was written, not at the first message after it.
func TestCopilotAgentSessionStartFallsBackToEventTime(t *testing.T) {
	const ask = `{"type":"user.message","timestamp":"2026-12-16T09:05:00Z","data":{"content":"Why does the build fail?"}}`
	s := parseCopilotAgentOne(t, `{"type":"session.start","timestamp":"2026-12-16T09:00:00Z","data":{"sessionId":"no-start-time"}}`+"\n"+ask+"\n")
	if want := time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC); s.ID != "no-start-time" || !s.Started.Equal(want) {
		t.Errorf("session %q started %v, want no-start-time started %v", s.ID, s.Started, want)
	}
	// A startTime of its own still wins over the event's.
	s = parseCopilotAgentOne(t, `{"type":"session.start","timestamp":"2026-12-16T09:00:00Z","data":{"startTime":"2026-12-16T08:59:30Z"}}`+"\n"+ask+"\n")
	if want := time.Date(2026, 12, 16, 8, 59, 30, 0, time.UTC); !s.Started.Equal(want) {
		t.Errorf("started %v, want the startTime %v", s.Started, want)
	}
}

// A call that starts twice under one id, a retry, is one call: when it never
// finishes, its requested edit is kept once, not once per start.
func TestCopilotAgentRetriedCallHoldsOneEdit(t *testing.T) {
	const start = `{"type":"tool.execution_start","data":{"toolCallId":"r1","toolName":"replace_string_in_file","arguments":{"filePath":"fixture/retry.go","oldString":"var retriedFixtureFlag = false","newString":"var retriedFixtureFlag = true"}}}`
	s := parseCopilotAgentOne(t, start+"\n"+start+"\n")
	if edits := copilotAgentTexts(s, RoleEdit); len(edits) != 1 || !strings.Contains(edits[0], "retry.go") {
		t.Errorf("edit records = %q, want the retried edit once", edits)
	}
	if writes := copilotAgentTexts(s, RoleWrote); len(writes) != 1 {
		t.Errorf("written records = %q, want one", writes)
	}
}

// A finished call is counted under its tool and, when it failed, among the
// session's tool errors; its exit code is stamped on the command it ran, and
// what it printed is kept as tool output, whatever shape the result has.
func TestCopilotAgentToolCompleteRecordsOutcome(t *testing.T) {
	const events = `{"type":"assistant.message","timestamp":"2026-12-16T11:00:00Z","data":{"toolRequests":[{"toolCallId":"c1","name":"run_in_terminal","arguments":"{\"command\":\"go test ./queue\"}"}]}}
{"type":"tool.execution_start","timestamp":"2026-12-16T11:00:00Z","data":{"toolCallId":"c1","toolName":"run_in_terminal","arguments":{"command":"go test ./queue"}}}
{"type":"tool.execution_complete","timestamp":"2026-12-16T11:00:04Z","data":{"toolCallId":"c1","success":true,"result":{"content":"--- FAIL: TestRetry (0.01s)\nFAIL\tqueue\t0.4s"},"toolTelemetry":{"metrics":{"exit_code":1}}}}
{"type":"tool.execution_start","timestamp":"2026-12-16T11:00:05Z","data":{"toolCallId":"c2","toolName":"run_in_terminal","arguments":{"command":"go build ./..."}}}
{"type":"tool.execution_complete","timestamp":"2026-12-16T11:00:09Z","data":{"toolCallId":"c2","success":true,"result":{"content":"ok\n<shellId: 0 completed with exit code 0>"}}}
{"type":"tool.execution_start","timestamp":"2026-12-16T11:00:10Z","data":{"toolCallId":"r1","toolName":"read_file","arguments":{"filePath":"fixture/missing.go"}}}
{"type":"tool.execution_complete","timestamp":"2026-12-16T11:00:11Z","data":{"toolCallId":"r1","success":false,"error":{"message":"file not found: fixture/missing.go"}}}
{"type":"tool.execution_start","timestamp":"2026-12-16T11:00:12Z","data":{"toolCallId":"s1","toolName":"file_search","arguments":{"query":"**/*.go"}}}
{"type":"tool.execution_complete","timestamp":"2026-12-16T11:00:13Z","data":{"toolCallId":"s1","success":true,"result":[{"type":"text","text":"queue/retry.go"},{"type":"text","text":"queue/retry_test.go"}]}}
{"type":"tool.execution_complete","timestamp":"2026-12-16T11:00:14Z","data":{"toolCallId":"x1","success":true,"result":42}}
{"type":"tool.execution_complete","timestamp":"2026-12-16T11:00:15Z","data":{"toolCallId":"x2","success":true,"result":"plain text"}}
{"type":"tool.execution_complete","timestamp":"2026-12-16T11:00:16Z","data":{"toolCallId":"x3","success":true,"result":{"content":{"nested":true}}}}
{"type":"tool.execution_complete","timestamp":"2026-12-16T11:00:17Z","data":null}
`
	s := parseCopilotAgentOne(t, events)
	if got := copilotAgentTexts(s, RoleCommand); !slices.Equal(got, []string{"$ go test ./queue  → exit 1", "$ go build ./...  → exit 0"}) {
		t.Errorf("commands = %q, want each stamped with its exit code", got)
	}
	if want := map[string]int{"run_in_terminal": 2, "read_file": 1, "file_search": 1}; !maps.Equal(s.ToolCalls, want) || s.ToolErrors != 2 {
		t.Errorf("tool calls = %v with %d errors, want %v with 2", s.ToolCalls, s.ToolErrors, want)
	}
	want := []string{
		"--- FAIL: TestRetry (0.01s)\nFAIL\tqueue\t0.4s",
		"ok\n<shellId: 0 completed with exit code 0>",
		"file not found: fixture/missing.go",
		"queue/retry.go\nqueue/retry_test.go",
		"plain text",
	}
	if got := copilotAgentTexts(s, RoleToolOutput); !slices.Equal(got, want) {
		t.Errorf("tool output = %q, want %q", got, want)
	}

	t.Setenv("DEJA_INDEX_TOOL_OUTPUT", "0")
	if got := copilotAgentTexts(parseCopilotAgentOne(t, events), RoleToolOutput); len(got) != 0 {
		t.Errorf("tool output with DEJA_INDEX_TOOL_OUTPUT=0 = %q, want none", got)
	}
}

// copilotAgentShellCall is a transcript of one shell call: the reply that
// requests it, its start and its completion, with the arguments written as an
// object or as a JSON-encoded string.
func copilotAgentShellCall(tb testing.TB, id, command, output string, code int, success, asString bool) []byte {
	tb.Helper()
	var args any = map[string]any{"command": command}
	if asString {
		b, err := json.Marshal(args)
		if err != nil {
			tb.Fatal(err)
		}
		args = string(b)
	}
	events := []map[string]any{
		{"type": "session.start", "timestamp": "2026-12-16T12:00:00Z", "data": map[string]any{"sessionId": "fuzz"}},
		{"type": "assistant.message", "timestamp": "2026-12-16T12:00:01Z", "data": map[string]any{
			"content":      "Running it.",
			"toolRequests": []any{map[string]any{"toolCallId": id, "name": "run_in_terminal", "arguments": args}},
		}},
		{"type": "tool.execution_start", "timestamp": "2026-12-16T12:00:01Z", "data": map[string]any{
			"toolCallId": id, "toolName": "run_in_terminal", "arguments": args,
		}},
		{"type": "tool.execution_complete", "timestamp": "2026-12-16T12:00:02Z", "data": map[string]any{
			"toolCallId": id, "success": success, "result": map[string]any{"content": output},
			"toolTelemetry": map[string]any{"metrics": map[string]any{"exit_code": code}},
		}},
	}
	var out []byte
	for _, e := range events {
		line, err := json.Marshal(e)
		if err != nil {
			tb.Fatal(err)
		}
		out = append(append(out, line...), '\n')
	}
	return out
}

// sameCopilotAgentSessions compares two parses of one transcript, with times
// compared as instants.
func sameCopilotAgentSessions(a, b []model.Session) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.ID != y.ID || !x.Started.Equal(y.Started) || !x.Updated.Equal(y.Updated) ||
			!maps.Equal(x.ToolCalls, y.ToolCalls) || x.ToolErrors != y.ToolErrors || len(x.Messages) != len(y.Messages) {
			return false
		}
		for j, m := range x.Messages {
			if m.Role != y.Messages[j].Role || m.Text != y.Messages[j].Text || !m.Time.Equal(y.Messages[j].Time) {
				return false
			}
		}
	}
	return true
}

// FuzzParseCopilotAgentTranscript reads arbitrary event logs, which must parse
// without a panic into at most one session, and one shell call built from the
// fuzzed parts with its arguments written both ways: the two must read the
// same, the call is counted once and fails exactly when it says so, its
// command carries the exit code, and what it printed is kept.
func FuzzParseCopilotAgentTranscript(f *testing.F) {
	for _, log := range []string{
		`{"type":"session.start","timestamp":"2026-12-16T09:00:00Z","data":{"sessionId":"s"}}`,
		`{"type":"assistant.message","data":{"content":"x","toolRequests":[{"toolCallId":"a","name":"run_in_terminal","arguments":{"command":"ls"}}]}}`,
		`{"type":"assistant.message","data":{"toolRequests":[{"toolCallId":"a","name":"run_in_terminal","arguments":"{\"command\":\"ls\"}"}]}}` + "\n" +
			`{"type":"tool.execution_complete","data":{"toolCallId":"a","success":false,"result":{"content":"no\n<shellId: 0 completed with exit code 2>"}}}`,
		`{"type":"tool.execution_start","data":{"toolCallId":"e","toolName":"replace_string_in_file","arguments":"{\"filePath\":\"a.go\",\"oldString\":\"x\",\"newString\":\"y\"}"}}` + "\n" +
			`{"type":"tool.execution_start","data":{"toolCallId":"e","toolName":"replace_string_in_file","arguments":{"filePath":"a.go","oldString":"x","newString":"y"}}}`,
		`{"type":"tool.execution_complete","data":{"toolCallId":"z","result":[1,"two",{"text":"three"}],"error":"boom"}}`,
		`{"type":"tool.execution_complete","data":[]}` + "\n" + `{"type":"tool.execution_complete","data":{"result":true}}`,
		"\xEF\xBB\xBF{\"type\":\"user.message\",\"data\":{\"content\":\"hi\"}}\n{",
	} {
		f.Add(log, "call-1", "go test ./...", "--- FAIL: TestRetry", 1, true)
	}
	f.Add("", "c", "  ", "ok\n<shellId: 0 completed with exit code 3>", -4, false)
	f.Add("{", "c", "make\nmake install", "", 300, true)
	f.Add("", "", "echo hi", "hi", 0, true)
	dir := f.TempDir()
	p := filepath.Join(dir, "GitHub.copilot-chat", "transcripts", "fuzz.jsonl")
	f.Fuzz(func(t *testing.T, log, id, command, output string, code int, success bool) {
		if ss, err := parseCopilotAgentTranscript(p, []byte(log)); err != nil || len(ss) > 1 {
			t.Fatalf("parse(%q) = %d sessions, %v, want at most one", log, len(ss), err)
		}

		code %= 1000
		var parsed [2][]model.Session
		for i, asString := range []bool{false, true} {
			ss, err := parseCopilotAgentTranscript(p, copilotAgentShellCall(t, id, command, output, code, success, asString))
			if err != nil || len(ss) != 1 {
				t.Fatalf("shell call (string arguments %t) = %d sessions, %v, want one", asString, len(ss), err)
			}
			parsed[i] = ss
		}
		if !sameCopilotAgentSessions(parsed[0], parsed[1]) {
			t.Fatalf("object and string arguments differ:\n%+v\n%+v", parsed[0], parsed[1])
		}
		s := parsed[0][0]
		if want := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC); !s.Started.Equal(want) {
			t.Errorf("started %v, want the session.start event time %v", s.Started, want)
		}
		if id == "" {
			// Without an id the request and the start are not joined, and
			// the completion names no call.
			return
		}

		wantCode := code
		if wantCode < -255 || wantCode > 255 {
			wantCode = 1
		}
		wantErrors := 0
		if !success || wantCode != 0 {
			wantErrors = 1
		}
		if want := map[string]int{"run_in_terminal": 1}; !maps.Equal(s.ToolCalls, want) || s.ToolErrors != wantErrors {
			t.Errorf("tool calls = %v with %d errors, want %v with %d", s.ToolCalls, s.ToolErrors, want, wantErrors)
		}

		// A code below 0 is a failure but no exit status to stamp.
		cmds := copilotAgentTexts(s, RoleCommand)
		blank := strings.TrimSpace(command) == ""
		want := "$ " + firstLineTrim(command)
		if wantCode >= 0 {
			want += fmt.Sprintf("  → exit %d", wantCode)
		}
		switch {
		case blank && len(cmds) != 0:
			t.Errorf("commands = %q for a blank command, want none", cmds)
		case !blank && len(cmds) != 1:
			t.Errorf("commands = %q, want the call's one command", cmds)
		case !blank && utf8.ValidString(command) && !strings.Contains(command, "→ exit") && cmds[0] != want:
			t.Errorf("command = %q, want %q", cmds[0], want)
		}

		outs := copilotAgentTexts(s, RoleToolOutput)
		trimmed := strings.TrimSpace(output)
		switch {
		case trimmed == "" && len(outs) != 0:
			t.Errorf("tool output = %q for a blank result, want none", outs)
		case trimmed != "" && len(outs) != 1:
			t.Errorf("tool output = %q, want the call's one output", outs)
		case trimmed != "" && utf8.ValidString(output) && outs[0] != capParsedMessage(trimmed):
			t.Errorf("tool output = %q, want %q", outs[0], trimmed)
		}
	})
}
