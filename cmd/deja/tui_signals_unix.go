//go:build !windows

package main

import (
	"os"
	"os/signal"
	"syscall"
)

var tuiExitSignals = []os.Signal{syscall.SIGTERM, syscall.SIGHUP, os.Interrupt}

func resignalTUI(sig os.Signal) {
	signal.Reset(sig)
	if p, err := os.FindProcess(os.Getpid()); err == nil {
		_ = p.Signal(sig)
	}
}
