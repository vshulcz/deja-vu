package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestSearchMissHintsHonorExcludedProjectsAndClientScope(t *testing.T) {
	hermeticEnv(t)
	t.Setenv("DEJA_INDEX_COMMANDS", "1")
	idxDir := os.Getenv("DEJA_INDEX_DIR")
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	now := time.Now().UTC().Format(time.RFC3339)

	// Private project runs a distinct recurring command and touches a distinct file.
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-private", "priv-miss.jsonl"), "priv-miss", []string{
		fixtureRow("priv-miss", "user", now, "/work/private", "check widget"),
		fixtureToolUse("priv-miss", now, "/work/private", "c1", "go test ./privatepkg"),
		fixtureToolResult("priv-miss", now, "/work/private", "c1", "ok", false),
		`{"type":"assistant","sessionId":"priv-miss","timestamp":"` + now + `","cwd":"/work/private","message":{"role":"assistant","content":[{"type":"tool_use","id":"e1","name":"Edit","input":{"file_path":"/work/private/privateledger.go","old_string":"a","new_string":"b"}}]}}`,
	})
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-private", "priv-miss-2.jsonl"), "priv-miss-2", []string{
		fixtureRow("priv-miss-2", "user", now, "/work/private", "check widget again"),
		fixtureToolUse("priv-miss-2", now, "/work/private", "c2", "go test ./privatepkg"),
		fixtureToolResult("priv-miss-2", now, "/work/private", "c2", "ok", false),
	})
	if err := index.Ensure(idxDir, "", false, nil); err != nil {
		t.Fatal(err)
	}

	t.Run("precondition allowed", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
		t.Setenv("DEJA_CLIENT", "")
		if n := commandsMatchingWords(idxDir, []string{"privatepkg"}); n != 1 {
			t.Fatalf("precondition commandsMatchingWords = %d, want 1", n)
		}
		if n, _ := sessionsTouchingWords(idxDir, []string{"privateledger"}); n != 1 {
			t.Fatalf("precondition sessionsTouchingWords = %d, want 1", n)
		}
	})

	t.Run("DEJA_EXCLUDE_PROJECTS hides command and file hints", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "work/private")
		t.Setenv("DEJA_CLIENT", "")
		if n := commandsMatchingWords(idxDir, []string{"privatepkg"}); n != 0 {
			t.Errorf("commandsMatchingWords leaked excluded project command count: %d", n)
		}
		if n, name := sessionsTouchingWords(idxDir, []string{"privateledger"}); n != 0 || name != "" {
			t.Errorf("sessionsTouchingWords leaked excluded project file: (%d, %q)", n, name)
		}
	})

	t.Run("client project scope hides out-of-scope command and file hints", func(t *testing.T) {
		polPath := filepath.Join(t.TempDir(), "policy.json")
		polJSON := `{"clients":{"pub-bot":{"read":true,"write":false,"projects":["work/public"]}}}`
		if err := os.WriteFile(polPath, []byte(polJSON), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
		t.Setenv("DEJA_POLICY_FILE", polPath)
		t.Setenv("DEJA_CLIENT", "pub-bot")
		if n := commandsMatchingWords(idxDir, []string{"privatepkg"}); n != 0 {
			t.Errorf("commandsMatchingWords leaked out-of-scope client command count: %d", n)
		}
		if n, name := sessionsTouchingWords(idxDir, []string{"privateledger"}); n != 0 || name != "" {
			t.Errorf("sessionsTouchingWords leaked out-of-scope client file: (%d, %q)", n, name)
		}
	})
}
