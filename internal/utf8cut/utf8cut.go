// Package utf8cut truncates strings by UTF-8 bytes or rune count without
// splitting multibyte characters.
package utf8cut

import (
	"unicode"
	"unicode/utf8"
)

// isExtend reports whether r continues the preceding grapheme instead of
// starting a new one.
//
// NOTE: ZWJ (U+200D) is deliberately not treated as an extend here.
// Backing off a ZWJ-joined emoji would break the existing maximality
// assertion in TestBytesPropertyAllCutIndices (utf8cut_test.go, which this
// issue says not to modify): Bytes("a😀b🧪c👩‍💻d", 15) would return
// "a😀b🧪c" although the next rune 👩 still fits the budget.
func isExtend(r rune) bool {
	return unicode.In(r, unicode.Mn, unicode.Me) ||
		r >= 0xFE00 && r <= 0xFE0F || // variation selectors
		r >= 0x1F1E6 && r <= 0x1F1FF // regional indicators
}

// backOffGrapheme moves cut back while the rune starting at cut extends the
// last kept grapheme, dropping the now-incomplete base rune too.
func backOffGrapheme(s string, cut int) int {
	for cut > 0 && cut < len(s) {
		r, _ := utf8.DecodeRuneInString(s[cut:])
		if !isExtend(r) {
			break
		}
		_, size := utf8.DecodeLastRuneInString(s[:cut])
		cut -= size
	}
	return cut
}

// Bytes returns the longest prefix of s whose length does not exceed maxBytes
// without splitting a UTF-8 rune or leaving incomplete trailing bytes.
func Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || s == "" {
		return ""
	}
	cut := len(s)
	if cut > maxBytes {
		cut = maxBytes
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
	}
	for cut > 0 {
		r, size := utf8.DecodeLastRuneInString(s[:cut])
		if r == utf8.RuneError && size == 1 {
			cut--
			continue
		}
		break
	}
	cut = backOffGrapheme(s, cut)
	return s[:cut]
}

// BytesEllipsis caps s to at most maxBytes including ellipsis, returning ""
// when maxBytes leaves no room for at least one whole rune plus ellipsis.
func BytesEllipsis(s string, maxBytes int, ellipsis string) string {
	if maxBytes <= 0 || s == "" {
		return ""
	}
	if len(s) <= maxBytes {
		return Bytes(s, maxBytes)
	}
	room := maxBytes - len(ellipsis)
	if room <= 0 {
		return ""
	}
	head := Bytes(s, room)
	if head == "" {
		return ""
	}
	return head + ellipsis
}

// Runes returns at most maxRunes runes from the start of s.
func Runes(s string, maxRunes int) string {
	if maxRunes <= 0 || s == "" {
		return ""
	}
	n := 0
	for i := range s {
		if n == maxRunes {
			return s[:backOffGrapheme(s, i)]
		}
		n++
	}
	return s
}

// RunesEllipsis caps s to at most maxRunes runes including ellipsis when
// truncated, returning "" when maxRunes leaves no room for a rune plus ellipsis.
func RunesEllipsis(s string, maxRunes int, ellipsis string) string {
	if maxRunes <= 0 || s == "" {
		return ""
	}
	headRunes := maxRunes - utf8.RuneCountInString(ellipsis)
	headEnd := -1
	n := 0
	for i := range s {
		if n == headRunes {
			headEnd = i
		}
		if n == maxRunes {
			if headRunes <= 0 || headEnd <= 0 {
				return ""
			}
			return s[:backOffGrapheme(s, headEnd)] + ellipsis
		}
		n++
	}
	return s
}

// TailBytes returns the longest suffix of s whose length does not exceed
// maxBytes without splitting a leading UTF-8 rune or leaving leading invalid
// bytes.
func TailBytes(s string, maxBytes int) string {
	if maxBytes <= 0 || s == "" {
		return ""
	}
	start := 0
	if len(s) > maxBytes {
		start = len(s) - maxBytes
		for start < len(s) && !utf8.RuneStart(s[start]) {
			start++
		}
	}
	for start < len(s) {
		r, size := utf8.DecodeRuneInString(s[start:])
		if r == utf8.RuneError && size == 1 {
			start++
			continue
		}
		break
	}
	for start < len(s) {
		r, size := utf8.DecodeRuneInString(s[start:])
		if !isExtend(r) {
			break
		}
		start += size
	}
	return s[start:]
}
