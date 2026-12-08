package tui

import (
	"bytes"
	"reflect"
	"testing"
)

// extendedCases are kitty keyboard protocol (CSI u) and xterm modifyOtherKeys
// (CSI 27;m;c~) sequences, and what each must decode to: the event the same
// keystroke makes on a terminal that sends plain bytes.
var extendedCases = []struct {
	name string
	in   string
	want []Event
	rest string
}{
	// Kitty CSI u: plain keys.
	{"q", "\x1b[113u", []Event{keyEv(KeyRune, 'q')}, ""},
	{"non-ascii", "\x1b[233u", []Event{keyEv(KeyRune, 'é')}, ""},
	{"esc", "\x1b[27u", []Event{keyEv(KeyEsc, 0)}, ""},
	{"enter", "\x1b[13u", []Event{keyEv(KeyEnter, 0)}, ""},
	{"tab", "\x1b[9u", []Event{keyEv(KeyTab, 0)}, ""},
	{"backspace", "\x1b[127u", []Event{keyEv(KeyBackspace, 0)}, ""},
	{"no modifiers", "\x1b[113;1u", []Event{keyEv(KeyRune, 'q')}, ""},
	{"empty modifiers and text", "\x1b[113;;113u", []Event{keyEv(KeyRune, 'q')}, ""},

	// Kitty CSI u: modifiers.
	{"shift-enter", "\x1b[13;2u", []Event{keyEv(KeyEnter, 0)}, ""},
	{"ctrl-enter", "\x1b[13;5u", []Event{keyEv(KeyEnter, 0)}, ""},
	{"alt-enter", "\x1b[13;3u", []Event{{Kind: EvKey, Key: KeyEnter, Alt: true}}, ""},
	{"shift-tab", "\x1b[9;2u", []Event{keyEv(KeyBackTab, 0)}, ""},
	{"ctrl-backspace", "\x1b[127;5u", []Event{keyEv(KeyBackspace, 0)}, ""},
	{"alt-esc", "\x1b[27;3u", []Event{{Kind: EvKey, Key: KeyEsc, Alt: true}}, ""},
	{"ctrl-a", "\x1b[97;5u", []Event{keyEv(KeyCtrl, 'a')}, ""},
	{"ctrl-shift-a", "\x1b[97;6u", []Event{keyEv(KeyCtrl, 'a')}, ""},
	{"ctrl-alt-a", "\x1b[97;7u", []Event{{Kind: EvKey, Key: KeyCtrl, Rune: 'a', Alt: true}}, ""},
	{"alt-x", "\x1b[120;3u", []Event{{Kind: EvKey, Key: KeyRune, Rune: 'x', Alt: true}}, ""},
	{"shift-a", "\x1b[97;2u", []Event{keyEv(KeyRune, 'A')}, ""},
	{"alt-shift-a", "\x1b[97;4u", []Event{{Kind: EvKey, Key: KeyRune, Rune: 'A', Alt: true}}, ""},
	{"shift-1 with shifted key", "\x1b[49:33;2u", []Event{keyEv(KeyRune, '!')}, ""},
	{"shifted and base keys", "\x1b[49:33:49;2u", []Event{keyEv(KeyRune, '!')}, ""},
	{"shifted key without shift", "\x1b[49:33u", []Event{keyEv(KeyRune, '1')}, ""},
	{"caps lock", "\x1b[97;65u", []Event{keyEv(KeyRune, 'A')}, ""},
	{"caps lock and shift", "\x1b[97;66u", []Event{keyEv(KeyRune, 'a')}, ""},
	{"num lock", "\x1b[113;129u", []Event{keyEv(KeyRune, 'q')}, ""},

	// Kitty CSI u: ctrl on the keys a VT220 keyboard maps to control bytes.
	{"ctrl-space", "\x1b[32;5u", []Event{keyEv(KeyCtrl, ' ')}, ""},
	{"ctrl-[", "\x1b[91;5u", []Event{keyEv(KeyEsc, 0)}, ""},
	{"ctrl-backslash", "\x1b[92;5u", []Event{keyEv(KeyCtrl, '\\')}, ""},
	{"ctrl-]", "\x1b[93;5u", []Event{keyEv(KeyCtrl, ']')}, ""},
	{"ctrl-_", "\x1b[95;5u", []Event{keyEv(KeyCtrl, '_')}, ""},
	{"ctrl-/", "\x1b[47;5u", []Event{keyEv(KeyCtrl, '_')}, ""},
	{"ctrl-?", "\x1b[63;5u", []Event{keyEv(KeyBackspace, 0)}, ""},
	{"ctrl-i", "\x1b[105;5u", []Event{keyEv(KeyTab, 0)}, ""},
	{"ctrl-m", "\x1b[109;5u", []Event{keyEv(KeyEnter, 0)}, ""},
	{"ctrl-h", "\x1b[104;5u", []Event{keyEv(KeyBackspace, 0)}, ""},
	{"ctrl-1 has no control byte", "\x1b[49;5u", nil, ""},

	// Kitty CSI u: event types.
	{"press", "\x1b[113;1:1u", []Event{keyEv(KeyRune, 'q')}, ""},
	{"repeat", "\x1b[113;1:2u", []Event{keyEv(KeyRune, 'q')}, ""},
	{"release", "\x1b[113;1:3u", nil, ""},
	{"ctrl-a release", "\x1b[97;5:3u", nil, ""},
	{"press then release", "\x1b[113u\x1b[113;1:3u", []Event{keyEv(KeyRune, 'q')}, ""},

	// Kitty CSI u: what is not a key a screen can bind.
	{"super-q", "\x1b[113;9u", nil, ""},
	{"hyper-q", "\x1b[113;17u", nil, ""},
	{"meta-q", "\x1b[113;33u", nil, ""},
	{"left shift alone", "\x1b[57441;2u", nil, ""},
	{"keypad enter", "\x1b[57414u", nil, ""},
	{"code zero", "\x1b[0u", nil, ""},
	{"past the last code point", "\x1b[1114112u", nil, ""},
	{"too long", "\x1b[99999999u", nil, ""},
	{"surrogate", "\x1b[55296u", nil, ""},
	{"signed", "\x1b[+113u", nil, ""},
	{"flags reply", "\x1b[?1u", nil, ""},
	{"no code", "\x1b[u", nil, ""},
	{"bad shifted key", "\x1b[97:=;2u", nil, ""},
	{"too many fields", "\x1b[97;1;97;1u", nil, ""},

	// xterm modifyOtherKeys.
	{"other ctrl-a", "\x1b[27;5;97~", []Event{keyEv(KeyCtrl, 'a')}, ""},
	{"other shift-enter", "\x1b[27;2;13~", []Event{keyEv(KeyEnter, 0)}, ""},
	{"other ctrl-enter", "\x1b[27;5;13~", []Event{keyEv(KeyEnter, 0)}, ""},
	{"other shift-tab", "\x1b[27;2;9~", []Event{keyEv(KeyBackTab, 0)}, ""},
	{"other esc", "\x1b[27;1;27~", []Event{keyEv(KeyEsc, 0)}, ""},
	{"other alt-x", "\x1b[27;3;120~", []Event{{Kind: EvKey, Key: KeyRune, Rune: 'x', Alt: true}}, ""},
	{"other shift-a", "\x1b[27;2;65~", []Event{keyEv(KeyRune, 'A')}, ""},
	{"other release", "\x1b[27;5:3;97~", nil, ""},
	{"other bad code", "\x1b[27;5;=~", nil, ""},
	{"other two fields", "\x1b[27;5~", nil, ""},

	// Event types on the legacy forms.
	{"ctrl-up press", "\x1b[1;5:1A", []Event{{Kind: EvKey, Key: KeyUp, Ctrl: true}}, ""},
	{"alt-down repeat", "\x1b[1;3:2B", []Event{{Kind: EvKey, Key: KeyDown, Alt: true}}, ""},
	{"ctrl-up release", "\x1b[1;5:3A", nil, ""},
	{"ctrl-delete press", "\x1b[3;5:1~", []Event{{Kind: EvKey, Key: KeyDelete, Ctrl: true}}, ""},
	{"pgup release", "\x1b[5;1:3~", nil, ""},

	// Mixed with plain input, and cut short.
	{"between runes", "q\x1b[97;5u\x1b[113;1:3uq", []Event{keyEv(KeyRune, 'q'), keyEv(KeyCtrl, 'a'), keyEv(KeyRune, 'q')}, ""},
	{"cut in the code", "\x1b[11", nil, "\x1b[11"},
	{"cut in the modifiers", "x\x1b[97;5", []Event{keyEv(KeyRune, 'x')}, "\x1b[97;5"},
	{"cut in the event type", "\x1b[97;5:", nil, "\x1b[97;5:"},
	{"cut in modifyOtherKeys", "\x1b[27;5;9", nil, "\x1b[27;5;9"},
}

func TestDecodeExtendedKeys(t *testing.T) {
	for _, c := range extendedCases {
		got, rest := Decode([]byte(c.in))
		if !reflect.DeepEqual(got, c.want) || string(rest) != c.rest {
			t.Errorf("%s: Decode(%q) = %+v rest %q; want %+v rest %q", c.name, c.in, got, rest, c.want, c.rest)
		}
	}
}

func TestFlushExtendedKeys(t *testing.T) {
	// An extended key cut short and never finished is dropped, not typed.
	for _, in := range []string{"\x1b[97;5", "\x1b[27;5;97", "\x1b[113;1:"} {
		if got := Flush([]byte(in)); got != nil {
			t.Errorf("Flush(%q) = %+v; want nothing", in, got)
		}
	}
}

// FuzzDecode checks that how input is split across reads does not change what
// it decodes to: Decode on the whole buffer and Decode fed in chunks, with each
// call's rest put in front of the next chunk as the reader does, give the same
// events and the same unfinished tail.
func FuzzDecode(f *testing.F) {
	for _, c := range extendedCases {
		f.Add([]byte(c.in), uint8(0))
		f.Add([]byte(c.in), uint8(1))
	}
	for _, s := range []string{
		"ab\r\t\x7f\x0b",
		"\x1b[A\x1b[1;5A\x1b[3;5~\x1bOH",
		"\x1bx\x1b\x1b",
		"\x1b[<0;5;3M\x1b[<64;1;1M",
		"\x1b[200~hi \x1b[97;5u there\x1b[201~x",
		"é\x1b[233u",
	} {
		f.Add([]byte(s), uint8(2))
	}
	f.Fuzz(func(t *testing.T, data []byte, step uint8) {
		want, wantRest := Decode(data)

		size := int(step%16) + 1
		var got []Event
		var rest []byte
		for len(data) > 0 {
			n := min(size, len(data))
			evs, r := Decode(append(rest, data[:n]...))
			got = append(got, evs...)
			rest = append([]byte(nil), r...)
			data = data[n:]
		}
		if len(got) != len(want) || (len(got) > 0 && !reflect.DeepEqual(got, want)) {
			t.Fatalf("in chunks of %d: %+v; whole: %+v", size, got, want)
		}
		if !bytes.Equal(rest, wantRest) {
			t.Fatalf("in chunks of %d: rest %q; whole: rest %q", size, rest, wantRest)
		}
	})
}
