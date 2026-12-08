package main

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"unicode/utf16"

	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/proc"
)

func digestHandoff(s model.Session) string { return digest.Handoff(s, handoffBudget) }

// clipEnv is everything the copy looks at, so a test can stand in any OS,
// environment and PATH: which system it is, its variables, where a tool is,
// and how a tool is run with the text on its stdin.
type clipEnv struct {
	goos     string
	getenv   func(string) string
	lookPath func(string) (string, error)
	run      func(argv []string, stdin []byte) error
}

func osClipEnv() clipEnv {
	return clipEnv{
		goos:     runtime.GOOS,
		getenv:   os.Getenv,
		lookPath: exec.LookPath,
		run: func(argv []string, stdin []byte) error {
			cmd := proc.CommandContext(context.Background(), argv[0], argv[1:]...)
			cmd.Stdin = strings.NewReader(string(stdin))
			return cmd.Run()
		},
	}
}

// clipTool is one way to fill the clipboard. clip.exe reads its input in the
// console's code page, which turns a non-ASCII path into mojibake, unless the
// input is UTF-16LE behind a byte order mark.
type clipTool struct {
	argv  []string
	utf16 bool
}

func (c clipTool) input(text string) []byte {
	if !c.utf16 {
		return []byte(text)
	}
	units := utf16.Encode([]rune(text))
	b := make([]byte, 2+2*len(units))
	b[0], b[1] = 0xff, 0xfe
	for i, u := range units {
		binary.LittleEndian.PutUint16(b[2+2*i:], u)
	}
	return b
}

var (
	clipTmux   = clipTool{argv: []string{"tmux", "load-buffer", "-w", "-"}}
	clipPbcopy = clipTool{argv: []string{"pbcopy"}}
	clipWlCopy = clipTool{argv: []string{"wl-copy"}}
	clipXclip  = clipTool{argv: []string{"xclip", "-selection", "clipboard"}}
	clipXsel   = clipTool{argv: []string{"xsel", "--clipboard", "--input"}}
	clipExe    = clipTool{argv: []string{"clip.exe"}, utf16: true}
)

// tools are the copy tools to try, in order, among those on PATH.
//
// The desktop tools fill the clipboard of the machine deja runs on, which
// over ssh is the server's, so they are left out there. xclip and xsel need
// an X display; without one they only fail. Under WSL, clip.exe reaches the
// Windows clipboard when no Linux one is there.
//
// Inside tmux, load-buffer -w (tmux 3.2 and later) hands the text to tmux,
// which sends it on to the outer terminal's clipboard itself, over ssh too:
// an application's own OSC 52 is dropped under the default set-clipboard
// external, and DCS passthrough is off by default since tmux 3.3.
func (e clipEnv) tools() []clipTool {
	var cands []clipTool
	if e.getenv("SSH_TTY") == "" && e.getenv("SSH_CONNECTION") == "" {
		switch e.goos {
		case "darwin":
			cands = append(cands, clipPbcopy)
		case "windows":
			cands = append(cands, clipExe)
		case "linux", "freebsd", "openbsd", "netbsd":
			if e.getenv("WAYLAND_DISPLAY") != "" {
				cands = append(cands, clipWlCopy)
			}
			if e.getenv("DISPLAY") != "" {
				cands = append(cands, clipXclip, clipXsel)
			}
			if e.goos == "linux" && (e.getenv("WSL_DISTRO_NAME") != "" || e.getenv("WSL_INTEROP") != "") {
				cands = append(cands, clipExe)
			}
		}
	}
	if e.getenv("TMUX") != "" {
		cands = append(cands, clipTmux)
	}
	var out []clipTool
	for _, c := range cands {
		if _, err := e.lookPath(c.argv[0]); err == nil {
			out = append(out, c)
		}
	}
	return out
}

// screenChunk is how much of the payload goes in one DCS string to screen,
// whose buffer for one is a few hundred bytes.
const screenChunk = 76

// osc52 is the escape that asks the terminal to fill its clipboard, wrapped
// so a multiplexer in between passes it on rather than swallowing it: tmux
// takes a DCS "tmux;" string with every ESC doubled, and GNU screen a plain
// DCS string, split into short ones it can hold.
func (e clipEnv) osc52(text string) string {
	b64 := base64.StdEncoding.EncodeToString([]byte(text))
	switch {
	case e.getenv("TMUX") != "":
		return "\x1bPtmux;\x1b\x1b]52;c;" + b64 + "\x07\x1b\\"
	case e.getenv("STY") != "":
		var sb strings.Builder
		sb.WriteString("\x1bP\x1b]52;c;")
		for len(b64) > screenChunk {
			sb.WriteString(b64[:screenChunk])
			sb.WriteString("\x1b\\\x1bP")
			b64 = b64[screenChunk:]
		}
		sb.WriteString(b64)
		sb.WriteString("\x07\x1b\\")
		return sb.String()
	}
	return "\x1b]52;c;" + b64 + "\x07"
}

// copy puts text on the clipboard: through the first copy tool that works,
// and otherwise through OSC 52, which the terminal carries to the clipboard
// of the machine the reader is sitting at, ssh or not.
func (e clipEnv) copy(osc func(string), text string) {
	for _, c := range e.tools() {
		if e.run(c.argv, c.input(text)) == nil {
			return
		}
	}
	osc(e.osc52(text))
}

func tuiCopy(osc func(string), text string) error {
	osClipEnv().copy(osc, text)
	return nil
}
