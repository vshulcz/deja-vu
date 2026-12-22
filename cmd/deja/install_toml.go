package main

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/vshulcz/deja-vu/internal/harness"
	"github.com/vshulcz/deja-vu/internal/wiring"
)

func launchTOMLMCPSpec(name string, homeFn func() string) func(string) harness.Spec {
	return func(exe string) harness.Spec {
		cmd, args := exe, []string{"mcp"}
		if exe != "" {
			cmd, args = mcpLaunchCommandArgs(exe)
		}
		// No `type` key: codex picks stdio from `command`, and 0.163 warns that
		// `mcp_servers.deja.type` is a setting it does not know (#5590).
		return &harness.TOMLMCPSpec{
			HarnessName: name,
			Path:        filepath.Join(homeFn(), "config.toml"),
			BlockHeader: "[mcp_servers.deja]",
			Block:       fmt.Sprintf("[mcp_servers.deja]\ncommand = %q\nargs = %s\n", cmd, tomlStringArray(args)),
			// Codex asks before calling a tool that is not read-only, and
			// `codex exec` cancels what it would have to ask about. Grok Build
			// shares the TOML shape, not the per-tool approval keys.
			ApproveDejaTool: name == "codex",
		}
	}
}

func installCodex(exe string, uninstall bool) (installResult, error) {
	return wireRegisteredMCP("codex", exe, uninstall)
}

func tomlStringArray(xs []string) string {
	return wiring.TOMLStringArray(xs)
}

// installGrok wires the MCP server into Grok Build's config.toml.
// Same [mcp_servers.NAME] TOML shape as Codex; Grok's hook stdout is ignored
// on passive events, so MCP is the deepest integration available.
func installGrok(exe string, uninstall bool) (installResult, error) {
	if !uninstall {
		if err := grokPreflight(exe, false); err != nil {
			return installResult{}, err
		}
	}
	res, err := installGrokConfig(exe, uninstall)
	if err != nil {
		return res, err
	}
	// The other CLI sharing this directory reads a different file entirely.
	// Both go through wroteAll, so the pair is accounted for the way every
	// other target's pair is — including on a run that changes neither.
	user, uerr := installGrokUserSettings(exe, uninstall)
	if uerr != nil {
		return res, uerr
	}
	return wroteAll(res, user), nil
}

// installGrokConfig is Grok Build's half: [mcp_servers.deja] in config.toml.
func installGrokConfig(exe string, uninstall bool) (installResult, error) {
	return wireRegisteredMCP("grok", exe, uninstall)
}

func tomlHeadersClose(text string) error {
	return wiring.TOMLHeadersClose(text, tomlCodeLines, tomlCode)
}

func tomlInlineKey(text, header string) error {
	return wiring.TOMLInlineKey(text, header, tomlCodeLines, tomlCode)
}

func tomlKeyPath(k string) []string {
	return wiring.TOMLKeyPath(k)
}

func tomlPathHasPrefix(path, prefix []string) bool {
	return wiring.TOMLPathHasPrefix(path, prefix)
}

type tomlMCPBlock struct {
	key        string
	start, end int
}

// tomlMCPBlocks takes the file's text as read, not tomlCodeLines output: it
// blanks the lines of multi-line strings itself, and a second pass over text
// whose closing delimiters are already gone would read the rest as string.
func tomlMCPBlocks(s string) []tomlMCPBlock {
	lines := tomlCodeLines(s)
	var out []tomlMCPBlock
	for i, line := range lines {
		key, ok := tomlMCPHeader(line)
		if !ok {
			continue
		}
		end := len(lines)
		for j := i + 1; j < len(lines); j++ {
			if strings.HasPrefix(strings.TrimSpace(lines[j]), "[") {
				end = j
				break
			}
		}
		out = append(out, tomlMCPBlock{key: key, start: i, end: end})
	}
	return out
}

// tomlMCPHeader reads the key out of an `[mcp_servers.X]` line. Through
// tomlCode first: a header is as entitled to a trailing comment as a value
// line, and requiring the bracket to end the raw line dropped the whole block
// — install then appended the duplicate this change exists to stop.
//
// The header is read as a key path, so `[ mcp_servers.deja ]`, `[mcp_servers .
// deja]` and `[mcp_servers."deja"]` are all deja's: matching the literal
// `[mcp_servers.` prefix missed the spaced ones, install appended a second
// table, and codex refused the file as a duplicate key (#5159). A sub-table
// keeps its dotted tail (`deja.env`); a name with a dot of its own stays
// quoted, so it is never mistaken for one.
func tomlMCPHeader(line string) (string, bool) {
	line = tomlCode(line)
	if !strings.HasPrefix(line, "[") || strings.HasPrefix(line, "[[") || !strings.HasSuffix(line, "]") {
		return "", false
	}
	path := tomlKeyPath(line[1 : len(line)-1])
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

// tomlBlockRunsDeja is entryIsDejaServer for a [mcp_servers.X] table: deja as
// the command, or deja in the args beside `mcp`. A filesystem server serving
// ~/code/deja ends its args with the binary's name too, and was adopted and
// overwritten with deja's command (#4556).
func tomlBlockRunsDeja(lines []string, block tomlMCPBlock) bool {
	command, inArgs, hasArgs, mcp := false, false, false, false
	for i := block.start + 1; i < block.end; i++ {
		key, value, ok := tomlLineKeyValue(lines[i])
		if !ok {
			continue
		}
		switch key {
		case "command":
			for _, value := range tomlStringValues(value) {
				if commandIsDeja(value) {
					command = true
				}
			}
		case "args":
			hasArgs = true
			value, i = tomlArrayValue(lines, i, block.end, value)
			for _, value := range tomlStringValues(value) {
				inArgs = inArgs || commandIsDeja(value)
				mcp = mcp || value == "mcp"
			}
		}
	}
	return (command && (!hasArgs || mcp)) || (inArgs && mcp)
}

func tomlLineKeyValue(line string) (string, string, bool) {
	line = tomlCode(line)
	key, value, ok := strings.Cut(line, "=")
	if !ok {
		return "", "", false
	}
	key = strings.TrimSpace(key)
	if key == "" {
		return "", "", false
	}
	return key, strings.TrimSpace(value), true
}

// tomlCode strips a line's trailing comment without misreading a `#` inside a
// quoted value — a Windows path or an arg can carry one, and cutting there
// would hand back half a string.
func tomlCode(line string) string {
	var out strings.Builder
	var quote byte
	escaped := false
	for i := range len(line) {
		c := line[i]
		if quote != 0 {
			out.WriteByte(c)
			if quote == '"' && escaped {
				escaped = false
				continue
			}
			if quote == '"' && c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '#' {
			break
		}
		if c == '"' || c == '\'' {
			quote = c
		}
		out.WriteByte(c)
	}
	return strings.TrimSpace(out.String())
}

func tomlArrayValue(lines []string, start, end int, value string) (string, int) {
	depth := tomlArrayDelta(value)
	if depth <= 0 {
		return value, start
	}
	var out strings.Builder
	out.WriteString(value)
	i := start
	for i+1 < end && depth > 0 {
		i++
		line := tomlCode(lines[i])
		out.WriteByte('\n')
		out.WriteString(line)
		depth += tomlArrayDelta(line)
	}
	return out.String(), i
}

func tomlArrayDelta(s string) int {
	depth := 0
	var quote byte
	escaped := false
	for i := range len(s) {
		c := s[i]
		if quote != 0 {
			if quote == '"' && escaped {
				escaped = false
				continue
			}
			if quote == '"' && c == '\\' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '[':
			depth++
		case ']':
			depth--
		}
	}
	return depth
}

func tomlStringValues(s string) []string {
	var out []string
	for i := 0; i < len(s); i++ {
		quote := s[i]
		if quote != '"' && quote != '\'' {
			continue
		}
		start := i
		escaped := false
		for i++; i < len(s); i++ {
			c := s[i]
			if quote == '"' && escaped {
				escaped = false
				continue
			}
			if quote == '"' && c == '\\' {
				escaped = true
				continue
			}
			if c != quote {
				continue
			}
			if quote == '\'' {
				out = append(out, s[start+1:i])
			} else if value, err := strconv.Unquote(s[start : i+1]); err == nil {
				out = append(out, value)
			}
			break
		}
	}
	return out
}

// tomlRecordedNames is every name an install may have recorded for a
// hand-named table. Before #5159 the name was the header as written, quotes
// and all — `mcp_servers."deja-vu"` — and an uninstall that only asked for the
// unquoted one left the table it had adopted behind.
func tomlRecordedNames(key string) []string {
	bare := key
	if u, err := strconv.Unquote(key); err == nil {
		bare = u
	}
	names := []string{"mcp_servers." + key}
	for _, k := range []string{strconv.Quote(bare), "'" + bare + "'", bare} {
		if k != key {
			names = append(names, "mcp_servers."+k)
		}
	}
	return names
}
