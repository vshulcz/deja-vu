//go:build !windows

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/proc"
)

func init() {
	runSignalTestHelper = signalTestHelperMain
}

func signalTestHelperMain() int {
	sentinel := os.Getenv("DEJA_SIGNAL_SENTINEL")
	pidFile := os.Getenv("DEJA_SIGNAL_CHILD_PID")
	readyFile := os.Getenv("DEJA_SIGNAL_READY")
	mode := os.Getenv("DEJA_SIGNAL_MODE")

	sigState := installProcessSignalHandler()
	if mode == "graceful" {
		release := proc.HoldGracefulShutdown()
		defer release()
		_ = os.WriteFile(readyFile, []byte("ready"), 0o600)
		time.Sleep(100 * time.Millisecond)
		sigState.finish(nil, func() {})
		return 0
	}

	if err := os.WriteFile(sentinel, []byte("busy"), 0o600); err != nil {
		return 2
	}
	defer func() { _ = os.Remove(sentinel) }()

	cmd := proc.CommandContext(
		context.Background(),
		"sqlite3",
		":memory:",
		"with recursive c(x) as (values(1) union all select x+1 from c where x<200000000) select sum(x) from c;",
	)
	if err := cmd.Start(); err != nil {
		return 3
	}
	if err := os.WriteFile(pidFile, []byte(strconv.Itoa(cmd.Process.Pid)), 0o600); err != nil {
		_ = cmd.Process.Kill()
		return 4
	}
	if err := os.WriteFile(readyFile, []byte("ready"), 0o600); err != nil {
		_ = cmd.Process.Kill()
		return 5
	}
	err := cmd.Wait()
	_ = os.Remove(sentinel)
	sigState.finish(err, func() {})
	if err != nil {
		return 1
	}
	return 0
}

func TestSIGTERMTerminatesInFlightChildAndCleansSentinel(t *testing.T) {
	if _, err := proc.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not installed")
	}

	dir := t.TempDir()
	sentinel := filepath.Join(dir, "cache.refreshing")
	pidFile := filepath.Join(dir, "child.pid")
	readyFile := filepath.Join(dir, "ready")

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	parent := exec.CommandContext(t.Context(), exe, "-test.run=^$")
	parent.Env = append(os.Environ(),
		signalTestHelperEnv+"=1",
		"DEJA_SIGNAL_SENTINEL="+sentinel,
		"DEJA_SIGNAL_CHILD_PID="+pidFile,
		"DEJA_SIGNAL_READY="+readyFile,
	)
	if startErr := parent.Start(); startErr != nil {
		t.Fatalf("start helper: %v", startErr)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, statErr := os.Stat(readyFile); statErr == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	rawPID, err := os.ReadFile(pidFile)
	if err != nil {
		_ = parent.Process.Kill()
		t.Fatalf("helper did not record child pid: %v", err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(string(rawPID)))
	if err != nil || childPID <= 0 {
		_ = parent.Process.Kill()
		t.Fatalf("invalid child pid %q: %v", rawPID, err)
	}

	if sigErr := parent.Process.Signal(syscall.SIGTERM); sigErr != nil {
		_ = parent.Process.Kill()
		t.Fatalf("send SIGTERM: %v", sigErr)
	}

	waitDone := make(chan error, 1)
	go func() { waitDone <- parent.Wait() }()
	select {
	case waitErr := <-waitDone:
		if waitErr == nil {
			t.Fatal("helper exited 0 after SIGTERM, want non-zero termination")
		}
	case <-time.After(2 * time.Second):
		_ = parent.Process.Kill()
		t.Fatal("helper did not exit within 2s of SIGTERM")
	}

	if _, statErr := os.Stat(sentinel); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("sentinel %s still exists after SIGTERM teardown (err=%v)", sentinel, statErr)
	}

	killDeadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(killDeadline) {
		if killErr := syscall.Kill(childPID, 0); errors.Is(killErr, syscall.ESRCH) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	_ = syscall.Kill(childPID, syscall.SIGKILL)
	t.Fatalf("sqlite3 child pid %d survived parent SIGTERM", childPID)
}

func TestHoldGracefulShutdownAllowsCleanExitOnSIGTERM(t *testing.T) {
	dir := t.TempDir()
	readyFile := filepath.Join(dir, "ready")

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	parent := exec.CommandContext(t.Context(), exe, "-test.run=^$")
	parent.Env = append(os.Environ(),
		signalTestHelperEnv+"=1",
		"DEJA_SIGNAL_MODE=graceful",
		"DEJA_SIGNAL_READY="+readyFile,
	)
	if startErr := parent.Start(); startErr != nil {
		t.Fatalf("start helper: %v", startErr)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, statErr := os.Stat(readyFile); statErr == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if sigErr := parent.Process.Signal(syscall.SIGTERM); sigErr != nil {
		_ = parent.Process.Kill()
		t.Fatalf("send SIGTERM: %v", sigErr)
	}
	if waitErr := parent.Wait(); waitErr != nil {
		t.Fatalf("graceful helper returned %v on SIGTERM, want clean exit 0", waitErr)
	}
}
