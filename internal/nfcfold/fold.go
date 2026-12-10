// Package nfcfold composes NFD base+mark sequences (Latin, Greek, Cyrillic,
// Arabic, Kana, and Hangul Jamo) back to their NFC precomposed form, so an
// accented or voiced word typed in one normalization matches the same word
// stored in the other (#1098).
package nfcfold

import "unicode/utf8"

const (
	hangulSBase  = 0xAC00
	hangulLBase  = 0x1100
	hangulVBase  = 0x1161
	hangulTBase  = 0x11A7
	hangulLCount = 19
	hangulVCount = 21
	hangulTCount = 28
	hangulNCount = hangulVCount * hangulTCount
	hangulSCount = hangulLCount * hangulNCount
)

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func hasCombining(s string) bool {
	if isASCII(s) {
		return false
	}
	for _, r := range s {
		if r >= 0x0300 && (r <= 0x036F ||
			(r >= 0x0653 && r <= 0x0655) ||
			(r >= 0x1161 && r <= 0x1175) ||
			(r >= 0x11A8 && r <= 0x11C2) ||
			r == 0x3099 || r == 0x309A) {
			return true
		}
	}
	return false
}

func composeHangul(prev, r rune) (rune, bool) {
	if lIndex := prev - hangulLBase; lIndex >= 0 && lIndex < hangulLCount {
		if vIndex := r - hangulVBase; vIndex >= 0 && vIndex < hangulVCount {
			return hangulSBase + (lIndex*hangulVCount+vIndex)*hangulTCount, true
		}
	}
	if sIndex := prev - hangulSBase; sIndex >= 0 && sIndex < hangulSCount && sIndex%hangulTCount == 0 {
		if tIndex := r - hangulTBase; tIndex > 0 && tIndex < hangulTCount {
			return prev + tIndex, true
		}
	}
	return 0, false
}

// Compose folds base+mark runs and Hangul Jamo sequences to their precomposed
// NFC rune. It returns s unchanged with zero allocations when s is pure ASCII
// or contains no composable combining marks.
func Compose(s string) string {
	if !hasCombining(s) {
		return s
	}
	runes := []rune(s)
	w := 0
	changed := false
	for _, r := range runes {
		if w > 0 {
			prev := runes[w-1]
			if c, ok := composeHangul(prev, r); ok {
				runes[w-1] = c
				changed = true
				continue
			}
			if c, ok := compose[[2]rune{prev, r}]; ok {
				runes[w-1] = c
				changed = true
				continue
			}
		}
		runes[w] = r
		w++
	}
	if !changed {
		return s
	}
	return string(runes[:w])
}
