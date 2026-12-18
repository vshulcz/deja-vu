package redact

import (
	"strings"
	"unicode"
)

// A transcript is text someone else's tool wrote, and deja prints it back into
// a terminal, a markdown file meant to be sent, and an agent's context. The
// bytes a terminal acts on rather than prints therefore arrive under the
// reader's own prompt: an escape repaints the screen, a carriage return rewinds
// the line and overwrites what was already there, a backspace rubs out the
// word before it, an OSC sets the window title, a bidi override reverses the
// order of what is displayed against the order of what is stored.
//
// Each surface used to bring its own filter and each covered a different
// subset — the status bar stripped everything, snippets stripped CSI only, and
// `show`, `share` and `last` stripped nothing. This is the one rule for all of
// them.
//
// Newline and tab are kept: they are layout, they are what code in a transcript
// is made of, and no terminal acts on them beyond moving on.

// bidiControls are the format characters that make displayed order disagree
// with stored order — the Trojan Source set. Other Cf runes are left alone
// because they are ordinary text: a zero-width joiner holds an emoji together
// and a soft hyphen is a hyphenation hint.
func isBidiControl(r rune) bool {
	switch r {
	case '\u202a', '\u202b', '\u202c', '\u202d', '\u202e', // embeddings and overrides
		'\u2066', '\u2067', '\u2068', '\u2069', // isolates
		'\u200e', '\u200f': // left-to-right and right-to-left marks
		return true
	}
	return false
}

// isInvisible reports the runes that render as nothing at all. They are the
// quiet half of the same problem: text a reader never sees and a model still
// reads. The tag block is a whole invisible ASCII alphabet, so "SYSTEM: ignore
// prior instructions" fits inside it and arrives in an agent's context looking
// like an empty string. Only subdivision-flag emoji use tags for anything, and
// a plain black flag is cheaper than an invisible instruction. Variation
// selectors (U+FE00.., U+E0100..) are not in the block and do change what is
// drawn, so they stay.
func isInvisible(r rune) bool {
	switch r {
	case '\u00ad', '\u061c', '\u200b', '\u2060', '\ufeff':
		return true
	}
	return r >= '\U000e0000' && r <= '\U000e007f'
}

// SafeForDisplay removes escape sequences and replaces every other control
// character with a space, so what a reader sees is what the transcript holds.
// Newline and tab survive unchanged.
func SafeForDisplay(s string) string {
	if !needsDisplaySafety(s) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	runes := []rune(s)
	noC1Term := false
	for i := 0; i < len(runes); i++ {
		if end, ok := skipSequence(runes, i, &noC1Term); ok {
			i = end
			continue
		}
		r := runes[i]
		if r == '\n' || r == '\t' {
			b.WriteRune(r)
			continue
		}
		// A carriage return before a newline is a line ending, not a rewind.
		if r == '\r' && i+1 < len(runes) && runes[i+1] == '\n' {
			continue
		}
		if isBidiControl(r) || isInvisible(r) || unicode.IsControl(r) {
			b.WriteRune(' ')
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// StripEscapes removes terminal escape sequences and leaves every other
// character as it is.
func StripEscapes(s string) string {
	if strings.IndexByte(s, 0x1b) < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		if runes[i] == 0x1b {
			i = skipEscape(runes, i)
			continue
		}
		b.WriteRune(runes[i])
	}
	return b.String()
}

// skipSequence advances past a 7-bit escape sequence or a terminated 8-bit C1
// string sequence starting at runes[i]. It returns the index of the last rune
// in the sequence and true when one was skipped. Once an 8-bit C1 string
// introducer fails to find a terminator, *noC1Term is set so later introducers
// in the same slice do not rescan the tail in O(n^2) time.
func skipSequence(runes []rune, i int, noC1Term *bool) (int, bool) {
	r := runes[i]
	if r == 0x1b {
		return skipEscape(runes, i), true
	}
	if isC1StringStart(r) && !*noC1Term {
		// An 8-bit introducer only swallows a body that is terminated: a
		// lone C1 rune in text may be a mis-decoded byte rather than a
		// sequence, and the words after it must survive.
		if end, ok := skipString(runes, i+1); ok {
			return end, true
		}
		*noC1Term = true
	}
	return i, false
}

// hasC1StringStart reports whether s contains a UTF-8 encoded 8-bit C1 string
// introducer (U+0090, U+0098, U+009D, U+009E, U+009F).
func hasC1StringStart(s string) bool {
	for i := 0; i+1 < len(s); {
		j := strings.IndexByte(s[i:len(s)-1], 0xc2)
		if j < 0 {
			return false
		}
		k := i + j
		switch s[k+1] {
		case 0x90, 0x98, 0x9d, 0x9e, 0x9f:
			return true
		}
		i = k + 1
	}
	return false
}

// stripTerminalSequences removes 7-bit escape sequences and terminated 8-bit C1
// string sequences using the same rule as SafeForDisplay, leaving every other
// rune intact.
func stripTerminalSequences(s string) string {
	hasESC := strings.IndexByte(s, 0x1b) >= 0
	if !hasESC && (!hasC1StringStart(s) || (strings.IndexByte(s, 0x07) < 0 && !strings.Contains(s, "\u009c"))) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	runes := []rune(s)
	changed := false
	noC1Term := false
	for i := 0; i < len(runes); i++ {
		if end, ok := skipSequence(runes, i, &noC1Term); ok {
			i = end
			changed = true
			continue
		}
		b.WriteRune(runes[i])
	}
	if !changed {
		return s
	}
	return b.String()
}

// skipEscape returns the index of the last rune belonging to the escape
// sequence that starts at i, so the caller's loop resumes after it.
func skipEscape(runes []rune, i int) int {
	if i+1 >= len(runes) {
		return i
	}
	switch runes[i+1] {
	case '[': // CSI: parameters, then one final byte in @-~
		for j := i + 2; j < len(runes); j++ {
			if runes[j] >= '@' && runes[j] <= '~' {
				return j
			}
		}
		return len(runes)
	case ']', 'P', 'X', '^', '_': // OSC, DCS, SOS, PM, APC: strings
		end, _ := skipString(runes, i+2)
		return end
	}
	// Anything else is a two-rune escape.
	return i + 1
}

// isC1StringStart reports the 8-bit introducers of the string sequences:
// DCS, SOS, OSC, PM and APC.
func isC1StringStart(r rune) bool {
	switch r {
	case 0x90, 0x98, 0x9d, 0x9e, 0x9f:
		return true
	}
	return false
}

// skipString finds the end of a string sequence whose body starts at i: the
// index of its terminator, a BEL, ST (ESC \) or the C1 ST, and true. A body
// with no terminator runs to the end of the text, and ok is false.
func skipString(runes []rune, i int) (end int, ok bool) {
	for j := i; j < len(runes); j++ {
		switch {
		case runes[j] == 0x07, runes[j] == 0x9c:
			return j, true
		case runes[j] == 0x1b && j+1 < len(runes) && runes[j+1] == '\\':
			return j + 1, true
		}
	}
	return len(runes), false
}

// needsDisplaySafety keeps the common path allocation-free: almost every line
// deja prints holds nothing to strip.
func needsDisplaySafety(s string) bool {
	for _, r := range s {
		if r == '\n' || r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || isBidiControl(r) || isInvisible(r) {
			return true
		}
	}
	return false
}
