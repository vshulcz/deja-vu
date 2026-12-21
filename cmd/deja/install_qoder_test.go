package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

// qoderHome points every home variable at a fresh directory and returns the
// ~/.qoder directory inside it.
func qoderHome(t *testing.T) string {
	t.Helper()
	hermeticEnv(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	return filepath.Join(home, ".qoder")
}

func readQoderSettings(t *testing.T, dir string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("settings.json is not JSON: %v\n%s", err, b)
	}
	return m
}

func TestQoderInstallTargets(t *testing.T) {
	const exe = "/opt/deja/bin/deja"
	tests := []struct {
		target    string
		wantHooks bool
	}{
		{"qoder", false},
		{"qoder-auto", true},
	}
	for _, tc := range tests {
		t.Run(tc.target, func(t *testing.T) {
			dir := qoderHome(t)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			existing := `{"model":"qoder-pro","mcpServers":{"other":{"command":"other-mcp"}},"hooks":{"Stop":[{"hooks":[{"type":"command","command":"echo mine"}]}]}}`
			if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(existing), 0o600); err != nil {
				t.Fatal(err)
			}

			if _, err := installTarget(tc.target, exe, false); err != nil {
				t.Fatalf("install %s: %v", tc.target, err)
			}
			m := readQoderSettings(t, dir)
			if m["model"] != "qoder-pro" {
				t.Fatalf("unrelated key clobbered: %v", m)
			}
			servers, _ := m["mcpServers"].(map[string]any)
			if _, ok := servers["other"]; !ok {
				t.Fatalf("existing server clobbered: %v", servers)
			}
			if _, ok := servers["deja"]; !ok {
				t.Fatalf("deja server missing: %v", servers)
			}
			hooks, _ := m["hooks"].(map[string]any)
			for _, ev := range []string{"SessionStart", "UserPromptSubmit", "PostToolUse", "PreCompact"} {
				if _, ok := hooks[ev]; ok != tc.wantHooks {
					t.Fatalf("%s: hook %s present=%v, want %v", tc.target, ev, ok, tc.wantHooks)
				}
			}
			stop, _ := json.Marshal(hooks["Stop"])
			if !strings.Contains(string(stop), "echo mine") {
				t.Fatalf("the user's own Stop hook was lost: %s", stop)
			}
			if got := strings.Contains(string(stop), "hook-session-end"); got != tc.wantHooks {
				t.Fatalf("%s: deja Stop hook present=%v, want %v: %s", tc.target, got, tc.wantHooks, stop)
			}
			if _, ok := hooks["PreToolUse"]; ok {
				t.Fatalf("PreToolUse is not a verified surface and must not be wired: %v", hooks)
			}

			// Idempotent: a second install changes nothing.
			before, _ := os.ReadFile(filepath.Join(dir, "settings.json"))
			res, err := installTarget(tc.target, exe, false)
			if err != nil {
				t.Fatal(err)
			}
			after, _ := os.ReadFile(filepath.Join(dir, "settings.json"))
			if !bytes.Equal(before, after) || res.Action != "unchanged" {
				t.Fatalf("re-install changed the file (action %q):\n%s\n---\n%s", res.Action, before, after)
			}

			// Uninstall removes deja and nothing else.
			if _, err := installTarget(tc.target, exe, true); err != nil {
				t.Fatal(err)
			}
			m = readQoderSettings(t, dir)
			servers, _ = m["mcpServers"].(map[string]any)
			if _, ok := servers["deja"]; ok {
				t.Fatalf("deja server survived uninstall: %v", servers)
			}
			if _, ok := servers["other"]; !ok || m["model"] != "qoder-pro" {
				t.Fatalf("uninstall removed the user's own settings: %v", m)
			}
			left, _ := json.Marshal(m)
			if strings.Contains(string(left), "hook-") {
				t.Fatalf("deja hooks survived uninstall: %s", left)
			}
			if !strings.Contains(string(left), "echo mine") {
				t.Fatalf("uninstall removed the user's hook: %s", left)
			}
		})
	}
}

func TestQoderInstallCreatesSettings(t *testing.T) {
	dir := qoderHome(t)
	if _, err := installTarget("qoder-auto", "/opt/deja/bin/deja", false); err != nil {
		t.Fatal(err)
	}
	m := readQoderSettings(t, dir)
	hooks, _ := m["hooks"].(map[string]any)
	for _, ev := range []string{"SessionStart", "UserPromptSubmit", "PostToolUse", "PreCompact", "Stop"} {
		if _, ok := hooks[ev]; !ok {
			t.Fatalf("missing hook %s in %v", ev, hooks)
		}
	}
	servers, _ := m["mcpServers"].(map[string]any)
	if _, ok := servers["deja"]; !ok {
		t.Fatalf("deja server missing: %v", m)
	}
}

func TestQoderGuidanceAndRulesPaths(t *testing.T) {
	dir := qoderHome(t)
	if got, want := guidancePath("qoder"), filepath.Join(dir, "skills", "deja-history", "SKILL.md"); got != want {
		t.Fatalf("guidancePath = %q, want %q", got, want)
	}
	if got, want := rulesPath("qoder"), filepath.Join(dir, "AGENTS.md"); got != want {
		t.Fatalf("rulesPath = %q, want %q", got, want)
	}
	if !guidanceOwnsWholeFile("qoder") {
		t.Fatal("the skill file is deja's alone")
	}
	res, err := guidanceResult("qoder-auto", false)
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != guidancePath("qoder") {
		t.Fatalf("skill written to %q", res.Path)
	}
	if b, err := os.ReadFile(res.Path); err != nil || !strings.Contains(string(b), "deja-history") {
		t.Fatalf("skill not written: %v %q", err, b)
	}
	if _, err := guidanceResult("qoder-auto", true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(res.Path); !os.IsNotExist(err) {
		t.Fatalf("skill survived uninstall: %v", err)
	}

	// Rules go in a marked block of AGENTS.md, beside the user's own text.
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f := rulesFileFor("qoder")
	if !f.ready() {
		t.Fatal("rules file is not ready with ~/.qoder present")
	}
	if err := os.WriteFile(f.path, []byte("# mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := writeRulesFile(f, "use deja"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(f.path)
	if !strings.Contains(string(b), "# mine") || !strings.Contains(string(b), "use deja") {
		t.Fatalf("AGENTS.md = %q", b)
	}
}

func TestQoderResumeCommand(t *testing.T) {
	dir := qoderHome(t)
	const id = "3f2b7c1e-0a5d-4b62-9e84-1c2d3e4f5a6b"
	project := t.TempDir()
	proj := filepath.Join(dir, "projects", "-workspace-demo")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(proj, id+".jsonl")
	line, _ := json.Marshal(map[string]any{"type": "user", "sessionId": id, "cwd": project})
	if err := os.WriteFile(path, append(line, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		s       model.Session
		wantDir string
		wantCmd string
		wantErr string
	}{
		{"recorded directory", model.Session{ID: id, Harness: "qoder", Path: path}, project, "qodercli -r " + id, ""},
		{"no transcript", model.Session{ID: id, Harness: "qoder", Path: "/tmp/gone.jsonl"}, "", "qodercli -r " + id, ""},
		{"sub-agent sidechain", model.Session{ID: "agent-1", Harness: "qoder", Kind: model.KindSidechain, Parent: id, Path: path}, "", "", "reopens the session that spawned it"},
		{"unsafe id", model.Session{ID: "x; rm -rf /", Harness: "qoder", Path: path}, "", "", "will not place"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, cmd, err := resumeCommand(tc.s)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if d != tc.wantDir || cmd != tc.wantCmd {
				t.Fatalf("got (%q, %q), want (%q, %q)", d, cmd, tc.wantDir, tc.wantCmd)
			}
		})
	}
}
