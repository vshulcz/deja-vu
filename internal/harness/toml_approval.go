package harness

import (
	"slices"
	"strings"
)

// dejaToolApproval is the per-tool setting Codex reads for an MCP tool. deja's
// one tool is not read-only (remember writes a note), so without it Codex asks
// before every call, and `codex exec`, which cannot ask, cancels the call.
const dejaToolApproval = `approval_mode = "approve"`

// approveDejaTool adds [<server>.tools.deja] approval_mode = "approve" to the
// TOML in s. Anything the reader already wrote on that path is left alone: an
// approval_mode of their own, and an inline table, which TOML does not let a
// later table extend.
func approveDejaTool(s string, server []string) string {
	key := slices.Concat(server, []string{"tools", "deja", "approval_mode"})
	tool := key[:len(key)-1]
	at, after := -1, len(s)
	for _, b := range parseTOMLBlocks(s) {
		if tomlPathHasPrefix(b.headerPath, server) {
			after = b.bodyEnd
		}
		if !tomlPathHasPrefix(tool, b.headerPath) {
			continue
		}
		if tomlPathEquals(tool, b.headerPath) {
			at = b.bodyStart
		}
		for k := range parseTOMLBlockKV(b.body) {
			if path := parseTOMLDottedKey(k); len(path) > 0 && tomlPathHasPrefix(key[len(b.headerPath):], path) {
				return s
			}
		}
	}
	if at >= 0 {
		return ensureTrailingLF(s[:at]) + dejaToolApproval + "\n" + s[at:]
	}
	// Beside the server and its other tables, not after whatever the file
	// holds below them, so the two read as one entry.
	out := strings.TrimRight(s[:after], "\n")
	if out != "" {
		out += "\n\n"
	}
	out += formatTOMLHeader(tool) + "\n" + dejaToolApproval + "\n"
	if rest := strings.TrimLeft(s[after:], "\n"); rest != "" {
		out += "\n" + rest
	}
	return out
}
