package utf8cut

import (
	"testing"
	"unicode"
	"unicode/utf8"
)

func TestBytesKeepsCombiningMarksAttached(t *testing.T) {
	t.Parallel()

	// "e" + combining acute (U+0301) + "x": the é grapheme is 3 bytes.
	if got := Bytes("e\u0301x", 2); got != "" {
		t.Fatalf("Bytes(%q, 2) = %q, want empty (the é grapheme needs 3 bytes)", "e\u0301x", got)
	}
	if got := Bytes("e\u0301x", 3); got != "e\u0301" {
		t.Fatalf("Bytes(%q, 3) = %q, want é", "e\u0301x", got)
	}
	if got := Runes("e\u0301x", 1); got != "" {
		t.Fatalf("Runes(%q, 1) = %q, want empty", "e\u0301x", got)
	}
	if got := Runes("e\u0301x", 2); got != "e\u0301" {
		t.Fatalf("Runes(%q, 2) = %q, want é", "e\u0301x", got)
	}
	// Regional-indicator flag pair: one indicator alone is not a grapheme.
	if got := Bytes("\U0001F1E6\U0001F1E7x", 4); got != "" {
		t.Fatalf("Bytes(%q, 4) = %q, want empty", "\U0001F1E6\U0001F1E7x", got)
	}
	if got := Bytes("\U0001F1E6\U0001F1E7x", 8); got != "\U0001F1E6\U0001F1E7" {
		t.Fatalf("Bytes(%q, 8) = %q, want 🇦🇧", "\U0001F1E6\U0001F1E7x", got)
	}
}

func TestTailBytesDropsOrphanCombiningMarks(t *testing.T) {
	t.Parallel()

	if got := TailBytes("e\u0301x", 3); got != "x" {
		t.Fatalf("TailBytes(%q, 3) = %q, want x", "e\u0301x", got)
	}
	if got := TailBytes("e\u0301x", 2); got != "x" {
		t.Fatalf("TailBytes(%q, 2) = %q, want x", "e\u0301x", got)
	}
}

func FuzzUTF8Cut(f *testing.F) {
	f.Add("e\u0301x", 2)
	f.Add("e\u0301x", 3)
	f.Add("a😀b", 5)
	f.Add("👨‍👩‍👧", 8)
	f.Add("\U0001F1E6\U0001F1E7x", 4)
	f.Add("hello", 3)
	f.Add("", 0)
	f.Add("abc", 10)

	f.Fuzz(func(t *testing.T, s string, n int) {
		for _, out := range []string{Bytes(s, n), TailBytes(s, n)} {
			if len(out) > n && n > 0 {
				t.Fatalf("output %q exceeds budget %d for input %q", out, n, s)
			}
			// Valid UTF-8 in, valid UTF-8 out; invalid input must not panic.
			if utf8.ValidString(s) && !utf8.ValidString(out) {
				t.Fatalf("output %q is not valid UTF-8 for input %q", out, s)
			}
		}
		if tail := TailBytes(s, n); tail != "" {
			r, _ := utf8.DecodeRuneInString(tail)
			if unicode.In(r, unicode.Mn, unicode.Me) {
				t.Fatalf("TailBytes(%q, %d) = %q starts with an orphan combining mark", s, n, tail)
			}
		}
		if got := Runes(s, n); n >= 0 && utf8.RuneCountInString(got) > n {
			t.Fatalf("Runes(%q, %d) = %q exceeds rune budget", s, n, got)
		}
	})
}
