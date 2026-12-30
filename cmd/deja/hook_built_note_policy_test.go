package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestBuiltNoteForHonorsExcludedProjectsAndClientScope(t *testing.T) {
	hermeticEnv(t)
	t.Setenv("DEJA_INDEX_TOOL_OUTPUT", "1")
	idxDir := os.Getenv("DEJA_INDEX_DIR")
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	now := time.Now().UTC()

	const errProg = "privbuiltnotetool"
	for i := range index.FrictionMinSessions {
		id := fmt.Sprintf("bn-priv-%d", i+1)
		ts := now.Add(-time.Duration(i+1) * time.Hour).Format(time.RFC3339)
		writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-private", id+".jsonl"), id, []string{
			fixtureRow(id, "user", ts, "/work/private", "check private build"),
			fixtureToolUse(id, ts, "/work/private", id+"-t", errProg+" --run"),
			fixtureToolResult(id, ts, "/work/private", id+"-t", "zsh:1: command not found: "+errProg, true),
		})
	}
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
	clearMarker := func() { _ = os.Remove(idxDir + ".builtnote") }

	t.Run("precondition allowed", func(t *testing.T) {
		clearMarker()
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
		t.Setenv("DEJA_CLIENT", "")
		writePolicy(`{}`)
		got := builtNoteFor(idxDir, true)
		if !strings.Contains(got, errProg) {
			t.Fatalf("precondition: expected builtNoteFor to include %s, got %q", errProg, got)
		}
	})

	t.Run("DEJA_EXCLUDE_PROJECTS hides excluded project sessions and findings", func(t *testing.T) {
		clearMarker()
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "work/private")
		t.Setenv("DEJA_CLIENT", "")
		writePolicy(`{}`)
		if got := builtNoteFor(idxDir, true); got != "" {
			t.Errorf("builtNoteFor leaked excluded project note: %q", got)
		}
		if _, err := os.Stat(idxDir + ".builtnote"); err == nil {
			t.Errorf("builtNoteFor wrote .builtnote marker when all sessions were excluded")
		}
	})

	t.Run("client project scope hides out-of-scope sessions and findings", func(t *testing.T) {
		clearMarker()
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
		t.Setenv("DEJA_CLIENT", "pub-bot")
		writePolicy(`{"clients":{"pub-bot":{"read":true,"write":false,"projects":["work/public"]}}}`)
		if got := builtNoteFor(idxDir, true); got != "" {
			t.Errorf("builtNoteFor leaked out-of-scope client note: %q", got)
		}
		if _, err := os.Stat(idxDir + ".builtnote"); err == nil {
			t.Errorf("builtNoteFor wrote .builtnote marker when all sessions were out of client scope")
		}
	})
}
