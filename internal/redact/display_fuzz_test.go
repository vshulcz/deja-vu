package redact

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// DCS, APC, PM and SOS are strings like OSC: everything up to the terminator
// is the sequence, and a reader must not see it as text. The 8-bit C1
// introducers start the same strings.
func TestSafeForDisplayRemovesStringSequences(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"DCS terminated by ST", "a\x1bPq#0;2;0;0;0\x1b\\b", "ab"},
		{"DCS terminated by BEL", "a\x1bP1$r0m\x07b", "ab"},
		{"DCS terminated by C1 ST", "a\x1bPpayload\u009cb", "ab"},
		{"APC (kitty graphics)", "a\x1b_Gf=100;AAAA\x1b\\b", "ab"},
		{"PM", "a\x1b^private\x1b\\b", "ab"},
		{"SOS", "a\x1bXstart of string\x1b\\b", "ab"},
		{"OSC terminated by C1 ST", "a\x1b]0;title\u009cb", "ab"},
		{"unterminated DCS", "a\x1bPpayload", "a"},
		{"C1 DCS", "a\u0090payload\x1b\\b", "ab"},
		{"C1 SOS", "a\u0098payload\u009cb", "ab"},
		{"C1 OSC", "a\u009d0;title\x07b", "ab"},
		{"C1 PM", "a\u009epayload\u009cb", "ab"},
		{"C1 APC", "a\u009fpayload\x1b\\b", "ab"},
		{"C1 introducer with no terminator is one control", "a\u009dno terminator", "a no terminator"},
		{"a lone C1 ST is one control", "a\u009cb", "a b"},
	}
	for _, c := range cases {
		if got := SafeForDisplay(c.in); got != c.want {
			t.Errorf("%s: SafeForDisplay(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestSafeForDisplayKeepsTheWordsAfterStringSequences(t *testing.T) {
	in := "before \x1bPDCSPAYLOAD\x1b\\ after \x1b_APCPAYLOAD\x07 tail \u009dC1PAYLOAD\u009c end"
	got := SafeForDisplay(in)
	for _, word := range []string{"before", "after", "tail", "end"} {
		if !strings.Contains(got, word) {
			t.Fatalf("word %q was taken with the sequences: %q", word, got)
		}
	}
	for _, payload := range []string{"DCSPAYLOAD", "APCPAYLOAD", "C1PAYLOAD"} {
		if strings.Contains(got, payload) {
			t.Fatalf("payload %q is part of its sequence and must go with it: %q", payload, got)
		}
	}
}

func TestStripEscapesRemovesStringSequences(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"a\x1bPpayload\x1b\\b", "ab"},
		{"a\x1b_payload\x07b", "ab"},
		{"a\x1b^payload\u009cb", "ab"},
		{"a\x1bXpayload\x1b\\b", "ab"},
		// Only escape sequences go; every other character stays as it is.
		{"a\u0090b\x1b[31mc", "a\u0090bc"},
	}
	for _, c := range cases {
		if got := StripEscapes(c.in); got != c.want {
			t.Errorf("StripEscapes(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

var displayFuzzSeeds = []string{
	"",
	"plain text",
	"\x1b[2J\x1b[H\x1b[31mred\x1b[0m",
	"\x1b]0;title\x07rest",
	"\x1b]0;title\x1b\\rest",
	"\x1bPq#0;2;0;0;0\x1b\\after",
	"\x1b_Gf=100;AAAA\x1b\\after",
	"\x1b^pm\x07after",
	"\x1bXsos\u009cafter",
	"\u0090dcs\x1b\\after",
	"\u009dosc\x07after",
	"\u009fapc",
	"a\x1b",
	"a\x1bP",
	"realtext\rSPOOFED",
	"one\r\ntwo",
	"safe \u202egnp.exe\u202c tail",
	"family \u200d emoji",
	"\xff\xfe\x1b[0m",
}

// residualControl reports the first rune SafeForDisplay must never let
// through: an escape, any other C0 or C1 control except newline and tab, DEL,
// a bidi control or an invisible rune.
func residualControl(s string) (rune, bool) {
	for _, r := range s {
		if r == '\n' || r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || isBidiControl(r) || isInvisible(r) {
			return r, true
		}
	}
	return 0, false
}

func FuzzSafeForDisplay(f *testing.F) {
	for _, s := range displayFuzzSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := SafeForDisplay(s)
		if utf8.ValidString(s) && !utf8.ValidString(got) {
			t.Fatalf("SafeForDisplay(%q) = %q is not valid UTF-8", s, got)
		}
		if again := SafeForDisplay(got); again != got {
			t.Fatalf("SafeForDisplay is not idempotent on %q: %q then %q", s, got, again)
		}
		if utf8.ValidString(s) {
			if r, ok := residualControl(got); ok {
				t.Fatalf("SafeForDisplay(%q) = %q kept %U", s, got, r)
			}
		}
	})
}

func FuzzStripEscapes(f *testing.F) {
	for _, s := range displayFuzzSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		got := StripEscapes(s)
		if utf8.ValidString(s) && !utf8.ValidString(got) {
			t.Fatalf("StripEscapes(%q) = %q is not valid UTF-8", s, got)
		}
		if strings.IndexByte(got, 0x1b) >= 0 {
			t.Fatalf("StripEscapes(%q) = %q kept an escape", s, got)
		}
		if again := StripEscapes(got); again != got {
			t.Fatalf("StripEscapes is not idempotent on %q: %q then %q", s, got, again)
		}
		if strings.IndexByte(s, 0x1b) < 0 && got != s {
			t.Fatalf("StripEscapes(%q) = %q changed text with no escape in it", s, got)
		}
	})
}
