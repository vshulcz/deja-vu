package proc

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/testenv"
)

const helperEnv = "DEJA_PROC_TEST_HELPER"

func writeTestMarker(path string, data []byte) error {
	return atomicfile.Write(path, data, 0o600)
}

func mustWriteTestMarker(path string, data []byte) {
	if err := writeTestMarker(path, data); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) == "1" {
		args := os.Args[1:]
		if len(args) > 0 {
			switch args[0] {
			case "write-file":
				if len(args) == 3 {
					mustWriteTestMarker(args[1], []byte(args[2]))
					os.Exit(0)
				}
			case "sleep":
				if len(args) == 4 {
					readyFile, mode, doneFile := args[1], args[2], args[3]
					if mode == "close-stdout" {
						_ = os.Stdout.Close()
					}
					if readyFile != "" {
						mustWriteTestMarker(readyFile, []byte("ready\n"))
					}
					time.Sleep(30 * time.Second)
					if doneFile != "" {
						mustWriteTestMarker(doneFile, []byte("done"))
					}
					os.Exit(0)
				}
			case "sleep-write":
				if len(args) == 4 {
					ms, _ := strconv.Atoi(args[1])
					time.Sleep(time.Duration(ms) * time.Millisecond)
					mustWriteTestMarker(args[2], []byte(args[3]))
					os.Exit(0)
				}
			case "exec-replace":
				if len(args) >= 4 {
					pidFile, dir, argv := args[1], args[2], args[3:]
					mustWriteTestMarker(pidFile, []byte(strconv.Itoa(os.Getpid())))
					if err := ExecInteractive(dir, argv); err != nil {
						fmt.Fprintln(os.Stderr, err)
						os.Exit(2)
					}
					os.Exit(0)
				}
			case "print-pid-cwd":
				wd, _ := os.Getwd()
				fmt.Fprintf(os.Stdout, "%d\n%s\n%s", os.Getpid(), wd, strings.Join(args[1:], " "))
				os.Exit(0)
			case "exit-code":
				if len(args) == 2 {
					code, _ := strconv.Atoi(args[1])
					os.Exit(code)
				}
			}
		}
		_, _ = os.Stdout.WriteString(strings.Join(args, " "))
		os.Exit(0)
	}
	os.Exit(testenv.Main(m))
}

func testExe(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	return exe
}

func canonicalDir(t *testing.T, path string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return resolved
}

func TestCommandAndCommandContext(t *testing.T) {
	exe := testExe(t)

	c := Command(exe, "alpha", "beta")
	c.Env = append(os.Environ(), helperEnv+"=1")
	out, err := c.Output()
	if err != nil {
		t.Fatalf("Command.Output: %v", err)
	}
	if got := string(out); got != "alpha beta" {
		t.Fatalf("Command output = %q, want %q", got, "alpha beta")
	}

	cc := CommandContext(t.Context(), exe, "gamma")
	cc.Env = append(os.Environ(), helperEnv+"=1")
	out, err = cc.Output()
	if err != nil {
		t.Fatalf("CommandContext.Output: %v", err)
	}
	if got := string(out); got != "gamma" {
		t.Fatalf("CommandContext output = %q, want %q", got, "gamma")
	}
}

func TestInteractiveCommandContextLeavesHideWindowUnset(t *testing.T) {
	exe := testExe(t)
	cmd := InteractiveCommandContext(t.Context(), exe, "one")
	if cmd.SysProcAttr != nil {
		t.Fatalf("expected nil SysProcAttr for InteractiveCommandContext, got %+v", cmd.SysProcAttr)
	}
}

func TestRunAndCombinedOutput(t *testing.T) {
	t.Setenv(helperEnv, "1")
	exe := testExe(t)

	out, err := Run(t.Context(), exe, "hello", "world")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if string(out) != "hello world" {
		t.Fatalf("Run = %q, want %q", out, "hello world")
	}

	both, err := CombinedOutput(t.Context(), exe, "combined")
	if err != nil {
		t.Fatalf("CombinedOutput: %v", err)
	}
	if string(both) != "combined" {
		t.Fatalf("CombinedOutput = %q, want %q", both, "combined")
	}
}

func TestStartDetachedPIDWritesFile(t *testing.T) {
	target := filepath.Join(t.TempDir(), "detached.txt")
	exe := testExe(t)
	cmd := CommandContext(t.Context(), exe, "write-file", target, "done")
	cmd.Env = append(os.Environ(), helperEnv+"=1")

	pid, err := StartDetachedPID(cmd)
	if err != nil {
		t.Fatalf("StartDetachedPID: %v", err)
	}
	if pid <= 0 {
		t.Fatalf("expected positive pid, got %d", pid)
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		b, readErr := os.ReadFile(target)
		if readErr == nil && string(b) == "done" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("detached child pid=%d never wrote %s", pid, target)
}

func TestStartDetachedErrorOnNil(t *testing.T) {
	if _, err := StartDetachedPID(nil); err == nil {
		t.Fatal("expected error for nil *exec.Cmd")
	}
	bad := Command("definitely-nonexistent-deja-test-binary-xyz")
	if err := StartDetached(bad); err == nil {
		t.Fatal("expected error when starting nonexistent binary")
	}
}

func waitForFile(t *testing.T, path string, timeout time.Duration) []byte {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 {
			return b
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
	return nil
}

func TestWaitForFileWaitsForNonEmptyContent(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "marker.txt")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatalf("os.WriteFile: %v", err)
	}

	var attempts atomic.Int32
	restore := atomicfile.SetPublishHookForTest(func(oldpath, newpath string, realRename func(string, string) error) error {
		switch attempts.Add(1) {
		case 1:
			return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: syscall.Errno(5)}
		case 2:
			return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: syscall.Errno(32)}
		default:
			return realRename(oldpath, newpath)
		}
	})
	defer restore()

	errCh := make(chan error, 1)
	go func() {
		time.Sleep(40 * time.Millisecond)
		errCh <- writeTestMarker(p, []byte("detached-ok"))
	}()
	var writeErr error
	var waited bool
	waitWriter := func() {
		if !waited {
			writeErr = <-errCh
			waited = true
		}
	}
	defer waitWriter()

	got := string(waitForFile(t, p, 5*time.Second))
	waitWriter()
	if writeErr != nil {
		t.Fatalf("writeTestMarker: %v", writeErr)
	}
	if got != "detached-ok" {
		t.Fatalf("waitForFile returned %q, want %q", got, "detached-ok")
	}
	if n := attempts.Load(); n < 3 {
		t.Fatalf("publish attempts = %d, want >= 3", n)
	}
}

func TestCancelManagedKillsRunningChildAndSparesDetached(t *testing.T) {
	defer ResetLifecycleForTest()

	dir := t.TempDir()
	exe := testExe(t)
	env := append(os.Environ(), helperEnv+"=1")

	ready1 := filepath.Join(dir, "ready1")
	done1 := filepath.Join(dir, "done1")
	cmd1 := CommandContext(t.Context(), exe, "sleep", ready1, "close-stdout", done1)
	cmd1.Env = env
	if err := cmd1.Start(); err != nil {
		t.Fatalf("cmd1.Start: %v", err)
	}
	untrack1 := TrackProcess(cmd1.Process)
	defer untrack1()

	ready2 := filepath.Join(dir, "ready2")
	done2 := filepath.Join(dir, "done2")
	cmd2 := Command(exe, "sleep", ready2, "keep-stdout", done2)
	cmd2.Env = env
	if err := cmd2.Start(); err != nil {
		t.Fatalf("cmd2.Start: %v", err)
	}

	detachedFile := filepath.Join(dir, "detached.txt")
	dcmd := CommandContext(t.Context(), exe, "sleep-write", "200", detachedFile, "detached-ok")
	dcmd.Env = env
	dpid, err := StartDetachedPID(dcmd)
	if err != nil {
		t.Fatalf("StartDetachedPID: %v", err)
	}

	waitForFile(t, ready1, 5*time.Second)
	waitForFile(t, ready2, 5*time.Second)

	CancelManaged()

	waitErr := func(c *exec.Cmd, name string) {
		t.Helper()
		ch := make(chan error, 1)
		go func() { ch <- c.Wait() }()
		select {
		case err := <-ch:
			if err == nil {
				t.Errorf("%s exited 0 after CancelManaged, want kill/error", name)
			}
		case <-time.After(1 * time.Second):
			_ = c.Process.Kill()
			t.Errorf("%s did not terminate within 1s of CancelManaged", name)
		}
	}
	waitErr(cmd1, "cmd1")
	waitErr(cmd2, "cmd2")

	for _, p := range []string{done1, done2} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("managed child wrote %s after CancelManaged", p)
		}
	}

	got := string(waitForFile(t, detachedFile, 5*time.Second))
	if got != "detached-ok" {
		t.Fatalf("detached pid=%d wrote %q, want %q", dpid, got, "detached-ok")
	}
}

func TestLifecycleGracefulHoldAndEdgeCases(t *testing.T) {
	defer ResetLifecycleForTest()

	if GracefulShutdownHeld() {
		t.Fatal("GracefulShutdownHeld() = true initially, want false")
	}
	rel1 := HoldGracefulShutdown()
	rel2 := HoldGracefulShutdown()
	if !GracefulShutdownHeld() {
		t.Fatal("GracefulShutdownHeld() = false with active holds")
	}
	rel1()
	rel1()
	if !GracefulShutdownHeld() {
		t.Fatal("GracefulShutdownHeld() = false after releasing only first hold")
	}
	rel2()
	if GracefulShutdownHeld() {
		t.Fatal("GracefulShutdownHeld() = true after releasing all holds")
	}

	TrackProcess(nil)()

	if got := managedContext(context.WithoutCancel(t.Context())); got != currentLifecycleContext() {
		t.Fatal("managedContext(WithoutCancel) did not return currentLifecycleContext()")
	}
	ctx, cancel := context.WithCancel(t.Context())
	mctx := managedContext(ctx)
	cancel()
	select {
	case <-mctx.Done():
	case <-time.After(time.Second):
		t.Fatal("managedContext did not cancel when parent context was canceled")
	}

	rawNoAttr := detachCmd(&exec.Cmd{Path: "/bin/echo", Args: []string{"echo"}})
	if rawNoAttr.SysProcAttr != nil {
		t.Fatalf("detachCmd set SysProcAttr = %+v, want nil", rawNoAttr.SysProcAttr)
	}
	attr := &syscall.SysProcAttr{}
	rawWithAttr := detachCmd(&exec.Cmd{Path: "/bin/echo", Args: []string{"echo"}, SysProcAttr: attr})
	if rawWithAttr.SysProcAttr == nil || rawWithAttr.SysProcAttr == attr {
		t.Fatal("detachCmd did not copy non-nil SysProcAttr")
	}

	dir := t.TempDir()
	ready := filepath.Join(dir, "ready")
	done := filepath.Join(dir, "done")
	cmd := InteractiveCommandContext(t.Context(), testExe(t), "sleep", ready, "keep-stdout", done)
	cmd.Env = append(os.Environ(), helperEnv+"=1")
	if err := cmd.Start(); err != nil {
		t.Fatalf("cmd.Start: %v", err)
	}
	waitForFile(t, ready, 5*time.Second)

	CancelManaged()
	untrack := TrackProcess(cmd.Process)
	untrack()

	ch := make(chan error, 1)
	go func() { ch <- cmd.Wait() }()
	select {
	case err := <-ch:
		if err == nil {
			t.Fatal("late-tracked child exited 0 after CancelManaged, want kill/error")
		}
	case <-time.After(1 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("late-tracked child did not terminate within 1s")
	}
}
