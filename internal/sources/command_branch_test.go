package sources

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestCodexCommandBranchTracking(t *testing.T) {
	runAuditShape := func(t *testing.T, switchCmd string, exitCode int, extraLines ...string) []model.Message {
		t.Helper()
		tmp := t.TempDir()
		path := filepath.Join(tmp, "rollout-shape.jsonl")
		argJSON, _ := json.Marshal(map[string]string{"cmd": switchCmd})
		lines := make([]string, 0, 7+len(extraLines))
		lines = append(lines,
			`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"atlas-1","cwd":"/atlas","git":{"branch":"feat/auth-refresh"}}}`,
			`{"timestamp":"2026-12-01T10:00:01Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"a","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
			`{"timestamp":"2026-12-01T10:00:02Z","type":"response_item","payload":{"type":"function_call_output","call_id":"a","output":"Process exited with code 1\nOutput:\nFAILED"}}`,
			`{"timestamp":"2026-12-01T10:00:03Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"b","arguments":`+string(mustJSON(t, string(argJSON)))+`}}`,
			`{"timestamp":"2026-12-01T10:00:04Z","type":"response_item","payload":{"type":"function_call_output","call_id":"b","output":"Process exited with code `+strconv.Itoa(exitCode)+`\nOutput:\n"}}`,
		)
		lines = append(lines, extraLines...)
		lines = append(lines,
			`{"timestamp":"2026-12-01T10:00:05Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
			`{"timestamp":"2026-12-01T10:00:06Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"Process exited with code 0\nOutput:\n1 passed"}}`,
		)
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		ss, err := ParseCodexRollout(path)
		if err != nil || len(ss) != 1 {
			t.Fatalf("ParseCodexRollout = %+v, %v", ss, err)
		}
		var cmds []model.Message
		for _, m := range ss[0].Messages {
			if m.Role == RoleCommand {
				cmds = append(cmds, m)
			}
		}
		return cmds
	}

	t.Run("all 15 audit patterns preserve or clear branch accurately", func(t *testing.T) {
		const old = "feat/auth-refresh"
		cases := []struct {
			name     string
			cmd      string
			exitCode int
			wantLast string
		}{
			{name: "original", cmd: "git switch -q main", exitCode: 0, wantLast: ""},
			{name: "chained", cmd: "git switch -q main && pytest -q", exitCode: 1, wantLast: ""},
			{name: "compound", cmd: "git switch -q main && false", exitCode: 1, wantLast: ""},
			{name: "cwd", cmd: "git -C /atlas switch -q main", exitCode: 0, wantLast: ""},
			{name: "double-dash", cmd: "git switch -q -- main", exitCode: 0, wantLast: ""},
			{name: "echo", cmd: "echo 'git switch -q main'", exitCode: 0, wantLast: old},
			{name: "explicit", cmd: "git switch -q main && git branch --show-current", exitCode: 0, wantLast: ""},
			{name: "failed-before", cmd: "false && git switch -q main", exitCode: 1, wantLast: old},
			{name: "failure", cmd: "git switch -q missing-branch", exitCode: 128, wantLast: old},
			{name: "paths", cmd: "git checkout -- file", exitCode: 0, wantLast: old},
			{name: "same-dir", cmd: "git -C . switch -q main", exitCode: 0, wantLast: ""},
			{name: "semicolon", cmd: "git switch -q main; echo ready", exitCode: 0, wantLast: ""},
			{name: "switch-and-ok", cmd: "git switch -q main && echo ready", exitCode: 0, wantLast: ""},
			{name: "trailing", cmd: "git checkout main --", exitCode: 0, wantLast: ""},
			{name: "wrapped", cmd: `bash -lc "git switch -q main"`, exitCode: 0, wantLast: ""},
			{name: "wrapped-compound-fail", cmd: `bash -lc "git switch -q main && false"`, exitCode: 1, wantLast: ""},
			{name: "wrapped-standalone-fail", cmd: `bash -lc "git switch -q missing"`, exitCode: 128, wantLast: old},
			{name: "checkout-head-path", cmd: "git checkout HEAD -- file", exitCode: 0, wantLast: old},
			{name: "other-dash-C", cmd: "git -C /other switch -q main", exitCode: 0, wantLast: old},
			{name: "other-cd", cmd: "cd /other && git switch -q main", exitCode: 0, wantLast: old},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				cmds := runAuditShape(t, tc.cmd, tc.exitCode)
				if len(cmds) < 2 {
					t.Fatalf("got %d commands (%+v), want >= 2", len(cmds), cmds)
				}
				if cmds[0].Branch != old {
					t.Fatalf("first command branch = %q, want %q", cmds[0].Branch, old)
				}
				last := cmds[len(cmds)-1]
				if last.Branch != tc.wantLast {
					t.Fatalf("last command branch = %q, want %q", last.Branch, tc.wantLast)
				}
				if !strings.Contains(last.Text, "→ exit 0") {
					t.Fatalf("last command lost exit status: %q", last.Text)
				}
			})
		}
	})

	t.Run("per-call workdir isolates other repo and matches session cwd", func(t *testing.T) {
		tmp := t.TempDir()
		path := filepath.Join(tmp, "rollout-workdir.jsonl")
		lines := []string{
			`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"atlas-wd","cwd":"/atlas","git":{"branch":"feat/auth-refresh"}}}`,
			`{"timestamp":"2026-12-01T10:00:01Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"o","arguments":"{\"cmd\":\"git switch -q main\",\"workdir\":\"/other\"}"}}`,
			`{"timestamp":"2026-12-01T10:00:02Z","type":"response_item","payload":{"type":"function_call_output","call_id":"o","output":"Process exited with code 0\nOutput:\n"}}`,
			`{"timestamp":"2026-12-01T10:00:03Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"p1","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
			`{"timestamp":"2026-12-01T10:00:04Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"s","arguments":"{\"cmd\":\"git -C /atlas switch -q main\",\"cwd\":\"/atlas\"}"}}`,
			`{"timestamp":"2026-12-01T10:00:05Z","type":"response_item","payload":{"type":"function_call_output","call_id":"s","output":"Process exited with code 0\nOutput:\n"}}`,
			`{"timestamp":"2026-12-01T10:00:06Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"p2","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
		}
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		ss, err := ParseCodexRollout(path)
		if err != nil {
			t.Fatalf("ParseCodexRollout: %v", err)
		}
		var cmds []model.Message
		for _, m := range ss[0].Messages {
			if m.Role == RoleCommand {
				cmds = append(cmds, m)
			}
		}
		if len(cmds) != 4 {
			t.Fatalf("got %d commands (%+v), want 4", len(cmds), cmds)
		}
		if cmds[1].Branch != "feat/auth-refresh" {
			t.Fatalf("command after other workdir switch = %q, want feat/auth-refresh", cmds[1].Branch)
		}
		if cmds[3].Branch != "" {
			t.Fatalf("command after matching cwd switch = %q, want empty", cmds[3].Branch)
		}
	})

	t.Run("incremental split between call and output matches full parse", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			prefix     []string
			tail       []string
			wantBranch string
		}{
			{
				name: "standalone failed switch split across offset restores branch",
				prefix: []string{
					`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"atlas-inc-1","cwd":"/atlas","git":{"branch":"feat/auth-refresh"}}}`,
					`{"timestamp":"2026-12-01T10:00:01Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"b","arguments":"{\"cmd\":\"git switch -q missing-branch\"}"}}`,
				},
				tail: []string{
					`{"timestamp":"2026-12-01T10:00:02Z","type":"response_item","payload":{"type":"function_call_output","call_id":"b","output":"Process exited with code 128\nOutput:\n"}}`,
					`{"timestamp":"2026-12-01T10:00:03Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:04Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"Process exited with code 0\nOutput:\n1 passed"}}`,
				},
				wantBranch: "feat/auth-refresh",
			},
			{
				name: "compound failed switch split across offset keeps branch cleared",
				prefix: []string{
					`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"atlas-inc-2","cwd":"/atlas","git":{"branch":"feat/auth-refresh"}}}`,
					`{"timestamp":"2026-12-01T10:00:01Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"b","arguments":"{\"cmd\":\"git switch -q main && false\"}"}}`,
				},
				tail: []string{
					`{"timestamp":"2026-12-01T10:00:02Z","type":"response_item","payload":{"type":"function_call_output","call_id":"b","output":"Process exited with code 1\nOutput:\n"}}`,
					`{"timestamp":"2026-12-01T10:00:03Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:04Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"Process exited with code 0\nOutput:\n1 passed"}}`,
				},
				wantBranch: "",
			},
			{
				name: "late standalone exit does not overwrite newer turn_context branch",
				prefix: []string{
					`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"atlas-inc-3","cwd":"/atlas","git":{"branch":"feat/auth-refresh"}}}`,
					`{"timestamp":"2026-12-01T10:00:01Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"b","arguments":"{\"cmd\":\"git switch -q missing-branch\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:02Z","type":"turn_context","payload":{"git":{"branch":"main"}}}`,
				},
				tail: []string{
					`{"timestamp":"2026-12-01T10:00:03Z","type":"response_item","payload":{"type":"function_call_output","call_id":"b","output":"Process exited with code 128\nOutput:\n"}}`,
					`{"timestamp":"2026-12-01T10:00:04Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:05Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"Process exited with code 0\nOutput:\n1 passed"}}`,
				},
				wantBranch: "main",
			},
			{
				name: "fork thread_settings_applied before offset restores own branch",
				prefix: []string{
					`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"child-1","cwd":"/atlas","git":{"branch":"feat/child"}}}`,
					`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"parent-0","cwd":"/atlas","git":{"branch":"main"}}}`,
					`{"timestamp":"2026-12-01T10:00:01Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"p1","arguments":"{\"cmd\":\"git switch -q other\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:02Z","type":"response_item","payload":{"type":"thread_settings_applied"}}`,
				},
				tail: []string{
					`{"timestamp":"2026-12-01T10:00:03Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:04Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"Process exited with code 0\nOutput:\n1 passed"}}`,
				},
				wantBranch: "feat/child",
			},
			{
				name: "failed standalone switch and output both before offset restores branch",
				prefix: []string{
					`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"atlas-inc-5","cwd":"/atlas","git":{"branch":"feat/auth-refresh"}}}`,
					`{"timestamp":"2026-12-01T10:00:01Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"b","arguments":"{\"cmd\":\"git switch -q missing-branch\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:02Z","type":"response_item","payload":{"type":"function_call_output","call_id":"b","output":"Process exited with code 128\nOutput:\n"}}`,
				},
				tail: []string{
					`{"timestamp":"2026-12-01T10:00:03Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:04Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"Process exited with code 0\nOutput:\n1 passed"}}`,
				},
				wantBranch: "feat/auth-refresh",
			},
			{
				name: "succeeded switch and output both before offset clears branch",
				prefix: []string{
					`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"atlas-inc-6","cwd":"/atlas","git":{"branch":"feat/auth-refresh"}}}`,
					`{"timestamp":"2026-12-01T10:00:01Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"b","arguments":"{\"cmd\":\"git switch -q main\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:02Z","type":"response_item","payload":{"type":"function_call_output","call_id":"b","output":"Process exited with code 0\nOutput:\n"}}`,
				},
				tail: []string{
					`{"timestamp":"2026-12-01T10:00:03Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:04Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"Process exited with code 0\nOutput:\n1 passed"}}`,
				},
				wantBranch: "",
			},
			{
				name: "shell_command switch before offset clears branch",
				prefix: []string{
					`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"atlas-inc-7","cwd":"/atlas","git":{"branch":"feat/auth-refresh"}}}`,
					`{"timestamp":"2026-12-01T10:00:01Z","type":"response_item","payload":{"type":"function_call","name":"shell_command","call_id":"b","arguments":"{\"command\":\"git switch -q main\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:02Z","type":"response_item","payload":{"type":"function_call_output","call_id":"b","output":"Process exited with code 0\nOutput:\n"}}`,
				},
				tail: []string{
					`{"timestamp":"2026-12-01T10:00:03Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:04Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"Process exited with code 0\nOutput:\n1 passed"}}`,
				},
				wantBranch: "",
			},
			{
				name: "non-shell and malformed function_call before offset preserve branch",
				prefix: []string{
					`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"atlas-inc-8","cwd":"/atlas","git":{"branch":"feat/auth-refresh"}}}`,
					`{"timestamp":"2026-12-01T10:00:01Z","type":"response_item","payload":{"type":"function_call","name":"read_file","call_id":"r1","arguments":"{\"path\":\"README.md\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:02Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"bad","arguments":"{not-json"}}`,
				},
				tail: []string{
					`{"timestamp":"2026-12-01T10:00:03Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:04Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"Process exited with code 0\nOutput:\n1 passed"}}`,
				},
				wantBranch: "feat/auth-refresh",
			},
			{
				name: "custom_tool_call exec switch before offset clears branch",
				prefix: []string{
					`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"atlas-inc-9","cwd":"/atlas","git":{"branch":"feat/auth-refresh"}}}`,
					`{"timestamp":"2026-12-01T10:00:01Z","type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","call_id":"ap1","input":"*** Begin Patch\n*** Update File: a.txt\n@@\n-a\n+b\n*** End Patch"}}`,
					`{"timestamp":"2026-12-01T10:00:02Z","type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"ex0","input":""}}`,
					`{"timestamp":"2026-12-01T10:00:03Z","type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"ex1","input":"await exec_command({cmd: \"git switch -q main\"});"}}`,
					`{"timestamp":"2026-12-01T10:00:04Z","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"ex1","output":"Process exited with code 0\nOutput:\n"}}`,
				},
				tail: []string{
					`{"timestamp":"2026-12-01T10:00:05Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:06Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"Process exited with code 0\nOutput:\n1 passed"}}`,
				},
				wantBranch: "",
			},
			{
				name: "custom_tool_call failed exec switch resolved before offset restores branch",
				prefix: []string{
					`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"atlas-inc-10","cwd":"/atlas","git":{"branch":"feat/auth-refresh"}}}`,
					`{"timestamp":"2026-12-01T10:00:01Z","type":"response_item","payload":{"type":"custom_tool_call","name":"exec","call_id":"ex2","input":"await shell_command({command: \"git switch -q missing-branch\"});"}}`,
					`{"timestamp":"2026-12-01T10:00:02Z","type":"response_item","payload":{"type":"custom_tool_call_output","call_id":"ex2","output":"Process exited with code 128\nOutput:\n"}}`,
				},
				tail: []string{
					`{"timestamp":"2026-12-01T10:00:03Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:04Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"Process exited with code 0\nOutput:\n1 passed"}}`,
				},
				wantBranch: "feat/auth-refresh",
			},
			{
				name: "external agent envelope in assistant content before offset clears branch",
				prefix: []string{
					`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"atlas-inc-11","cwd":"/atlas","git":{"branch":"feat/auth-refresh"}}}`,
					`{"timestamp":"2026-12-01T10:00:01Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"[external_agent_tool_call: Bash]\ncommand: git switch -q main\n[/external_agent_tool_call]"}]}}`,
				},
				tail: []string{
					`{"timestamp":"2026-12-01T10:00:02Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:03Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"Process exited with code 0\nOutput:\n1 passed"}}`,
				},
				wantBranch: "",
			},
			{
				name: "external agent envelope in assistant message fallback before offset clears branch",
				prefix: []string{
					`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"atlas-inc-12","cwd":"/atlas","git":{"branch":"feat/auth-refresh"}}}`,
					`{"timestamp":"2026-12-01T10:00:01Z","type":"response_item","payload":{"type":"message","role":"assistant","message":"[external_agent_tool_call: Bash]\ncommand: git switch -q main\n[/external_agent_tool_call]"}}`,
				},
				tail: []string{
					`{"timestamp":"2026-12-01T10:00:02Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:03Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"Process exited with code 0\nOutput:\n1 passed"}}`,
				},
				wantBranch: "",
			},
			{
				name: "external agent envelope in other workdir before offset preserves branch",
				prefix: []string{
					`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"atlas-inc-13","cwd":"/atlas","git":{"branch":"feat/auth-refresh"}}}`,
					`{"timestamp":"2026-12-01T10:00:01Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"[external_agent_tool_call: Bash]\ncommand: git switch -q main\nworkdir: /other\n[/external_agent_tool_call]"}]}}`,
				},
				tail: []string{
					`{"timestamp":"2026-12-01T10:00:02Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:03Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"Process exited with code 0\nOutput:\n1 passed"}}`,
				},
				wantBranch: "feat/auth-refresh",
			},
			{
				name: "late session_meta fills missing cwd and isolates other dash C before offset",
				prefix: []string{
					`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"atlas-inc-14","git":{"branch":"feat/auth-refresh"}}}`,
					`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"atlas-inc-14","cwd":"/atlas"}}`,
					`{"timestamp":"2026-12-01T10:00:01Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"o","arguments":"{\"cmd\":\"git -C /other switch -q main\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:02Z","type":"response_item","payload":{"type":"function_call_output","call_id":"o","output":"Process exited with code 0\nOutput:\n"}}`,
				},
				tail: []string{
					`{"timestamp":"2026-12-01T10:00:03Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:04Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"Process exited with code 0\nOutput:\n1 passed"}}`,
				},
				wantBranch: "feat/auth-refresh",
			},
			{
				name: "late session_meta fills missing cwd and matches repo dash C before offset",
				prefix: []string{
					`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"atlas-inc-15","git":{"branch":"feat/auth-refresh"}}}`,
					`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"atlas-inc-15","cwd":"/atlas"}}`,
					`{"timestamp":"2026-12-01T10:00:01Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"s","arguments":"{\"cmd\":\"git -C /atlas switch -q main\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:02Z","type":"response_item","payload":{"type":"function_call_output","call_id":"s","output":"Process exited with code 0\nOutput:\n"}}`,
				},
				tail: []string{
					`{"timestamp":"2026-12-01T10:00:03Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","call_id":"c","arguments":"{\"cmd\":\"pytest -q\"}"}}`,
					`{"timestamp":"2026-12-01T10:00:04Z","type":"response_item","payload":{"type":"function_call_output","call_id":"c","output":"Process exited with code 0\nOutput:\n1 passed"}}`,
				},
				wantBranch: "",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				tmp := t.TempDir()
				t.Setenv("HOME", tmp)
				t.Setenv("USERPROFILE", tmp)
				t.Setenv("CODEX_HOME", filepath.Join(tmp, ".codex"))
				path := filepath.Join(tmp, "rollout-inc.jsonl")
				prefixStr := strings.Join(tc.prefix, "\n") + "\n"
				tailStr := strings.Join(tc.tail, "\n") + "\n"
				if err := os.WriteFile(path, []byte(prefixStr+tailStr), 0o600); err != nil {
					t.Fatal(err)
				}

				full, err := ParseCodexRollout(path)
				if err != nil || len(full) != 1 {
					t.Fatalf("ParseCodexRollout: %+v, %v", full, err)
				}
				inc, err := ParseCodexRolloutFromOffset(path, int64(len(prefixStr)))
				if err != nil || len(inc) != 1 {
					t.Fatalf("ParseCodexRolloutFromOffset: %+v, %v", inc, err)
				}

				var fullPytest, incPytest model.Message
				for _, m := range full[0].Messages {
					if m.Role == RoleCommand && strings.HasPrefix(m.Text, "$ pytest -q") {
						fullPytest = m
					}
				}
				for _, m := range inc[0].Messages {
					if m.Role == RoleCommand && strings.HasPrefix(m.Text, "$ pytest -q") {
						incPytest = m
					}
				}
				if fullPytest.Branch != tc.wantBranch {
					t.Fatalf("full pytest branch = %q, want %q", fullPytest.Branch, tc.wantBranch)
				}
				if incPytest.Branch != fullPytest.Branch {
					t.Fatalf("incremental pytest branch = %q != full %q", incPytest.Branch, fullPytest.Branch)
				}
			})
		}
	})

	t.Run("offset read on missing rollout returns error cleanly", func(t *testing.T) {
		tmp := t.TempDir()
		t.Setenv("HOME", tmp)
		t.Setenv("USERPROFILE", tmp)
		t.Setenv("CODEX_HOME", filepath.Join(tmp, ".codex"))
		missing := filepath.Join(tmp, "rollout-missing.jsonl")
		if _, err := ParseCodexRolloutFromOffset(missing, 64); err == nil {
			t.Fatal("ParseCodexRolloutFromOffset on missing file returned nil error, want error")
		}
	})
}

func TestTraeRefSwitchCommandHandlesNilBranchTracker(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("CODEX_HOME", filepath.Join(tmp, ".codex"))
	path := filepath.Join(tmp, "rollout-2026-12-01T10-00-00-019fbcca-0000-7000-8000-000000000009.jsonl")
	lines := []string{
		`{"timestamp":"2026-12-01T10:00:00Z","type":"session_meta","payload":{"id":"019fbcca-0000-7000-8000-000000000009","cwd":"/atlas","model_provider":"trae"}}`,
		`{"timestamp":"2026-12-01T10:00:01Z","type":"history_mutation","payload":{"turn_id":"turn-1","operation":"append","items":[` +
			`{"type":"function_call","id":"fc_1","call_id":"call_1","name":"exec","arguments":"{\"command\":[\"bash\",\"-lc\",\"git switch -q main\"]}"},` +
			`{"type":"function_call_output","id":"fco_1","call_id":"call_1","output":[{"type":"input_text","text":"Process exited with code 0\nOutput:\n"}]}]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ss, err := ParseTraeRollout(path)
	if err != nil || len(ss) != 1 {
		t.Fatalf("ParseTraeRollout = %+v, %v", ss, err)
	}
	var cmds []model.Message
	for _, m := range ss[0].Messages {
		if m.Role == RoleCommand {
			cmds = append(cmds, m)
		}
	}
	if len(cmds) != 1 {
		t.Fatalf("got %d commands (%+v), want 1", len(cmds), cmds)
	}
	if !strings.Contains(cmds[0].Text, "git switch -q main") || !strings.Contains(cmds[0].Text, "→ exit 0") {
		t.Fatalf("unexpected TRAE command text: %q", cmds[0].Text)
	}
	if cmds[0].Branch != "" {
		t.Fatalf("TRAE command branch = %q, want empty", cmds[0].Branch)
	}
}

func TestClaudeCommandBranchTracking(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "claude-branch.jsonl")
	lines := []string{
		`{"type":"user","sessionId":"claude-b1","cwd":"/work/atlas","gitBranch":"feat/auth-refresh","timestamp":"2026-12-01T10:00:00Z","message":{"role":"user","content":"run pytest"}}`,
		`{"type":"assistant","sessionId":"claude-b1","cwd":"/work/atlas","gitBranch":"feat/auth-refresh","timestamp":"2026-12-01T10:00:01Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"pytest -q"}}]}}`,
		`{"type":"user","sessionId":"claude-b1","cwd":"/work/atlas","gitBranch":"feat/auth-refresh","timestamp":"2026-12-01T10:00:02Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":"Exit code 1\nFAILED"}]}}`,
		`{"type":"assistant","sessionId":"claude-b1","cwd":"/work/atlas","gitBranch":"main","timestamp":"2026-12-01T10:00:03Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t2","name":"Bash","input":{"command":"pytest -q"}}]}}`,
		`{"type":"user","sessionId":"claude-b1","cwd":"/work/atlas","gitBranch":"main","timestamp":"2026-12-01T10:00:04Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t2","is_error":false,"content":"1 passed"}]}}`,
		`{"type":"assistant","sessionId":"claude-b1","cwd":"/work/atlas","timestamp":"2026-12-01T10:00:05Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t3","name":"Bash","input":{"command":"pytest -q"}}]}}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ss, err := ParseClaudeFile(path)
	if err != nil {
		t.Fatalf("ParseClaudeFile: %v", err)
	}
	if len(ss) != 1 {
		t.Fatalf("got %d sessions, want 1", len(ss))
	}
	var cmdBranches []string
	for _, m := range ss[0].Messages {
		if m.Role == RoleCommand {
			cmdBranches = append(cmdBranches, m.Branch)
		} else if m.Branch != "" {
			t.Fatalf("non-command role %q unexpectedly carried branch %q", m.Role, m.Branch)
		}
	}
	want := []string{"feat/auth-refresh", "main", ""}
	if len(cmdBranches) != len(want) {
		t.Fatalf("got %d command records (%v), want %v", len(cmdBranches), cmdBranches, want)
	}
	for i := range want {
		if cmdBranches[i] != want[i] {
			t.Fatalf("cmd[%d].Branch = %q, want %q", i, cmdBranches[i], want[i])
		}
	}
}
