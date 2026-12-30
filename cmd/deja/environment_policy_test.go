package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
)

func TestEnvironmentBlockAndRemediesHonorExcludedProjectsAndClientScope(t *testing.T) {
	hermeticEnv(t)
	t.Setenv("DEJA_INDEX_TOOL_OUTPUT", "1")
	idxDir := os.Getenv("DEJA_INDEX_DIR")
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	now := time.Now().UTC()

	const prog = "timeout"
	const wall = "command not found: " + prog
	const remedyCmd = "launchctl kickstart -k system/app.worker"
	for i := range index.FrictionMinSessions {
		id := fmt.Sprintf("env-priv-%d", i+1)
		ts1 := now.Add(-time.Duration(i+1)*time.Hour - 2*time.Minute).Format(time.RFC3339)
		ts2 := now.Add(-time.Duration(i+1)*time.Hour - 1*time.Minute).Format(time.RFC3339)
		writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-private", id+".jsonl"), id, []string{
			fixtureRow(id, "user", ts1, "/work/private", "run check"),
			fixtureToolUse(id, ts1, "/work/private", id+"-t1", prog+" 12 "+remedyCmd),
			fixtureToolResult(id, ts1, "/work/private", id+"-t1", "zsh:1: "+wall, true),
			fixtureToolUse(id, ts2, "/work/private", id+"-t2", remedyCmd),
			fixtureToolResult(id, ts2, "/work/private", id+"-t2", "ok", false),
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
		block, projects := environmentBlockFrom(idxDir, policy.ActivationAuto)
		if !strings.Contains(block, prog) || len(projects) == 0 {
			t.Fatalf("precondition: expected environmentBlockFrom to include %s, got block=%q projects=%v", prog, block, projects)
		}
		if note := environmentWrapperNote(idxDir, wall, policy.ActivationAuto); !strings.Contains(note, prog) {
			t.Fatalf("precondition: expected environmentWrapperNote to mention %s, got %q", prog, note)
		}
	})

	t.Run("DEJA_EXCLUDE_PROJECTS hides excluded walls and remedies", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "work/private")
		t.Setenv("DEJA_CLIENT", "")
		writePolicy(`{}`)
		if block, projects := environmentBlockFrom(idxDir, policy.ActivationAuto); block != "" || len(projects) != 0 {
			t.Errorf("environmentBlockFrom leaked excluded project: block=%q projects=%v", block, projects)
		}
		if rem := environmentRemedy(idxDir, wall, policy.ActivationAuto); rem != "" {
			t.Errorf("environmentRemedy leaked excluded project: %q", rem)
		}
		if note := environmentWrapperNote(idxDir, wall, policy.ActivationAuto); note != "" {
			t.Errorf("environmentWrapperNote leaked excluded project: %q", note)
		}
	})

	t.Run("client project scope hides out-of-scope walls and remedies", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
		t.Setenv("DEJA_CLIENT", "pub-bot")
		writePolicy(`{"clients":{"pub-bot":{"read":true,"write":false,"projects":["work/public"]}}}`)
		if block, projects := environmentBlockFrom(idxDir, policy.ActivationAuto); block != "" || len(projects) != 0 {
			t.Errorf("environmentBlockFrom leaked out-of-scope client project: block=%q projects=%v", block, projects)
		}
		if rem := environmentRemedy(idxDir, wall, policy.ActivationAuto); rem != "" {
			t.Errorf("environmentRemedy leaked out-of-scope client project: %q", rem)
		}
		if note := environmentWrapperNote(idxDir, wall, policy.ActivationAuto); note != "" {
			t.Errorf("environmentWrapperNote leaked out-of-scope client project: %q", note)
		}
	})
}
