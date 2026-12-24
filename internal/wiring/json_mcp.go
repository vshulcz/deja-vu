package wiring

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"sort"
	"strings"
)

// SwitchedOffNote is reported when an MCP entry was left disabled/off.
const SwitchedOffNote = "left the entry switched off, the way it was — deja will not answer until you turn it back on"

// MCPCommandArgs returns the command and arguments used to launch deja's MCP
// server on the current OS.
func MCPCommandArgs(exe string) (string, []string) {
	if runtime.GOOS == "windows" {
		return "cmd", []string{"/c", exe, "mcp"}
	}
	return exe, []string{"mcp"}
}

// MCPServerEntry returns the standard stdio MCP server JSON object for exe.
func MCPServerEntry(exe string) map[string]any {
	command, args := MCPCommandArgs(exe)
	return map[string]any{"type": "stdio", "command": command, "args": args}
}

// DejaEntryKey returns the key in m that already runs deja's server, or "deja"
// if none exists.
func DejaEntryKey(m map[string]any, isDejaToken func(string) bool) string {
	if _, ok := m["deja"]; ok {
		return "deja"
	}
	keys := make([]string, 0, len(m))
	for key := range m {
		if key != "deja" {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		if entry, ok := m[key].(map[string]any); ok && EntryIsDejaServer(entry, isDejaToken) {
			return key
		}
	}
	return "deja"
}

// LeftDejaEntriesNote formats the uninstall note for non-"deja" entries that
// still invoke deja.
func LeftDejaEntriesNote(m map[string]any, entryRunsDeja func(any) bool) string {
	var keys []string
	for key, entry := range m {
		if key != "deja" && entryRunsDeja(entry) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return LeftNamedDejaEntriesNote(keys)
}

// LeftNamedDejaEntriesNote formats the uninstall note for a sorted list of
// left-behind entry keys.
func LeftNamedDejaEntriesNote(keys []string) string {
	if len(keys) == 0 {
		return ""
	}
	quoted := make([]string, len(keys))
	for i, key := range keys {
		quoted[i] = fmt.Sprintf("%q", key)
	}
	if len(quoted) == 1 {
		return fmt.Sprintf("left %s, which also runs deja — deja did not write it, so uninstall does not remove it", quoted[0])
	}
	return fmt.Sprintf("left %s, which also run deja — deja did not write them, so uninstall does not remove them", NaturalList(quoted))
}

// NaturalList formats xs as an English comma-separated list.
func NaturalList(xs []string) string {
	switch len(xs) {
	case 0:
		return ""
	case 1:
		return xs[0]
	case 2:
		return strings.Join(xs, " and ")
	default:
		return strings.Join(xs[:len(xs)-1], ", ") + ", and " + xs[len(xs)-1]
	}
}

// QuotedList formats up to maxNames entries from names in quotes, summarizing
// any remainder.
func QuotedList(names []string, maxNames int) string {
	if len(names) == 0 {
		return ""
	}
	limit := len(names)
	if maxNames > 0 && limit > maxNames {
		limit = maxNames
	}
	quoted := make([]string, limit)
	for i := range limit {
		quoted[i] = fmt.Sprintf("%q", names[i])
	}
	if len(names) > limit {
		return strings.Join(quoted, ", ") + fmt.Sprintf(", and %d more", len(names)-limit)
	}
	return NaturalList(quoted)
}

// OtherDejaNamesNote formats the note warning about duplicate deja entries.
func OtherDejaNamesNote(names []string) string {
	if len(names) == 0 {
		return ""
	}
	sort.Strings(names)
	noun, verb, it := "the entry ", "runs", "it"
	if len(names) > 1 {
		noun, verb, it = "the entries ", "run", "them"
	}
	return fmt.Sprintf("%s%s also %s deja — this harness will start %s alongside deja's own; remove what you do not want",
		noun, QuotedList(names, 3), verb, it)
}

// WithOtherDejaNames appends OtherDejaNamesNote(names) to note when non-empty.
func WithOtherDejaNames(note string, names []string) string {
	other := OtherDejaNamesNote(names)
	if other == "" {
		return note
	}
	if note != "" {
		return note + "; " + other
	}
	return other
}

// OtherDejaEntriesNote finds entries in servers (other than mine) that run
// deja's MCP server and formats a warning note.
func OtherDejaEntriesNote(servers map[string]any, mine string, isDejaToken func(string) bool) string {
	var names []string
	for name, entry := range servers {
		if name == mine {
			continue
		}
		m, _ := entry.(map[string]any)
		if m != nil && EntryIsDejaServer(m, isDejaToken) {
			names = append(names, name)
		}
	}
	return OtherDejaNamesNote(names)
}

// WithOtherDejaEntries folds OtherDejaEntriesNote into note.
func WithOtherDejaEntries(note string, servers map[string]any, mine string, isDejaToken func(string) bool) string {
	other := OtherDejaEntriesNote(servers, mine, isDejaToken)
	if other == "" {
		return note
	}
	if note != "" {
		return note + "; " + other
	}
	return other
}

// CommandListRunsMCP reports whether "mcp" appears in words.
func CommandListRunsMCP(words []any) bool {
	for _, v := range words {
		if s, ok := v.(string); ok && s == "mcp" {
			return true
		}
	}
	return false
}

// DejaServerArgs reports whether an entry whose command is deja runs the MCP
// server.
func DejaServerArgs(entry map[string]any) bool {
	args, ok := entry["args"].([]any)
	if !ok {
		return entry["args"] == nil
	}
	return CommandListRunsMCP(args)
}

// EntryRunsDeja reports whether an MCP entry invokes a deja binary.
func EntryRunsDeja(entry map[string]any, isDejaToken func(string) bool) bool {
	if t, ok := entry["transport"].(map[string]any); ok && EntryRunsDeja(t, isDejaToken) {
		return true
	}
	var words []string
	switch c := entry["command"].(type) {
	case string:
		words = append(words, c)
	case []any:
		for _, v := range c {
			if s, ok := v.(string); ok {
				words = append(words, s)
			}
		}
	}
	if args, ok := entry["args"].([]any); ok {
		for _, v := range args {
			if s, ok := v.(string); ok {
				words = append(words, s)
			}
		}
	}
	return slices.ContainsFunc(words, isDejaToken)
}

// EntryIsDejaServer reports whether an MCP entry runs deja's MCP server.
func EntryIsDejaServer(entry map[string]any, isDejaToken func(string) bool) bool {
	if t, ok := entry["transport"].(map[string]any); ok && EntryIsDejaServer(t, isDejaToken) {
		return true
	}
	switch c := entry["command"].(type) {
	case string:
		if isDejaToken(c) {
			return DejaServerArgs(entry)
		}
	case []any:
		if len(c) > 0 {
			if head, ok := c[0].(string); ok && isDejaToken(head) {
				return DejaServerArgs(entry)
			}
			for _, v := range c {
				if s, ok := v.(string); ok && isDejaToken(s) {
					return CommandListRunsMCP(c)
				}
			}
		}
	}
	if args, ok := entry["args"].([]any); ok {
		for _, v := range args {
			if s, ok := v.(string); ok && isDejaToken(s) {
				return CommandListRunsMCP(args)
			}
		}
	}
	return false
}

// EntryCommandName returns the primary command string from an MCP entry.
func EntryCommandName(entry any) string {
	m, ok := entry.(map[string]any)
	if !ok {
		return ""
	}
	switch c := m["command"].(type) {
	case string:
		return c
	case []any:
		if len(c) > 0 {
			if first, ok := c[0].(string); ok {
				return first
			}
		}
	}
	return ""
}

// SameEntry reports whether a and b serialize to identical JSON.
func SameEntry(a, b any) bool {
	x, err := json.Marshal(a)
	if err != nil {
		return false
	}
	y, err := json.Marshal(b)
	if err != nil {
		return false
	}
	return bytes.Equal(x, y)
}

// ReplacedEntryNote describes an existing deja entry that install overwrote.
func ReplacedEntryNote(prev, entry any, sameDejaCommand func(was, now string) bool, safeCommand func(string, int) string) string {
	if prev == nil || SameEntry(prev, entry) {
		return ""
	}
	was := EntryCommandName(prev)
	if was == "" {
		return "replaced the deja entry that was already here"
	}
	if sameDejaCommand != nil && sameDejaCommand(was, EntryCommandName(entry)) {
		return ""
	}
	if safeCommand != nil {
		was = safeCommand(was, 200)
	}
	return "replaced the deja entry that was already here, which ran " + was
}

// IsPortableDejaToken reports whether tok is a bare PATH-based deja binary
// name without a directory separator.
func IsPortableDejaToken(tok string) bool {
	tok = strings.Trim(strings.TrimSpace(tok), `"'`)
	if tok == "" || strings.ContainsAny(tok, `/\`) {
		return false
	}
	return strings.EqualFold(tok, "deja") || strings.EqualFold(tok, "deja.exe")
}

// PortablePathCommand reports whether an existing MCP entry invokes deja via
// PATH rather than a machine-specific absolute or relative path.
func PortablePathCommand(entry map[string]any) bool {
	cmd := EntryCommandName(entry)
	if IsPortableDejaToken(cmd) {
		return true
	}
	if !strings.EqualFold(cmd, "cmd") && !strings.EqualFold(cmd, "cmd.exe") {
		return false
	}
	args, ok := entry["args"].([]any)
	if !ok || len(args) < 2 {
		return false
	}
	flag, ok := args[0].(string)
	if !ok || !strings.EqualFold(flag, "/c") {
		return false
	}
	bin, ok := args[1].(string)
	return ok && IsPortableDejaToken(bin)
}

// MergeDejaEntry merges deja's launch fields onto an existing deja entry while
// preserving user-configured fields such as env, timeout, or disabled.
func MergeDejaEntry(
	prev any,
	entry map[string]any,
	isDejaToken func(string) bool,
	sameDejaCommand func(was, now string) bool,
	safeCommand func(string, int) string,
) (map[string]any, string) {
	old, ok := prev.(map[string]any)
	if !ok || !EntryRunsDeja(old, isDejaToken) {
		return entry, ReplacedEntryNote(prev, entry, sameDejaCommand, safeCommand)
	}
	out := make(map[string]any, len(old)+len(entry))
	maps.Copy(out, old)
	maps.Copy(out, entry)
	if PortablePathCommand(old) {
		if cmd, hasCmd := old["command"]; hasCmd {
			out["command"] = cmd
		}
		if args, hasArgs := old["args"]; hasArgs {
			out["args"] = args
		}
	}
	if _, ok := out["command"]; ok {
		delete(out, "transport")
	}
	note := ReplacedEntryNote(prev, out, sameDejaCommand, safeCommand)
	if EntrySwitchedOff(out) {
		if note != "" {
			note += "; "
		}
		note += SwitchedOffNote
	}
	return out, note
}

// EntrySwitchedOff reports whether an entry has disabled=true or enabled=false.
func EntrySwitchedOff(entry map[string]any) bool {
	if off, ok := entry["disabled"].(bool); ok && off {
		return true
	}
	if on, ok := entry["enabled"].(bool); ok && !on {
		return true
	}
	return false
}

// EntrySwitchKeys returns the disable/enable keys honored by client.
func EntrySwitchKeys(client string) []string {
	switch client {
	case "cursor", "claude-code":
		return nil
	case "kimi":
		return []string{"enabled"}
	}
	return []string{"disabled", "enabled"}
}

// EntrySwitchHonored reports whether client honors per-entry disabled/enabled keys.
func EntrySwitchHonored(client string) bool {
	return len(EntrySwitchKeys(client)) > 0
}

// EntrySwitchedOffFor reports whether entry is switched off using a key
// honored by client.
func EntrySwitchedOffFor(client string, entry map[string]any) bool {
	for _, k := range EntrySwitchKeys(client) {
		switch k {
		case "disabled":
			if off, ok := entry[k].(bool); ok && off {
				return true
			}
		case "enabled":
			if on, ok := entry[k].(bool); ok && !on {
				return true
			}
		}
	}
	return false
}

// KeepSwitch preserves disabled/enabled keys from prev onto next when prev was
// switched off.
func KeepSwitch(prev any, next map[string]any) string {
	old, ok := prev.(map[string]any)
	if !ok || !EntrySwitchedOff(old) {
		return ""
	}
	for _, k := range []string{"disabled", "enabled"} {
		if v, ok := old[k]; ok {
			next[k] = v
		}
	}
	return SwitchedOffNote
}

// DropNotePart removes one "; "-delimited clause from note.
func DropNotePart(note, part string) string {
	var keep []string
	for p := range strings.SplitSeq(note, "; ") {
		if p != part {
			keep = append(keep, p)
		}
	}
	return strings.Join(keep, "; ")
}

// ParseConfigRoot decodes a JSON or JSONC config file into a root object.
func ParseConfigRoot(path string, old []byte, isJSONC func([]byte) bool, stripComments func(string) string) (map[string]any, error) {
	text := string(old)
	if isJSONC != nil && isJSONC(old) && stripComments != nil {
		text = stripComments(text)
	}
	var root map[string]any
	if err := json.Unmarshal([]byte(text), &root); err != nil {
		return nil, ConfigParseError(path, err)
	}
	if root == nil {
		return nil, ConfigParseError(path, errors.New("the file holds null, not an object"))
	}
	return root, nil
}

// RemoveAdoptedDejaEntries removes renamed deja entries that install recorded
// as adopted.
func RemoveAdoptedDejaEntries(
	path, container string,
	m map[string]any,
	entryRunsDeja func(any) bool,
	blockWasAdded func(string, string) bool,
	forgetBlockAdded func(string, string),
) {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if !entryRunsDeja(m[key]) {
			continue
		}
		name := container + "." + key
		if blockWasAdded(path, name) {
			delete(m, key)
			forgetBlockAdded(path, name)
		}
	}
}
