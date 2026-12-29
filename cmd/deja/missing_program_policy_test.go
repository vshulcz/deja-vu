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

func TestMissingProgramLineHonorsExcludedProjectsAndClientScope(t *testing.T) {
	hermeticEnv(t)
	t.Setenv("DEJA_INDEX_TOOL_OUTPUT", "1")
	idxDir := os.Getenv("DEJA_INDEX_DIR")
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	now := time.Now().UTC()

	const prog = "dejamissingpoltestprog"
	for i := range missingProgramMinSessions {
		id := fmt.Sprintf("priv-mp-%d", i+1)
		ts := now.Add(-time.Duration(i+1) * time.Hour).Format(time.RFC3339)
		writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-private", id+".jsonl"), id, []string{
			fixtureRow(id, "user", ts, "/work/private", "run tool"),
			fixtureToolUse(id, ts, "/work/private", id+"-t", prog+" --version"),
			fixtureToolResult(id, ts, "/work/private", id+"-t", "zsh:1: command not found: "+prog, true),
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

	t.Run("precondition allowed", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
		t.Setenv("DEJA_CLIENT", "")
		writePolicy(`{}`)
		got := missingProgramLine(idxDir, prog+" --check")
		if !strings.Contains(got, prog) {
			t.Fatalf("precondition: expected missingProgramLine to mention %s, got %q", prog, got)
		}
	})

	t.Run("DEJA_EXCLUDE_PROJECTS hides excluded project sightings", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "work/private")
		t.Setenv("DEJA_CLIENT", "")
		writePolicy(`{}`)
		if got := missingProgramLine(idxDir, prog+" --check"); got != "" {
			t.Errorf("missingProgramLine leaked excluded project sighting: %q", got)
		}
	})

	t.Run("client project scope hides out-of-scope project sightings", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
		t.Setenv("DEJA_CLIENT", "pub-bot")
		writePolicy(`{"clients":{"pub-bot":{"read":true,"write":false,"projects":["work/public"]}}}`)
		if got := missingProgramLine(idxDir, prog+" --check"); got != "" {
			t.Errorf("missingProgramLine leaked out-of-scope client sighting: %q", got)
		}
	})
}
