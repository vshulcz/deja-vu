//go:build !windows

package proc

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func TestExecInteractiveReplacesProcess(t *testing.T) {
	t.Parallel()
	exe := testExe(t)
	tmp := t.TempDir()
	targetDir := filepath.Join(tmp, "work")
	if err := os.Mkdir(targetDir, 0o700); err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(tmp, "before.pid")

	cmd := CommandContext(t.Context(), exe, "exec-replace", pidFile, targetDir, exe, "print-pid-cwd", "alpha", "beta")
	cmd.Env = append(os.Environ(), helperEnv+"=1")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("exec-replace failed: %v", err)
	}

	beforeBytes, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("read before.pid: %v", err)
	}
	beforePID, err := strconv.Atoi(strings.TrimSpace(string(beforeBytes)))
	if err != nil {
		t.Fatalf("parse before.pid %q: %v", beforeBytes, err)
	}

	lines := strings.Split(string(out), "\n")
	if len(lines) != 3 {
		t.Fatalf("unexpected helper output %q", out)
	}
	afterPID, err := strconv.Atoi(lines[0])
	if err != nil {
		t.Fatalf("parse after pid %q: %v", lines[0], err)
	}
	if afterPID != beforePID {
		t.Fatalf("PID changed across ExecInteractive: before=%d after=%d", beforePID, afterPID)
	}
	if got, want := canonicalDir(t, lines[1]), canonicalDir(t, targetDir); got != want {
		t.Fatalf("cwd = %q, want %q", got, want)
	}
	if lines[2] != "alpha beta" {
		t.Fatalf("args = %q, want %q", lines[2], "alpha beta")
	}
}

func TestExecInteractivePropagatesExitCode(t *testing.T) {
	t.Parallel()
	exe := testExe(t)
	pidFile := filepath.Join(t.TempDir(), "before.pid")

	cmd := CommandContext(t.Context(), exe, "exec-replace", pidFile, "", exe, "exit-code", "42")
	cmd.Env = append(os.Environ(), helperEnv+"=1")
	err := cmd.Run()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 42 {
		t.Fatalf("exit error = %v, want exit code 42", err)
	}
}

func TestExecInteractiveValidationAndErrors(t *testing.T) {
	cases := []struct {
		name string
		argv []string
	}{
		{"nil argv", nil},
		{"empty argv", []string{}},
		{"blank binary", []string{""}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ExecInteractive("", tc.argv); err == nil {
				t.Fatalf("ExecInteractive(%q) succeeded, want error", tc.argv)
			}
		})
	}

	err := ExecInteractive("", []string{"definitely-nonexistent-deja-test-binary-xyz"})
	if !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("missing binary error = %v, want exec.ErrNotFound", err)
	}

	exe := testExe(t)
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")
	if chErr := ExecInteractive(missingDir, []string{exe}); chErr == nil {
		t.Fatal("expected error for missing working directory")
	}
}

func TestExecInteractiveResolvesRelativeBinaryAndRestoresCWDOnError(t *testing.T) {
	base := t.TempDir()
	targetDir := filepath.Join(base, "target")
	if err := os.Mkdir(targetDir, 0o700); err != nil {
		t.Fatal(err)
	}
	toolPath := filepath.Join(base, "fake-agent")
	if err := os.WriteFile(toolPath, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	t.Chdir(base)

	var gotBin string
	var gotArgv []string
	var gotWD string
	orig := execSyscall
	execSyscall = func(argv0 string, argv []string, _ []string) error {
		gotBin = argv0
		gotArgv = slices.Clone(argv)
		gotWD, _ = os.Getwd()
		return nil
	}
	t.Cleanup(func() { execSyscall = orig })

	if err := ExecInteractive(targetDir, []string{"./fake-agent", "--flag"}); err != nil {
		t.Fatalf("ExecInteractive: %v", err)
	}
	if got, want := canonicalDir(t, gotBin), canonicalDir(t, toolPath); got != want {
		t.Fatalf("resolved bin = %q, want %q", got, want)
	}
	if !slices.Equal(gotArgv, []string{"./fake-agent", "--flag"}) {
		t.Fatalf("argv = %q, want [./fake-agent --flag]", gotArgv)
	}
	if got, want := canonicalDir(t, gotWD), canonicalDir(t, targetDir); got != want {
		t.Fatalf("cwd during exec = %q, want %q", got, want)
	}

	// Restore starting directory, then confirm a failing exec rolls cwd back.
	t.Chdir(base)
	execSyscall = func(string, []string, []string) error {
		return syscall.EACCES
	}
	err := ExecInteractive(targetDir, []string{"./fake-agent"})
	if !errors.Is(err, syscall.EACCES) {
		t.Fatalf("error = %v, want EACCES", err)
	}
	afterWD, wdErr := os.Getwd()
	if wdErr != nil {
		t.Fatal(wdErr)
	}
	if got, want := canonicalDir(t, afterWD), canonicalDir(t, base); got != want {
		t.Fatalf("cwd after failed exec = %q, want restored %q", got, want)
	}
}
