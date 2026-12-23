//go:build windows

package proc

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestExecInteractiveWindows(t *testing.T) {
	if err := ExecInteractive("", nil); err == nil {
		t.Fatal("expected error for nil argv")
	}
	if err := ExecInteractive("", []string{""}); err == nil {
		t.Fatal("expected error for empty binary")
	}

	exe := testExe(t)
	tmp := t.TempDir()
	targetDir := filepath.Join(tmp, "work")
	if err := os.Mkdir(targetDir, 0o700); err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(tmp, "before.pid")

	cmd := CommandContext(t.Context(), exe, "exec-replace", pidFile, targetDir, exe, "print-pid-cwd", "win")
	cmd.Env = append(os.Environ(), helperEnv+"=1")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("exec-replace failed: %v", err)
	}
	lines := strings.Split(string(out), "\n")
	if len(lines) != 3 || lines[2] != "win" {
		t.Fatalf("unexpected helper output %q", out)
	}
	if got, want := canonicalDir(t, lines[1]), canonicalDir(t, targetDir); !strings.EqualFold(got, want) {
		t.Fatalf("cwd = %q, want %q", got, want)
	}
}

const testShimHead = "@ECHO off\r\nGOTO start\r\n:find_dp0\r\nSET dp0=%~dp0\r\nEXIT /b\r\n:start\r\nSETLOCAL\r\nCALL :find_dp0\r\n"

func TestExecInteractiveWindowsNpmShim(t *testing.T) {
	shimDir := filepath.Join(t.TempDir(), "npm bin")
	if err := os.Mkdir(shimDir, 0o700); err != nil {
		t.Fatal(err)
	}
	exe := testExe(t)
	b, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(shimDir, "agent.exe"), b, 0o700); err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(shimDir, "opencode.cmd")
	if err = os.WriteFile(shim, []byte(testShimHead+"\"%dp0%\\agent.exe\"   %*\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	prompt := "You are picking up work.\n\n--- begin quoted session ---\n100%PATH%done"
	pidFile := filepath.Join(t.TempDir(), "before.pid")
	cmd := CommandContext(t.Context(), exe, "exec-replace", pidFile, shimDir, shim, "--prompt", prompt)
	cmd.Env = append(os.Environ(), helperEnv+"=1")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("exec-replace failed: %v", err)
	}
	if want := "--prompt " + prompt; string(out) != want {
		t.Fatalf("child argv = %q, want %q", out, want)
	}
}

func TestNpmShimArgv(t *testing.T) {
	dir, nodeDir := t.TempDir(), t.TempDir()
	pathNode := filepath.Join(nodeDir, "node.exe")
	if err := os.WriteFile(pathNode, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	node := "\r\nIF EXIST \"%dp0%\\node.exe\" (\r\n  SET \"_prog=%dp0%\\node.exe\"\r\n) ELSE (\r\n  SET \"_prog=node\"\r\n" +
		"  SET PATHEXT=%PATHEXT:;.JS;=;%\r\n)\r\n\r\nendLocal & goto #_undefined_# 2>NUL || title %COMSPEC% & \"%_prog%\"  "
	script := "\"%dp0%\\cli.js\" %*\r\n"
	for _, tc := range []struct {
		name, body, path string
		want             []string
	}{
		{"node shim", testShimHead + node + script, nodeDir, []string{pathNode, filepath.Join(dir, "cli.js")}},
		{"two spaces in the target", testShimHead + node + "\"%dp0%\\my  app\\cli.js\" %*\r\n", nodeDir, []string{pathNode, filepath.Join(dir, "my  app", "cli.js")}},
		{"no node", testShimHead + node + script, dir, nil},
		{"other batch file", "@echo hi\r\n", nodeDir, nil},
		{"variable before the shim", "@SET NODE_PATH=x\r\n" + testShimHead + node + script, nodeDir, nil},
		{"node option", testShimHead + node + "--flag " + script, nodeDir, nil},
		{"command after the target", testShimHead + "\"%dp0%\\a.exe\" & \"%dp0%\\b.exe\" %*\r\n", nodeDir, nil},
		{"script without node", testShimHead + script, nodeDir, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PATH", tc.path)
			shim := filepath.Join(dir, "agent.cmd")
			if err := os.WriteFile(shim, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			want := []string{shim, "a\nb"}
			if tc.want != nil {
				want = append(slices.Clone(tc.want), "a\nb")
			}
			if got := npmShimArgv([]string{shim, "a\nb"}); !slices.Equal(got, want) {
				t.Fatalf("npmShimArgv = %q, want %q", got, want)
			}
		})
	}

	local := filepath.Join(dir, "node.exe")
	if err := os.WriteFile(local, nil, 0o700); err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(dir, "agent.cmd")
	if err := os.WriteFile(shim, []byte(testShimHead+node+script), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, want := npmShimArgv([]string{shim}), []string{local, filepath.Join(dir, "cli.js")}; !slices.Equal(got, want) {
		t.Fatalf("npmShimArgv with node next to the shim = %q, want %q", got, want)
	}
}
