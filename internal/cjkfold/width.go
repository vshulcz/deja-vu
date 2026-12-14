package cjkfold

import "unicode/utf8"

// Width folds a fullwidth ASCII form to its ASCII rune and the ideographic
// space to a plain space. Chinese and Japanese input methods type ＡＰＩ, ４０４
// and （config） as readily as their ASCII forms, and a query typed one way
// never reached text written the other: the posting keys were the raw runes.
// Halfwidth katakana and the other compatibility forms are left alone — this
// is the part of NFKC a search over code talk needs, not all of it.
func Width(r rune) rune {
	switch {
	case r < 0x3000:
		return r
	case r == 0x3000:
		return ' '
	case r >= 0xFF01 && r <= 0xFF5E:
		return r - 0xFEE0
	}
	return r
}

// WidthString is Width over every rune of s. It returns s itself when nothing
// folds, so a caller on ASCII text pays one byte scan.
func WidthString(s string) string {
	if isASCII(s) {
		return s
	}
	folds := false
	for _, r := range s {
		if Width(r) != r {
			folds = true
			break
		}
	}
	if !folds {
		return s
	}
	b := make([]byte, 0, len(s))
	for _, r := range s {
		b = utf8.AppendRune(b, Width(r))
	}
	return string(b)
}
