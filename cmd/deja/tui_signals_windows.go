//go:build windows

package main

import (
	"os"
	"os/signal"
	"syscall"
)

var tuiExitSignals = []os.Signal{os.Interrupt, syscall.SIGTERM}

func resignalTUI(sig os.Signal) {
	signal.Reset(sig)
	os.Exit(1)
}
