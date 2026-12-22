package wiring

import (
	"fmt"
	"strconv"
	"strings"
)

// TOMLMCPBlock describes an [mcp_servers.<key>] table span in a TOML file.
type TOMLMCPBlock struct {
	Key   string
	Start int
	End   int
}

// TOMLStringArray formats xs as a TOML inline array of quoted strings.
func TOMLStringArray(xs []string) string {
	quoted := make([]string, len(xs))
	for i, x := range xs {
		quoted[i] = fmt.Sprintf("%q", x)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// TOMLHeadersClose verifies that every table header line in text closes with ']'.
func TOMLHeadersClose(text string, codeLines func(string) []string, stripComment func(string) string) error {
	for i, line := range codeLines(text) {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, "[") {
			continue
		}
		t = stripComment(t)
		if !strings.HasSuffix(t, "]") {
			return fmt.Errorf("line %d is a table header that never closes: %s", i+1, strings.TrimSpace(line))
		}
	}
	return nil
}

// TOMLInlineKey refuses a TOML file that defines header or a parent table inline
// or as an array of tables when deja needs to append a plain table.
func TOMLInlineKey(text, header string, codeLines func(string) []string, stripComment func(string) string) error {
	want := TOMLKeyPath(strings.Trim(header, "[]"))
	wantArray := strings.HasPrefix(header, "[[")
	table := []string(nil)
	for i, line := range codeLines(text) {
		code := stripComment(line)
		if strings.HasPrefix(code, "[") && strings.HasSuffix(code, "]") {
			table = TOMLKeyPath(strings.Trim(code, "[]"))
			if strings.HasPrefix(code, "[[") && !wantArray && TOMLPathHasPrefix(want, table) {
				return fmt.Errorf("line %d declares %s as an array of tables, and the %s table deja adds would define it twice — write it as %s tables or add deja by hand", i+1, strings.Join(table, "."), header, header)
			}
			continue
		}
		k, _, ok := strings.Cut(code, "=")
		if !ok || TOMLPathHasPrefix(table, want) {
			continue
		}
		path := append(append([]string(nil), table...), TOMLKeyPath(k)...)
		if TOMLPathHasPrefix(want, path) || TOMLPathHasPrefix(path, want) {
			return fmt.Errorf("line %d sets %s inline, and the %s table deja adds would define it twice — write it as %s tables or add deja by hand", i+1, strings.Join(path, "."), header, header)
		}
	}
	return nil
}

// TOMLKeyPath splits a dotted TOML key into unquoted path segments.
func TOMLKeyPath(k string) []string {
	var out []string
	var part strings.Builder
	var quote byte
	flush := func() {
		p := strings.TrimSpace(part.String())
		if len(p) >= 2 && p[0] == '"' && p[len(p)-1] == '"' {
			if u, err := strconv.Unquote(p); err == nil {
				p = u
			}
		} else {
			p = strings.Trim(p, `"'`)
		}
		out = append(out, p)
		part.Reset()
	}
	for i := 0; i < len(k); i++ {
		c := k[i]
		switch {
		case quote != 0:
			if quote == '"' && c == '\\' && i+1 < len(k) {
				part.WriteByte(c)
				i++
				c = k[i]
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '.':
			flush()
			continue
		}
		part.WriteByte(c)
	}
	flush()
	return out
}

// TOMLPathHasPrefix reports whether path starts with prefix.
func TOMLPathHasPrefix(path, prefix []string) bool {
	if len(path) < len(prefix) {
		return false
	}
	for i := range prefix {
		if path[i] != prefix[i] {
			return false
		}
	}
	return true
}

// TOMLMCPHeader parses an [mcp_servers.<name>] header line and returns its key.
func TOMLMCPHeader(line string, stripComment func(string) string) (string, bool) {
	line = stripComment(line)
	if !strings.HasPrefix(line, "[") || strings.HasPrefix(line, "[[") || !strings.HasSuffix(line, "]") {
		return "", false
	}
	path := TOMLKeyPath(line[1 : len(line)-1])
	if len(path) < 2 || path[0] != "mcp_servers" {
		return "", false
	}
	parts := make([]string, 0, len(path)-1)
	for _, p := range path[1:] {
		if p == "" {
			return "", false
		}
		if strings.ContainsAny(p, ".[]") {
			p = strconv.Quote(p)
		}
		parts = append(parts, p)
	}
	return strings.Join(parts, "."), true
}

// TOMLBlockOwnedBy reports whether a found TOML MCP table key is owned by key
// (either exact match or a sub-table such as key.env).
func TOMLBlockOwnedBy(found, key string) bool {
	return found == key || strings.HasPrefix(found, key+".")
}

// TOMLRecordedNames returns the block-added record keys for an adopted TOML
// MCP server key.
func TOMLRecordedNames(key string) []string {
	return []string{
		"mcp_servers." + QuoteTOMLMCPKey(key),
		"mcp_servers." + key,
	}
}

// QuoteTOMLMCPKey quotes k if it contains TOML key-path delimiters.
func QuoteTOMLMCPKey(k string) string {
	if strings.ContainsAny(k, ".[]") && !isQuotedTOMLKey(k) {
		return strconv.Quote(k)
	}
	return k
}

// UnquoteTOMLKey unquotes a basic or literal TOML key segment.
func UnquoteTOMLKey(k string) string {
	if u, err := strconv.Unquote(k); err == nil {
		return u
	}
	if len(k) >= 2 && k[0] == '\'' && k[len(k)-1] == '\'' {
		return k[1 : len(k)-1]
	}
	return k
}

func isQuotedTOMLKey(k string) bool {
	if len(k) < 2 {
		return false
	}
	return (k[0] == '"' && k[len(k)-1] == '"') || (k[0] == '\'' && k[len(k)-1] == '\'')
}
