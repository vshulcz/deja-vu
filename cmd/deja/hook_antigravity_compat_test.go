package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSelectAntigravityWorkspacesFallsBackToStepsWhenPathsEmpty(t *testing.T) {
	hermeticEnv(t)
	repoDir := filepath.Join(t.TempDir(), "alpha")
	initTestGitRepo(t, repoDir)
	subDir := filepath.Join(repoDir, "pkg")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(subDir, "server.go")
	if err := os.WriteFile(targetFile, []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	quoteJSON := func(v string) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	t.Run("read_file Path resolves repo when workspacePaths and last_conversations are absent", func(t *testing.T) {
		steps := []transcriptStep{{
			Type: "PLANNER_RESPONSE",
			ToolCalls: []any{
				map[string]any{
					"name": "read_file",
					"args": map[string]any{"Path": quoteJSON(targetFile)},
				},
			},
		}}
		ws, proj := selectAntigravityWorkspaces(nil, "", steps)
		if ws != repoDir || proj != repoDir {
			t.Errorf("selectAntigravityWorkspaces(nil, \"\", read_file) = (%q, %q), want (%q, %q)", ws, proj, repoDir, repoDir)
		}
	})

	t.Run("grep_search SearchPath resolves repo when workspacePaths are absent", func(t *testing.T) {
		steps := []transcriptStep{{
			Type: "PLANNER_RESPONSE",
			ToolCalls: []any{
				map[string]any{
					"name": "grep_search",
					"args": map[string]any{"SearchPath": quoteJSON(subDir), "Query": `"handler"`},
				},
			},
		}}
		ws, proj := selectAntigravityWorkspaces(nil, "", steps)
		if ws != repoDir || proj != repoDir {
			t.Errorf("selectAntigravityWorkspaces(nil, \"\", grep_search) = (%q, %q), want (%q, %q)", ws, proj, repoDir, repoDir)
		}
	})

	t.Run("still returns empty when neither workspacePaths nor steps name a repo", func(t *testing.T) {
		ws, proj := selectAntigravityWorkspaces(nil, "", nil)
		if ws != "" || proj != "" {
			t.Errorf("selectAntigravityWorkspaces(nil, \"\", nil) = (%q, %q), want empty", ws, proj)
		}
	})
}

func TestAntigravityStructuredFailuresAndSuccessFromTranscriptTail(t *testing.T) {
	t.Run("status ERROR without prose exit line is surfaced by latestToolFailureFromSteps and skipped by latestSearchFromSteps", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "transcript.jsonl")
		lines := []string{
			`{"type":"USER_INPUT","content":"<USER_REQUEST>find handler</USER_REQUEST>"}`,
			`{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"grep_search","args":{"Query":"\"handler\""}}]}`,
			`{"type":"GENERIC","status":"ERROR","error":"search path does not exist","content":"Created At: 2026-08-14T09:00:01Z\nCompleted At: 2026-08-14T09:00:01Z\nsearch path does not exist"}`,
		}
		if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		steps := transcriptTailSteps(p)
		gotFail := latestToolFailureFromSteps(steps)
		if !strings.Contains(gotFail, "search path does not exist") {
			t.Errorf("latestToolFailureFromSteps(status=ERROR) = %q, want error body", gotFail)
		}
		if q, out := latestSearchFromSteps(steps); q != "" || out != "" {
			t.Errorf("latestSearchFromSteps(status=ERROR) = (%q, %q), want empty", q, out)
		}
	})

	t.Run("status ERROR with empty content falls back to error field", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "transcript.jsonl")
		lines := []string{
			`{"type":"USER_INPUT","content":"<USER_REQUEST>edit file</USER_REQUEST>"}`,
			`{"type":"GENERIC","status":"ERROR","error":"target not found","content":""}`,
		}
		if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gotFail := latestToolFailureFromSteps(transcriptTailSteps(p))
		if gotFail != "target not found" {
			t.Errorf("latestToolFailureFromSteps(empty content) = %q, want %q", gotFail, "target not found")
		}
	})

	t.Run("structured exit_code drives failure and success detection without prose headers", func(t *testing.T) {
		failPath := filepath.Join(t.TempDir(), "fail.jsonl")
		failLines := []string{
			`{"type":"USER_INPUT","content":"<USER_REQUEST>run tests</USER_REQUEST>"}`,
			`{"type":"GENERIC","status":"DONE","exit_code":2,"content":"FAIL\texample.com/pkg"}`,
		}
		if err := os.WriteFile(failPath, []byte(strings.Join(failLines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		failSteps := transcriptTailSteps(failPath)
		if got := latestToolFailureFromSteps(failSteps); !strings.Contains(got, "FAIL\texample.com/pkg") {
			t.Errorf("latestToolFailureFromSteps(exit_code=2) = %q, want FAIL output", got)
		}
		if latestToolStepSucceededFromSteps(failSteps) {
			t.Errorf("latestToolStepSucceededFromSteps(exit_code=2) = true, want false")
		}

		okPath := filepath.Join(t.TempDir(), "ok.jsonl")
		okLines := []string{
			`{"type":"USER_INPUT","content":"<USER_REQUEST>run tests</USER_REQUEST>"}`,
			`{"type":"GENERIC","status":"DONE","exit_code":0,"content":"ok\texample.com/pkg"}`,
		}
		if err := os.WriteFile(okPath, []byte(strings.Join(okLines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		okSteps := transcriptTailSteps(okPath)
		if got := latestToolFailureFromSteps(okSteps); got != "" {
			t.Errorf("latestToolFailureFromSteps(exit_code=0) = %q, want empty", got)
		}
		if !latestToolStepSucceededFromSteps(okSteps) {
			t.Errorf("latestToolStepSucceededFromSteps(exit_code=0) = false, want true")
		}
	})
}

func TestAntigravityThrashFileHandlesQuotedVerifyCommandAndStructuredExitCode(t *testing.T) {
	hermeticEnv(t)
	repoDir := filepath.Join(t.TempDir(), "alpha")
	initTestGitRepo(t, repoDir)
	target := filepath.Join(repoDir, "api.go")
	if err := os.WriteFile(target, []byte("package alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	editJSON, err := json.Marshal(map[string]any{
		"type": "PLANNER_RESPONSE",
		"tool_calls": []map[string]any{{
			"name": "edit_file",
			"args": map[string]any{"Path": `"` + filepath.ToSlash(target) + `"`},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	verifyLine := `{"type":"PLANNER_RESPONSE","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"go test ./...\""}}]}`

	editLines := make([]string, 0, midSessionThrashThreshold)
	for range midSessionThrashThreshold {
		editLines = append(editLines, string(editJSON))
	}

	// Passing JSON-quoted verify command clears prior edit thrash.
	passPath := filepath.Join(t.TempDir(), "pass.jsonl")
	passLines := append(slices.Clone(editLines), verifyLine, `{"type":"GENERIC","status":"DONE","exit_code":0,"content":"ok\texample.com/alpha"}`)
	if werr := os.WriteFile(passPath, []byte(strings.Join(passLines, "\n")+"\n"), 0o644); werr != nil {
		t.Fatal(werr)
	}
	if file, count := antigravityThrashFile(repoDir, transcriptTailSteps(passPath)); file != "" || count != 0 {
		t.Errorf("antigravityThrashFile after passing JSON-quoted verify = (%q, %d), want empty", file, count)
	}

	// Failing structured exit_code=1 verify command must NOT clear thrash.
	failPath := filepath.Join(t.TempDir(), "fail.jsonl")
	failLines := append(slices.Clone(editLines), verifyLine, `{"type":"GENERIC","status":"DONE","exit_code":1,"content":"FAIL\texample.com/alpha"}`)
	if werr := os.WriteFile(failPath, []byte(strings.Join(failLines, "\n")+"\n"), 0o644); werr != nil {
		t.Fatal(werr)
	}
	if file, count := antigravityThrashFile(repoDir, transcriptTailSteps(failPath)); file == "" || count < midSessionThrashThreshold {
		t.Errorf("antigravityThrashFile after failing exit_code=1 verify = (%q, %d), want thrash preserved", file, count)
	}
}
