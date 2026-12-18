package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// The Claude plugin's MCP command is claude-plugin/mcp/deja-mcp, with no
// extension. Claude Code on Windows starts it through cmd.exe, which resolves
// it to deja-mcp.cmd by PATHEXT. This test runs it the way Node starts a
// command with shell set, against a stand-in deja in a directory with spaces,
// and checks the POSIX launcher's search order: DEJA_BIN, PATH, then the
// installers' locations.
//
// Every case also plants what must never run: a stale DEJA_BIN (all but
// override), npm's extensionless POSIX shim ahead of the real binary on PATH,
// a deja.cmd in the working directory (the project the client opened), and,
// behind the expected binary, the next candidate in the order. Each decoy
// fails if it runs, so the case fails with it.
func TestClaudePluginMCPLauncherOnWindows(t *testing.T) {
	launcher, err := filepath.Abs(filepath.Join("..", "..", "claude-plugin", "mcp", "deja-mcp"))
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	standin := filepath.Join(t.TempDir(), "deja.exe")
	copyFile(t, self, standin)
	system32 := filepath.Join(os.Getenv("SystemRoot"), "System32")

	const (
		override  = `custom dir\deja.exe`
		onPath    = `bin\deja.exe`
		npmShim   = `npm\deja`
		local     = `.local\bin\deja.exe`
		goBin     = `go\bin\deja.exe`
		cargo     = `.cargo\bin\deja.exe`
		programs  = `Local Data\Programs\deja\deja.exe`
		winget    = `Local Data\Microsoft\WinGet\Links\deja.exe`
		scoop     = `Scoop Root\shims\deja.exe`
		userScoop = `scoop\shims\deja.exe`
	)
	for _, tc := range []struct {
		name    string
		bins    []string // the first is deja; the rest must not run
		noScoop bool
		exit    int // what the stand-in exits with
	}{
		{name: "override", bins: []string{override, onPath}},
		{name: "path", bins: []string{onPath, local}},
		{name: "path keeps the exit code", bins: []string{onPath}, exit: 3},
		{name: "local", bins: []string{local, goBin}},
		{name: "go", bins: []string{goBin, cargo}},
		{name: "cargo", bins: []string{cargo, programs}},
		{name: "programs", bins: []string{programs, winget}},
		{name: "winget", bins: []string{winget, scoop}},
		{name: "scoop", bins: []string{scoop, userScoop}},
		{name: "user scoop", bins: []string{userScoop}},
		{name: "user scoop without SCOOP", bins: []string{userScoop}, noScoop: true},
		{name: "missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := filepath.Join(t.TempDir(), "First Last")
			write := func(rel, body string) string {
				t.Helper()
				path := filepath.Join(home, rel)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
					t.Fatal(err)
				}
				return path
			}
			for i, bin := range tc.bins {
				if i > 0 {
					write(bin, "not a program")
					continue
				}
				path := write(bin, "")
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				// Hard-link a copy rather than self: Windows refuses to unlink a
				// hard link to a running executable while the test binary is alive.
				if err := os.Link(standin, path); err != nil {
					copyFile(t, standin, path)
				}
			}
			write(npmShim, "#!/bin/sh\nexit 9\n")
			project := filepath.Dir(write(`project\deja.cmd`, "@exit /b 9\r\n"))

			c := exec.CommandContext(t.Context(), filepath.Join(system32, "cmd.exe"))
			c.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /c ""` + launcher + `""`}
			c.Dir = project
			c.Env = []string{
				"SystemRoot=" + os.Getenv("SystemRoot"),
				"PATH=" + strings.Join([]string{filepath.Join(home, "npm"), filepath.Join(home, "bin"), system32}, ";"),
				"PATHEXT=.COM;.EXE;.BAT;.CMD",
				"USERPROFILE=" + home,
				"LOCALAPPDATA=" + filepath.Join(home, "Local Data"),
				"DEJA_BIN=" + filepath.Join(home, override),
				"TEMP=" + home, "TMP=" + home,
				hookEchoEnv + "=1",
			}
			if !tc.noScoop {
				c.Env = append(c.Env, "SCOOP="+filepath.Join(home, "Scoop Root"))
			}
			if tc.exit != 0 {
				c.Env = append(c.Env, hookEchoExitEnv+"="+strconv.Itoa(tc.exit))
			}
			c.Stdin = strings.NewReader("payload")
			var stderr strings.Builder
			c.Stderr = &stderr
			out, err := c.Output()
			code := 0
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				code = ee.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}

			if len(tc.bins) == 0 {
				if code != 1 || len(out) != 0 || !strings.Contains(stderr.String(), "deja binary not found") {
					t.Fatalf("missing deja: exit %d, stdout %q, stderr %q", code, out, stderr.String())
				}
				return
			}
			if want := "mcp\npayload"; string(out) != want || code != tc.exit {
				t.Fatalf("exit %d, stdout %q, stderr %q; want exit %d, stdout %q", code, out, stderr.String(), tc.exit, want)
			}
		})
	}
}
