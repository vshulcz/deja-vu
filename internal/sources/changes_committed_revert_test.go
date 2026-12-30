package sources

import (
	"fmt"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

// A checkout or restore of a file takes back the edits made since the session
// last committed it. What was committed is still the session's work.
func TestRevertKeepsWhatTheSessionCommitted(t *testing.T) {
	// A step is "file old new" for an edit, "$ cmd" for a command that worked
	// and "! cmd" for one that failed.
	const a1, a2, b1 = "a.go 1 2", "a.go 2 3", "b.go 1 2"
	const back = "$ git checkout -- a.go"
	for _, c := range []struct {
		name  string
		steps []string
		want  string
	}{
		{"commit -am", []string{a1, "$ git commit -am wip", a2, back}, "a.go=2"},
		{"restore", []string{a1, "$ git commit -am wip", a2, "$ git restore a.go"}, "a.go=2"},
		{"checkout HEAD", []string{a1, "$ git commit -am wip", a2, "$ git checkout HEAD -- a.go"}, "a.go=2"},
		{"nothing edited since", []string{a1, "$ git commit -am wip", back}, "a.go=2"},
		{"edited again after", []string{a1, "$ git commit -am wip", a2, back, "a.go 2 4"}, "a.go=4"},
		{"add -A", []string{a1, "$ git add -A && git commit -m wip", a2, back}, "a.go=2"},
		{"add .", []string{a1, "$ git add .", "$ git commit -m wip", a2, back}, "a.go=2"},
		{"add the file", []string{a1, "$ git add a.go", "$ git commit -m wip", a2, back}, "a.go=2"},
		{"add a glob", []string{a1, "$ git add *.go && git commit -m wip", a2, back}, "a.go=2"},
		{"add its directory", []string{"src/a.go 1 2", "$ git add src/ && git commit -m wip", "src/a.go 2 3", "$ git restore src/a.go"}, "src/a.go=2"},
		{"add from its directory", []string{"src/a.go 1 2", "$ cd src && git add a.go && git commit -m wip", "src/a.go 2 3", "$ git restore src/a.go"}, "src/a.go=2"},
		{"commit the file", []string{a1, "$ git -c user.name=x commit -m 'fix b.go' a.go", a2, back}, "a.go=2"},
		{"message attached to -m", []string{a1, b1, "$ git commit -m'fix test' b.go", back}, "b.go=2"},
		{"several files added", []string{a1, b1, "$ git add 'a.go' b.go && git commit -qm wip", a2, back}, "b.go=2 a.go=2"},
		{"staged out of view", []string{a1, "$ git commit -m wip", a2, back}, "a.go=2"},
		{"heredoc message", []string{a1, "$ git add a.go && git commit -m \"$(cat <<'EOF'\nfix the \"b\" case\nEOF\n)\"", a2, back}, "a.go=2"},
		{"one command", []string{a1, "$ git commit -am wip && git checkout a.go"}, "a.go=2"},

		{"never committed", []string{a1, back}, ""},
		{"reverted, then committed", []string{a1, "$ git checkout a.go && git commit -am wip"}, ""},
		{"add alone", []string{a1, "$ git add a.go", back}, ""},
		{"commit failed", []string{a1, "! git commit -am wip", back}, ""},
		{"only b added", []string{a1, b1, "$ git add b.go && git commit -m 'fix a.go'", back}, "b.go=2"},
		{"only b committed", []string{a1, b1, "$ git commit b.go -m wip", back}, "b.go=2"},
		{"b committed after a", []string{a1, "$ git commit -am a", a2, b1, "$ git add b.go", "$ git commit -m b", back}, "b.go=2 a.go=2"},
		{"older commit", []string{a1, "$ git commit -am wip", "$ git checkout HEAD~1 -- a.go"}, ""},
		{"older commit, no dashes", []string{a1, "$ git commit -am wip", "$ git checkout main a.go"}, ""},
		{"restore --source", []string{a1, "$ git commit -am wip", "$ git restore --source=HEAD~1 a.go"}, ""},
		{"restore -s", []string{a1, "$ git commit -am wip", "$ git restore -s main a.go"}, ""},
		{"rm", []string{a1, "$ git commit -am wip", "$ rm a.go"}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			var claude, inline []any
			codex := []any{map[string]any{"type": "session_meta", "payload": map[string]any{"cwd": "/w"}}}
			say := func(role string, content any) map[string]any {
				return map[string]any{"type": role, "sessionId": "s", "cwd": "/w", "message": map[string]any{"content": content}}
			}
			item := func(p map[string]any) map[string]any { return map[string]any{"type": "response_item", "payload": p} }
			for i, s := range c.steps {
				id, out, failed := fmt.Sprint("c", i), "ok", strings.HasPrefix(s, "! ")
				if failed {
					out = "Exit code: 1"
				}
				name, in := "Bash", map[string]any{"command": s[2:]}
				call := map[string]any{"type": "function_call", "call_id": id, "name": "exec_command", "arguments": string(mustJSON(t, map[string]any{"cmd": s[2:]}))}
				if !failed && !strings.HasPrefix(s, "$ ") {
					f := strings.Fields(s)
					name, in = "Edit", map[string]any{"file_path": "/w/" + f[0], "old_string": f[1], "new_string": f[2]}
					call = map[string]any{"type": "custom_tool_call", "call_id": id, "name": "apply_patch",
						"input": "*** Begin Patch\n*** Update File: " + f[0] + "\n@@\n-" + f[1] + "\n+" + f[2] + "\n*** End Patch"}
				}
				claude = append(claude, say("assistant", []any{map[string]any{"type": "tool_use", "id": id, "name": name, "input": in}}),
					say("user", []any{map[string]any{"type": "tool_result", "tool_use_id": id, "is_error": failed, "content": out}}))
				inlineOut := out
				if failed {
					inlineOut = "<tool_use_error>" + out
				}
				inline = append(inline, say("assistant", fmt.Sprintf("[tool_use %s] %s", name, mustJSON(t, in))), say("user", "[tool_result]\n"+inlineOut))
				codex = append(codex, item(call), item(map[string]any{"type": "function_call_output", "call_id": id, "output": out}))
			}
			for _, h := range []struct {
				name, harness string
				lines         []any
			}{{"claude", "claude", claude}, {"claude inline", "claude", inline}, {"codex", "codex", codex}} {
				var got []string
				for _, g := range FinalChanges(Changes(model.Session{Harness: h.harness, ID: "s", Path: writeTempJSONL(t, h.lines)})) {
					got = append(got, g.Path+"="+g.New)
				}
				if s := strings.Join(got, " "); s != c.want {
					t.Errorf("%s: %q left, want %q", h.name, s, c.want)
				}
			}
		})
	}
}
