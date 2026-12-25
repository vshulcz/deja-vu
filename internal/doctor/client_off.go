package doctor

import (
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// GeminiExtensionEnabled applies gemini's override rules to dir: `!` disables,
// a trailing `*` takes the subdirectories too, the last match wins.
func GeminiExtensionEnabled(rules []string, dir string) bool {
	slashed := func(s string) string {
		s = strings.ReplaceAll(s, `\`, "/")
		if !strings.HasPrefix(s, "/") {
			s = "/" + s
		}
		if !strings.HasSuffix(s, "/") {
			s += "/"
		}
		return s
	}
	at := slashed(dir)
	enabled := true
	for _, rule := range rules {
		base, off := strings.CutPrefix(rule, "!")
		base, subdirs := strings.CutSuffix(base, "*")
		if subdirs && strings.HasPrefix(at, base) || !subdirs && at == base {
			enabled = !off
		}
	}
	return enabled
}

// PiExtensionExcluded is the entry in pi's `extensions` setting that turns
// deja's extension off, and "" when none does: `-path` excludes exactly and
// wins over everything, `+path` brings back what a `!glob` took. An entry
// written with Windows separators names the same file.
func PiExtensionExcluded(entries []string, dir string) string {
	rel := "extensions/deja.ts"
	slashed := func(s string) string { return strings.ReplaceAll(s, `\`, "/") }
	abs := slashed(filepath.Join(dir, "extensions", "deja.ts"))
	exact := func(s string) bool {
		s = strings.TrimPrefix(slashed(s), "./")
		return s == rel || path.Clean(s) == abs
	}
	glob := func(s string) bool {
		s = strings.TrimPrefix(slashed(s), "./")
		for _, p := range []string{rel, abs, "deja.ts"} {
			if ok, _ := path.Match(s, p); ok {
				return true
			}
		}
		return false
	}
	off, forced := "", false
	for _, e := range entries {
		switch {
		case strings.HasPrefix(e, "-") && exact(e[1:]):
			return e
		case strings.HasPrefix(e, "+") && exact(e[1:]):
			forced = true
		case strings.HasPrefix(e, "!") && glob(e[1:]):
			off = e
		}
	}
	if forced {
		return ""
	}
	return off
}

// ServerPatternMatch is qwen's matchesServerPattern and opencode's
// Wildcard.match: `*` any run, `?` one character, everything else literal.
// Only the last `*` is ever reopened, so a pattern full of them costs
// pattern times name rather than doubling with each one.
func ServerPatternMatch(pattern, name string) bool {
	p, n := 0, 0
	star, tried := -1, 0
	for n < len(name) {
		if p < len(pattern) && pattern[p] == '*' {
			star, tried = p, n
			p++
			continue
		}
		_, nw := utf8.DecodeRuneInString(name[n:])
		if p < len(pattern) {
			// Compared as bytes: two different broken bytes both decode to
			// U+FFFD.
			_, pw := utf8.DecodeRuneInString(pattern[p:])
			if pattern[p] == '?' || pattern[p:p+pw] == name[n:n+nw] {
				p += pw
				n += nw
				continue
			}
		}
		if star < 0 {
			return false
		}
		_, w := utf8.DecodeRuneInString(name[tried:])
		tried += w
		p, n = star+1, tried
	}
	return strings.Trim(pattern[p:], "*") == ""
}

// YAMLOpenQuote is the quote a value starts and does not close on its line,
// 0 when it closes or is not quoted.
func YAMLOpenQuote(v string) byte {
	if v == "" || v[0] != '"' && v[0] != '\'' {
		return 0
	}
	if YAMLQuoteEnd(v[1:], v[0]) >= 0 {
		return 0
	}
	return v[0]
}

// YAMLQuoteEnd is the index of the quote that closes a scalar in s, or -1: a
// `"` not escaped by a backslash, a `'` not doubled.
func YAMLQuoteEnd(s string, quote byte) int {
	for i := 0; i < len(s); i++ {
		switch {
		case quote == '"' && s[i] == '\\':
			i++
		case s[i] == quote && quote == '\'' && i+1 < len(s) && s[i+1] == '\'':
			i++
		case s[i] == quote:
			return i
		}
	}
	return -1
}

// TOMLCodeLines is text's lines with those inside a multi-line string
// blanked, so a line of a string never reads as a key or a table. The scan is
// per character: a triple quote inside a one-line string or a literal, or an
// escaped quote in a basic multi-line string, opens nothing. Counting
// delimiters per line took any of them for an opening, blanked the file from
// there on, and install could no longer see deja's own table (#5158).
func TOMLCodeLines(text string) []string {
	lines := strings.Split(text, "\n")
	open := ""
	for i, line := range lines {
		was := open
		open = TOMLStringOpenAfter(line, open)
		if was != "" {
			lines[i] = ""
		}
	}
	return lines
}

// TOMLStringOpenAfter says which multi-line delimiter is still open at the end
// of line, given the one open at its start.
func TOMLStringOpenAfter(line, open string) string {
	for i := 0; i < len(line); {
		switch {
		case open == `"""`:
			if line[i] == '\\' {
				i += 2
				continue
			}
			if strings.HasPrefix(line[i:], `"""`) {
				// Up to two more quotes may end the string's content.
				i += 3
				for extra := 0; extra < 2 && i < len(line) && line[i] == '"'; extra++ {
					i++
				}
				open = ""
				continue
			}
			i++
		case open == "'''":
			j := strings.Index(line[i:], "'''")
			if j < 0 {
				return open
			}
			i += j + 3
			for extra := 0; extra < 2 && i < len(line) && line[i] == '\''; extra++ {
				i++
			}
			open = ""
		case strings.HasPrefix(line[i:], `"""`):
			open = `"""`
			i += 3
		case strings.HasPrefix(line[i:], "'''"):
			open = "'''"
			i += 3
		case line[i] == '#':
			return ""
		case line[i] == '"':
			i++
			for i < len(line) && line[i] != '"' {
				if line[i] == '\\' {
					i++
				}
				i++
			}
			i++
		case line[i] == '\'':
			j := strings.IndexByte(line[i+1:], '\'')
			if j < 0 {
				return ""
			}
			i += j + 2
		default:
			i++
		}
	}
	return open
}
