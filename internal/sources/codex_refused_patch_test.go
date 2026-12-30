package sources

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A patch Codex refused replaced nothing, so the lines it wanted gone are not
// a span to restore. A failed shell command is another matter: the patch may
// have gone in before the step that failed.
func TestCodexRefusedPatchLeavesNoReplacedSpan(t *testing.T) {
	const patch = "*** Begin Patch\n*** Update File: main.go\n@@\n-old line\n+new line\n*** End Patch"
	rec := func(typ string, payload map[string]any) string {
		return string(mustJSON(t, map[string]any{"timestamp": "2026-12-01T10:00:00Z", "type": typ, "payload": payload}))
	}
	tool := func(id string) string {
		return rec("response_item", map[string]any{"type": "custom_tool_call", "call_id": id, "name": "apply_patch", "input": patch})
	}
	shell := func(id string) string {
		args := mustJSON(t, map[string]any{"cmd": "apply_patch <<'EOF'\n" + patch + "\nEOF\ngo test ./..."})
		return rec("response_item", map[string]any{"type": "function_call", "call_id": id, "name": "exec_command", "arguments": string(args)})
	}
	answer := func(typ, id string, output any) string {
		return rec("response_item", map[string]any{"type": typ, "call_id": id, "output": output})
	}
	const toolOut, shellOut = "custom_tool_call_output", "function_call_output"
	const refused = "apply_patch verification failed: Failed to find expected lines in /w/main.go:\nold line"
	parent := rec("session_meta", map[string]any{"id": "parent", "cwd": "/w"})
	forkEnd := rec("event_msg", map[string]any{"type": "thread_settings_applied"})

	for _, c := range []struct {
		name  string
		lines []string
		want  int
	}{
		{"lines not found", []string{tool("c1"), answer(toolOut, "c1", refused)}, 0},
		{"lines not found, as content blocks", []string{tool("c1"), answer(toolOut, "c1", []map[string]any{{"type": "input_text", "text": refused}})}, 0},
		{"exit code 1", []string{tool("c1"), answer(toolOut, "c1", "Exit code: 1\nWall time: 0.1 seconds\nOutput:\nFailed to write file")}, 0},
		{"turned down by the person", []string{tool("c1"), answer(toolOut, "c1", "patch rejected by user")}, 0},
		{"applied", []string{tool("c1"), answer(toolOut, "c1", "Exit code: 0\nWall time: 0.1 seconds\nOutput:\nSuccess.")}, 1},
		{"no answer yet", []string{tool("c1")}, 1},
		{"refused, then applied", []string{tool("c1"), answer(toolOut, "c1", refused), tool("c2"), answer(toolOut, "c2", "Success.")}, 1},
		{"shell patch refused", []string{shell("c1"), answer(shellOut, "c1", refused)}, 0},
		{"shell patch applied, a later step failed", []string{shell("c1"), answer(shellOut, "c1", "Process exited with code 1\nOutput:\nFAIL")}, 1},
		{"id of a call the fork copied", []string{parent, tool("c1"), forkEnd, tool("c2"), answer(toolOut, "c1", refused)}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			t.Setenv("USERPROFILE", t.TempDir())
			lines := append([]string{
				rec("session_meta", map[string]any{"id": "own", "cwd": "/w"}),
				rec("response_item", map[string]any{"type": "message", "role": "user", "content": []map[string]any{{"type": "input_text", "text": "edit main.go"}}}),
			}, c.lines...)
			p := filepath.Join(t.TempDir(), "rollout-own.jsonl")
			if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			ss, err := ParseCodexRollout(p)
			if err != nil || len(ss) != 1 {
				t.Fatalf("got %d sessions, err %v", len(ss), err)
			}
			got := 0
			for _, m := range ss[0].Messages {
				// Whatever its role: a span taken back is gone, not relabelled.
				if m.Text == "/w/main.go\nold line" {
					got++
				}
			}
			if got != c.want {
				t.Errorf("%d replaced spans, want %d", got, c.want)
			}
		})
	}
}
