package tui

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Key names a key that is not a printable rune.
type Key int

// The keys. KeyRune is a printable rune, held in Event.Rune.
const (
	KeyRune Key = iota
	KeyEnter
	KeyTab
	KeyBackTab
	KeyBackspace
	KeyEsc
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyHome
	KeyEnd
	KeyPgUp
	KeyPgDn
	KeyDelete
	KeyCtrl // Rune holds the letter: ctrl-k is {KeyCtrl, 'k'}
)

// Kind tells an Event's fields apart.
type Kind int

// The kinds of event.
const (
	EvKey Kind = iota
	EvMouse
	EvPaste
	EvResize
)

// Mouse buttons as SGR reports them, plus the wheel.
const (
	MouseLeft      = 0
	MouseWheelUp   = 64
	MouseWheelDown = 65
)

// Event is one thing the terminal reported: a key, a mouse action, a paste or a resize.
type Event struct {
	Kind Kind
	Key  Key
	Rune rune
	Alt  bool
	Ctrl bool // a modified arrow: ctrl-up and the like

	// Mouse: zero-based cell, the button, and whether it was a press.
	X, Y   int
	Button int
	Press  bool

	Text string // paste
	W, H int    // resize
}

const (
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

// Decode turns raw terminal input into events. rest is a trailing sequence
// that has not finished arriving; the caller prepends it to the next read.
func Decode(b []byte) (evs []Event, rest []byte) {
	for len(b) > 0 {
		ev, n, ok := decodeOne(b)
		if !ok {
			return evs, b
		}
		if n > 0 {
			b = b[n:]
		}
		if ev != nil {
			evs = append(evs, *ev)
		}
	}
	return evs, nil
}

// Flush is what a lone trailing sequence means once nothing more is coming: a
// bare ESC is the Esc key, ESC [ is alt-[, a paste that never closed is the
// paste so far, anything else is dropped.
func Flush(rest []byte) []Event {
	switch {
	case len(rest) == 1 && rest[0] == 0x1b:
		return []Event{{Kind: EvKey, Key: KeyEsc}}
	case string(rest) == "\x1b[":
		return []Event{{Kind: EvKey, Key: KeyRune, Rune: '[', Alt: true}}
	case PasteOpen(rest):
		return []Event{{Kind: EvPaste, Text: string(rest[len(pasteStart):])}}
	}
	return nil
}

// PasteOpen says whether rest is a paste whose end has not arrived yet. A
// paste over ssh comes in pieces with pauses between them, and the reader
// waits longer for one than for a key.
func PasteOpen(rest []byte) bool {
	return strings.HasPrefix(string(rest), pasteStart)
}

func key(k Key) *Event { return &Event{Kind: EvKey, Key: k} }

func decodeOne(b []byte) (*Event, int, bool) {
	c := b[0]
	if c == 0x1b {
		return decodeEsc(b)
	}
	if ev := controlKey(c); ev != nil {
		return ev, 1, true
	}
	if !utf8.FullRune(b) {
		return nil, 0, false
	}
	r, n := utf8.DecodeRune(b)
	return &Event{Kind: EvKey, Key: KeyRune, Rune: r}, n, true
}

// controlKey is the key a lone control byte stands for, or nil for a byte
// that is not one.
func controlKey(c byte) *Event {
	switch {
	case c == 0x1b:
		return key(KeyEsc)
	case c == '\r' || c == '\n':
		return key(KeyEnter)
	case c == '\t':
		return key(KeyTab)
	case c == 0x7f || c == 0x08:
		return key(KeyBackspace)
	case c == 0:
		return &Event{Kind: EvKey, Key: KeyCtrl, Rune: ' '}
	case c < 0x1b:
		return &Event{Kind: EvKey, Key: KeyCtrl, Rune: rune('a' + c - 1)}
	case c < 0x20:
		// ctrl-\ ] ^ _
		return &Event{Kind: EvKey, Key: KeyCtrl, Rune: rune(c + 0x40)}
	}
	return nil
}

func decodeEsc(b []byte) (*Event, int, bool) {
	if len(b) == 1 {
		return nil, 0, false
	}
	switch b[1] {
	case '[':
		return decodeCSI(b)
	case 'O':
		if len(b) < 3 {
			return nil, 0, false
		}
		if k, ok := finalKey(b[2]); ok {
			return key(k), 3, true
		}
		return nil, 3, true
	case 0x1b:
		// ESC ESC: the first one was the key.
		return key(KeyEsc), 1, true
	}
	ev, n, ok := decodeOne(b[1:])
	if !ok {
		return nil, 0, false
	}
	if ev != nil {
		ev.Alt = true
	}
	return ev, n + 1, true
}

func finalKey(c byte) (Key, bool) {
	switch c {
	case 'A':
		return KeyUp, true
	case 'B':
		return KeyDown, true
	case 'C':
		return KeyRight, true
	case 'D':
		return KeyLeft, true
	case 'H':
		return KeyHome, true
	case 'F':
		return KeyEnd, true
	case 'Z':
		return KeyBackTab, true
	}
	return 0, false
}

func decodeCSI(b []byte) (*Event, int, bool) {
	// The Linux console sends F1-F5 as ESC [ [ A..E.
	if len(b) > 2 && b[2] == '[' {
		if len(b) < 4 {
			return nil, 0, false
		}
		return nil, 4, true
	}
	// Parameters run until a final byte in 0x40..0x7e.
	i := 2
	for i < len(b) && (b[i] < 0x40 || b[i] > 0x7e) {
		i++
	}
	if i >= len(b) {
		return nil, 0, false
	}
	params, final, n := string(b[2:i]), b[i], i+1
	if strings.HasPrefix(params, "<") && (final == 'M' || final == 'm') {
		return decodeMouse(params[1:], final == 'M'), n, true
	}
	if params == "200" && final == '~' {
		end := strings.Index(string(b[n:]), pasteEnd)
		if end < 0 {
			return nil, 0, false
		}
		return &Event{Kind: EvPaste, Text: string(b[n : n+end])}, n + end + len(pasteEnd), true
	}
	fields := strings.Split(params, ";")
	if final == 'u' {
		return decodeKittyKey(fields), n, true
	}
	if final == '~' && len(fields) == 3 && fields[0] == "27" {
		return decodeOtherKey(fields), n, true
	}
	var ev *Event
	if final == '~' {
		switch fields[0] {
		case "1", "7":
			ev = key(KeyHome)
		case "4", "8":
			ev = key(KeyEnd)
		case "3":
			ev = key(KeyDelete)
		case "5":
			ev = key(KeyPgUp)
		case "6":
			ev = key(KeyPgDn)
		default:
			return nil, n, true
		}
	} else {
		k, ok := finalKey(final)
		if !ok {
			return nil, n, true
		}
		ev = key(k)
	}
	// 1;5A is ctrl-up, 1;3A alt-up, 3;5~ ctrl-delete. Under the kitty
	// protocol the modifiers can carry an event type: 1;5:3A is ctrl-up let go.
	if len(fields) > 1 {
		mods, release := parseMods(fields[1])
		if release {
			return nil, n, true
		}
		ev.Alt = mods&modAlt != 0
		ev.Ctrl = mods&modCtrl != 0
	}
	return ev, n, true
}

// Modifier bits of a CSI parameter, once one is taken off its value.
const (
	modShift = 1 << iota
	modAlt
	modCtrl
	modSuper
	modHyper
	modMeta
	modCapsLock
	modNumLock
)

// parseMods reads a "modifiers[:event]" parameter: the modifier bits, and
// whether the event is a key release (3) rather than a press (1) or repeat (2).
// A missing or unreadable value is no modifiers.
func parseMods(field string) (mods int, release bool) {
	m, event, _ := strings.Cut(field, ":")
	if v, ok := csiNum(m); ok && v > 0 {
		mods = v - 1
	}
	return mods, event == "3"
}

// csiNum reads a parameter made of digits only: strconv.Atoi would also take
// a sign, and a value past the last code point is never a key.
func csiNum(s string) (int, bool) {
	if s == "" || len(s) > 7 {
		return 0, false
	}
	v := 0
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		v = v*10 + int(s[i]-'0')
	}
	return v, true
}

// csiRune reads a parameter that names a key by its code point.
func csiRune(s string) (rune, bool) {
	v, ok := csiNum(s)
	if !ok || v < 0 || v > unicode.MaxRune {
		return 0, false
	}
	return rune(v), true
}

// decodeKittyKey reads the kitty keyboard protocol's CSI code[:shifted[:base]]
// [;modifiers[:event][;text]] u.
func decodeKittyKey(fields []string) *Event {
	if len(fields) > 3 {
		return nil
	}
	codes := strings.Split(fields[0], ":")
	code, ok := csiRune(codes[0])
	if !ok {
		return nil
	}
	var shifted rune
	if len(codes) > 1 && codes[1] != "" {
		if shifted, ok = csiRune(codes[1]); !ok {
			return nil
		}
	}
	mods, release := 0, false
	if len(fields) > 1 {
		mods, release = parseMods(fields[1])
	}
	if release {
		return nil
	}
	return extendedKey(code, shifted, mods)
}

// decodeOtherKey reads xterm's modifyOtherKeys form, CSI 27 ; modifiers ; code ~.
func decodeOtherKey(fields []string) *Event {
	code, ok := csiRune(fields[2])
	if !ok {
		return nil
	}
	mods, release := parseMods(fields[1])
	if release {
		return nil
	}
	return extendedKey(code, 0, mods)
}

// extendedKey turns a key code and its modifiers, as the kitty protocol and
// modifyOtherKeys report them, into the event the same keystroke makes on a
// terminal that sends plain bytes: ctrl-a is {KeyCtrl, 'a'}, ctrl-i is Tab,
// shift-tab is BackTab, shift-enter is Enter. The screens then act the same
// whichever way the terminal encodes keys. shifted is the shifted key when the
// terminal reports one, or 0.
func extendedKey(code, shifted rune, mods int) *Event {
	// Super, hyper and meta have no plain-byte form, so no screen binds them:
	// super-q must not quit as q would.
	if code <= 0 || mods&(modSuper|modHyper|modMeta) != 0 {
		return nil
	}
	shift, alt, ctrl := mods&modShift != 0, mods&modAlt != 0, mods&modCtrl != 0
	var ev *Event
	switch {
	case code == '\t' && shift:
		ev = key(KeyBackTab)
	case code == 0x7f:
		ev = key(KeyBackspace)
	case code < 0x20:
		// Enter, Tab, Esc and Backspace stay themselves under shift and ctrl,
		// as they do on a plain terminal.
		ev = controlKey(byte(code))
	case !unicode.IsGraphic(code):
		// The kitty protocol's private-use codes: keypad keys, F13 and up,
		// and modifier keys pressed on their own.
		return nil
	case ctrl:
		c, ok := ctrlByte(unicode.ToLower(code))
		if !ok {
			return nil
		}
		ev = controlKey(c)
	default:
		r := code
		if shift && shifted > 0 && unicode.IsGraphic(shifted) {
			r = shifted
		} else if shift {
			r = unicode.ToUpper(r)
		}
		if mods&modCapsLock != 0 {
			r = swapCase(r)
		}
		ev = &Event{Kind: EvKey, Key: KeyRune, Rune: r}
	}
	ev.Alt = alt
	return ev
}

// ctrlByte is the control byte a terminal sends for ctrl and r, as a VT220
// keyboard maps it: ctrl-a is 0x01, ctrl-[ is Esc, ctrl-? is Backspace.
func ctrlByte(r rune) (byte, bool) {
	switch {
	case r >= 'a' && r <= 'z':
		return byte(r-'a') + 1, true
	case r == ' ' || r == '@' || r == '2':
		return 0, true
	case r >= '[' && r <= '_':
		return byte(r) - 0x40, true
	case r >= '3' && r <= '7':
		return byte(r-'3') + 0x1b, true
	case r == '/':
		return 0x1f, true
	case r == '8' || r == '?':
		return 0x7f, true
	}
	return 0, false
}

func swapCase(r rune) rune {
	if unicode.IsUpper(r) {
		return unicode.ToLower(r)
	}
	return unicode.ToUpper(r)
}

func decodeMouse(p string, press bool) *Event {
	parts := strings.Split(p, ";")
	if len(parts) != 3 {
		return nil
	}
	btn, e1 := strconv.Atoi(parts[0])
	x, e2 := strconv.Atoi(parts[1])
	y, e3 := strconv.Atoi(parts[2])
	if e1 != nil || e2 != nil || e3 != nil {
		return nil
	}
	// Motion and modifier bits ride on the button; keep the button itself.
	if btn&32 != 0 {
		return nil
	}
	return &Event{Kind: EvMouse, Button: btn &^ (4 | 8 | 16), X: x - 1, Y: y - 1, Press: press}
}
