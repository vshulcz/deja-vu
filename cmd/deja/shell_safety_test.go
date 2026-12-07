package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestBoundedBufferConcurrentRace(t *testing.T) {
	b := &boundedBuffer{}
	var wg sync.WaitGroup
	for g := range 8 {
		ch := "abcdefgh"[g : g+1]
		wg.Go(func() {
			msg := strings.Repeat(ch, 24) + "\n"
			for range 100 {
				if _, err := b.Write([]byte(msg)); err != nil {
					t.Errorf("Write error: %v", err)
					return
				}
			}
		})
	}
	for range 4 {
		wg.Go(func() {
			for range 100 {
				_ = b.String()
			}
		})
	}
	wg.Wait()
	if b.String() == "" {
		t.Fatal("expected boundedBuffer to capture output")
	}
}

func writeShellHookStub(t *testing.T) (binDir, logPath string) {
	t.Helper()
	binDir = t.TempDir()
	logPath = filepath.Join(t.TempDir(), "hook.log")
	stub := "#!/bin/sh\nprintf '%s\\n' \"$*\" >> " + "'" + logPath + "'" + "\nexit 0\n"
	if err := os.WriteFile(filepath.Join(binDir, "deja"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	return binDir, logPath
}

func TestBashShellLayerSafety(t *testing.T) {
	bashPath, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not installed")
	}
	binDir, hookLog := writeShellHookStub(t)
	trapLog := filepath.Join(t.TempDir(), "trap.log")
	scriptFile := filepath.Join(t.TempDir(), "layer.bash")
	if err := os.WriteFile(scriptFile, []byte(bashShellLayerScript), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("preserves_prior_debug_trap", func(t *testing.T) {
		_ = os.Remove(trapLog)
		cmdStr := `
set -o functrace
prior_dbg() { printf 'prior:%s\n' "$BASH_COMMAND" >> "$TRAP_LOG"; }
trap 'prior_dbg' DEBUG
source "$LAYER_SCRIPT"
echo hello >/dev/null
`
		cmd := exec.CommandContext(t.Context(), bashPath, "-c", cmdStr)
		cmd.Env = append(os.Environ(),
			"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
			"TRAP_LOG="+trapLog,
			"LAYER_SCRIPT="+scriptFile,
			"DEJA_SESSION=test-sess",
		)
		out, runErr := cmd.CombinedOutput()
		if runErr != nil {
			t.Fatalf("bash failed: %v\n%s", runErr, out)
		}
		got, err := os.ReadFile(trapLog)
		if err != nil {
			t.Fatalf("prior DEBUG trap did not fire at all (trapLog missing): %v", err)
		}
		if !strings.Contains(string(got), "prior:echo hello") {
			t.Fatalf("prior DEBUG trap missed command, log:\n%s", string(got))
		}
	})

	t.Run("preserves_exit_status_across_debug_trap_and_prompt", func(t *testing.T) {
		cmdStr := `
source "$LAYER_SCRIPT"
(exit 42)
got_after_cmd=$?
if [ "$got_after_cmd" -ne 42 ]; then
  echo "clobbered_after_cmd=$got_after_cmd" >&2
  exit 1
fi
(exit 37)
_deja_shell_precmd
got_after_precmd=$?
if [ "$got_after_precmd" -ne 37 ]; then
  echo "clobbered_after_precmd=$got_after_precmd" >&2
  exit 1
fi
`
		cmd := exec.CommandContext(t.Context(), bashPath, "-c", cmdStr)
		cmd.Env = append(os.Environ(),
			"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
			"LAYER_SCRIPT="+scriptFile,
			"DEJA_SESSION=test-sess",
		)
		out, runErr := cmd.CombinedOutput()
		if runErr != nil {
			t.Fatalf("exit status was clobbered: %v\n%s", runErr, out)
		}
		_ = hookLog
	})

	t.Run("resets_had_fail_on_zero_status", func(t *testing.T) {
		_ = os.Remove(hookLog)
		cmdStr := `
source "$LAYER_SCRIPT"
_deja_shell_last_cmd="failing cmd"
(exit 1)
_deja_shell_precmd
if [ "${_deja_shell_had_fail:-0}" != "1" ]; then
  echo "expected fail flag=1 after non-zero, got=${_deja_shell_had_fail:-unset}" >&2
  exit 1
fi
true
_deja_shell_precmd
if [ "${_deja_shell_had_fail:-}" != "0" ]; then
  echo "expected fail flag=0 after zero status, got=${_deja_shell_had_fail:-unset}" >&2
  exit 1
fi
`
		cmd := exec.CommandContext(t.Context(), bashPath, "-c", cmdStr)
		cmd.Env = append(os.Environ(),
			"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
			"LAYER_SCRIPT="+scriptFile,
			"DEJA_SESSION=test-sess",
		)
		out, runErr := cmd.CombinedOutput()
		if runErr != nil {
			t.Fatalf("fail flag reset failed: %v\n%s", runErr, out)
		}
		got, err := os.ReadFile(hookLog)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(got), "shell postexec") || !strings.Contains(string(got), " 0 true") {
			t.Fatalf("expected postexec 0 reset call, hook log:\n%s", string(got))
		}
	})
}

func TestShellLayerResetsFailStreakAcrossShells(t *testing.T) {
	binDir, _ := writeShellHookStub(t)
	if zshPath, err := exec.LookPath("zsh"); err == nil {
		scriptFile := filepath.Join(t.TempDir(), "layer.zsh")
		if err := os.WriteFile(scriptFile, []byte(zshShellLayerScript), 0o644); err != nil {
			t.Fatal(err)
		}
		cmdStr := `
source "$LAYER_SCRIPT"
_deja_shell_last_cmd="failing cmd"
(exit 1)
_deja_shell_precmd
if [ "${_deja_shell_had_fail:-0}" != "1" ]; then
  print -u2 "zsh expected fail flag=1 after non-zero, got=${_deja_shell_had_fail:-unset}"
  exit 1
fi
_deja_shell_last_cmd="ok cmd"
true
_deja_shell_precmd
if [ "${_deja_shell_had_fail:-}" != "0" ]; then
  print -u2 "zsh expected fail flag=0 after zero status, got=${_deja_shell_had_fail:-unset}"
  exit 1
fi
`
		cmd := exec.CommandContext(t.Context(), zshPath, "-f", "-c", cmdStr)
		cmd.Env = append(os.Environ(),
			"PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"),
			"LAYER_SCRIPT="+scriptFile,
			"DEJA_SESSION=test-sess",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("zsh fail flag reset failed: %v\n%s", err, out)
		}
	}
	if !strings.Contains(fishShellLayerScript, "set -g _deja_shell_had_fail 0") {
		t.Fatalf("fishShellLayerScript missing fail reset on status 0:\n%s", fishShellLayerScript)
	}
}

// `deja shell` routes unknown dash-prefixed flags through unknownFlag, so the
// error lists --json and a typo gets the near-miss suggestion like every other
// command (issue #6352).
func TestShellUnknownFlagUsesSharedError(t *testing.T) {
	dir := t.TempDir()
	err := runShell(dir, []string{"--bogus"}, io.Discard, io.Discard)
	if err == nil {
		t.Fatal("runShell(--bogus) succeeded, want an unknown-flag error")
	}
	if !strings.Contains(err.Error(), `shell: unknown flag "--bogus"`) {
		t.Fatalf("error = %v, want shell unknown-flag message", err)
	}
	typo := runShell(dir, []string{"--verfiy"}, io.Discard, io.Discard)
	if typo == nil || !strings.Contains(typo.Error(), `did you mean --verify?`) {
		t.Fatalf("runShell(--verfiy) error = %v, want near-miss suggestion for --verify", typo)
	}
	typoJSON := runShell(dir, []string{"--jsno"}, io.Discard, io.Discard)
	if typoJSON == nil || !strings.Contains(typoJSON.Error(), `did you mean --json?`) {
		t.Fatalf("runShell(--jsno) error = %v, want near-miss suggestion for --json", typoJSON)
	}
	// The supported flags still parse.
	if err := runShell(dir, []string{"--json", "--verify"}, io.Discard, io.Discard); err != nil {
		t.Fatalf("runShell(--json --verify) failed: %v", err)
	}
}
