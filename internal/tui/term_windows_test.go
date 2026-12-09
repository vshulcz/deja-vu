//go:build windows

package tui

import (
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestDisableEchoWindowsNilAndNonConsole(t *testing.T) {
	restoreNil, ok := DisableEcho(nil)
	if ok {
		t.Fatal("DisableEcho(nil) ok = true, want false")
	}
	if restoreNil == nil {
		t.Fatal("DisableEcho(nil) returned nil restore func")
	}
	restoreNil()
	restoreNil()

	f, err := os.CreateTemp(t.TempDir(), "nonconsole")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	restoreFile, ok := DisableEcho(f)
	if ok {
		t.Fatal("DisableEcho(file) ok = true, want false")
	}
	restoreFile()
	restoreFile()

	r, _ := newTestPipe(t)

	restorePipe, ok := DisableEcho(r)
	if ok {
		t.Fatal("DisableEcho(pipe) ok = true, want false")
	}
	restorePipe()
	restorePipe()
}

func TestDisableEchoWindowsConsoleAndRestoreOnce(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "console")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	origGet := consoleModeFn
	origSet := setConsoleModeFn
	t.Cleanup(func() {
		consoleModeFn = origGet
		setConsoleModeFn = origSet
	})

	const initialMode = uint32(enableProcessedInput | enableLineInput | enableEchoInput)
	var sets []uint32
	consoleModeFn = func(got *os.File) (uint32, bool) {
		if got != f {
			t.Errorf("consoleMode file = %v, want %v", got, f)
		}
		return initialMode, true
	}
	setConsoleModeFn = func(got *os.File, m uint32) bool {
		if got != f {
			t.Errorf("setConsoleMode file = %v, want %v", got, f)
		}
		sets = append(sets, m)
		return true
	}

	restore, ok := DisableEcho(f)
	if !ok {
		t.Fatal("DisableEcho ok = false, want true")
	}
	if len(sets) != 1 || sets[0] != initialMode&^enableEchoInput {
		t.Fatalf("sets after DisableEcho = %#v, want [%#x]", sets, initialMode&^enableEchoInput)
	}

	restore()
	restore()

	if len(sets) != 2 || sets[1] != initialMode {
		t.Fatalf("sets after double restore = %#v, want [..., %#x]", sets, initialMode)
	}
}

func TestDisableEchoWindowsConsoleSetFailure(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "console-fail")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	origGet := consoleModeFn
	origSet := setConsoleModeFn
	t.Cleanup(func() {
		consoleModeFn = origGet
		setConsoleModeFn = origSet
	})

	var setCalls int
	consoleModeFn = func(*os.File) (uint32, bool) { return enableEchoInput, true }
	setConsoleModeFn = func(*os.File, uint32) bool {
		setCalls++
		return false
	}

	restore, ok := DisableEcho(f)
	if ok {
		t.Fatal("DisableEcho ok = true, want false on setConsoleMode failure")
	}
	restore()
	restore()
	if setCalls != 1 {
		t.Errorf("setCalls = %d, want 1", setCalls)
	}
}

func TestDisableEchoWindowsMinttyPTY(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "mintty")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	origGet := consoleModeFn
	origMintty := isMinttyPTYFn
	origStty := sttyFn
	t.Cleanup(func() {
		consoleModeFn = origGet
		isMinttyPTYFn = origMintty
		sttyFn = origStty
	})

	consoleModeFn = func(*os.File) (uint32, bool) { return 0, false }
	isMinttyPTYFn = func(got *os.File) bool { return got == f }

	var calls []string
	sttyFn = func(got *os.File, args ...string) (string, error) {
		if got != f {
			t.Errorf("stty file = %v, want %v", got, f)
		}
		calls = append(calls, strings.Join(args, " "))
		if len(args) == 1 && args[0] == "-g" {
			return "4500:5:bf:8a3b", nil
		}
		return "", nil
	}

	restore, ok := DisableEcho(f)
	if !ok {
		t.Fatal("DisableEcho on mintty PTY ok = false, want true")
	}
	restore()
	restore()

	want := []string{"-g", "-echo", "4500:5:bf:8a3b"}
	if len(calls) != len(want) {
		t.Fatalf("stty calls = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Errorf("call[%d] = %q, want %q", i, calls[i], want[i])
		}
	}
}

func TestFirstKeyEventFiltering(t *testing.T) {
	tests := []struct {
		name string
		recs []inputRecord
		want int
	}{
		{
			name: "ignores non-key, key-up, and pure modifier events",
			recs: []inputRecord{
				{eventType: 0x2, keyDown: 1, char: 'x'}, // mouse event
				{eventType: keyEvent, keyDown: 0, char: 'a'}, // key-up
				{eventType: keyEvent, keyDown: 1, vk: 0x10, char: 0}, // Shift modifier
				{eventType: keyEvent, keyDown: 1, vk: 0x11, char: 0}, // Ctrl modifier
				{eventType: keyEvent, keyDown: 1, vk: 'B', char: 'b'},
			},
			want: 4,
		},
		{
			name: "handles Ctrl+Z",
			recs: []inputRecord{
				{eventType: keyEvent, keyDown: 1, vk: 0x11, char: 0}, // Ctrl press
				{eventType: keyEvent, keyDown: 1, vk: 'Z', char: 0x1a},
			},
			want: 1,
		},
		{
			name: "returns -1 when no key-down character is present",
			recs: []inputRecord{
				{eventType: keyEvent, keyDown: 0, char: 'a'},
				{eventType: keyEvent, keyDown: 1, char: 0},
			},
			want: -1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := firstKeyEvent(tc.recs); got != tc.want {
				t.Errorf("firstKeyEvent = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestDecodeUTF16Key(t *testing.T) {
	tests := []struct {
		name         string
		recs         []inputRecord
		wantConsumed int
		wantStr      string
	}{
		{
			name:         "Ctrl+Z",
			recs:         []inputRecord{{eventType: keyEvent, keyDown: 1, char: 0x1a}},
			wantConsumed: 1,
			wantStr:      "\x1a",
		},
		{
			name:         "BMP multi-byte rune",
			recs:         []inputRecord{{eventType: keyEvent, keyDown: 1, char: '中'}},
			wantConsumed: 1,
			wantStr:      "中",
		},
		{
			name: "UTF-16 surrogate pair",
			recs: []inputRecord{
				{eventType: keyEvent, keyDown: 1, char: 0xD83D},
				{eventType: keyEvent, keyDown: 1, char: 0xDE80},
			},
			wantConsumed: 2,
			wantStr:      "🚀",
		},
		{
			name: "lone high surrogate",
			recs: []inputRecord{
				{eventType: keyEvent, keyDown: 1, char: 0xD83D},
				{eventType: keyEvent, keyDown: 0, char: 0xDE80},
			},
			wantConsumed: 1,
			wantStr:      "\ufffd",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf [16]byte
			consumed, n := decodeUTF16Key(tc.recs, buf[:])
			if consumed != tc.wantConsumed {
				t.Errorf("consumed = %d, want %d", consumed, tc.wantConsumed)
			}
			if got := string(buf[:n]); got != tc.wantStr {
				t.Errorf("decoded = %q, want %q", got, tc.wantStr)
			}
		})
	}
}

func newTestPipe(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = r.Close()
		_ = w.Close()
	})
	return r, w
}

func TestPipeFallbackDetectionAndMakeRaw(t *testing.T) {
	pipeCases := []struct {
		name string
		want bool
	}{
		{`\msys-dd50a72ab4668b33-pty0-from-master`, true},
		{`\msys-dd50a72ab4668b33-pty0-to-master`, true},
		{`\CYGWIN-e022582115c10879-PTY1-from-master`, true},
		{`\my-regular-pipe`, false},
		{`\msys-dd50a72ab4668b33-pipe-not-tty`, false},
		{"", false},
	}
	for _, tc := range pipeCases {
		if got := isMinttyPipeName(tc.name); got != tc.want {
			t.Errorf("isMinttyPipeName(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}

	r, w := newTestPipe(t)

	if !isPipe(r) {
		t.Error("isPipe(os.Pipe()) = false, want true")
	}
	if isMinttyPTY(r) {
		t.Error("isMinttyPTY(os.Pipe()) = true, want false")
	}
	if _, err := makeRaw(r, w); !errors.Is(err, ErrNotTerminal) {
		t.Errorf("makeRaw(os.Pipe()) = %v, want ErrNotTerminal", err)
	}

	origGet := consoleModeFn
	origMintty := isMinttyPTYFn
	origStty := sttyFn
	t.Cleanup(func() {
		consoleModeFn = origGet
		isMinttyPTYFn = origMintty
		sttyFn = origStty
	})

	consoleModeFn = func(*os.File) (uint32, bool) { return 0, false }

	// Piped stdout (in=mintty PTY, out=regular pipe) must still return ErrNotTerminal.
	isMinttyPTYFn = func(f *os.File) bool { return f == r }
	if _, err := makeRaw(r, w); !errors.Is(err, ErrNotTerminal) {
		t.Errorf("makeRaw(mintty, regular pipe) = %v, want ErrNotTerminal", err)
	}

	// Both in and out are mintty PTYs: stty raw fallback + guaranteed idempotent restore.
	isMinttyPTYFn = func(f *os.File) bool { return f == r || f == w }
	var calls []string
	sttyFn = func(f *os.File, args ...string) (string, error) {
		if f != r {
			t.Errorf("stty file = %v, want %v", f, r)
		}
		calls = append(calls, strings.Join(args, " "))
		if len(args) == 1 && args[0] == "-g" {
			return "saved-termios", nil
		}
		return "", nil
	}

	restore, err := makeRaw(r, w)
	if err != nil {
		t.Fatalf("makeRaw(mintty, mintty) error = %v", err)
	}
	restore()
	restore()

	want := []string{"-g", "raw -echo", "saved-termios"}
	if len(calls) != len(want) {
		t.Fatalf("stty calls = %v, want %v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Errorf("call[%d] = %q, want %q", i, calls[i], want[i])
		}
	}
}

func TestReadPipeTimeoutAndSttySize(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()

	var buf [64]byte
	if n, err := readTimeout(r, buf[:], 30*time.Millisecond); !errors.Is(err, errTimeout) || n != 0 {
		t.Fatalf("empty pipe readTimeout = (%d, %v), want (0, errTimeout)", n, err)
	}

	if _, err := w.WriteString("\x1b[A"); err != nil {
		t.Fatal(err)
	}
	n, err := readTimeout(r, buf[:], 100*time.Millisecond)
	if err != nil || string(buf[:n]) != "\x1b[A" {
		t.Fatalf("pipe readTimeout = (%q, %v), want (\"\\x1b[A\", nil)", string(buf[:n]), err)
	}

	_ = w.Close()
	if n, err := readTimeout(r, buf[:], 30*time.Millisecond); !errors.Is(err, io.EOF) || n != 0 {
		t.Fatalf("closed pipe readTimeout = (%d, %v), want (0, io.EOF)", n, err)
	}

	if cols, rows, ok := parseSttySize(" 30 120 \n"); !ok || cols != 120 || rows != 30 {
		t.Errorf("parseSttySize(\"30 120\") = (%d, %d, %v), want (120, 30, true)", cols, rows, ok)
	}
	if _, _, ok := parseSttySize("0 80"); ok {
		t.Error("parseSttySize(\"0 80\") ok = true, want false")
	}
	if _, _, ok := parseSttySize("bad"); ok {
		t.Error("parseSttySize(\"bad\") ok = true, want false")
	}
}
