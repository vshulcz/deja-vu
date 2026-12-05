package main

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestTUIShutdownDrainsWorkersBeforeStderrRestore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "index.db")
	a := newTUIApp(dir, nil)

	// Fill updates so post() hits the overflow branch while the event loop is not running.
	for range cap(a.updates) {
		a.updates <- func() {}
	}

	started := make(chan struct{})
	var finished atomic.Bool

	a.spawn(a.detailWorker)
	a.spawn(func() {
		close(started)
		time.Sleep(40 * time.Millisecond)
		a.post(func() {})
		finished.Store(true)
	})

	<-started

	done := make(chan struct{})
	go func() {
		a.shutdown()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown() timed out waiting for workers to drain")
	}

	if !finished.Load() {
		t.Fatal("shutdown() returned before background worker completed")
	}
}

func TestWatchTUISignalsRestoresTerminalAndResignals(t *testing.T) {
	t.Run("signal_runs_onSignal_before_resignal", func(t *testing.T) {
		sigCh := make(chan os.Signal, 1)
		var mu sync.Mutex
		var order []string
		done := make(chan os.Signal, 1)

		stop := watchTUISignals(
			sigCh,
			func() {
				mu.Lock()
				order = append(order, "restore")
				mu.Unlock()
			},
			func(sig os.Signal) {
				mu.Lock()
				order = append(order, "resignal:"+sig.String())
				mu.Unlock()
				done <- sig
			},
		)
		defer stop()

		sigCh <- syscall.SIGTERM

		select {
		case got := <-done:
			if got != syscall.SIGTERM {
				t.Fatalf("resignal got %v, want SIGTERM", got)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for resignal callback")
		}

		mu.Lock()
		defer mu.Unlock()
		want := []string{"restore", "resignal:" + syscall.SIGTERM.String()}
		if len(order) != len(want) || order[0] != want[0] || order[1] != want[1] {
			t.Fatalf("callback order = %v, want %v", order, want)
		}
	})

	t.Run("stop_exits_cleanly_without_callbacks", func(t *testing.T) {
		sigCh := make(chan os.Signal, 1)
		var called atomic.Bool

		stop := watchTUISignals(
			sigCh,
			func() { called.Store(true) },
			func(os.Signal) { called.Store(true) },
		)

		stopped := make(chan struct{})
		go func() {
			stop()
			close(stopped)
		}()

		select {
		case <-stopped:
		case <-time.After(2 * time.Second):
			t.Fatal("stop() timed out waiting for signal watcher to exit")
		}

		if called.Load() {
			t.Fatal("callbacks must not run when stopped normally")
		}
	})
}
