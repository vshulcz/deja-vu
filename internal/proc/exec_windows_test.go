//go:build windows

package proc

import (
	"os"
	"path/filepath"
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
