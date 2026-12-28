package sources

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAntigravityTopLevelTokensAndExitCode(t *testing.T) {
	t.Setenv("DEJA_INDEX_COMMANDS", "1")
	t.Setenv("DEJA_INDEX_TOOL_OUTPUT", "1")
	root := t.TempDir()
	t.Setenv("DEJA_ANTIGRAVITY_ROOT", root)

	logsDir := filepath.Join(root, "brain", "conv-tel", ".system_generated", "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(logsDir, "transcript.jsonl")
	lines := []string{
		`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-08-14T09:00:00Z","content":"run tests"}`,
		`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-08-14T09:00:01Z","model":"gemini-3-pro","thinking":"running go test","input_tokens":17406,"cache_read_tokens":4096,"output_tokens":3517,"content":"Running the suite.","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"go test ./pkg\""}}]}`,
		`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-08-14T09:00:02Z","exit_code":2,"content":"Created At: 2026-08-14T09:00:01Z\nCompleted At: 2026-08-14T09:00:02Z\nFAIL\texample.com/pkg"}`,
		`{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-08-14T09:00:03Z","model":"gemini-3-pro","input_tokens":1000,"cache_read_tokens":500,"output_tokens":200,"content":"Retrying.","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"go test -count=1 ./pkg\""}}]}`,
		`{"step_index":4,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-08-14T09:00:04Z","exit_code":-1,"content":"Created At: 2026-08-14T09:00:03Z\nCompleted At: 2026-08-14T09:00:04Z\nkilled"}`,
	}
	if err := os.WriteFile(transcript, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sessions, err := ParseAntigravityFile(transcript)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 {
		t.Fatalf("parsed %d sessions, want 1", len(sessions))
	}
	s := sessions[0]
	if s.Tokens == nil {
		t.Fatalf("Tokens = nil, want populated from top-level input_tokens/cache_read_tokens/output_tokens")
	}
	if s.Tokens.Input != 18406 || s.Tokens.CacheRead != 4596 || s.Tokens.Output != 3717 || s.Tokens.Reasoning != 0 {
		t.Errorf("Tokens = %+v, want Input=18406 Output=3717 CacheRead=4596 Reasoning=0", *s.Tokens)
	}
	if s.ToolErrors != 2 {
		t.Errorf("ToolErrors = %d, want 2 from top-level exit_code 2 and -1", s.ToolErrors)
	}
	var cmds []string
	for _, m := range s.Messages {
		if m.Role == RoleCommand {
			cmds = append(cmds, m.Text)
		}
	}
	wantCmds := []string{"$ go test ./pkg  → exit 2", "$ go test -count=1 ./pkg  → exit 1"}
	if !slices.Equal(cmds, wantCmds) {
		t.Errorf("commands = %q, want %q", cmds, wantCmds)
	}

	// Offset positioned right before step 2 must not resume without its planner row.
	step2Off := int64(len(lines[0]) + 1 + len(lines[1]) + 1)
	if antigravityResumes(transcript, step2Off) {
		t.Errorf("antigravityResumes before top-level exit_code step = true, want false")
	}
}

func TestAntigravityMultiEditCallsAndAppliedSentence(t *testing.T) {
	t.Setenv("DEJA_INDEX_EDITS", "1")
	t.Setenv("DEJA_INDEX_WRITES", "1")
	t.Setenv("DEJA_INDEX_TOOL_PATHS", "1")
	root := t.TempDir()
	t.Setenv("DEJA_ANTIGRAVITY_ROOT", root)

	logsDir := filepath.Join(root, "brain", "conv-edits", ".system_generated", "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	targetPath := filepath.Join(root, "work", "my app", "handler.go")
	quoteJSON := func(v string) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	// Compact transcript: step 1 has JSON-string Edits; step 3 has truncated tool_calls hydrated as native []any from transcript_full.jsonl.
	compactEdits, err := json.Marshal([]map[string]string{
		{"Target": "const defaultRequestTimeoutSeconds = 5", "Replacement": "const defaultRequestTimeoutSeconds = 30"},
		{"Target": "const defaultRetryAttempts = 1", "Replacement": "const defaultRetryAttempts = 3"},
	})
	if err != nil {
		t.Fatal(err)
	}
	step1, err := json.Marshal(map[string]any{
		"step_index": 1,
		"source":     "MODEL",
		"type":       "PLANNER_RESPONSE",
		"status":     "DONE",
		"created_at": "2026-08-14T09:00:01Z",
		"content":    "Updating handler defaults.",
		"tool_calls": []map[string]any{{
			"name": "edit_file",
			"args": map[string]any{
				"Path":  quoteJSON(targetPath),
				"Edits": string(compactEdits),
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	step2, err := json.Marshal(map[string]any{
		"step_index": 2,
		"source":     "MODEL",
		"type":       "GENERIC",
		"status":     "DONE",
		"created_at": "2026-08-14T09:00:02Z",
		"content":    "Created At: 2026-08-14T09:00:01Z\nCompleted At: 2026-08-14T09:00:02Z\nApplied 2 edits (2 replacements) in " + targetPath + " (+2/-2 lines).",
	})
	if err != nil {
		t.Fatal(err)
	}
	step3Short, err := json.Marshal(map[string]any{
		"step_index":       3,
		"source":           "MODEL",
		"type":             "PLANNER_RESPONSE",
		"status":           "DONE",
		"created_at":       "2026-08-14T09:00:03Z",
		"truncated_fields": []string{"tool_calls"},
		"content":          "Applying hydrated edit.",
		"tool_calls": []map[string]any{{
			"name": "edit_file",
			"args": map[string]any{
				"Path":  quoteJSON(targetPath),
				"Edits": "[{\"Target\":\"trunc",
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	step3Full, err := json.Marshal(map[string]any{
		"step_index": 3,
		"source":     "MODEL",
		"type":       "PLANNER_RESPONSE",
		"status":     "DONE",
		"created_at": "2026-08-14T09:00:03Z",
		"content":    "Applying hydrated edit.",
		"tool_calls": []map[string]any{{
			"name": "edit_file",
			"args": map[string]any{
				"Path": targetPath,
				"Edits": []map[string]any{
					{"Target": "const hydratedPoolMaxIdleConns = 2", "Replacement": "const hydratedPoolMaxIdleConns = 16"},
				},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}

	userLine := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-08-14T09:00:00Z","content":"update handler"}`
	transcript := filepath.Join(logsDir, "transcript.jsonl")
	fullTranscript := filepath.Join(logsDir, "transcript_full.jsonl")
	if werr := os.WriteFile(transcript, []byte(strings.Join([]string{userLine, string(step1), string(step2), string(step3Short)}, "\n")+"\n"), 0o644); werr != nil {
		t.Fatal(werr)
	}
	if werr := os.WriteFile(fullTranscript, []byte(strings.Join([]string{userLine, string(step1), string(step2), string(step3Full)}, "\n")+"\n"), 0o644); werr != nil {
		t.Fatal(werr)
	}

	sessions, err := ParseAntigravityFile(transcript)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 {
		t.Fatalf("parsed %d sessions, want 1", len(sessions))
	}
	var edits, writes []string
	for _, m := range sessions[0].Messages {
		switch m.Role {
		case RoleEdit:
			edits = append(edits, m.Text)
		case RoleWrote:
			writes = append(writes, m.Text)
		}
	}
	joinedEdits := strings.Join(edits, "\n---\n")
	for _, want := range []string{"const defaultRequestTimeoutSeconds = 5", "const defaultRetryAttempts = 1", "const hydratedPoolMaxIdleConns = 2"} {
		if !strings.Contains(joinedEdits, want) {
			t.Errorf("RoleEdit missing %q; got:\n%s", want, joinedEdits)
		}
	}
	for _, wantLine := range []string{"const defaultRequestTimeoutSeconds = 30", "const defaultRetryAttempts = 3", "const hydratedPoolMaxIdleConns = 16"} {
		h, ok := HashWrittenLine(wantLine)
		if !ok {
			t.Fatalf("HashWrittenLine(%q) = false", wantLine)
		}
		matched := slices.ContainsFunc(writes, func(rec string) bool {
			p, has := WroteRecordHas(rec, h)
			return has && p == targetPath
		})
		if !matched {
			t.Errorf("RoleWrote missing hash for %q; got writes=%q", wantLine, writes)
		}
	}

	// Standalone GENERIC "Applied N edits" sentence extracts file path even with spaces.
	applied := antigravityCLIEditPath("Created At: 2026-08-14T09:00:01Z\nApplied 1 edit (1 replacement) in " + targetPath + " (+1/-1 lines).")
	if applied != targetPath {
		t.Errorf("antigravityCLIEditPath(Applied) = %q, want %q", applied, targetPath)
	}

	// AntigravityEditCalls extracts Edits from both JSON strings and native []any slices.
	gotCalls := AntigravityEditCalls([]any{
		map[string]any{
			"name": "edit_file",
			"args": map[string]any{
				"Path":  "/work/app/a.go",
				"Edits": string(compactEdits),
			},
		},
		map[string]any{
			"name": "edit_file",
			"args": map[string]any{
				"Path": "/work/app/b.go",
				"Edits": []any{
					map[string]any{"Target": "oldHydrated", "Replacement": "newHydrated"},
				},
			},
		},
	})
	wantCalls := []EditCall{
		{ToolName: "edit_file", FilePath: "/work/app/a.go", OldString: "const defaultRequestTimeoutSeconds = 5\nconst defaultRetryAttempts = 1", NewString: "const defaultRequestTimeoutSeconds = 30\nconst defaultRetryAttempts = 3"},
		{ToolName: "edit_file", FilePath: "/work/app/b.go", OldString: "oldHydrated", NewString: "newHydrated"},
	}
	if !slices.Equal(gotCalls, wantCalls) {
		t.Errorf("AntigravityEditCalls(Edits) = %+v, want %+v", gotCalls, wantCalls)
	}
}

func TestAntigravityCurrentSidecarsAndSkipDirs(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEJA_ANTIGRAVITY_ROOT", root)

	sidecars := []string{
		"antigravity_state.pbtxt",
		"agyhub_summaries_proto.pb",
		"chapter_titles/conv-1.pb",
		"lib/runtime.mjs",
		"sidecar_data/conv-1.json",
		"voice_chats/session.meta",
		"brain/conv-1/.system_generated/steps/12/output.txt",
		"brain/conv-1/.system_generated/tasks/task-7.log",
		"brain/conv-1/.system_generated/logs/media/step_3_media_0.png",
	}
	for _, rel := range sidecars {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if !IsAntigravitySidecar(root, p) {
			t.Errorf("IsAntigravitySidecar(%q) = false, want true", rel)
		}
	}

	skipDirs := []string{
		"chapter_titles",
		"lib",
		"sidecar_data",
		"voice_chats",
		"brain/conv-1/.system_generated/steps",
		"brain/conv-1/.system_generated/tasks",
		"brain/conv-1/.system_generated/logs/media",
	}
	for _, rel := range skipDirs {
		d := filepath.Join(root, filepath.FromSlash(rel))
		if !AntigravitySkipUnplacedDir(root, d) {
			t.Errorf("AntigravitySkipUnplacedDir(%q) = false, want true", rel)
		}
	}

	// Ensure real transcripts and arbitrary restored files are still NOT hidden.
	for _, rel := range []string{
		"brain/conv-1/.system_generated/logs/transcript.jsonl",
		"restored_backup/transcript.jsonl",
	} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if IsAntigravitySidecar(root, p) {
			t.Errorf("IsAntigravitySidecar(%q) = true, want false", rel)
		}
	}
}
