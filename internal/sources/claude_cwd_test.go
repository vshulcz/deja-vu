package sources

import (
	"os"
	"path/filepath"
	"testing"
)

func TestClaudeFolderCWDScansUppercaseAndBracketedPaths(t *testing.T) {
	const cwd = "/home/u/work"
	// The folder Claude Code names for cwd; the parent carries [ and ] so a
	// glob over the folder path would treat them as pattern characters.
	const folder = "-home-u-work"
	write := func(t *testing.T, path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		line := []byte(`{"type":"user","cwd":"` + cwd + `"}` + "\n")
		if err := os.WriteFile(path, line, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("top-level uppercase JSONL", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "[a]b", folder)
		write(t, filepath.Join(dir, "SESSION.JSONL"))
		if got := claudeFolderCWD(dir); got != cwd {
			t.Fatalf("claudeFolderCWD = %q, want %q", got, cwd)
		}
	})

	t.Run("subagent uppercase JSONL in bracketed path", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "[a]b", folder)
		write(t, filepath.Join(dir, "sess-1", "subagents", "AGENT.JSONL"))
		if got := claudeFolderCWD(dir); got != cwd {
			t.Fatalf("claudeFolderCWD = %q, want %q", got, cwd)
		}
	})
}
