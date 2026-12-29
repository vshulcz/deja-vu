package sources

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCodeArtsSubtractsCachedTokensFromInclusivePromptTokens(t *testing.T) {
	dir := t.TempDir()
	meta := `{"session_id":"ca-t1","title":"cache tokens","working_directory":"/work/ca","created_at":"2026-10-18T10:00:00Z"}`
	hist := `{"role":"User","content":{"SinglePart":{"Text":{"text":"hello"}}},"timestamp":"2026-10-18T10:00:00Z"}` + "\n" +
		// Inclusive OpenAI-style layout: prompt_tokens + completion_tokens == total_tokens.
		`{"role":"Assistant","content":{"SinglePart":{"Text":{"text":"inclusive"}}},"token_usage":{"prompt_tokens":1000,"completion_tokens":200,"cached_tokens":400,"reasoning_tokens":50,"total_tokens":1200},"timestamp":"2026-10-18T10:00:01Z"}` + "\n" +
		// Exclusive Anthropic-style layout: prompt_tokens + completion_tokens + cached_tokens == total_tokens.
		`{"role":"Assistant","content":{"SinglePart":{"Text":{"text":"exclusive"}}},"token_usage":{"prompt_tokens":500,"completion_tokens":100,"cached_tokens":200,"total_tokens":800},"timestamp":"2026-10-18T10:00:02Z"}` + "\n"
	if err := os.WriteFile(filepath.Join(dir, codeartsMetaFile), []byte(meta), 0o600); err != nil {
		t.Fatal(err)
	}
	hp := filepath.Join(dir, codeartsHistoryFile)
	if err := os.WriteFile(hp, []byte(hist), 0o600); err != nil {
		t.Fatal(err)
	}
	ss, err := ParseCodeArtsFile(hp)
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 1 || ss[0].Tokens == nil {
		t.Fatalf("Tokens = nil, sessions = %+v", ss)
	}
	tok := ss[0].Tokens
	if tok.Input != 1100 || tok.Output != 300 || tok.Reasoning != 50 || tok.CacheRead != 600 {
		t.Errorf("Tokens = %+v, want {Input:1100 Output:300 Reasoning:50 CacheRead:600}", tok)
	}
}
