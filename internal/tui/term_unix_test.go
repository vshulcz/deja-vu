//go:build darwin || dragonfly || freebsd || netbsd || openbsd || linux

package tui

import (
	"errors"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func next(t *testing.T, term *Term) Event {
	t.Helper()
	select {
	case ev := <-term.Events():
		return ev
	case <-time.After(3 * time.Second):
		t.Fatal("no event")
	}
	return Event{}
}

// The reader turns what arrives into events, a bare ESC into the key, a
// SIGWINCH into a resize, and stops when the terminal is closed.
func TestReadLoopAndClose(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	restored := false
	term := &Term{in: r, out: out, events: make(chan Event, 8), stop: make(chan struct{}), restore: func() { restored = true }}
	term.wg.Add(2)
	go term.readLoop()
	go term.watchSize()

	_, _ = w.WriteString("x\x1b[A")
	if ev := next(t, term); ev.Rune != 'x' {
		t.Errorf("first = %+v", ev)
	}
	if ev := next(t, term); ev.Key != KeyUp {
		t.Errorf("second = %+v", ev)
	}
	_, _ = w.WriteString("\x1b")
	if ev := next(t, term); ev.Key != KeyEsc {
		t.Errorf("a lone ESC = %+v", ev)
	}
	_, _ = w.WriteString("\x1b[")
	time.Sleep(50 * time.Millisecond)
	_, _ = w.WriteString("B")
	if ev := next(t, term); ev.Key != KeyDown {
		t.Errorf("a sequence split over two reads = %+v", ev)
	}
	_ = syscall.Kill(os.Getpid(), syscall.SIGWINCH)
	if ev := next(t, term); ev.Kind != EvResize || ev.W != 80 || ev.H != 24 {
		t.Errorf("resize = %+v", ev)
	}
	_ = w.Close()
	term.Close()
	term.Close()
	if !restored {
		t.Error("Close must restore the terminal")
	}
	b, _ := os.ReadFile(out.Name())
	if !strings.Contains(string(b), leaveSeq) {
		t.Error("Close leaves the alternate screen")
	}
	if w, h := term.Size(); w != 80 || h != 24 {
		t.Errorf("a file reports the 80x24 default, got %dx%d", w, h)
	}
}

// A paste that arrives in two pieces with a pause between them, as it does
// over ssh, is still one paste: its tail must not run as keystrokes.
func TestReadLoopWaitsForASlowPaste(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	term := &Term{in: r, out: out, events: make(chan Event, 8), stop: make(chan struct{}), restore: func() {}}
	term.wg.Add(1)
	go term.readLoop()
	_, _ = w.WriteString("\x1b[200~line one\r")
	time.Sleep(450 * time.Millisecond)
	_, _ = w.WriteString("rm -rf x\r\x1b[201~")
	if ev := next(t, term); ev.Kind != EvPaste || ev.Text != "line one\rrm -rf x\r" {
		t.Errorf("slow paste = %+v", ev)
	}
	_ = w.Close()
	close(term.stop)
	term.wg.Wait()
}

func TestOpenRefusesAFile(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "in")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := makeRaw(f, f); !errors.Is(err, ErrNotTerminal) {
		t.Errorf("makeRaw on a file = %v", err)
	}
	old := os.Stdout
	os.Stdout = f
	defer func() { os.Stdout = old }()
	if _, err := Open(); !errors.Is(err, ErrNotTerminal) {
		t.Errorf("Open with a file for stdout = %v", err)
	}
}

func TestDisableEchoDisablesAndRestoresOnce(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "tty")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	orig := ioctlFn
	t.Cleanup(func() { ioctlFn = orig })

	initial := syscall.Termios{Lflag: syscall.ECHO | syscall.ICANON | syscall.ISIG}
	var getCalls int
	var sets []syscall.Termios

	ioctlFn = func(gotFile *os.File, req uintptr, arg unsafe.Pointer) syscall.Errno {
		if gotFile != f {
			t.Errorf("ioctl file = %v, want %v", gotFile, f)
		}
		switch req {
		case ioctlGetTermios:
			getCalls++
			*(*syscall.Termios)(arg) = initial
			return 0
		case ioctlSetTermios:
			sets = append(sets, *(*syscall.Termios)(arg))
			return 0
		default:
			t.Fatalf("unexpected ioctl req %#x", req)
			return 0
		}
	}

	restore, ok := DisableEcho(f)
	if !ok {
		t.Fatal("DisableEcho ok = false, want true")
	}
	if restore == nil {
		t.Fatal("DisableEcho returned nil restore func")
	}
	if getCalls != 1 {
		t.Errorf("getCalls = %d, want 1", getCalls)
	}
	if len(sets) != 1 {
		t.Fatalf("len(sets) after DisableEcho = %d, want 1", len(sets))
	}
	if sets[0].Lflag&syscall.ECHO != 0 {
		t.Errorf("ECHO bit still set in Lflag = %#x", sets[0].Lflag)
	}
	if want := initial.Lflag &^ syscall.ECHO; sets[0].Lflag != want {
		t.Errorf("Lflag = %#x, want %#x", sets[0].Lflag, want)
	}

	restore()
	restore()

	if len(sets) != 2 {
		t.Fatalf("len(sets) after double restore = %d, want 2", len(sets))
	}
	if sets[1] != initial {
		t.Errorf("restored Termios = %+v, want %+v", sets[1], initial)
	}
}

func TestDisableEchoSetFailure(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "tty")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	orig := ioctlFn
	t.Cleanup(func() { ioctlFn = orig })

	var setCalls int
	ioctlFn = func(gotFile *os.File, req uintptr, arg unsafe.Pointer) syscall.Errno {
		if gotFile != f {
			t.Errorf("ioctl file = %v, want %v", gotFile, f)
		}
		switch req {
		case ioctlGetTermios:
			*(*syscall.Termios)(arg) = syscall.Termios{Lflag: syscall.ECHO}
			return 0
		case ioctlSetTermios:
			setCalls++
			return syscall.EIO
		default:
			t.Fatalf("unexpected ioctl req %#x", req)
			return 0
		}
	}

	restore, ok := DisableEcho(f)
	if ok {
		t.Fatal("DisableEcho ok = true, want false on ioctlSetTermios failure")
	}
	if restore == nil {
		t.Fatal("DisableEcho returned nil restore func")
	}
	if setCalls != 1 {
		t.Errorf("setCalls after DisableEcho = %d, want 1", setCalls)
	}

	restore()
	restore()

	if setCalls != 1 {
		t.Errorf("setCalls after no-op restore = %d, want 1", setCalls)
	}
}

func TestIsTerminalUnix(t *testing.T) {
	if IsTerminal(nil) {
		t.Error("IsTerminal(nil) = true, want false")
	}

	reg, err := os.CreateTemp(t.TempDir(), "regular")
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()
	if IsTerminal(reg) {
		t.Error("IsTerminal(regular file) = true, want false")
	}

	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()

	orig := ioctlFn
	t.Cleanup(func() { ioctlFn = orig })

	var errno syscall.Errno
	ioctlFn = func(got *os.File, req uintptr, _ unsafe.Pointer) syscall.Errno {
		if got != devNull {
			t.Errorf("ioctl file = %v, want %v", got, devNull)
		}
		if req != ioctlGetTermios {
			t.Errorf("ioctl req = %#x, want %#x", req, ioctlGetTermios)
		}
		return errno
	}

	if !IsTerminal(devNull) {
		t.Error("IsTerminal(/dev/null with errno 0) = false, want true")
	}
	errno = syscall.ENOTTY
	if IsTerminal(devNull) {
		t.Error("IsTerminal(/dev/null with ENOTTY) = true, want false")
	}
}
