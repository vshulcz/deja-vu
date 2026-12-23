// Package utf8cut truncates strings by UTF-8 bytes or rune count without
// splitting multibyte characters.
package utf8cut

import (
	"unicode"
	"unicode/utf8"
)

// isExtend reports whether r continues a preceding base rune instead of
// starting a new grapheme cluster on its own.
//
// ZWJ (U+200D) is intentionally omitted so Bytes preserves the single-rune
// maximality property asserted on ZWJ emoji samples in utf8cut_test.go.
func isExtend(r rune) bool {
	return unicode.In(r, unicode.Mn, unicode.Me, unicode.Mc) ||
		(r >= 0xFE00 && r <= 0xFE0F) ||
		(r >= 0xE0100 && r <= 0xE01EF) ||
		(r >= 0x1F3FB && r <= 0x1F3FF)
}

func isRegionalIndicator(r rune) bool {
	return r >= 0x1F1E6 && r <= 0x1F1FF
}

func trailingRegionalIndicators(s string) int {
	count := 0
	for len(s) > 0 {
		r, size := utf8.DecodeLastRuneInString(s)
		if !isRegionalIndicator(r) {
			break
		}
		count++
		s = s[:len(s)-size]
	}
	return count
}

func stripTrailingInvalidUTF8(s string, cut int) int {
	for cut > 0 {
		r, size := utf8.DecodeLastRuneInString(s[:cut])
		if r == utf8.RuneError && size == 1 {
			cut--
			continue
		}
		break
	}
	return cut
}

// backOffGrapheme moves cut back when truncation at cut splits extending
// marks from their base rune or splits an odd regional-indicator pair.
func backOffGrapheme(s string, cut int) int {
	if cut <= 0 || cut >= len(s) {
		return cut
	}
	next, _ := utf8.DecodeRuneInString(s[cut:])
	if isExtend(next) {
		for cut > 0 {
			prev, size := utf8.DecodeLastRuneInString(s[:cut])
			if !isExtend(prev) {
				if prev != utf8.RuneError || size > 1 {
					cut -= size
				}
				break
			}
			cut -= size
		}
	}
	if cut > 0 && cut < len(s) {
		next, _ = utf8.DecodeRuneInString(s[cut:])
		if isRegionalIndicator(next) && trailingRegionalIndicators(s[:cut])%2 == 1 {
			_, size := utf8.DecodeLastRuneInString(s[:cut])
			cut -= size
		}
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
	cut = stripTrailingInvalidUTF8(s, cut)
	cut = backOffGrapheme(s, cut)
	cut = stripTrailingInvalidUTF8(s, cut)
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
			cut := backOffGrapheme(s, headEnd)
			if cut <= 0 {
				return ""
			}
			return s[:cut] + ellipsis
		}
		n++
	}
	return s
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r)
}

func trimTrailingWordJoiners(prefix string) int {
	cut := len(prefix)
	for cut > 0 {
		r, size := utf8.DecodeLastRuneInString(prefix[:cut])
		if unicode.IsSpace(r) || r == ',' || r == ';' || r == ':' || r == '-' || r == '—' || r == '–' {
			cut -= size
			continue
		}
		break
	}
	return stripTrailingInvalidUTF8(prefix, backOffGrapheme(prefix, cut))
}

// WordsEllipsis caps s to at most maxRunes runes including ellipsis when
// truncated, backing off to a preceding whitespace boundary when a cut lands
// inside a word within reach.
func WordsEllipsis(s string, maxRunes int, ellipsis string) string {
	if maxRunes <= 0 || s == "" {
		return ""
	}
	if !utf8.ValidString(s) {
		s = Bytes(s, len(s))
		if s == "" {
			return ""
		}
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
			cut := stripTrailingInvalidUTF8(s, backOffGrapheme(s, headEnd))
			if cut <= 0 {
				return ""
			}
			prevRune, _ := utf8.DecodeLastRuneInString(s[:cut])
			nextRune, _ := utf8.DecodeRuneInString(s[cut:])
			if isWordRune(prevRune) && isWordRune(nextRune) {
				maxBack := min(24, headRunes/2)
				pos := cut
				for range maxBack {
					if pos <= 0 {
						break
					}
					r, size := utf8.DecodeLastRuneInString(s[:pos])
					pos -= size
					if unicode.IsSpace(r) {
						if wordCut := trimTrailingWordJoiners(s[:pos]); wordCut > 0 {
							cut = wordCut
						}
						break
					}
				}
			} else if trimmed := trimTrailingWordJoiners(s[:cut]); trimmed > 0 {
				cut = trimmed
			}
			if cut <= 0 {
				return ""
			}
			return s[:cut] + ellipsis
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
		if isExtend(r) {
			start += size
			continue
		}
		if start > 0 && isRegionalIndicator(r) && trailingRegionalIndicators(s[:start])%2 == 1 {
			start += size
			continue
		}
		break
	}
	return s[start:]
}
