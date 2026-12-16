package utf8cut

import (
	"testing"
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
	if got := Bytes("e\u0301\u0302x", 3); got != "" {
		t.Fatalf("Bytes(%q, 3) = %q, want empty when second combining mark is cut", "e\u0301\u0302x", got)
	}
	if got := Bytes("e\u0301\u0302x", 5); got != "e\u0301\u0302" {
		t.Fatalf("Bytes(%q, 5) = %q, want e\u0301\u0302", "e\u0301\u0302x", got)
	}
	if got := Runes("e\u0301x", 1); got != "" {
		t.Fatalf("Runes(%q, 1) = %q, want empty", "e\u0301x", got)
	}
	if got := Runes("e\u0301x", 2); got != "e\u0301" {
		t.Fatalf("Runes(%q, 2) = %q, want é", "e\u0301x", got)
	}
	if got := RunesEllipsis("e\u0301xyz", 4, "..."); got != "" {
		t.Fatalf("RunesEllipsis(%q, 4, %q) = %q, want empty", "e\u0301xyz", "...", got)
	}
	if got := RunesEllipsis("e\u0301xyzw", 5, "..."); got != "e\u0301..." {
		t.Fatalf("RunesEllipsis(%q, 5, %q) = %q, want e\u0301...", "e\u0301xyzw", "...", got)
	}
	// Spacing combining mark (unicode.Mc): Devanagari ka + aa vowel sign (3 + 3 bytes).
	if got := Bytes("\u0915\u093Ex", 3); got != "" {
		t.Fatalf("Bytes(%q, 3) = %q, want empty", "\u0915\u093Ex", got)
	}
	if got := Bytes("\u0915\u093Ex", 6); got != "\u0915\u093E" {
		t.Fatalf("Bytes(%q, 6) = %q, want \u0915\u093E", "\u0915\u093Ex", got)
	}
	// Emoji skin-tone modifier (U+1F3FD): 4 + 4 bytes.
	if got := Bytes("\U0001F44B\U0001F3FDx", 4); got != "" {
		t.Fatalf("Bytes(%q, 4) = %q, want empty", "\U0001F44B\U0001F3FDx", got)
	}
	if got := Bytes("\U0001F44B\U0001F3FDx", 8); got != "\U0001F44B\U0001F3FD" {
		t.Fatalf("Bytes(%q, 8) = %q, want \U0001F44B\U0001F3FD", "\U0001F44B\U0001F3FDx", got)
	}
	// Regional-indicator flag pairs: pair indicators from the left without
	// letting a later flag drop preceding text.
	if got := Bytes("\U0001F1E6\U0001F1E7x", 4); got != "" {
		t.Fatalf("Bytes(%q, 4) = %q, want empty", "\U0001F1E6\U0001F1E7x", got)
	}
	if got := Bytes("\U0001F1E6\U0001F1E7x", 8); got != "\U0001F1E6\U0001F1E7" {
		t.Fatalf("Bytes(%q, 8) = %q, want 🇦🇧", "\U0001F1E6\U0001F1E7x", got)
	}
	if got := Bytes("hello\U0001F1E6\U0001F1E7", 5); got != "hello" {
		t.Fatalf("Bytes(%q, 5) = %q, want hello", "hello\U0001F1E6\U0001F1E7", got)
	}
	if got := Bytes("hello\U0001F1E6\U0001F1E7", 9); got != "hello" {
		t.Fatalf("Bytes(%q, 9) = %q, want hello", "hello\U0001F1E6\U0001F1E7", got)
	}
	const twoFlags = "\U0001F1E6\U0001F1E7\U0001F1E8\U0001F1E9"
	if got := Bytes(twoFlags, 8); got != "\U0001F1E6\U0001F1E7" {
		t.Fatalf("Bytes(%q, 8) = %q, want first flag", twoFlags, got)
	}
	if got := Bytes(twoFlags, 12); got != "\U0001F1E6\U0001F1E7" {
		t.Fatalf("Bytes(%q, 12) = %q, want first flag", twoFlags, got)
	}
	if got := Bytes("\U0001F1E6\U0001F1E7\uFE0Fx", 8); got != "" {
		t.Fatalf("Bytes(%q, 8) = %q, want empty", "\U0001F1E6\U0001F1E7\uFE0Fx", got)
	}
	if got := Bytes("\U0001F1E6\U0001F1E7\uFE0Fx", 11); got != "\U0001F1E6\U0001F1E7\uFE0F" {
		t.Fatalf("Bytes(%q, 11) = %q, want \U0001F1E6\U0001F1E7\uFE0F", "\U0001F1E6\U0001F1E7\uFE0Fx", got)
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
	if got := TailBytes("\u0915\u093Ex", 4); got != "x" {
		t.Fatalf("TailBytes(%q, 4) = %q, want x", "\u0915\u093Ex", got)
	}
	if got := TailBytes("\U0001F44B\U0001F3FDx", 5); got != "x" {
		t.Fatalf("TailBytes(%q, 5) = %q, want x", "\U0001F44B\U0001F3FDx", got)
	}
	if got := TailBytes("x\U0001F1E6\U0001F1E7", 8); got != "\U0001F1E6\U0001F1E7" {
		t.Fatalf("TailBytes(%q, 8) = %q, want 🇦🇧", "x\U0001F1E6\U0001F1E7", got)
	}
	if got := TailBytes("\U0001F1E6\U0001F1E7\U0001F1E8\U0001F1E9", 12); got != "\U0001F1E8\U0001F1E9" {
		t.Fatalf("TailBytes(%q, 12) = %q, want 🇨🇩", "\U0001F1E6\U0001F1E7\U0001F1E8\U0001F1E9", got)
	}
}

func FuzzUTF8Cut(f *testing.F) {
	f.Add("e\u0301x", 2)
	f.Add("e\u0301x", 3)
	f.Add("e\u0301xyz", 4)
	f.Add("a😀b", 5)
	f.Add("👨‍👩‍👧", 8)
	f.Add("\U0001F1E6\U0001F1E7x", 4)
	f.Add("hello\U0001F1E6\U0001F1E7", 5)
	f.Add("\U0001F1E6\U0001F1E7\U0001F1E8\U0001F1E9", 8)
	f.Add("\u0915\u093Ex", 3)
	f.Add("\U0001F44B\U0001F3FDx", 4)
	f.Add("hello", 3)
	f.Add("", 0)
	f.Add("abc", 10)

	f.Fuzz(func(t *testing.T, s string, n int) {
		for _, out := range []string{Bytes(s, n), TailBytes(s, n)} {
			if n <= 0 && out != "" {
				t.Fatalf("output %q must be empty for non-positive budget %d", out, n)
			}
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
			if isExtend(r) {
				t.Fatalf("TailBytes(%q, %d) = %q starts with an orphan extender", s, n, tail)
			}
		}
		if got := Runes(s, n); n <= 0 && got != "" {
			t.Fatalf("Runes(%q, %d) = %q, want empty", s, n, got)
		} else if n > 0 && utf8.RuneCountInString(got) > n {
			t.Fatalf("Runes(%q, %d) = %q exceeds rune budget", s, n, got)
		} else if utf8.ValidString(s) && !utf8.ValidString(got) {
			t.Fatalf("Runes(%q, %d) = %q is not valid UTF-8", s, n, got)
		}
		for _, ell := range []string{"...", "…"} {
			gotBytes := BytesEllipsis(s, n, ell)
			if n <= 0 && gotBytes != "" {
				t.Fatalf("BytesEllipsis(%q, %d, %q) = %q, want empty", s, n, ell, gotBytes)
			}
			if n > 0 && len(gotBytes) > n {
				t.Fatalf("BytesEllipsis(%q, %d, %q) = %q exceeds budget", s, n, ell, gotBytes)
			}
			if utf8.ValidString(s) && !utf8.ValidString(gotBytes) {
				t.Fatalf("BytesEllipsis(%q, %d, %q) = %q is not valid UTF-8", s, n, ell, gotBytes)
			}
			if len(s) > n && gotBytes == ell {
				t.Fatalf("BytesEllipsis(%q, %d, %q) returned bare ellipsis", s, n, ell)
			}

			gotRunes := RunesEllipsis(s, n, ell)
			if n <= 0 && gotRunes != "" {
				t.Fatalf("RunesEllipsis(%q, %d, %q) = %q, want empty", s, n, ell, gotRunes)
			}
			if n > 0 && utf8.RuneCountInString(gotRunes) > n {
				t.Fatalf("RunesEllipsis(%q, %d, %q) = %q exceeds rune budget", s, n, ell, gotRunes)
			}
			if utf8.ValidString(s) && !utf8.ValidString(gotRunes) {
				t.Fatalf("RunesEllipsis(%q, %d, %q) = %q is not valid UTF-8", s, n, ell, gotRunes)
			}
			if utf8.ValidString(s) && s != ell && gotRunes == ell {
				t.Fatalf("RunesEllipsis(%q, %d, %q) returned bare ellipsis", s, n, ell)
			}
		}
	})
}
