// Package utf8cut truncates strings by UTF-8 bytes or rune count without
// splitting multibyte characters.
package utf8cut

import "unicode/utf8"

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
			return s[:i]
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
			return s[:headEnd] + ellipsis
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
	return s[start:]
}
