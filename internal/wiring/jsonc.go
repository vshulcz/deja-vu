package wiring

import "strings"

// JSONCCodeOf returns the code a parser reads on one line, whether the line
// leaves a /* ... */ block open, and the offset where that code ends.
func JSONCCodeOf(line string, inBlock bool) (code string, stillInBlock bool, end int) {
	var b strings.Builder
	inString, escaped := false, false
	end = 0
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inBlock {
			if c == '*' && i+1 < len(line) && line[i+1] == '/' {
				inBlock, i = false, i+1
			}
			continue
		}
		switch {
		case escaped:
			escaped = false
		case c == '\\' && inString:
			escaped = true
		case c == '"':
			inString = !inString
		case !inString && c == '/' && i+1 < len(line) && line[i+1] == '/':
			return strings.TrimSpace(b.String()), false, end
		case !inString && c == '/' && i+1 < len(line) && line[i+1] == '*':
			inBlock, i = true, i+1
			continue
		}
		b.WriteByte(c)
		if c != ' ' && c != '\t' && c != '\r' {
			end = i + 1
		}
	}
	return strings.TrimSpace(b.String()), inBlock, end
}

// JSONCFirstCodeLine finds the first line of a JSONC block that a parser would
// read as code, or -1 if none exists.
func JSONCFirstCodeLine(body []string) int {
	inBlock := false
	for i, line := range body {
		c, nextBlock, _ := JSONCCodeOf(line, inBlock)
		inBlock = nextBlock
		if c != "" {
			return i
		}
	}
	return -1
}

// JSONCLineOpensInBlock reports whether line i starts inside a /* ... */ comment.
func JSONCLineOpensInBlock(body []string, i int) bool {
	inBlock := false
	for j := range i {
		_, inBlock, _ = JSONCCodeOf(body[j], inBlock)
	}
	return inBlock
}

// JSONCBlockCommentStart returns the line that opens the block comment line i
// starts inside.
func JSONCBlockCommentStart(body []string, i int) int {
	for j := i - 1; j >= 0; j-- {
		if !JSONCLineOpensInBlock(body, j) {
			return j
		}
	}
	return 0
}

// JSONCCommentAbove walks back from line i over any leading // comment lines.
func JSONCCommentAbove(body []string, i int) int {
	opensInBlock := make([]bool, len(body))
	inBlock := false
	for j, line := range body {
		opensInBlock[j] = inBlock
		_, inBlock, _ = JSONCCodeOf(line, inBlock)
	}
	for i > 0 && !opensInBlock[i-1] && strings.HasPrefix(strings.TrimSpace(body[i-1]), "//") {
		i--
	}
	return i
}

// JSONCLastCodeLine finds the last line of a JSONC block containing code, along
// with the byte offset where the code ends and the trimmed code text.
func JSONCLastCodeLine(body []string) (idx, end int, code string) {
	idx = -1
	inBlock := false
	for i, line := range body {
		c, nextBlock, e := JSONCCodeOf(line, inBlock)
		if c != "" {
			idx, end, code = i, e, c
		}
		inBlock = nextBlock
	}
	return idx, end, code
}

// MatchingBrace returns the index of the '}' matching the '{' at open, or -1.
func MatchingBrace(line string, open int) int {
	if open < 0 || open >= len(line) || line[open] != '{' {
		return -1
	}
	depth, inString, escaped := 0, false, false
	for i := open; i < len(line); i++ {
		switch c := line[i]; {
		case escaped:
			escaped = false
		case c == '\\' && inString:
			escaped = true
		case c == '"':
			inString = !inString
		case inString:
		case c == '{':
			depth++
		case c == '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// BraceOutsideString returns the index of the first want byte outside a JSON
// string literal, or -1.
func BraceOutsideString(line string, want byte) int {
	inString, escaped := false, false
	for i := range len(line) {
		switch c := line[i]; {
		case escaped:
			escaped = false
		case c == '\\' && inString:
			escaped = true
		case c == '"':
			inString = !inString
		case inString:
		case c == want:
			return i
		}
	}
	return -1
}

// JSONCBraceDelta returns the net '{' minus '}' count outside strings in code.
func JSONCBraceDelta(code string) int {
	depth := 0
	inString, escaped := false, false
	for i := range len(code) {
		switch c := code[i]; {
		case escaped:
			escaped = false
		case c == '\\' && inString:
			escaped = true
		case c == '"':
			inString = !inString
		case inString:
		case c == '{':
			depth++
		case c == '}':
			depth--
		}
	}
	return depth
}

// OpenInlineBlock expands a single-line `"key": { ... }` JSONC object into
// multiple lines so line-based entry editors can insert or remove entries.
func OpenInlineBlock(lines []string, key string) ([]string, bool) {
	inBlock := false
	for i, l := range lines {
		code, next, _ := JSONCCodeOf(l, inBlock)
		inBlock = next
		if !strings.Contains(code, `"`+key+`"`) || !strings.Contains(code, "{") {
			continue
		}
		if JSONCBraceDelta(code) > 0 {
			open := BraceOutsideString(l, '{')
			if open < 0 {
				return lines, false
			}
			codeOpen := BraceOutsideString(code, '{')
			if codeOpen < 0 || strings.TrimSpace(code[codeOpen+1:]) == "" {
				return lines, true
			}
			rest := strings.TrimSpace(l[open+1:])
			if strings.TrimSpace(code) != strings.TrimSpace(l) {
				return lines, false
			}
			indent := l[:len(l)-len(strings.TrimLeft(l, " \t"))]
			out := append([]string{}, lines[:i]...)
			out = append(out, l[:open+1], indent+"  "+rest)
			return append(out, lines[i+1:]...), true
		}
		if strings.TrimSpace(code) != strings.TrimSpace(l) {
			return lines, false
		}
		open := BraceOutsideString(l, '{')
		end := MatchingBrace(l, open)
		if open < 0 || end < 0 {
			return lines, false
		}
		indent := l[:len(l)-len(strings.TrimLeft(l, " \t"))]
		inner := strings.TrimSpace(l[open+1 : end])
		out := append([]string{}, lines[:i]...)
		out = append(out, l[:open+1])
		if inner != "" {
			out = append(out, indent+"  "+inner)
		}
		out = append(out, indent+l[end:])
		return append(out, lines[i+1:]...), true
	}
	return lines, true
}
