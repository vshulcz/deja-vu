package index

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTouchedOnlyMatchesJSONLInAnyCase(t *testing.T) {
	for _, name := range []string{"session.jsonl", "session.JSONL"} {
		t.Run(name, func(t *testing.T) {
			tmp := t.TempDir()
			setHome(t, tmp)
			root := filepath.Join(tmp, "claude")
			t.Setenv("DEJA_CLAUDE_ROOT", root)
			path := filepath.Join(root, "-work-demo", name)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			line := `{"type":"user","sessionId":"s","timestamp":"2026-07-20T09:00:00Z","message":{"role":"user","content":"hello"}}` + "\n"
			if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
				t.Fatal(err)
			}
			stat := func() FileState {
				fi, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				return walkFileState(path, fi)
			}
			before := stat()
			later := time.Unix(0, before.MTime).Add(time.Hour)
			if err := os.Chtimes(path, later, later); err != nil {
				t.Fatal(err)
			}
			if !touchedOnly(path, before, stat()) {
				t.Errorf("a touched transcript with unchanged bytes would be read again")
			}
		})
	}
}
