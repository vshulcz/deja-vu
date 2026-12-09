//go:build windows

package tui

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"github.com/vshulcz/deja-vu/internal/proc"
)

var (
	kernel32                  = syscall.NewLazyDLL("kernel32.dll")
	procGetMode               = kernel32.NewProc("GetConsoleMode")
	procSetMode               = kernel32.NewProc("SetConsoleMode")
	procBufferInfo            = kernel32.NewProc("GetConsoleScreenBufferInfo")
	procWaitForInput          = kernel32.NewProc("WaitForSingleObject")
	procPeekInput             = kernel32.NewProc("PeekConsoleInputW")
	procReadInput             = kernel32.NewProc("ReadConsoleInputW")
	procGetFileType           = kernel32.NewProc("GetFileType")
	procGetFileInfoByHandleEx = kernel32.NewProc("GetFileInformationByHandleEx")
	procPeekNamedPipe         = kernel32.NewProc("PeekNamedPipe")
)

var (
	consoleModeFn    = consoleMode
	setConsoleModeFn = setConsoleMode
	isMinttyPTYFn    = isMinttyPTY
	sttyFn           = runStty
)

const (
	enableProcessedInput  = 0x1
	enableLineInput       = 0x2
	enableEchoInput       = 0x4
	enableQuickEdit       = 0x40
	enableExtendedFlags   = 0x80
	enableVTInput         = 0x200
	enableProcessedOutput = 0x1
	enableVTProcessing    = 0x4
	disableAutoReturn     = 0x8

	fileTypePipe = 3
	fileNameInfo = 2
)

func consoleMode(f *os.File) (uint32, bool) {
	if f == nil {
		return 0, false
	}
	var m uint32
	r, _, _ := procGetMode.Call(f.Fd(), uintptr(unsafe.Pointer(&m))) //nolint:gosec // the console API writes the mode through a pointer
	return m, r != 0
}

func setConsoleMode(f *os.File, m uint32) bool {
	if f == nil {
		return false
	}
	r, _, _ := procSetMode.Call(f.Fd(), uintptr(m))
	return r != 0
}

func isPipe(f *os.File) bool {
	if f == nil {
		return false
	}
	r, _, _ := procGetFileType.Call(f.Fd())
	return r == fileTypePipe
}

func pipeName(f *os.File) (string, bool) {
	if !isPipe(f) {
		return "", false
	}
	var info struct {
		length uint32
		name   [syscall.MAX_PATH]uint16
	}
	r, _, _ := procGetFileInfoByHandleEx.Call(
		f.Fd(),
		fileNameInfo,
		uintptr(unsafe.Pointer(&info)), //nolint:gosec // kernel32 fills FILE_NAME_INFO through pointer
		uintptr(unsafe.Sizeof(info)),
	)
	if r == 0 || info.length == 0 {
		return "", false
	}
	n := int(info.length / 2)
	if n > len(info.name) {
		n = len(info.name)
	}
	return syscall.UTF16ToString(info.name[:n]), true
}

func isMinttyPipeName(name string) bool {
	name = strings.ToLower(name)
	return (strings.Contains(name, "msys-") || strings.Contains(name, "cygwin-")) &&
		strings.Contains(name, "-pty")
}

func isMinttyPTY(f *os.File) bool {
	name, ok := pipeName(f)
	return ok && isMinttyPipeName(name)
}

// IsTerminal reports whether f is a Win32 console or an MSYS2/Cygwin/Git Bash PTY.
func IsTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	if _, ok := consoleModeFn(f); ok {
		return true
	}
	return isMinttyPTYFn(f)
}

func runStty(f *os.File, args ...string) (string, error) {
	sttyPath, err := proc.LookPath("stty")
	if err != nil {
		return "", err
	}
	cmd := proc.Command(sttyPath, args...) //nolint:gosec // sttyPath is resolved via LookPath for MSYS/Git Bash PTYs
	cmd.Stdin = f
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return strings.TrimSpace(out.String()), nil
}

// makeRaw turns line input and echo off and asks the console for VT
// sequences both ways, which is what Windows Terminal and conhost since 1809
// speak. Under Git Bash / MSYS2 / Cygwin (mintty), standard streams are
// named-pipe PTYs rather than Win32 console handles, so we fall back to stty.
func makeRaw(in, out *os.File) (func(), error) {
	oldIn, ok1 := consoleModeFn(in)
	oldOut, ok2 := consoleModeFn(out)
	if ok1 && ok2 {
		rawIn := oldIn&^(enableProcessedInput|enableLineInput|enableEchoInput|enableQuickEdit) | enableVTInput | enableExtendedFlags
		if !setConsoleModeFn(in, rawIn) {
			return nil, ErrNotTerminal
		}
		if !setConsoleModeFn(out, oldOut|enableProcessedOutput|enableVTProcessing|disableAutoReturn) {
			setConsoleModeFn(in, oldIn)
			return nil, ErrNotTerminal
		}
		var once sync.Once
		return func() {
			once.Do(func() {
				setConsoleModeFn(in, oldIn)
				setConsoleModeFn(out, oldOut)
			})
		}, nil
	}

	if isMinttyPTYFn(in) && isMinttyPTYFn(out) {
		saved, err := sttyFn(in, "-g")
		if err != nil || saved == "" {
			return nil, ErrNotTerminal
		}
		if _, err := sttyFn(in, "raw", "-echo"); err != nil {
			return nil, ErrNotTerminal
		}
		var once sync.Once
		return func() {
			once.Do(func() {
				_, _ = sttyFn(in, saved)
			})
		}, nil
	}

	return nil, ErrNotTerminal
}

func parseSttySize(s string) (int, int, bool) {
	fields := strings.Fields(s)
	if len(fields) != 2 {
		return 0, 0, false
	}
	rows, err1 := strconv.Atoi(fields[0])
	cols, err2 := strconv.Atoi(fields[1])
	if err1 != nil || err2 != nil || cols <= 0 || rows <= 0 {
		return 0, 0, false
	}
	return cols, rows, true
}

func size(f *os.File) (int, int, bool) {
	if f == nil {
		return 0, 0, false
	}
	var info struct {
		size              struct{ x, y int16 }
		cursor            struct{ x, y int16 }
		attributes        uint16
		left, top         int16
		right, bottom     int16
		maximumWindowSize struct{ x, y int16 }
	}
	r, _, _ := procBufferInfo.Call(f.Fd(), uintptr(unsafe.Pointer(&info))) //nolint:gosec // the console API fills the struct through a pointer
	if r != 0 {
		w := int(info.right) - int(info.left) + 1
		h := int(info.bottom) - int(info.top) + 1
		if w > 0 && h > 0 {
			return w, h, true
		}
	}
	if isMinttyPTYFn(f) {
		if out, err := sttyFn(f, "size"); err == nil {
			return parseSttySize(out)
		}
	}
	return 0, 0, false
}

// inputRecord is INPUT_RECORD with the KEY_EVENT_RECORD arm of its union.
type inputRecord struct {
	eventType uint16
	_         uint16
	keyDown   int32
	repeat    uint16
	vk        uint16
	scan      uint16
	char      uint16
	state     uint32
}

const keyEvent = 0x1

// firstKeyEvent returns the index of the first key-down record in recs that
// carries a non-zero UTF-16 character, ignoring key-up and pure modifier events.
func firstKeyEvent(recs []inputRecord) int {
	for i, rec := range recs {
		if rec.eventType == keyEvent && rec.keyDown != 0 && rec.char != 0 {
			return i
		}
	}
	return -1
}

// decodeUTF16Key decodes one key event (or a UTF-16 surrogate pair across two
// consecutive key-down events) from recs[0] into buf as UTF-8, returning the
// number of records consumed and bytes written.
func decodeUTF16Key(recs []inputRecord, buf []byte) (consumed, n int) {
	if len(recs) == 0 || len(buf) == 0 {
		return 0, 0
	}
	r1 := rune(recs[0].char)
	if utf16.IsSurrogate(r1) {
		if len(recs) > 1 && recs[1].eventType == keyEvent && recs[1].keyDown != 0 && utf16.IsSurrogate(rune(recs[1].char)) {
			r := utf16.DecodeRune(r1, rune(recs[1].char))
			if r != utf8.RuneError && len(buf) >= utf8.RuneLen(r) {
				return 2, utf8.EncodeRune(buf, r)
			}
		}
		if len(buf) >= utf8.RuneLen(utf8.RuneError) {
			return 1, utf8.EncodeRune(buf, utf8.RuneError)
		}
		return 1, 0
	}
	if len(buf) < utf8.RuneLen(r1) {
		return 0, 0
	}
	return 1, utf8.EncodeRune(buf, r1)
}

func readPipeTimeout(f *os.File, buf []byte, d time.Duration) (int, error) {
	deadline := time.Now().Add(d)
	for {
		var avail uint32
		r, _, err := procPeekNamedPipe.Call(
			f.Fd(),
			0,
			0,
			0,
			uintptr(unsafe.Pointer(&avail)), //nolint:gosec // kernel32 writes available byte count
			0,
		)
		if r == 0 {
			if errors.Is(err, syscall.ERROR_BROKEN_PIPE) {
				return 0, io.EOF
			}
			return f.Read(buf)
		}
		if avail > 0 {
			return f.Read(buf)
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			return 0, errTimeout
		}
		time.Sleep(min(rem, 10*time.Millisecond))
	}
}

// readTimeout waits on the console handle (or polls a named-pipe PTY) before
// reading, so the reader can see a stop instead of blocking until the next key.
//
// The handle is signalled by key-ups, focus and mouse records too, and a
// read on those blocks until a character is typed: Close then hung until the
// next key, and that key was lost. Records without a character are taken
// off the queue here, and the read happens only when one is waiting.
func readTimeout(f *os.File, buf []byte, d time.Duration) (int, error) {
	if isPipe(f) {
		return readPipeTimeout(f, buf, d)
	}
	const waitObject0 = 0
	r, _, _ := procWaitForInput.Call(f.Fd(), uintptr(d.Milliseconds())) //nolint:gosec // callers pass a short positive timeout
	if r != waitObject0 {
		return 0, errTimeout
	}
	var recs [64]inputRecord
	var n uint32
	if ok, _, _ := procPeekInput.Call(f.Fd(), uintptr(unsafe.Pointer(&recs[0])), uintptr(len(recs)), uintptr(unsafe.Pointer(&n))); ok == 0 { //nolint:gosec // the console API fills the records through a pointer
		return f.Read(buf)
	}
	first := firstKeyEvent(recs[:int(n)])
	drop := func(k int) {
		if k > 0 {
			var got uint32
			_, _, _ = procReadInput.Call(f.Fd(), uintptr(unsafe.Pointer(&recs[0])), uintptr(k), uintptr(unsafe.Pointer(&got))) //nolint:gosec // the console API fills the records through a pointer
		}
	}
	if first < 0 {
		drop(int(n))
		return 0, errTimeout
	}
	drop(first)
	// The runtime's console read takes ctrl-z for end of input and returns
	// nothing, so the key is read here.
	if recs[first].char == 0x1a { //nolint:gosec // first is an index the loop above found in recs
		consumed, wrote := decodeUTF16Key(recs[first:int(n)], buf)
		drop(consumed)
		return wrote, nil
	}
	return f.Read(buf)
}

// The console has no resize signal a program can wait on through the VT
// input, so the size is polled.
func (t *Term) watchSize() {
	defer t.wg.Done()
	w, h := t.Size()
	interval := 200 * time.Millisecond
	if _, ok := consoleModeFn(t.out); !ok && isMinttyPTYFn(t.out) {
		interval = time.Second
	}
	tick := time.NewTicker(interval)
	defer tick.Stop()
	for {
		select {
		case <-t.stop:
			return
		case <-tick.C:
			if nw, nh := t.Size(); nw != w || nh != h {
				w, h = nw, nh
				t.send(Event{Kind: EvResize, W: w, H: h})
			}
		}
	}
}

// DisableEcho turns off console input echo on f and returns an idempotent
// restore callback; non-console files return a no-op callback and false.
func DisableEcho(f *os.File) (func(), bool) {
	if f == nil {
		return func() {}, false
	}
	if old, ok := consoleModeFn(f); ok {
		if !setConsoleModeFn(f, old&^enableEchoInput) {
			return func() {}, false
		}
		var once sync.Once
		return func() {
			once.Do(func() {
				_ = setConsoleModeFn(f, old)
			})
		}, true
	}
	if isMinttyPTYFn(f) {
		saved, err := sttyFn(f, "-g")
		if err != nil || saved == "" {
			return func() {}, false
		}
		if _, err := sttyFn(f, "-echo"); err != nil {
			return func() {}, false
		}
		var once sync.Once
		return func() {
			once.Do(func() {
				_, _ = sttyFn(f, saved)
			})
		}, true
	}
	return func() {}, false
}
