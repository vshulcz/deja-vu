package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPluginWrappersScript(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no POSIX shell")
	}
	// MSYS shells can share the /tmp mount across subprocesses. Keep its
	// backing directory alive for the whole suite, independent of each HOME.
	tmp := t.TempDir()
	for _, name := range []string{"sh", "bash", "dash"} {
		t.Run(name, func(t *testing.T) {
			shell, err := exec.LookPath(name)
			if runtime.GOOS == "windows" {
				// Use Git Bash's siblings, not the WSL launcher.
				shell, err = exec.LookPath(filepath.Join(filepath.Dir(sh), name+".exe"))
			}
			if err != nil {
				t.Skipf("%s not installed", name)
			}
			for _, w := range []struct{ plugin, settings, script string }{
				{"claude", ".claude/settings.json", "hooks/deja.sh"},
				{"cursor", ".cursor/hooks.json", "hooks/deja.sh"},
				{"codex", ".codex/hooks.json", "hooks/deja.sh"},
				{"codebuddy", ".codebuddy/settings.json", "hooks/deja.sh"},
				{"devin", ".config/devin/config.json", "hooks/deja.sh"},
				{"claude", "", "mcp/deja-mcp"},
				{"cursor", "", "mcp/deja-mcp.sh"},
				{"codebuddy", "", "mcp/deja-mcp.sh"},
			} {
				script := w.script
				t.Run(w.plugin+"/"+script, func(t *testing.T) {
					path := filepath.Join("..", "..", w.plugin+"-plugin", script)
					checkPluginWrapper(t, shell, path, w.settings, tmp, w.plugin == "cursor")
				})
			}
		})
	}
}

func checkPluginWrapper(t *testing.T, shell, script, settings, tmp string, cursor bool) {
	t.Helper()
	source, err := os.ReadFile(script)
	if err != nil {
		t.Fatal(err)
	}
	// Keep absolute fallbacks inside the fixture even on a host with deja installed.
	wrapper := strings.NewReplacer(
		"/opt/homebrew/", "$HOME/opt/homebrew/",
		"/usr/local/", "$HOME/usr/local/",
		"/home/linuxbrew/", "$HOME/home/linuxbrew/",
	).Replace(strings.ReplaceAll(string(source), "\r\n", "\n"))

	const (
		override  = "custom dir/deja"
		onPath    = "bin/deja"
		local     = ".local/bin/deja"
		cargo     = ".cargo/bin/deja"
		brew      = "home/linuxbrew/.linuxbrew/bin/deja"
		programs  = "Local Data/Programs/deja/deja.exe"
		winget    = "Local Data/Microsoft/WinGet/Links/deja.exe"
		scoop     = "Scoop Root/shims/deja.exe"
		userScoop = "scoop/shims/deja.exe"
	)
	for _, tc := range []struct {
		name      string
		bins      []string // first entry wins
		standDown bool
	}{
		{"override", []string{override, onPath, local}, false},
		{"path", []string{onPath, local}, false},
		{"local", []string{local, cargo}, false},
		{"cargo", []string{cargo, brew}, false},
		{"linuxbrew", []string{brew, programs}, false},
		{"programs", []string{programs, winget}, false},
		{"winget", []string{winget, scoop}, false},
		{"scoop", []string{scoop, userScoop}, false},
		{"user-scoop", []string{userScoop}, false},
		{"missing", nil, false},
		{"standalone", []string{override, onPath}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			write := func(name, body string) {
				t.Helper()
				path := filepath.Join(home, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			write("wrapper.sh", wrapper)
			// Expose only these two tools on PATH, never the user's deja.
			for _, tool := range []string{"cat", "grep"} {
				path, err := exec.LookPath(tool)
				if err != nil {
					t.Skipf("%s not installed", tool)
				}
				write("bin/"+tool, "#!/bin/sh\nexec "+shellQuote(filepath.ToSlash(path))+" \"$@\"\n")
			}
			for _, bin := range tc.bins {
				write(bin, "#!/bin/sh\nprintf '%s\\n' '"+bin+"' \"$@\"\ncat\n")
			}
			if tc.standDown {
				file := settings
				if file == "" {
					// MCP must still start alongside a standalone hook.
					file = ".claude/settings.json"
				}
				write(file, `{"command":"deja-hook hook-context"}`)
			}
			cmd := exec.CommandContext(t.Context(), shell, "./wrapper.sh", "hook-context", "two words")
			cmd.Dir = home
			cmd.Env = []string{
				"HOME=" + home, "USERPROFILE=" + home, "PATH=" + filepath.Join(home, "bin"),
				"TMP=" + tmp, "TEMP=" + tmp, "TMPDIR=" + filepath.ToSlash(tmp),
			}
			if len(tc.bins) != 0 {
				cmd.Env = append(cmd.Env,
					"DEJA_BIN="+filepath.ToSlash(filepath.Join(home, override)),
					"LOCALAPPDATA="+filepath.ToSlash(filepath.Join(home, "Local Data")),
					"SCOOP="+filepath.ToSlash(filepath.Join(home, "Scoop Root")),
				)
			}
			cmd.Stdin = strings.NewReader("payload")
			var stderr strings.Builder
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			mcp := settings == ""
			if len(tc.bins) == 0 && mcp {
				if err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 || len(out) != 0 || !strings.Contains(stderr.String(), "deja binary not found") {
					t.Fatalf("missing MCP: %v, stdout %q, stderr %q", err, out, stderr.String())
				}
				return
			}
			if err != nil || stderr.Len() != 0 {
				t.Fatalf("wrapper: %v, stderr %q", err, stderr.String())
			}
			switch {
			case tc.standDown && !mcp, len(tc.bins) == 0 && cursor:
				if len(out) != 0 {
					t.Fatalf("expected silent hook, got %q", out)
				}
			case len(tc.bins) == 0:
				if !strings.Contains(string(out), "systemMessage") || !strings.Contains(string(out), "not on PATH") {
					t.Fatalf("missing install message: %q", out)
				}
			default:
				args := "hook-context\ntwo words"
				if mcp {
					args = "mcp"
				}
				if want := tc.bins[0] + "\n" + args + "\npayload"; string(out) != want {
					t.Fatalf("got %q, want %q", out, want)
				}
			}
		})
	}
}
