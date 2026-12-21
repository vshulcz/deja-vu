package main

import (
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/vshulcz/deja-vu/internal/proc"
)

const signalForceExitGrace = 250 * time.Millisecond

type processSignalState struct {
	sigCh       chan os.Signal
	done        chan struct{}
	exiting     atomic.Bool
	sawGraceful atomic.Bool

	mu    sync.Mutex
	sig   os.Signal
	timer *time.Timer
	once  sync.Once
}

func installProcessSignalHandler() *processSignalState {
	s := &processSignalState{
		sigCh: make(chan os.Signal, 2),
		done:  make(chan struct{}),
	}
	signal.Notify(s.sigCh, tuiExitSignals...)
	go s.watch()
	return s
}

func (s *processSignalState) watch() {
	select {
	case sig := <-s.sigCh:
		graceful := proc.GracefulShutdownHeld()
		s.sawGraceful.Store(graceful)
		s.mu.Lock()
		s.sig = sig
		if !graceful && !s.exiting.Load() {
			s.timer = time.AfterFunc(signalForceExitGrace, func() {
				if !s.exiting.Load() && !proc.GracefulShutdownHeld() {
					forceSignalExit(sig)
				}
			})
		}
		s.mu.Unlock()
		proc.CancelManaged()
	case <-s.done:
	}
}

func (s *processSignalState) finish(err error, stopProfiling func()) {
	s.once.Do(func() {
		signal.Stop(s.sigCh)
		s.exiting.Store(true)
		close(s.done)
		s.mu.Lock()
		if s.timer != nil {
			s.timer.Stop()
		}
		sig := s.sig
		s.mu.Unlock()
		if sig != nil && (err != nil || !s.sawGraceful.Load()) {
			if stopProfiling != nil {
				stopProfiling()
			}
			forceSignalExit(sig)
		}
	})
}

func forceSignalExit(sig os.Signal) {
	resignalTUI(sig)
	time.Sleep(50 * time.Millisecond)
	if ss, ok := sig.(syscall.Signal); ok {
		os.Exit(128 + int(ss))
	}
	os.Exit(130)
}
