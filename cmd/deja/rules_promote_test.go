package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
)

func seedRecurringRuleSessions(t *testing.T, rel, projDir string) {
	t.Helper()
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	ruleCases := []struct {
		id, open, corr string
		offset         time.Duration
	}{
		{"rule-1", "update parser validation", "no, always run go test with -race flag", 1 * time.Hour},
		{"rule-2", "refactor cache loader", "stop, always run go test with -race flag", 2 * time.Hour},
		{"rule-3", "fix retry backoff logic", "wrong, always run go test with -race flag", 3 * time.Hour},
	}
	for _, rc := range ruleCases {
		at := time.Now().UTC().Add(-24*time.Hour + rc.offset)
		ts := at.Format(time.RFC3339)
		writeClaudeFixture(t, filepath.Join(claudeRoot, rel, rc.id+".jsonl"), rc.id, []string{
			fixtureRow(rc.id, "user", ts, projDir, rc.open),
			fixtureToolUse(rc.id, ts, projDir, rc.id+"-cmd", "go test ./..."),
			fixtureToolResult(rc.id, ts, projDir, rc.id+"-cmd", "ok example.com/alpha", false),
			fixtureRow(rc.id, "assistant", ts, projDir, "Ran plain go test without race."),
			fixtureRow(rc.id, "user", ts, projDir, rc.corr),
		})
	}
}

func TestClusterRecurringRuleCandidatesThreeVsTwoSessions(t *testing.T) {
	candidateEnv(t)
	projDir := filepath.Join(t.TempDir(), "alpha")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const rel = "-work-alpha"
	seedRecurringRuleSessions(t, rel, projDir)

	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	for i, tc := range []struct{ id, open string }{
		{"pair-1", "write login test"},
		{"pair-2", "write billing test"},
	} {
		ts := time.Now().UTC().Add(-12*time.Hour + time.Duration(i)*time.Hour).Format(time.RFC3339)
		writeClaudeFixture(t, filepath.Join(claudeRoot, rel, tc.id+".jsonl"), tc.id, []string{
			fixtureRow(tc.id, "user", ts, projDir, tc.open),
			fixtureRow(tc.id, "assistant", ts, projDir, "Used live endpoint in test."),
			fixtureRow(tc.id, "user", ts, projDir, "no, always keep fixtures strictly hermetic"),
		})
	}

	got := runCandidatesJSON(t)
	var clustered []ruleCandidate
	var pairRows []ruleCandidate
	for _, c := range got {
		if c.Kind != "rule" {
			continue
		}
		if strings.Contains(strings.ToLower(c.Correction), "-race") {
			clustered = append(clustered, c)
		}
		if strings.Contains(strings.ToLower(c.Correction), "hermetic") {
			pairRows = append(pairRows, c)
		}
	}
	if len(clustered) != 1 {
		t.Fatalf("expected 1 clustered 3-session rule candidate, got %d: %+v", len(clustered), clustered)
	}
	c := clustered[0]
	if c.SessionCount != 3 || len(c.Sessions) != 3 {
		t.Fatalf("clustered session_count=%d len(sessions)=%d, want 3/3: %+v", c.SessionCount, len(c.Sessions), c)
	}
	if c.Target != "AGENTS.md" {
		t.Errorf("clustered target = %q, want AGENTS.md", c.Target)
	}
	if c.DraftRule != "Always run go test with -race flag" {
		t.Errorf("clustered draft_rule = %q, want %q", c.DraftRule, "Always run go test with -race flag")
	}
	if len(pairRows) != 2 {
		t.Fatalf("expected 2-session correction to stay unclustered (2 rows), got %d: %+v", len(pairRows), pairRows)
	}
	for _, pr := range pairRows {
		if pr.SessionCount != 0 {
			t.Errorf("2-session rule should not cluster, got session_count=%d: %+v", pr.SessionCount, pr)
		}
	}

	out, err := captureRun(t, "rules", "candidates")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"sessions: 3 (", "target: AGENTS.md", "draft: Always run go test with -race flag"} {
		if !strings.Contains(out, want) {
			t.Errorf("expected %q in text output:\n%s", want, out)
		}
	}
}

func TestRulesPromoteDryRunAtomicWriteAndIdempotency(t *testing.T) {
	candidateEnv(t)
	projDir := filepath.Join(t.TempDir(), "alpha")
	initTestGitRepo(t, projDir)
	t.Chdir(projDir)
	seedRecurringRuleSessions(t, "-work-alpha", projDir)

	cands := runCandidatesJSON(t)
	idx := 0
	for _, c := range cands {
		if c.Kind == "rule" && c.SessionCount >= 3 {
			idx = c.N
			break
		}
	}
	if idx == 0 {
		t.Fatalf("missing clustered rule candidate: %+v", cands)
	}

	agentsPath := filepath.Join(projDir, "AGENTS.md")
	dryOut, err := captureRun(t, "rules", "promote", fmt.Sprintf("#%d", idx), "--dry-run", "--json")
	if err != nil {
		t.Fatalf("dry-run promote failed: %v", err)
	}
	var dry rulesPromoteJSON
	if err := json.Unmarshal([]byte(dryOut), &dry); err != nil {
		t.Fatalf("dry-run JSON parse failed: %v\n%s", err, dryOut)
	}
	if !dry.DryRun || dry.Written || dry.AlreadyPresent || dry.Target != "AGENTS.md" {
		t.Fatalf("unexpected dry-run result: %+v", dry)
	}
	if _, statErr := os.Stat(agentsPath); !os.IsNotExist(statErr) {
		t.Fatalf("dry-run must not create AGENTS.md (stat err=%v)", statErr)
	}

	writeOut, err := captureRun(t, "rules", "promote", fmt.Sprintf("#%d", idx), "--json")
	if err != nil {
		t.Fatalf("promote write failed: %v", err)
	}
	var wr rulesPromoteJSON
	if err := json.Unmarshal([]byte(writeOut), &wr); err != nil {
		t.Fatalf("promote JSON parse failed: %v\n%s", err, writeOut)
	}
	if !wr.Written || wr.AlreadyPresent || wr.DryRun {
		t.Fatalf("unexpected write result: %+v", wr)
	}
	raw, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatal(err)
	}
	content := string(raw)
	if !strings.Contains(content, "## Standing Rules") || !strings.Contains(content, "- Always run go test with -race flag") {
		t.Fatalf("unexpected AGENTS.md contents:\n%s", content)
	}

	idemOut, err := captureRun(t, "rules", "promote", fmt.Sprintf("#%d", idx), "--json")
	if err != nil {
		t.Fatalf("idempotent promote failed: %v", err)
	}
	var idem rulesPromoteJSON
	if err := json.Unmarshal([]byte(idemOut), &idem); err != nil {
		t.Fatalf("idempotent JSON parse failed: %v\n%s", err, idemOut)
	}
	if !idem.AlreadyPresent || idem.Written {
		t.Fatalf("expected already_present=true written=false, got %+v", idem)
	}
	raw2, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw2), "Always run go test with -race flag") != 1 {
		t.Fatalf("expected single rule bullet after repeat promote:\n%s", string(raw2))
	}
}

func TestRulesPromoteRejectsDisallowedTargets(t *testing.T) {
	candidateEnv(t)
	projDir := filepath.Join(t.TempDir(), "alpha")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	seedCandidateSession(t, "-work-alpha", "single-r", t0,
		candidateTurn{"user", "run tests"},
		candidateTurn{"assistant", "Skipped race detector."},
		candidateTurn{"user", "no, always run go test with -race flag"},
	)
	for _, bad := range []string{"../evil.md", "README.md"} {
		_, err := captureRun(t, "rules", "promote", "#1", "--target", bad)
		if err == nil || !strings.Contains(err.Error(), "invalid --target") {
			t.Errorf("expected invalid --target error for %q, got %v", bad, err)
		}
	}
}

func TestOrientRulePromotionNudgeOneShotAndSuppressedWhenPresent(t *testing.T) {
	t.Run("emits once then ledger suppresses", func(t *testing.T) {
		candidateEnv(t)
		projDir := filepath.Join(t.TempDir(), "alpha")
		initTestGitRepo(t, projDir)
		seedRecurringRuleSessions(t, "-work-alpha", projDir)

		dir := index.DefaultDir()
		if err := index.Ensure(dir, "", true, nil); err != nil {
			t.Fatal(err)
		}
		first := orientDigestBlock(dir, projDir, []string{"work/alpha"}, policy.ActivationAuto)
		if !strings.Contains(first, "promote recurring rule") || !strings.Contains(first, "3 sessions") || !strings.Contains(first, "deja rules promote #") {
			t.Fatalf("expected one-shot promotion nudge in orientDigestBlock:\n%s", first)
		}
		second := orientDigestBlock(dir, projDir, []string{"work/alpha"}, policy.ActivationAuto)
		if strings.Contains(second, "promote recurring rule") {
			t.Fatalf("expected ledger to suppress repeated promotion nudge:\n%s", second)
		}
	})

	t.Run("suppressed when already in AGENTS.md", func(t *testing.T) {
		candidateEnv(t)
		projDir := filepath.Join(t.TempDir(), "alpha")
		initTestGitRepo(t, projDir)
		seedRecurringRuleSessions(t, "-work-alpha", projDir)
		if err := os.WriteFile(filepath.Join(projDir, "AGENTS.md"), []byte("## Standing Rules\n\n- Always run go test with -race flag\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		dir := index.DefaultDir()
		if err := index.Ensure(dir, "", true, nil); err != nil {
			t.Fatal(err)
		}
		block := orientDigestBlock(dir, projDir, []string{"work/alpha"}, policy.ActivationAuto)
		if strings.Contains(block, "promote recurring rule") {
			t.Fatalf("expected nudge suppressed when rule already exists in AGENTS.md:\n%s", block)
		}
	})
}
