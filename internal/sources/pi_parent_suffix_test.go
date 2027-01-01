package sources

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestParsePiSpawnParentSuffixCaseInsensitive(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	tests := []struct {
		name   string
		parent string
		want   string
	}{
		{"lowercase", "/sessions/Parent-A.jsonl", "Parent-A"},
		{"uppercase", "/sessions/Parent-A.JSONL", "Parent-A"},
		{"mixed case", "/sessions/Parent-A.JsOnL", "Parent-A"},
		{"bare filename", "Parent-A.JSONL", "Parent-A"},
		{"no suffix", "/sessions/Parent-A", "Parent-A"},
		{"other suffix", "/sessions/Parent-A.JSON", "Parent-A.JSON"},
		{"longer suffix", "/sessions/Parent-A.JSONLX", "Parent-A.JSONLX"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			header, err := json.Marshal(map[string]any{
				"type":          "session",
				"version":       3,
				"id":            "child",
				"timestamp":     "2026-10-01T22:27:58Z",
				"parentSession": tt.parent,
				"rlmDepth":      1,
			})
			if err != nil {
				t.Fatal(err)
			}
			message := `{"type":"message","id":"u1","timestamp":"2026-10-01T22:27:59Z","message":{"role":"user","content":"hello"}}`
			path := filepath.Join(t.TempDir(), "child.jsonl")
			err = os.WriteFile(path, []byte(string(header)+"\n"+message+"\n"), 0o600)
			if err != nil {
				t.Fatal(err)
			}
			sessions, err := ParsePiFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if len(sessions) != 1 {
				t.Fatalf("got %d sessions, want 1", len(sessions))
			}
			s := sessions[0]
			if s.Kind != "subagent" || s.Parent != tt.want {
				t.Errorf("kind = %q, parent = %q; want kind = %q, parent = %q", s.Kind, s.Parent, "subagent", tt.want)
			}
		})
	}
}
