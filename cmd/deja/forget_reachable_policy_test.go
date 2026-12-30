package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestReachableSessionCountHonorsExcludedProjectsAndClientScope(t *testing.T) {
	hermeticEnv(t)
	idxDir := os.Getenv("DEJA_INDEX_DIR")
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	ts := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)

	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-public", "pub-1.jsonl"), "pub-1", []string{
		fixtureRow("pub-1", "user", ts, "/work/public", "public work"),
		fixtureRow("pub-1", "assistant", ts, "/work/public", "done"),
	})
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-private", "priv-1.jsonl"), "priv-1", []string{
		fixtureRow("priv-1", "user", ts, "/work/private", "private work"),
		fixtureRow("priv-1", "assistant", ts, "/work/private", "done"),
	})
	if err := index.Ensure(idxDir, "", false, nil); err != nil {
		t.Fatal(err)
	}

	writePolicy := func(body string) {
		t.Helper()
		p := filepath.Join(t.TempDir(), "policy.json")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEJA_POLICY_FILE", p)
	}

	t.Run("precondition allowed", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
		t.Setenv("DEJA_CLIENT", "")
		writePolicy(`{}`)
		reach, trusted, total, ok := reachableSessionCount(idxDir)
		if !ok || reach != 2 || trusted != 2 || total != 2 {
			t.Fatalf("precondition: reachableSessionCount = (%d,%d,%d,%v), want (2,2,2,true)", reach, trusted, total, ok)
		}
	})

	t.Run("DEJA_EXCLUDE_PROJECTS omits excluded sessions from total and reach", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "work/private")
		t.Setenv("DEJA_CLIENT", "")
		writePolicy(`{}`)
		reach, trusted, total, ok := reachableSessionCount(idxDir)
		if !ok || reach != 1 || trusted != 1 || total != 1 {
			t.Errorf("reachableSessionCount with excluded project = (%d,%d,%d,%v), want (1,1,1,true)", reach, trusted, total, ok)
		}
	})

	t.Run("client project scope keeps total but withholds out-of-scope sessions from trusted and reach", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
		t.Setenv("DEJA_CLIENT", "pub-bot")
		writePolicy(`{"clients":{"pub-bot":{"read":true,"write":false,"projects":["work/public"]}}}`)
		reach, trusted, total, ok := reachableSessionCount(idxDir)
		if !ok || reach != 1 || trusted != 1 || total != 2 {
			t.Errorf("reachableSessionCount with client scope = (%d,%d,%d,%v), want (1,1,2,true)", reach, trusted, total, ok)
		}
	})
}
