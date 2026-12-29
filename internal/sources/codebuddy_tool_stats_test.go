package sources

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseCodeBuddyTracksToolCallsAndErrors(t *testing.T) {
	home := cb4Env(t)
	proj := filepath.Join(home, ".workbuddy", "projects", "repo-tools")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(proj, "wb-tools-1.jsonl")
	body := `{"type":"message","role":"user","cwd":"/work/repo","timestamp":1772615400000,"content":[{"type":"input_text","text":"run checks"}]}` + "\n" +
		// 1. Clean Bash call (exitCode 0, status completed) — NOT an error.
		`{"type":"function_call","callId":"c1","name":"Bash","arguments":"{\"command\":\"go version\"}","cwd":"/work/repo","timestamp":1772615401000}` + "\n" +
		`{"type":"function_call_result","callId":"c1","name":"Bash","status":"completed","cwd":"/work/repo","timestamp":1772615402000,"output":{"type":"text","text":"Command: go version\nStdout: go1.27\nExit Code: 0"},"providerData":{"toolResult":{"rawResponse":{"exitCode":0,"tool_error_code":"0"}}}}` + "\n" +
		// 2. Bash call failing via non-zero exitCode + is_error.
		`{"type":"function_call","callId":"c2","name":"Bash","arguments":"{\"command\":\"go test ./...\"}","cwd":"/work/repo","timestamp":1772615403000}` + "\n" +
		`{"type":"function_call_result","callId":"c2","name":"Bash","status":"completed","cwd":"/work/repo","timestamp":1772615404000,"output":{"type":"text","text":"Command: go test ./...\nStdout: FAIL\nExit Code: 1"},"providerData":{"toolResult":{"rawResponse":{"exitCode":1,"is_error":true,"tool_error_code":"8002"}}}}` + "\n" +
		// 3. Glob call with status "incomplete" and tool_error_code 7204.
		`{"type":"function_call","callId":"c3","name":"Glob","arguments":"{\"pattern\":\"*.go\"}","cwd":"/work/repo","timestamp":1772615405000}` + "\n" +
		`{"type":"function_call_result","callId":"c3","name":"Glob","status":"incomplete","cwd":"/work/repo","timestamp":1772615406000,"output":{"type":"text","text":"failed"},"providerData":{"toolResult":{"rawResponse":{"tool_error_code":"7204"}}}}` + "\n" +
		// 4. Write call denied by sandbox (status completed, sandboxDenied true).
		`{"type":"function_call","callId":"c4","name":"Write","arguments":"{\"file_path\":\"/etc/x\",\"content\":\"no\"}","cwd":"/work/repo","timestamp":1772615407000}` + "\n" +
		`{"type":"function_call_result","callId":"c4","name":"Write","status":"completed","cwd":"/work/repo","timestamp":1772615408000,"output":{"type":"text","text":"denied"},"providerData":{"toolResult":{"rawResponse":{"sandboxDenied":true}}}}` + "\n" +
		// 5. Read call returning non-zero tool_error_code without is_error.
		`{"type":"function_call","callId":"c5","name":"Read","arguments":"{\"file_path\":\"/work/repo/missing.go\"}","cwd":"/work/repo","timestamp":1772615409000}` + "\n" +
		`{"type":"function_call_result","callId":"c5","name":"Read","status":"completed","cwd":"/work/repo","timestamp":1772615410000,"output":{"type":"text","text":"not found"},"providerData":{"toolResult":{"rawResponse":{"tool_error_code":"1006"}}}}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	ss, err := ParseCodeBuddyFile(path)
	if err != nil {
		t.Fatalf("ParseCodeBuddyFile: %v", err)
	}
	if len(ss) != 1 {
		t.Fatalf("got %d sessions, want 1", len(ss))
	}
	s := ss[0]
	if s.ToolCalls["Bash"] != 2 || s.ToolCalls["Glob"] != 1 || s.ToolCalls["Write"] != 1 || s.ToolCalls["Read"] != 1 {
		t.Errorf("ToolCalls = %v, want Bash:2 Glob:1 Write:1 Read:1", s.ToolCalls)
	}
	if s.ToolErrors != 4 {
		t.Errorf("ToolErrors = %d, want 4", s.ToolErrors)
	}
}
