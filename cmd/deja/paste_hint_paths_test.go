package main

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// restore and blame end by printing the command to run next, and that command
// carries the path the reader typed. Raw, `theme file.go` came back as two
// arguments and the pasted line was refused with "restore accepts one path".
func TestPrintedRestoreAndBlameCommandsQuoteThePath(t *testing.T) {
	tmp := hermeticEnv(t)
	work := filepath.Join(tmp, "work")
	lines := make([]string, 0, 8)
	for i, name := range []string{"theme file.go", "plain.go"} {
		input, err := json.Marshal(map[string]string{
			"file_path":  filepath.Join(work, name),
			"old_string": "const theme = \"dark\"",
			"new_string": "const theme = \"light\"",
		})
		if err != nil {
			t.Fatal(err)
		}
		cwd, err := json.Marshal(work)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines,
			fmt.Sprintf(`{"type":"assistant","sessionId":"claude-theme","cwd":%s,"timestamp":"2026-03-04T05:%02d:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_%d","name":"Edit","input":%s}]}}`, cwd, i, i, input),
			fmt.Sprintf(`{"type":"user","sessionId":"claude-theme","cwd":%s,"timestamp":"2026-03-04T05:%02d:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_%d","content":"The file has been updated."}]}}`, cwd, i, i),
			// The same edit again, so -o alone has two spans to choose from.
			fmt.Sprintf(`{"type":"assistant","sessionId":"claude-theme","cwd":%s,"timestamp":"2026-03-04T06:%02d:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"toolu_b%d","name":"Edit","input":%s}]}}`, cwd, i, i, input),
			fmt.Sprintf(`{"type":"user","sessionId":"claude-theme","cwd":%s,"timestamp":"2026-03-04T06:%02d:30Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_b%d","content":"The file has been updated."}]}}`, cwd, i, i),
		)
	}
	writeClaudeFixture(t, filepath.Join(tmp, "claude", "project", "claude-theme.jsonl"), "claude-theme", lines)

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"restore", []string{"restore", "theme file.go"}, "\ndeja restore 'theme file.go' --span 1 -o recovered.txt\n"},
		{"restore with -o", []string{"restore", "theme file.go", "-o", "old theme.go"}, "\ndeja restore 'theme file.go' --span 1 -o 'old theme.go'\n"},
		{"restore plain path", []string{"restore", "plain.go", "-o", "old.go"}, "\ndeja restore plain.go --span 1 -o old.go\n"},
		{"blame", []string{"blame", "theme file.go", "--attribution"}, "`deja blame 'theme file.go:42' --attribution`"},
		{"blame plain path", []string{"blame", "plain.go", "--attribution"}, "`deja blame plain.go:42 --attribution`"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := captureRun(t, tc.args...)
			if err != nil {
				out += err.Error()
			}
			if !strings.Contains(out, tc.want) {
				t.Errorf("deja %q printed:\n%s\nwant it to contain:\n%s", tc.args, out, tc.want)
			}
		})
	}
}
