package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRulesPromoteEnforcesWritePolicyAndRedactsSecrets(t *testing.T) {
	candidateEnv(t)
	projDir := filepath.Join(t.TempDir(), "alpha")
	initTestGitRepo(t, projDir)
	t.Chdir(projDir)
	seedRecurringRuleSessions(t, projDir)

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
	candArg := fmt.Sprintf("#%d", idx)
	agentsPath := filepath.Join(projDir, "AGENTS.md")

	t.Run("CLI write deny blocks rules promote but allows dry-run", func(t *testing.T) {
		polPath := filepath.Join(t.TempDir(), "policy-no-write.json")
		if err := os.WriteFile(polPath, []byte(`{"write":{"cli":false}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEJA_POLICY_FILE", polPath)

		if _, err := captureRun(t, "rules", "promote", candArg, "--dry-run"); err != nil {
			t.Fatalf("dry-run should still succeed when writes are denied: %v", err)
		}
		if out, err := captureRun(t, "rules", "promote", candArg, "--target", "AGENTS.md"); err == nil {
			t.Fatalf("rules promote succeeded despite write.cli=false; out=%q", out)
		}
		if _, statErr := os.Stat(agentsPath); !os.IsNotExist(statErr) {
			t.Fatalf("blocked rules promote still wrote AGENTS.md (stat=%v)", statErr)
		}
	})

	t.Run("read-only client policy blocks rules promote", func(t *testing.T) {
		polPath := filepath.Join(t.TempDir(), "policy-ro-client.json")
		polJSON := `{"clients":{"readonly-bot":{"read":true,"write":false,"projects":["*"]}}}`
		if err := os.WriteFile(polPath, []byte(polJSON), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEJA_POLICY_FILE", polPath)
		t.Setenv("DEJA_CLIENT", "readonly-bot")

		if out, err := captureRun(t, "rules", "promote", candArg, "--target", "rules"); err == nil {
			t.Fatalf("rules promote succeeded for read-only client; out=%q", out)
		}
		if _, statErr := os.Stat(rulesSourcePath()); !os.IsNotExist(statErr) {
			t.Fatalf("read-only client still wrote rules.md (stat=%v)", statErr)
		}
	})

	t.Run("read-denied and out-of-scope clients are blocked even on dry-run", func(t *testing.T) {
		polPath := filepath.Join(t.TempDir(), "policy-scoped.json")
		polJSON := `{"clients":{"no-read":{"read":false,"write":true,"projects":["*"]},"other-only":{"read":true,"write":true,"projects":["other"]}}}`
		if err := os.WriteFile(polPath, []byte(polJSON), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEJA_POLICY_FILE", polPath)

		t.Setenv("DEJA_CLIENT", "no-read")
		if out, err := captureRun(t, "rules", "promote", candArg, "--dry-run"); err == nil {
			t.Fatalf("rules promote --dry-run succeeded for read-denied client; out=%q", out)
		}

		t.Setenv("DEJA_CLIENT", "other-only")
		if out, err := captureRun(t, "rules", "promote", candArg, "--dry-run"); err == nil {
			t.Fatalf("rules promote --dry-run succeeded for out-of-scope client; out=%q", out)
		}
		if out, err := captureRun(t, "rules", "promote", candArg, "--target", "AGENTS.md"); err == nil {
			t.Fatalf("rules promote succeeded for out-of-scope client; out=%q", out)
		}
		if _, statErr := os.Stat(agentsPath); !os.IsNotExist(statErr) {
			t.Fatalf("out-of-scope client still wrote AGENTS.md (stat=%v)", statErr)
		}
	})

	t.Run("secrets in promoted rule text are redacted before writing", func(t *testing.T) {
		textWithSecret := "Always connect staging checks via " + fakeDSN
		dryOut, err := captureRun(t, "rules", "promote", candArg, "--target", "AGENTS.md", "--text", textWithSecret, "--dry-run")
		if err != nil {
			t.Fatalf("rules promote --dry-run with --text failed: %v\n%s", err, dryOut)
		}
		if strings.Contains(dryOut, fakePass) || !strings.Contains(dryOut, "[redacted:url-credentials]") {
			t.Errorf("dry-run preview did not redact credential:\n%s", dryOut)
		}
		if out, perr := captureRun(t, "rules", "promote", candArg, "--target", "AGENTS.md", "--text", textWithSecret); perr != nil {
			t.Fatalf("rules promote with --text failed: %v\n%s", perr, out)
		}
		raw, err := os.ReadFile(agentsPath)
		if err != nil {
			t.Fatal(err)
		}
		content := string(raw)
		if strings.Contains(content, fakePass) {
			t.Errorf("AGENTS.md contains unredacted credential:\n%s", content)
		}
		if !strings.Contains(content, "[redacted:url-credentials]") {
			t.Errorf("AGENTS.md missing redaction marker:\n%s", content)
		}
	})
}
