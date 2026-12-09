//go:build darwin || dragonfly || freebsd || netbsd || openbsd || linux

package tui

import (
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

func ioctl(f *os.File, req uintptr, arg unsafe.Pointer) syscall.Errno {
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), req, uintptr(arg))
	return e
}

var ioctlFn = ioctl

// makeRaw is cfmakeraw, plus VMIN=0 VTIME=1: a read returns after a tenth of
// a second with nothing, which is what lets the reader stop (see readLoop).
func makeRaw(in, out *os.File) (func(), error) {
	if _, _, ok := size(out); !ok {
		return nil, ErrNotTerminal
	}
	var old syscall.Termios
	if e := ioctl(in, ioctlGetTermios, unsafe.Pointer(&old)); e != 0 { //nolint:gosec // ioctl takes the struct's address
		return nil, ErrNotTerminal
	}
	raw := old
	raw.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP | syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON
	raw.Oflag &^= syscall.OPOST
	raw.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	raw.Cflag &^= syscall.CSIZE | syscall.PARENB
	raw.Cflag |= syscall.CS8
	raw.Cc[syscall.VMIN] = 0
	raw.Cc[syscall.VTIME] = 1
	if e := ioctl(in, ioctlSetTermios, unsafe.Pointer(&raw)); e != 0 { //nolint:gosec // ioctl takes the struct's address
		return nil, ErrNotTerminal
	}
	return func() { _ = ioctl(in, ioctlSetTermios, unsafe.Pointer(&old)) }, nil //nolint:gosec // ioctl takes the struct's address
}

func size(f *os.File) (int, int, bool) {
	var ws struct{ rows, cols, xpixel, ypixel uint16 }
	if e := ioctl(f, syscall.TIOCGWINSZ, unsafe.Pointer(&ws)); e != 0 || ws.cols == 0 { //nolint:gosec // ioctl takes the struct's address
		return 0, 0, false
	}
	return int(ws.cols), int(ws.rows), true
}

func readTimeout(f *os.File, buf []byte, _ time.Duration) (int, error) {
	n, err := f.Read(buf)
	if n == 0 && err == io.EOF {
		return 0, errTimeout
	}
	return n, err
}

func (t *Term) watchSize() {
	defer t.wg.Done()
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGWINCH)
	defer signal.Stop(ch)
	for {
		select {
		case <-t.stop:
			return
		case <-ch:
			w, h := t.Size()
			t.send(Event{Kind: EvResize, W: w, H: h})
		}
	}
}

// IsTerminal reports whether f is a terminal character device.
func IsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	fi, err := f.Stat()
	if err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	var old syscall.Termios
	return ioctlFn(f, ioctlGetTermios, unsafe.Pointer(&old)) == 0 //nolint:gosec // ioctl takes the struct's address
}

// DisableEcho turns off terminal input echo on f and returns an idempotent
// restore callback; non-TTY files return a no-op callback and false.
func DisableEcho(f *os.File) (func(), bool) {
	if f == nil {
		return func() {}, false
	}
	var old syscall.Termios
	if e := ioctlFn(f, ioctlGetTermios, unsafe.Pointer(&old)); e != 0 { //nolint:gosec // ioctl takes the struct's address
		return func() {}, false
	}
	noEcho := old
	noEcho.Lflag &^= syscall.ECHO
	if e := ioctlFn(f, ioctlSetTermios, unsafe.Pointer(&noEcho)); e != 0 { //nolint:gosec // ioctl takes the struct's address
		return func() {}, false
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = ioctlFn(f, ioctlSetTermios, unsafe.Pointer(&old)) //nolint:gosec // ioctl takes the struct's address
		})
	}, true
}
