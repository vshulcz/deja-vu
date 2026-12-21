package proc

import (
	"context"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
)

var (
	lifecycleMu     sync.Mutex
	lifecycleCtx    context.Context
	lifecycleCancel context.CancelFunc
	trackedProcs    = map[*os.Process]struct{}{}
	gracefulHolds   atomic.Int32
)

func init() {
	lifecycleCtx, lifecycleCancel = context.WithCancel(context.Background())
}

func currentLifecycleContext() context.Context {
	lifecycleMu.Lock()
	ctx := lifecycleCtx
	lifecycleMu.Unlock()
	return ctx
}

// managedContext binds ctx (or nil/background) to the process-wide managed
// lifecycle context so CancelManaged terminates active non-detached commands.
func managedContext(ctx context.Context) context.Context {
	lctx := currentLifecycleContext()
	if ctx == nil || ctx.Done() == nil {
		return lctx
	}
	merged, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(lctx, cancel)
	context.AfterFunc(ctx, func() {
		stop()
		cancel()
	})
	return merged
}

// TrackProcess registers a live managed subprocess so CancelManaged can kill
// it synchronously without waiting for context-watcher goroutine scheduling.
// Call the returned idempotent function once the process has been waited on or
// released.
func TrackProcess(p *os.Process) func() {
	if p == nil {
		return func() {}
	}
	lifecycleMu.Lock()
	if lifecycleCtx.Err() != nil {
		lifecycleMu.Unlock()
		_ = p.Kill()
		return func() {}
	}
	trackedProcs[p] = struct{}{}
	lifecycleMu.Unlock()
	return sync.OnceFunc(func() {
		lifecycleMu.Lock()
		delete(trackedProcs, p)
		lifecycleMu.Unlock()
	})
}

// CancelManaged cancels the managed lifecycle context and synchronously kills
// every registered managed subprocess. Detached children started through
// StartDetached/StartDetachedPID are unaffected.
func CancelManaged() {
	lifecycleMu.Lock()
	cancel := lifecycleCancel
	procs := make([]*os.Process, 0, len(trackedProcs))
	for p := range trackedProcs {
		procs = append(procs, p)
	}
	lifecycleMu.Unlock()

	if cancel != nil {
		cancel()
	}
	for _, p := range procs {
		_ = p.Kill()
	}
}

// ResetLifecycleForTest cancels any prior managed lifecycle context and resets
// package state to a fresh active lifecycle for subsequent tests.
func ResetLifecycleForTest() {
	lifecycleMu.Lock()
	oldCancel := lifecycleCancel
	lifecycleCtx, lifecycleCancel = context.WithCancel(context.Background())
	clear(trackedProcs)
	gracefulHolds.Store(0)
	lifecycleMu.Unlock()
	if oldCancel != nil {
		oldCancel()
	}
}

// HoldGracefulShutdown marks an interactive or graceful-shutdown scope (such
// as TUI raw-mode restoration, hidden-echo passphrase input, or HTTP/socket
// servers) so top-level signal handling does not force-exit before cleanup.
func HoldGracefulShutdown() func() {
	gracefulHolds.Add(1)
	return sync.OnceFunc(func() {
		gracefulHolds.Add(-1)
	})
}

// GracefulShutdownHeld reports whether any HoldGracefulShutdown scope is active.
func GracefulShutdownHeld() bool {
	return gracefulHolds.Load() > 0
}

// detachCmd clones cmd into a fresh exec.Cmd without any bound context so
// cancelling the parent's managed lifecycle never terminates a detached child.
func detachCmd(cmd *exec.Cmd) *exec.Cmd {
	raw := &exec.Cmd{
		Path:       cmd.Path,
		Args:       cmd.Args,
		Env:        cmd.Env,
		Dir:        cmd.Dir,
		Stdin:      cmd.Stdin,
		Stdout:     cmd.Stdout,
		Stderr:     cmd.Stderr,
		ExtraFiles: cmd.ExtraFiles,
		Err:        cmd.Err,
	}
	if cmd.SysProcAttr != nil {
		attr := *cmd.SysProcAttr
		raw.SysProcAttr = &attr
	}
	return raw
}
