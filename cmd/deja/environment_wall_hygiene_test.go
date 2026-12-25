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

func TestEnvironmentBlockSkipsTimeoutBannersAndGitPushRejects(t *testing.T) {
	writeWallSessions := func(t *testing.T, outputs []string) string {
		t.Helper()
		tmp := hermeticEnv(t)
		t.Setenv("HERMES_HOME", filepath.Join(tmp, "hermes"))
		claude := filepath.Join(tmp, "claude")
		t.Setenv("DEJA_CLAUDE_ROOT", claude)
		at := time.Now().Add(-24 * time.Hour).UTC()
		for p := range 3 {
			root := filepath.Join(claude, fmt.Sprintf("proj-%d", p))
			if err := os.MkdirAll(root, 0o755); err != nil {
				t.Fatal(err)
			}
			sid := fmt.Sprintf("sess-env-%d", p)
			cwd := fmt.Sprintf("/work/proj%d", p)
			lines := make([]string, 0, 1+len(outputs))
			lines = append(lines, fmt.Sprintf(`{"type":"user","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"role":"user","content":"run checks"}}`, sid, cwd, at.Format(time.RFC3339)))
			for i, out := range outputs {
				ts := at.Add(time.Duration(i+1) * time.Minute).Format(time.RFC3339)
				lines = append(lines, fmt.Sprintf(`{"type":"user","sessionId":%q,"cwd":%q,"timestamp":%q,"message":{"role":"user","content":[{"type":"tool_result","content":%q}]}}`, sid, cwd, ts, out))
			}
			if err := os.WriteFile(filepath.Join(root, sid+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		dir := index.DefaultDir()
		if err := index.Ensure(dir, "", true, nil); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	t.Run("non-environment walls suppressed even when alone", func(t *testing.T) {
		dir := writeWallSessions(t, []string{
			"[COMMAND TIMED OUT AFTER 30s — do NOT retry this exact command]",
			"error: failed to push some refs to 'https://github.com/acme/widget.git'",
		})
		if block, _ := environmentBlockFrom(dir, policy.ActivationAuto); block != "" {
			t.Fatalf("expected empty environment block, got:\n%s", block)
		}
	})

	t.Run("real environment wall still surfaces alongside non-environment walls", func(t *testing.T) {
		dir := writeWallSessions(t, []string{
			"[COMMAND TIMED OUT AFTER 30s — do NOT retry this exact command]",
			"error: failed to push some refs to 'https://github.com/acme/widget.git'",
			"zsh:1: command not found: shellcheck",
		})
		block, _ := environmentBlockFrom(dir, policy.ActivationAuto)
		if !strings.Contains(block, "command not found: shellcheck") {
			t.Fatalf("expected real environment wall in block, got:\n%s", block)
		}
		if strings.Contains(block, "COMMAND TIMED OUT AFTER") || strings.Contains(block, "failed to push some refs") {
			t.Fatalf("non-environment wall leaked into block:\n%s", block)
		}
	})
}
