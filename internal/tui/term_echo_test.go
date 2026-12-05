package tui

import (
	"os"
	"testing"
)

func TestDisableEchoNonTTYAndNil(t *testing.T) {
	restoreNil, ok := DisableEcho(nil)
	if ok {
		t.Fatal("DisableEcho(nil) ok = true, want false")
	}
	if restoreNil == nil {
		t.Fatal("DisableEcho(nil) returned nil restore func")
	}
	restoreNil()
	restoreNil()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = r.Close()
		_ = w.Close()
	}()

	restorePipe, ok := DisableEcho(r)
	if ok {
		t.Fatal("DisableEcho(pipe) ok = true, want false")
	}
	if restorePipe == nil {
		t.Fatal("DisableEcho(pipe) returned nil restore func")
	}
	restorePipe()
	restorePipe()
}
