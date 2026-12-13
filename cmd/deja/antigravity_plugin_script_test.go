package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// antigravityPluginScriptShells lists the POSIX shells the wrapper runs
// under: sh always, bash and dash when the machine has them.
func antigravityPluginScriptShells(t *testing.T) []string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the wrapper is a POSIX shell script")
	}
	var shells []string
	for _, name := range []string{"sh", "bash", "dash"} {
		path, err := exec.LookPath(name)
		if err != nil {
			if name == "sh" {
				t.Skip("sh not found")
			}
			continue
		}
		shells = append(shells, path)
	}
	return shells
}

// antigravityPluginToolsDir links only the utilities the wrapper and the fake
// deja need, so PATH can never reach a deja installed on the machine.
func antigravityPluginToolsDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"cat", "grep"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("%s not found", name)
		}
		if err := os.Symlink(path, filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// writeFakeDeja writes an executable standing in for deja that records its
// arguments and stdin into marker.
func writeFakeDeja(t *testing.T, path, marker string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n{ printf '%s\\n' \"$*\"; cat; } > " + shellQuote(marker) + "\nprintf '{\"ran\":true}\\n'\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// antigravityStandaloneHooks is the hooks.json `deja install antigravity-auto`
// writes for exe.
func antigravityStandaloneHooks(exe string) string {
	return "{\n  \"deja-recall\": {\n    \"PreInvocation\": [\n      {\n" +
		"        \"command\": \"\\\"" + exe + "\\\" hook-antigravity\",\n" +
		"        \"timeout\": 10,\n        \"type\": \"command\"\n      }\n    ],\n" +
		"    \"Stop\": [\n      {\n" +
		"        \"command\": \"\\\"" + exe + "\\\" hook-session-end --json\",\n" +
		"        \"timeout\": 10,\n        \"type\": \"command\"\n      }\n    ]\n  }\n}\n"
}

type antigravityScriptEnv struct {
	home, tools, marker string
	vars                map[string]string
}

func TestAntigravityPluginScript(t *testing.T) {
	script, err := filepath.Abs(filepath.Join("..", "..", "antigravity-plugin", "scripts", "deja.sh"))
	if err != nil {
		t.Fatal(err)
	}
	selfHooks, err := os.ReadFile(filepath.Join("..", "..", "antigravity-plugin", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}

	const ran = `{"ran":true}`
	tests := []struct {
		name string
		// setup prepares the environment and returns the hooks.json to
		// place at ~/.gemini/config/plugins/deja, or "" for none.
		setup      func(t *testing.T, e *antigravityScriptEnv) string
		wantDeja   bool
		wantStdout string
	}{
		{
			name: "plugin's own hooks.json still invokes deja",
			setup: func(t *testing.T, e *antigravityScriptEnv) string {
				t.Helper()
				writeFakeDeja(t, filepath.Join(e.tools, "deja"), e.marker)
				return string(selfHooks)
			},
			wantDeja:   true,
			wantStdout: ran,
		},
		{
			name: "standalone deja-hook install stands down",
			setup: func(t *testing.T, e *antigravityScriptEnv) string {
				t.Helper()
				writeFakeDeja(t, filepath.Join(e.tools, "deja"), e.marker)
				return antigravityStandaloneHooks(filepath.Join(e.home, ".config", "deja", "bin", "deja-hook"))
			},
		},
		{
			name: "standalone deja binary install stands down",
			setup: func(t *testing.T, e *antigravityScriptEnv) string {
				t.Helper()
				writeFakeDeja(t, filepath.Join(e.tools, "deja"), e.marker)
				return antigravityStandaloneHooks("/usr/local/bin/deja")
			},
		},
		{
			name: "DEJA_BIN wins over PATH",
			setup: func(t *testing.T, e *antigravityScriptEnv) string {
				t.Helper()
				writeFakeDeja(t, filepath.Join(e.tools, "deja"), filepath.Join(e.home, "path-ran"))
				bin := filepath.Join(e.home, "custom dir", "deja")
				writeFakeDeja(t, bin, e.marker)
				e.vars["DEJA_BIN"] = bin
				return ""
			},
			wantDeja:   true,
			wantStdout: ran,
		},
		{
			name: "missing DEJA_BIN falls back to PATH",
			setup: func(t *testing.T, e *antigravityScriptEnv) string {
				t.Helper()
				writeFakeDeja(t, filepath.Join(e.tools, "deja"), e.marker)
				e.vars["DEJA_BIN"] = filepath.Join(e.home, "missing", "deja")
				return ""
			},
			wantDeja:   true,
			wantStdout: ran,
		},
		{
			name: "missing binary drains stdin and answers {}",
			setup: func(*testing.T, *antigravityScriptEnv) string {
				return ""
			},
			wantStdout: `{}`,
		},
		{
			name: "falls back to ~/.local/bin",
			setup: func(t *testing.T, e *antigravityScriptEnv) string {
				t.Helper()
				writeFakeDeja(t, filepath.Join(e.home, ".local", "bin", "deja"), e.marker)
				return ""
			},
			wantDeja:   true,
			wantStdout: ran,
		},
		{
			name: "falls back to ~/.cargo/bin",
			setup: func(t *testing.T, e *antigravityScriptEnv) string {
				t.Helper()
				writeFakeDeja(t, filepath.Join(e.home, ".cargo", "bin", "deja"), e.marker)
				return ""
			},
			wantDeja:   true,
			wantStdout: ran,
		},
		{
			name: "falls back to LOCALAPPDATA Programs",
			setup: func(t *testing.T, e *antigravityScriptEnv) string {
				t.Helper()
				lad := filepath.Join(e.home, "AppData", "Local")
				writeFakeDeja(t, filepath.Join(lad, "Programs", "deja", "deja.exe"), e.marker)
				e.vars["LOCALAPPDATA"] = lad
				return ""
			},
			wantDeja:   true,
			wantStdout: ran,
		},
		{
			name: "falls back to WinGet links",
			setup: func(t *testing.T, e *antigravityScriptEnv) string {
				t.Helper()
				lad := filepath.Join(e.home, "AppData", "Local")
				writeFakeDeja(t, filepath.Join(lad, "Microsoft", "WinGet", "Links", "deja.exe"), e.marker)
				e.vars["LOCALAPPDATA"] = lad
				return ""
			},
			wantDeja:   true,
			wantStdout: ran,
		},
		{
			name: "falls back to SCOOP shims",
			setup: func(t *testing.T, e *antigravityScriptEnv) string {
				t.Helper()
				scoop := filepath.Join(e.home, "scoop-root")
				writeFakeDeja(t, filepath.Join(scoop, "shims", "deja.exe"), e.marker)
				e.vars["SCOOP"] = scoop
				return ""
			},
			wantDeja:   true,
			wantStdout: ran,
		},
		{
			name: "falls back to ~/scoop shims",
			setup: func(t *testing.T, e *antigravityScriptEnv) string {
				t.Helper()
				writeFakeDeja(t, filepath.Join(e.home, "scoop", "shims", "deja.exe"), e.marker)
				return ""
			},
			wantDeja:   true,
			wantStdout: ran,
		},
	}

	for _, shell := range antigravityPluginScriptShells(t) {
		for _, tt := range tests {
			t.Run(filepath.Base(shell)+"/"+tt.name, func(t *testing.T) {
				e := &antigravityScriptEnv{
					home:  t.TempDir(),
					tools: antigravityPluginToolsDir(t),
					vars:  map[string]string{},
				}
				e.marker = filepath.Join(e.home, "deja-ran")
				if hooks := tt.setup(t, e); hooks != "" {
					p := filepath.Join(e.home, ".gemini", "config", "plugins", "deja", "hooks.json")
					if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(p, []byte(hooks), 0o644); err != nil {
						t.Fatal(err)
					}
				}

				cmd := exec.CommandContext(t.Context(), shell, script, "hook-antigravity")
				cmd.Env = []string{"HOME=" + e.home, "PATH=" + e.tools}
				for k, v := range e.vars {
					cmd.Env = append(cmd.Env, k+"="+v)
				}
				cmd.Stdin = strings.NewReader(`{"hook":"payload"}`)
				var stderr strings.Builder
				cmd.Stderr = &stderr
				out, err := cmd.Output()
				if err != nil {
					t.Fatalf("wrapper failed: %v\nstderr: %s", err, stderr.String())
				}
				if got := strings.TrimSpace(string(out)); got != tt.wantStdout {
					t.Errorf("stdout = %q, want %q (stderr: %s)", got, tt.wantStdout, stderr.String())
				}

				recorded, err := os.ReadFile(e.marker)
				switch {
				case tt.wantDeja && err != nil:
					t.Fatalf("deja was not invoked: %v", err)
				case !tt.wantDeja && err == nil:
					t.Fatalf("the wrapper ran deja but should have stood down: %q", recorded)
				case tt.wantDeja:
					if want := "hook-antigravity\n" + `{"hook":"payload"}`; string(recorded) != want {
						t.Errorf("deja got %q, want args and stdin %q", recorded, want)
					}
				}
			})
		}
	}
}
