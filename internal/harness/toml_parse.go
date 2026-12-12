package harness

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type tomlBlock struct {
	headerPath []string
	arrayTable bool
	start      int
	startLine  int
	bodyStart  int
	bodyEnd    int
	body       string
}

func (b tomlBlock) entryKey() string {
	if len(b.headerPath) == 0 {
		return ""
	}
	return b.headerPath[len(b.headerPath)-1]
}

func (b tomlBlock) disabledFlags() []string {
	kv := parseTOMLBlockKV(b.body)
	var flags []string
	if strings.EqualFold(kv["enabled"], "false") {
		flags = append(flags, "enabled")
	}
	if strings.EqualFold(kv["disabled"], "true") {
		flags = append(flags, "disabled")
	}
	return flags
}

func validateTOMLSyntaxAndArrayConflict(s string, targetSegs []string) error {
	if err := checkTOMLHeadersClosed(s); err != nil {
		return err
	}
	blocks := parseTOMLBlocks(s)
	hdr := formatTOMLHeader(targetSegs)
	for _, b := range blocks {
		if b.arrayTable && tomlPathHasPrefix(targetSegs, b.headerPath) {
			return fmt.Errorf(
				"line %d declares %s as an array of tables, and the %s table deja adds would define it twice — write it as %s tables or add deja by hand",
				b.startLine, strings.Join(b.headerPath, "."), hdr, hdr,
			)
		}
	}
	return nil
}

func validateTOMLForWire(s string, targetSegs []string) error {
	if err := validateTOMLSyntaxAndArrayConflict(s, targetSegs); err != nil {
		return err
	}
	return checkTOMLInlineConflict(s, targetSegs)
}

func checkTOMLHeadersClosed(s string) error {
	lines := strings.Split(s, "\n")
	inStr := byte(0)
	triple := false
	for idx, line := range lines {
		if inStr == 0 {
			rawTrim := strings.TrimSpace(line)
			if strings.HasPrefix(rawTrim, "[") {
				clean := strings.TrimSpace(stripTOMLComment(line))
				_, _, ok := parseTOMLHeaderLine(clean)
				if !strings.HasSuffix(clean, "]") || !ok {
					return fmt.Errorf("line %d is a table header that never closes: %s", idx+1, rawTrim)
				}
			}
		}
		inStr, triple = advanceTOMLStringState(line, inStr, triple)
	}
	if inStr != 0 {
		return errors.New("unclosed multi-line string in TOML file")
	}
	return nil
}

func checkTOMLInlineConflict(s string, targetSegs []string) error {
	var curTable []string
	lines := strings.Split(s, "\n")
	inStr := byte(0)
	triple := false
	hdr := formatTOMLHeader(targetSegs)
	for idx, line := range lines {
		if inStr == 0 {
			clean := strings.TrimSpace(stripTOMLComment(line))
			if clean == "" {
				inStr, triple = advanceTOMLStringState(line, inStr, triple)
				continue
			}
			if strings.HasPrefix(clean, "[") {
				if segs, _, ok := parseTOMLHeaderLine(clean); ok {
					curTable = segs
				}
			} else if !tomlPathHasPrefix(curTable, targetSegs) {
				if key, _, ok := splitTOMLKeyVal(clean); ok {
					keySegs := parseTOMLDottedKey(key)
					if len(keySegs) == 0 {
						continue
					}
					fullSegs := append(append([]string(nil), curTable...), keySegs...)
					if tomlPathHasPrefix(targetSegs, fullSegs) || tomlPathHasPrefix(fullSegs, targetSegs) {
						return fmt.Errorf(
							"line %d sets %s inline, and the %s table deja adds would define it twice — write it as %s tables or add deja by hand",
							idx+1, strings.Join(fullSegs, "."), hdr, hdr,
						)
					}
				}
			}
		}
		inStr, triple = advanceTOMLStringState(line, inStr, triple)
	}
	return nil
}

func parseTOMLBlocks(s string) []tomlBlock {
	var out []tomlBlock
	offset := 0
	inStr := byte(0)
	triple := false
	lines := strings.SplitAfter(s, "\n")
	for lineIdx, rawLine := range lines {
		lineLen := len(rawLine)
		if inStr == 0 {
			clean := strings.TrimSpace(stripTOMLComment(strings.TrimRight(rawLine, "\r\n")))
			if strings.HasPrefix(clean, "[") {
				if segs, isArr, ok := parseTOMLHeaderLine(clean); ok {
					if len(out) > 0 {
						out[len(out)-1].bodyEnd = offset
						out[len(out)-1].body = s[out[len(out)-1].bodyStart:offset]
					}
					out = append(out, tomlBlock{
						headerPath: segs,
						arrayTable: isArr,
						start:      offset,
						startLine:  lineIdx + 1,
						bodyStart:  offset + lineLen,
					})
				}
			}
		}
		inStr, triple = advanceTOMLStringState(strings.TrimRight(rawLine, "\r\n"), inStr, triple)
		offset += lineLen
	}
	if len(out) > 0 {
		out[len(out)-1].bodyEnd = len(s)
		out[len(out)-1].body = s[out[len(out)-1].bodyStart:]
	}
	return out
}

func parseTOMLHeaderLine(trimmed string) ([]string, bool, bool) {
	if strings.HasPrefix(trimmed, "[[") {
		if !strings.HasSuffix(trimmed, "]]") || len(trimmed) < 4 {
			return nil, true, false
		}
		segs := parseTOMLDottedKey(strings.TrimSpace(trimmed[2 : len(trimmed)-2]))
		return segs, true, len(segs) > 0
	}
	if !strings.HasPrefix(trimmed, "[") || !strings.HasSuffix(trimmed, "]") || len(trimmed) < 2 {
		return nil, false, false
	}
	segs := parseTOMLDottedKey(strings.TrimSpace(trimmed[1 : len(trimmed)-1]))
	return segs, false, len(segs) > 0
}

// isTOMLBareKeyChar reports whether c is a valid TOML bare-key character
// (ASCII letter, digit, underscore, or hyphen per the TOML spec).
func isTOMLBareKeyChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
}

// parseTOMLDottedKey parses a TOML dotted key and returns its segments.
// Returns nil on any syntax error.
//
// Validation enforced:
//   - Bare key characters are restricted to [a-zA-Z0-9_-].
//   - After a quoted segment closes, the next non-whitespace character must be
//     '.' (another segment follows) or end-of-string; e.g. "a""b" and "a"b are
//     both rejected.
func parseTOMLDottedKey(raw string) []string {
	var segs []string
	var cur strings.Builder
	inQuote := byte(0)
	escaped := false
	afterSeg := false // true once a quoted segment has just been completed
	i := 0
	for i < len(raw) {
		c := raw[i]
		if inQuote != 0 {
			if inQuote == '"' && !escaped && c == '\\' {
				escaped = true
				cur.WriteByte(c)
				i++
				continue
			}
			if c == inQuote && !escaped {
				s := cur.String()
				if c == '"' {
					uq, ok := unescapeTOMLBasicString(s)
					if !ok {
						return nil // invalid escape sequence in quoted key
					}
					s = uq
				}
				inQuote = 0
				segs = append(segs, s)
				cur.Reset()
				afterSeg = true
				i++
				// After a quoted segment, the next non-whitespace must be '.' or end.
				j := i
				for j < len(raw) && (raw[j] == ' ' || raw[j] == '\t') {
					j++
				}
				if j >= len(raw) {
					return segs
				}
				if raw[j] == '.' {
					i = j + 1
					afterSeg = false
					// Guard against trailing dot.
					k := i
					for k < len(raw) && (raw[k] == ' ' || raw[k] == '\t') {
						k++
					}
					if k >= len(raw) {
						return nil // trailing dot
					}
					continue
				}
				return nil // invalid character after quoted segment (e.g. "a""b" or "a"b)
			}
			escaped = false
			cur.WriteByte(c)
			i++
			continue
		}
		if c == '"' || c == '\'' {
			if cur.Len() > 0 {
				return nil // bare prefix before opening quote (e.g. a"b" is invalid)
			}
			inQuote = c
			cur.Reset()
			i++
			continue
		}
		if c == '.' {
			p := strings.TrimSpace(cur.String())
			if p == "" && !afterSeg {
				return nil // empty segment (leading or consecutive dot)
			}
			if p != "" {
				segs = append(segs, p)
			}
			cur.Reset()
			afterSeg = false
			i++
			continue
		}
		// Whitespace is allowed around dots between segments.
		if c == ' ' || c == '\t' {
			if cur.Len() > 0 {
				// Whitespace after a bare segment: peek ahead for '.' or end.
				j := i
				for j < len(raw) && (raw[j] == ' ' || raw[j] == '\t') {
					j++
				}
				if j >= len(raw) {
					segs = append(segs, cur.String())
					return segs
				}
				if raw[j] == '.' {
					segs = append(segs, cur.String())
					cur.Reset()
					afterSeg = false
					i = j + 1
					continue
				}
				return nil // invalid character after bare segment
			}
			// Leading whitespace or whitespace after a dot - skip.
			i++
			continue
		}
		if !isTOMLBareKeyChar(c) {
			return nil // invalid bare key character
		}
		afterSeg = false
		cur.WriteByte(c)
		i++
	}
	if inQuote != 0 {
		return nil // unterminated quoted key
	}
	if p := cur.String(); p != "" {
		segs = append(segs, p)
		return segs
	}
	if len(segs) > 0 && !afterSeg {
		return nil // trailing dot
	}
	return segs
}

// unescapeTOMLBasicString processes TOML escape sequences in the raw content of
// a double-quoted basic string (the caller strips the surrounding quotes first).
// Returns ("", false) for any unrecognised or malformed escape sequence, and
// also for Unicode code points that are surrogates or above MaxRune.
func unescapeTOMLBasicString(s string) (string, bool) {
	if !strings.ContainsRune(s, '\\') {
		return s, true
	}
	var b strings.Builder
	i := 0
	for i < len(s) {
		c := s[i]
		if c != '\\' {
			b.WriteByte(c)
			i++
			continue
		}
		if i+1 >= len(s) {
			return "", false
		}
		i++
		switch s[i] {
		case 'b':
			b.WriteByte('\b')
		case 't':
			b.WriteByte('\t')
		case 'n':
			b.WriteByte('\n')
		case 'f':
			b.WriteByte('\f')
		case 'r':
			b.WriteByte('\r')
		case '"':
			b.WriteByte('"')
		case '\\':
			b.WriteByte('\\')
		case 'e': // TOML 1.1 escape character (U+001B)
			b.WriteByte(0x1B)
		case 'u':
			if i+4 >= len(s) {
				return "", false
			}
			r, err := strconv.ParseUint(s[i+1:i+5], 16, 32)
			if err != nil {
				return "", false
			}
			if r > uint64(unicode.MaxRune) || !utf8.ValidRune(rune(r)) {
				return "", false
			}
			b.WriteRune(rune(r))
			i += 4
		case 'U':
			if i+8 >= len(s) {
				return "", false
			}
			r, err := strconv.ParseUint(s[i+1:i+9], 16, 32)
			if err != nil {
				return "", false
			}
			if r > uint64(unicode.MaxRune) || !utf8.ValidRune(rune(r)) {
				return "", false
			}
			b.WriteRune(rune(r))
			i += 8
		default:
			return "", false // unknown escape sequence
		}
		i++
	}
	return b.String(), true
}

func tomlPathEquals(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func tomlPathHasPrefix(path, prefix []string) bool {
	if len(path) < len(prefix) {
		return false
	}
	return tomlPathEquals(path[:len(prefix)], prefix)
}

func parseTOMLBlockKV(body string) map[string]string {
	kv := map[string]string{}
	lines := strings.Split(body, "\n")
	for i := 0; i < len(lines); i++ {
		clean := strings.TrimSpace(stripTOMLComment(lines[i]))
		if clean == "" {
			continue
		}
		k, v, ok := splitTOMLKeyVal(clean)
		if !ok {
			continue
		}
		for strings.HasPrefix(strings.TrimSpace(v), "[") && bracketDepth(v) > 0 && i+1 < len(lines) {
			i++
			v += "\n" + stripTOMLComment(lines[i])
		}
		kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return kv
}

func parseTOMLStringArray(raw string) []string {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "[") || !strings.HasSuffix(raw, "]") {
		return nil
	}
	inner := raw[1 : len(raw)-1]
	var out []string
	i := 0
	for i < len(inner) {
		for i < len(inner) && (inner[i] == ' ' || inner[i] == '\t' || inner[i] == '\n' || inner[i] == '\r' || inner[i] == ',') {
			i++
		}
		if i >= len(inner) {
			break
		}
		q := inner[i]
		if q != '"' && q != '\'' {
			for i < len(inner) && inner[i] != ',' {
				i++
			}
			continue
		}
		j := i + 1
		escaped := false
		for j < len(inner) {
			if q == '"' && !escaped && inner[j] == '\\' {
				escaped = true
				j++
				continue
			}
			if inner[j] == q && !escaped {
				j++
				break
			}
			escaped = false
			j++
		}
		out = append(out, unquoteTOMLString(inner[i:j]))
		i = j
	}
	return out
}

func unquoteTOMLString(raw string) string {
	raw = strings.TrimSpace(raw)
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		if uq, err := strconv.Unquote(raw); err == nil {
			return uq
		}
		return raw[1 : len(raw)-1]
	}
	if len(raw) >= 2 && raw[0] == '\'' && raw[len(raw)-1] == '\'' {
		return raw[1 : len(raw)-1]
	}
	return ""
}

func splitTOMLKeyVal(clean string) (string, string, bool) {
	inQuote := byte(0)
	escaped := false
	for i := range len(clean) {
		c := clean[i]
		if inQuote != 0 {
			if inQuote == '"' && !escaped && c == '\\' {
				escaped = true
				continue
			}
			if c == inQuote && !escaped {
				inQuote = 0
			}
			escaped = false
			continue
		}
		if c == '"' || c == '\'' {
			inQuote = c
			continue
		}
		if c == '=' {
			return strings.TrimSpace(clean[:i]), strings.TrimSpace(clean[i+1:]), true
		}
	}
	return "", "", false
}

func stripTOMLComment(line string) string {
	inQuote := byte(0)
	escaped := false
	for i := range len(line) {
		c := line[i]
		if inQuote != 0 {
			if inQuote == '"' && !escaped && c == '\\' {
				escaped = true
				continue
			}
			if c == inQuote && !escaped {
				inQuote = 0
			}
			escaped = false
			continue
		}
		if c == '"' || c == '\'' {
			inQuote = c
			continue
		}
		if c == '#' {
			return line[:i]
		}
	}
	return line
}

func bracketDepth(s string) int {
	depth := 0
	inQuote := byte(0)
	escaped := false
	for i := range len(s) {
		c := s[i]
		if inQuote != 0 {
			if inQuote == '"' && !escaped && c == '\\' {
				escaped = true
				continue
			}
			if c == inQuote && !escaped {
				inQuote = 0
			}
			escaped = false
			continue
		}
		if c == '"' || c == '\'' {
			inQuote = c
			continue
		}
		switch c {
		case '[':
			depth++
		case ']':
			depth--
		}
	}
	return depth
}

func advanceTOMLStringState(line string, inStr byte, triple bool) (byte, bool) {
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inStr != 0 {
			if inStr == '"' && !escaped && c == '\\' {
				escaped = true
				continue
			}
			if triple && i+2 < len(line) && line[i] == inStr && line[i+1] == inStr && line[i+2] == inStr && !escaped {
				inStr = 0
				triple = false
				i += 2
				continue
			}
			if !triple && c == inStr && !escaped {
				inStr = 0
			}
			escaped = false
			continue
		}
		if c == '#' {
			break
		}
		if c == '"' || c == '\'' {
			if i+2 < len(line) && line[i+1] == c && line[i+2] == c {
				inStr = c
				triple = true
				i += 2
				continue
			}
			inStr = c
			triple = false
		}
	}
	if !triple {
		inStr = 0
	}
	return inStr, triple
}
