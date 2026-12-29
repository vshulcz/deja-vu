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

func TestScanFrictionHonorsExcludedProjectsAndClientScope(t *testing.T) {
	hermeticEnv(t)
	t.Setenv("DEJA_INDEX_TOOL_OUTPUT", "1")
	idxDir := os.Getenv("DEJA_INDEX_DIR")
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	now := time.Now().UTC()

	const errLine = "zsh: command not found: privatewalltool"
	for i := range index.FrictionMinSessions {
		id := fmt.Sprintf("priv-fr-%d", i+1)
		ts := now.Add(-time.Duration(i+1) * time.Hour).Format(time.RFC3339)
		writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-private", id+".jsonl"), id, []string{
			fixtureRow(id, "user", ts, "/work/private", "run tests"),
			fixtureToolUse(id, ts, "/work/private", id+"-t", "go test ./..."),
			fixtureToolResult(id, ts, "/work/private", id+"-t", errLine, true),
		})
	}
	if err := index.Ensure(idxDir, "", false, nil); err != nil {
		t.Fatal(err)
	}

	hasMarker := func(scan *frictionScan) bool {
		for _, r := range scan.rows {
			if strings.Contains(r.line, "privatewalltool") {
				return true
			}
		}
		return false
	}

	t.Run("precondition allowed", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
		t.Setenv("DEJA_CLIENT", "")
		scan, err := scanFriction(idxDir, loadPolicyForTest(t, `{}`))
		if err != nil {
			t.Fatal(err)
		}
		if !hasMarker(scan) {
			t.Fatalf("precondition: expected privatewalltool in friction rows, got %+v", scan.rows)
		}
	})

	t.Run("DEJA_EXCLUDE_PROJECTS hides excluded project errors", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "work/private")
		t.Setenv("DEJA_CLIENT", "")
		scan, err := scanFriction(idxDir, loadPolicyForTest(t, `{}`))
		if err != nil {
			t.Fatal(err)
		}
		if hasMarker(scan) {
			t.Errorf("scanFriction leaked excluded project error: %+v", scan.rows)
		}
		if scan.sessions != 0 {
			t.Errorf("scanFriction counted excluded project sessions: %d", scan.sessions)
		}
	})

	t.Run("client project scope hides out-of-scope project errors", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
		t.Setenv("DEJA_CLIENT", "pub-bot")
		pol := loadPolicyForTest(t, `{"clients":{"pub-bot":{"read":true,"write":false,"projects":["work/public"]}}}`)
		scan, err := scanFriction(idxDir, pol)
		if err != nil {
			t.Fatal(err)
		}
		if hasMarker(scan) {
			t.Errorf("scanFriction leaked out-of-scope client error: %+v", scan.rows)
		}
		if scan.withheldSessions == 0 {
			t.Errorf("scanFriction did not count out-of-scope client sessions as withheld")
		}
	})
}

func loadPolicyForTest(t *testing.T, body string) policy.Policy {
	t.Helper()
	p := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_POLICY_FILE", p)
	return policy.Load()
}
