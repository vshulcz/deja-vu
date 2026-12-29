package sources

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseCodeBuddyExtractsUsageAndModel(t *testing.T) {
	home := cb4Env(t)
	proj := filepath.Join(home, ".workbuddy-ai", "projects", "repo-usage")
	if err := os.MkdirAll(proj, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(proj, "wb-usage-1.jsonl")
	body := `{"type":"message","role":"user","cwd":"/work/repo","timestamp":1772615400000,"content":[{"type":"input_text","text":"inspect usage"}]}` + "\n" +
		`{"type":"function_call","callId":"c1","name":"Read","arguments":"{\"file_path\":\"/work/repo/main.go\"}","cwd":"/work/repo","timestamp":1772615401000,"message":{"usage":{"input_tokens":1000,"output_tokens":200,"cache_read_input_tokens":300,"total_tokens":1200}},"providerData":{"messageId":"m1","model":"deepseek-v4.1-flash"}}` + "\n" +
		// Duplicate messageId should not double-count.
		`{"type":"function_call","callId":"c1-dup","name":"Read","arguments":"{\"file_path\":\"/work/repo/main.go\"}","cwd":"/work/repo","timestamp":1772615401500,"message":{"usage":{"input_tokens":1000,"output_tokens":200,"cache_read_input_tokens":300,"total_tokens":1200}},"providerData":{"messageId":"m1","model":"deepseek-v4.1-flash"}}` + "\n" +
		// Anthropic-shaped usage (input excludes cache) should not subtract cache twice.
		`{"type":"message","role":"assistant","cwd":"/work/repo","timestamp":1772615402000,"content":[{"type":"output_text","text":"checked usage"}],"message":{"usage":{"input_tokens":500,"output_tokens":80,"cache_read_input_tokens":100,"total_tokens":680}},"providerData":{"messageId":"m2","requestModelId":"deepseek-v4.1-flash"}}` + "\n"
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
	if s.Model == nil || s.Model.ID != "deepseek-v4.1-flash" {
		t.Errorf("Model = %+v, want deepseek-v4.1-flash", s.Model)
	}
	if s.Tokens == nil || s.Tokens.Input != 1200 || s.Tokens.Output != 280 || s.Tokens.CacheRead != 400 {
		t.Errorf("Tokens = %+v, want {Input:1200 Output:280 CacheRead:400}", s.Tokens)
	}
}
