package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// fakeClipEnv is a clipEnv with the given OS and variables, where every tool
// in onPath is found and nothing else is, and runs are recorded, failing for
// the tools in failing.
type fakeClipEnv struct {
	clipEnv
	ran [][]string
	in  [][]byte
}

func newFakeClipEnv(goos string, vars map[string]string, onPath []string, failing ...string) *fakeClipEnv {
	f := &fakeClipEnv{}
	f.clipEnv = clipEnv{
		goos:   goos,
		getenv: func(k string) string { return vars[k] },
		lookPath: func(name string) (string, error) {
			if slices.Contains(onPath, name) {
				return "/bin/" + name, nil
			}
			return "", errors.New("not found")
		},
		run: func(argv []string, stdin []byte) error {
			f.ran = append(f.ran, argv)
			f.in = append(f.in, stdin)
			if slices.Contains(failing, argv[0]) {
				return errors.New("exit status 1")
			}
			return nil
		},
	}
	return f
}

func toolNames(ts []clipTool) []string {
	if len(ts) == 0 {
		return nil
	}
	out := make([]string, 0, len(ts))
	for _, t := range ts {
		out = append(out, t.argv[0])
	}
	return out
}

func TestTUIClipTools(t *testing.T) {
	all := []string{"pbcopy", "clip.exe", "wl-copy", "xclip", "xsel", "tmux"}
	cases := []struct {
		name   string
		goos   string
		vars   map[string]string
		onPath []string
		want   []string
	}{
		{"macOS", "darwin", nil, all, []string{"pbcopy"}},
		{"macOS in tmux keeps pbcopy first", "darwin", map[string]string{"TMUX": "/tmp/t,1,0"}, all, []string{"pbcopy", "tmux"}},
		{"Windows", "windows", nil, all, []string{"clip.exe"}},
		{"X11", "linux", map[string]string{"DISPLAY": ":0"}, all, []string{"xclip", "xsel"}},
		{"X11 with only xsel", "linux", map[string]string{"DISPLAY": ":0"}, []string{"xsel"}, []string{"xsel"}},
		{"Wayland with XWayland", "linux", map[string]string{"WAYLAND_DISPLAY": "wayland-0", "DISPLAY": ":0"}, all, []string{"wl-copy", "xclip", "xsel"}},
		{"Wayland without wl-copy, no X", "linux", map[string]string{"WAYLAND_DISPLAY": "wayland-0"}, all[3:], nil},
		{"Linux VT: no display, no X tools", "linux", nil, all, nil},
		{"FreeBSD with X", "freebsd", map[string]string{"DISPLAY": ":0"}, all, []string{"xclip", "xsel"}},
		{"WSL2 without WSLg", "linux", map[string]string{"WSL_DISTRO_NAME": "Ubuntu"}, all, []string{"clip.exe"}},
		{"WSL2 by interop socket", "linux", map[string]string{"WSL_INTEROP": "/run/WSL/1_interop"}, all, []string{"clip.exe"}},
		{"WSLg tries Linux tools first", "linux", map[string]string{"WSL_DISTRO_NAME": "Ubuntu", "WAYLAND_DISPLAY": "wayland-0", "DISPLAY": ":0"}, all, []string{"wl-copy", "xclip", "xsel", "clip.exe"}},
		{"WSL variables mean nothing off Linux", "freebsd", map[string]string{"WSL_DISTRO_NAME": "Ubuntu"}, all, nil},
		{"over ssh: no local tool", "linux", map[string]string{"SSH_TTY": "/dev/pts/1", "DISPLAY": "localhost:10.0"}, all, nil},
		{"over ssh by connection", "darwin", map[string]string{"SSH_CONNECTION": "10.0.0.1 22 10.0.0.2 22"}, all, nil},
		{"tmux over ssh reaches the reader", "linux", map[string]string{"SSH_TTY": "/dev/pts/1", "TMUX": "/tmp/t,1,0"}, all, []string{"tmux"}},
		{"tmux not on PATH", "linux", map[string]string{"TMUX": "/tmp/t,1,0"}, nil, nil},
		{"unknown OS", "plan9", map[string]string{"DISPLAY": ":0"}, all, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := toolNames(newFakeClipEnv(tc.goos, tc.vars, tc.onPath).tools())
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("tools = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTUIClipOSC52(t *testing.T) {
	long := strings.Repeat("x", 120) // 160 base64 bytes: three screen strings
	b64 := "eHh4" + strings.Repeat("eHh4", 39)
	cases := []struct {
		name string
		vars map[string]string
		text string
		want string
	}{
		{"bare", nil, "hi", "\x1b]52;c;aGk=\x07"},
		{"tmux doubles the inner ESC", map[string]string{"TMUX": "/tmp/t,1,0"}, "hi", "\x1bPtmux;\x1b\x1b]52;c;aGk=\x07\x1b\\"},
		{"screen, short", map[string]string{"STY": "1.pts-0.host"}, "hi", "\x1bP\x1b]52;c;aGk=\x07\x1b\\"},
		{"screen splits long payloads", map[string]string{"STY": "1.pts-0.host"}, long,
			"\x1bP\x1b]52;c;" + b64[:76] + "\x1b\\\x1bP" + b64[76:152] + "\x1b\\\x1bP" + b64[152:] + "\x07\x1b\\"},
		{"screen, exactly one chunk", map[string]string{"STY": "1.pts-0.host"}, strings.Repeat("x", 57),
			"\x1bP\x1b]52;c;" + b64[:76] + "\x07\x1b\\"},
		{"tmux wins when nested in screen", map[string]string{"TMUX": "/tmp/t,1,0", "STY": "1.pts-0.host"}, "hi", "\x1bPtmux;\x1b\x1b]52;c;aGk=\x07\x1b\\"},
		{"unicode", nil, "路径", "\x1b]52;c;6Lev5b6E\x07"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := newFakeClipEnv("linux", tc.vars, nil).osc52(tc.text); got != tc.want {
				t.Errorf("osc52 = %q\n          want %q", got, tc.want)
			}
		})
	}
}

func TestTUIClipCopy(t *testing.T) {
	tmux := map[string]string{"TMUX": "/tmp/t,1,0"}
	cases := []struct {
		name    string
		goos    string
		vars    map[string]string
		onPath  []string
		failing []string
		ran     []string
		osc     string
	}{
		{"first tool works", "darwin", nil, []string{"pbcopy"}, nil, []string{"pbcopy"}, ""},
		{"a failing tool falls through to the next", "linux", map[string]string{"DISPLAY": ":1", "WSL_DISTRO_NAME": "Ubuntu"},
			[]string{"xclip", "xsel", "clip.exe"}, []string{"xclip", "xsel"}, []string{"xclip", "xsel", "clip.exe"}, ""},
		{"every tool failing ends in OSC 52", "linux", map[string]string{"DISPLAY": ":1"},
			[]string{"xclip"}, []string{"xclip"}, []string{"xclip"}, "\x1b]52;c;aGk=\x07"},
		{"no tool: OSC 52 at once", "linux", nil, nil, nil, nil, "\x1b]52;c;aGk=\x07"},
		{"old tmux without -w passes through", "linux", tmux, []string{"tmux"}, []string{"tmux"}, []string{"tmux"}, "\x1bPtmux;\x1b\x1b]52;c;aGk=\x07\x1b\\"},
		{"tmux load-buffer", "linux", tmux, []string{"tmux"}, nil, []string{"tmux"}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeClipEnv(tc.goos, tc.vars, tc.onPath, tc.failing...)
			var sent string
			f.copy(func(s string) { sent = s }, "hi")
			var ran []string
			for _, argv := range f.ran {
				ran = append(ran, argv[0])
			}
			if !reflect.DeepEqual(ran, tc.ran) {
				t.Errorf("ran %v, want %v", ran, tc.ran)
			}
			if sent != tc.osc {
				t.Errorf("OSC = %q, want %q", sent, tc.osc)
			}
		})
	}
}

// clip.exe reads the console code page unless it is given UTF-16LE behind a
// byte order mark; every other tool takes the text as it is.
func TestTUIClipInput(t *testing.T) {
	f := newFakeClipEnv("windows", nil, []string{"clip.exe"})
	f.copy(func(string) { t.Error("clip.exe worked, no OSC 52") }, "a路😀")
	want := []byte{0xff, 0xfe, 'a', 0, 0xef, 0x8d, 0x3d, 0xd8, 0x00, 0xde}
	if len(f.in) != 1 || !bytes.Equal(f.in[0], want) {
		t.Errorf("clip.exe stdin = % x, want % x", f.in, want)
	}
	if got := clipXclip.input("a路"); string(got) != "a路" {
		t.Errorf("xclip stdin = %q", got)
	}
	if !reflect.DeepEqual(clipTmux.argv, []string{"tmux", "load-buffer", "-w", "-"}) {
		t.Errorf("tmux argv = %v", clipTmux.argv)
	}
}

// The real environment end to end: a copy tool found on PATH is run with the
// text on its stdin, and over ssh with nothing on PATH the copy is OSC 52.
func TestTUIClipReal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in copy tool is a shell script")
	}
	for _, k := range []string{"SSH_TTY", "SSH_CONNECTION", "STY", "DISPLAY", "WAYLAND_DISPLAY", "WSL_DISTRO_NAME", "WSL_INTEROP"} {
		t.Setenv(k, "")
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "copied")
	script := "#!/bin/sh\nexec /bin/cat > '" + out + "'\n"
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("TMUX", "/tmp/t,1,0")
	if err := tuiCopy(func(s string) { t.Errorf("tool failed, fell back to OSC 52 %q", s) }, "hi"); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(out); err != nil || string(b) != "hi" {
		t.Errorf("tool got %q, %v", b, err)
	}

	t.Setenv("TMUX", "")
	t.Setenv("SSH_TTY", "/dev/pts/1")
	t.Setenv("PATH", t.TempDir())
	var sent string
	if err := tuiCopy(func(s string) { sent = s }, "hi"); err != nil {
		t.Fatal(err)
	}
	if sent != "\x1b]52;c;aGk=\x07" {
		t.Errorf("OSC 52 = %q", sent)
	}
}
