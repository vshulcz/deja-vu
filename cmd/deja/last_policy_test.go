package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestAmbiguousJSONPrefixRespectsClientScopeAndExcludedProjects(t *testing.T) {
	hermeticEnv(t)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	idxDir := os.Getenv("DEJA_INDEX_DIR")
	now := time.Now().UTC().Format(time.RFC3339)

	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-public", "abcd1111.jsonl"), "abcd1111", []string{
		fixtureRow("abcd1111", "user", now, "/work/public", "public session note"),
	})
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-private", "abcd2222.jsonl"), "abcd2222", []string{
		fixtureRow("abcd2222", "user", now, "/work/private", "private session note"),
	})
	if err := index.Ensure(idxDir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	t.Run("client project scope does not collide with out-of-scope session", func(t *testing.T) {
		polPath := filepath.Join(t.TempDir(), "policy.json")
		polJSON := `{"clients":{"pub-bot":{"read":true,"write":false,"projects":["work/public"]}}}`
		if err := os.WriteFile(polPath, []byte(polJSON), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEJA_POLICY_FILE", polPath)
		t.Setenv("DEJA_CLIENT", "pub-bot")
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "")

		if err := ambiguousJSONPrefix(idxDir, "abcd"); err != nil {
			t.Errorf("ambiguousJSONPrefix leaked out-of-scope collision: %v", err)
		}
		if err := ambiguousJSONPrefixIn(idxDir, "abcd", "claude"); err != nil {
			t.Errorf("ambiguousJSONPrefixIn leaked out-of-scope collision: %v", err)
		}
	})

	t.Run("DEJA_EXCLUDE_PROJECTS does not collide with excluded session", func(t *testing.T) {
		t.Setenv("DEJA_POLICY_FILE", filepath.Join(t.TempDir(), "empty.json"))
		t.Setenv("DEJA_CLIENT", "")
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "work/private")

		if err := ambiguousJSONPrefix(idxDir, "abcd"); err != nil {
			t.Errorf("ambiguousJSONPrefix leaked excluded project collision: %v", err)
		}
		if err := ambiguousJSONPrefixIn(idxDir, "abcd", "claude"); err != nil {
			t.Errorf("ambiguousJSONPrefixIn leaked excluded project collision: %v", err)
		}
	})
}
