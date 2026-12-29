package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestWipSessionForFiltersPolicyDeniedBeforeCap(t *testing.T) {
	hermeticEnv(t)
	idxDir := os.Getenv("DEJA_INDEX_DIR")
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	now := time.Now().UTC()

	// Seed an older allowed session in work/alpha with enough facts to be chosen as WIP.
	oldTS := now.Add(-48 * time.Hour).Format(time.RFC3339)
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-alpha", "keep-me.jsonl"), "keep-me", []string{
		fixtureRow("keep-me", "user", oldTS, "/work/alpha", "finish billing webhook retries"),
		fixtureToolUse("keep-me", oldTS, "/work/alpha", "t1", "go test ./billing/..."),
		fixtureToolResult("keep-me", oldTS, "/work/alpha", "t1", "ok example.com/alpha/billing", false),
		fixtureRow("keep-me", "assistant", oldTS, "/work/alpha", "Updated billing webhook retry backoff in billing/retry.go and tests pass."),
	})

	// Seed wipScan+2 newer sessions in other/alpha (denied by client project scope).
	for i := range wipScan + 2 {
		id := fmt.Sprintf("denied-%02d", i)
		ts := now.Add(-time.Duration(i+1) * time.Minute).Format(time.RFC3339)
		writeClaudeFixture(t, filepath.Join(claudeRoot, "-other-alpha", id+".jsonl"), id, []string{
			fixtureRow(id, "user", ts, "/other/alpha", "denied probe "+id),
			fixtureRow(id, "assistant", ts, "/other/alpha", "done "+id),
		})
	}
	if err := index.Ensure(idxDir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	polPath := filepath.Join(t.TempDir(), "policy.json")
	polJSON := `{"clients":{"alpha-bot":{"read":true,"write":false,"projects":["work/alpha"]}}}`
	if err := os.WriteFile(polPath, []byte(polJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_POLICY_FILE", polPath)
	t.Setenv("DEJA_CLIENT", "alpha-bot")

	res, err := wipSessionFor(idxDir, "alpha", "")
	if err != nil {
		t.Fatalf("wipSessionFor: %v", err)
	}
	if !res.Found || res.Session.ID != "keep-me" {
		t.Fatalf("wipSessionFor dropped allowed session behind >wipScan denied sessions: found=%v id=%q hidden=%d", res.Found, res.Session.ID, res.Hidden)
	}
	if res.Hidden != wipScan+2 {
		t.Errorf("res.Hidden = %d, want %d", res.Hidden, wipScan+2)
	}
}
