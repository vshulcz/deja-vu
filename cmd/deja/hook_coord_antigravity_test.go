package main

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestCoordRecordAntigravityStepsQuotedVerifyAndResultStatus(t *testing.T) {
	hermeticEnv(t)
	dir := filepath.Join(t.TempDir(), "index.db")
	repo := filepath.Join(t.TempDir(), "alpha")
	initTestGitRepo(t, repo)
	target := filepath.Join(repo, "a.go")
	if err := os.WriteFile(target, []byte("package alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	passCode := 0
	failCode := 1
	quotedTarget := strconv.Quote(target)

	t.Run("decodes JSON-quoted CommandLine on passing verify step", func(t *testing.T) {
		steps := []transcriptStep{
			// Index 0: newest planner row (skipped by coordRecordAntigravitySteps).
			{
				Type:      "PLANNER_RESPONSE",
				ToolCalls: []any{map[string]any{"name": "read_file", "args": map[string]any{"Path": quotedTarget}}},
			},
			// Chronologically after step 3: unrelated system note followed by passing command result.
			{Type: "GENERIC", Status: "DONE", ExitCode: &passCode, Content: "ok\texample.com/alpha"},
			{Type: "SYSTEM_MESSAGE", Content: "status note"},
			{
				Type:      "PLANNER_RESPONSE",
				Content:   "Running unit tests.",
				ToolCalls: []any{map[string]any{"name": "run_command", "args": map[string]any{"CommandLine": strconv.Quote("go test ./pkg/...")}}},
			},
		}
		coordRecordAntigravitySteps(dir, repo, "ag-quoted-pass", steps)
		brief := gatherParentBriefData(dir, "ag-quoted-pass", "", repo)
		if brief.VerifyCmd != "go test ./pkg/..." {
			t.Fatalf("VerifyCmd = %q, want %q", brief.VerifyCmd, "go test ./pkg/...")
		}
	})

	t.Run("ignores failing GENERIC result step even when planner prose has no friction", func(t *testing.T) {
		steps := []transcriptStep{
			{
				Type:      "PLANNER_RESPONSE",
				ToolCalls: []any{map[string]any{"name": "read_file", "args": map[string]any{"Path": quotedTarget}}},
			},
			// Newer verify attempt failed via structured exit_code=1.
			{Type: "GENERIC", Status: "DONE", ExitCode: &failCode, Content: "Command exited with code 1."},
			{
				Type:      "PLANNER_RESPONSE",
				Content:   "Running full checks.",
				ToolCalls: []any{map[string]any{"name": "run_command", "args": map[string]any{"CommandLine": strconv.Quote("go test -race ./...")}}},
			},
			// Older verify attempt succeeded.
			{Type: "GENERIC", Status: "DONE", ExitCode: &passCode, Content: "ok\texample.com/alpha"},
			{
				Type:      "PLANNER_RESPONSE",
				Content:   "Running baseline check.",
				ToolCalls: []any{map[string]any{"name": "run_command", "args": map[string]any{"CommandLine": strconv.Quote("go test ./cmd/...")}}},
			},
		}
		coordRecordAntigravitySteps(dir, repo, "ag-quoted-fail", steps)
		brief := gatherParentBriefData(dir, "ag-quoted-fail", "", repo)
		if brief.VerifyCmd != "go test ./cmd/..." {
			t.Fatalf("VerifyCmd = %q, want %q (failing -race run must not overwrite passing verify)", brief.VerifyCmd, "go test ./cmd/...")
		}
	})
}
