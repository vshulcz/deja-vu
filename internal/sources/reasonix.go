package sources

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/ospaths"
)

// Reasonix (esengine/DeepSeek-Reasonix) keeps one transcript per session, one
// message per line with no envelope, in two places under its state root:
//
//	<state>/sessions/<id>.jsonl                   sessions with no workspace
//	<state>/projects/<slug>/sessions/<id>.jsonl   everything else
//
// The state root is $REASONIX_STATE_HOME, else $REASONIX_HOME, else a
// `[storage] state` entry in <home>/config.toml, else the home itself:
// %APPDATA%\reasonix on Windows, ~/.reasonix elsewhere
// (internal/contract/config/storage_roots.go). The slug is the workspace path
// with separators and colons turned into dashes, the same fold
// pathToProjectKey makes.
//
// A message carries `createdAt` in unix milliseconds on the turns the host
// stamps, and `<id>.jsonl.meta` beside it holds created_at, updated_at, the
// workspace_root and the titles. The v0.x builds wrote the same line shape
// with OpenAI's nested tool_calls, a `<id>.meta.json` holding only the
// workspace and a summary, and the clock in `<id>.events.jsonl` as `ts`.
// Reasonix copies those into its current store without touching the
// originals, so a legacy file is read only when no current one has its id.

// ReasonixHome is where config.toml, plugin-packages.json and plugins/ live.
func ReasonixHome() string { return reasonixHome() }

// reasonixHome is where config.toml lives: $REASONIX_HOME, else the OS default.
func reasonixHome() string {
	if v := os.Getenv("REASONIX_HOME"); v != "" {
		return expandReasonixDir(v)
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(windowsAppData(), "reasonix")
	}
	return filepath.Join(Home(), ".reasonix")
}

func windowsAppData() string {
	if app := os.Getenv("APPDATA"); app != "" {
		return app
	}
	return filepath.Join(Home(), "AppData", "Roaming")
}

// ReasonixStateRoot is the directory holding sessions/ and projects/.
func ReasonixStateRoot() string {
	if v := os.Getenv("REASONIX_STATE_HOME"); v != "" {
		return expandReasonixDir(v)
	}
	home := reasonixHome()
	if dir := reasonixConfiguredState(filepath.Join(home, "config.toml")); dir != "" {
		return dir
	}
	return home
}

// ReasonixRoot is the state root deja reads. DEJA_REASONIX_ROOT replaces it,
// and may also name a sessions directory itself.
func ReasonixRoot() string {
	return EnvPath("DEJA_REASONIX_ROOT", ReasonixStateRoot())
}

// reasonixConfiguredState reads `state = "<dir>"` from the [storage] table,
// which is how a user relocates the state root from the app. Only that key is
// read; a config that does not parse this way leaves the default in place.
//
// The value is a TOML basic string ("...", escapes decoded, so a Windows path
// written "C:\\Users\\..." comes back with single backslashes) or a literal
// string ('...', taken as written). A UTF-8 byte order mark before the first
// line, spaces inside the brackets of a table header and lines longer than
// bufio's default 64 KiB are tolerated.
func reasonixConfiguredState(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), reasonixConfigMaxLine)
	inStorage := false
	first := true
	for sc.Scan() {
		raw := sc.Text()
		if first {
			raw = strings.TrimPrefix(raw, "\ufeff")
			first = false
		}
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "[") {
			inStorage = reasonixTableName(line) == "storage"
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !inStorage || !ok || strings.TrimSpace(key) != "state" {
			continue
		}
		dir, ok := reasonixTOMLString(strings.TrimSpace(val))
		if !ok || dir == "" {
			return ""
		}
		return expandReasonixDir(dir)
	}
	return ""
}

// reasonixConfigMaxLine bounds one config line. A longer line ends the scan
// and leaves the default root in place, as any unreadable config does.
const reasonixConfigMaxLine = 1 << 20

// reasonixTableName is the name in a `[ name ]` header, with the spaces TOML
// allows around it, or "" for an array of tables (`[[name]]`) or a header
// followed by anything but a comment.
func reasonixTableName(line string) string {
	if strings.HasPrefix(line, "[[") {
		return ""
	}
	end := strings.IndexByte(line, ']')
	if end < 0 {
		return ""
	}
	if rest := strings.TrimSpace(line[end+1:]); rest != "" && rest[0] != '#' {
		return ""
	}
	return strings.Trim(line[1:end], " \t")
}

// reasonixTOMLString decodes the one-line TOML string at the start of val and
// reports whether it is well formed, with nothing after it but a comment.
// Basic strings decode the escapes TOML defines (\b \t \n \f \r \" \\ \e
// \xHH \uXXXX \UXXXXXXXX); a literal string is taken as written. A basic
// string whose escapes do not decode is read as written up to the next quote,
// as before: a Windows path typed with single backslashes ("C:\Users\a") is
// not valid TOML, but it is what users write and what this has always read.
// Multi-line strings are not a path anyone writes and read as unset.
func reasonixTOMLString(val string) (string, bool) {
	if len(val) < 2 || strings.HasPrefix(val, `"""`) || strings.HasPrefix(val, "'''") {
		return "", false
	}
	var out strings.Builder
	end := -1
	switch val[0] {
	case '\'':
		i := strings.IndexByte(val[1:], '\'')
		if i < 0 {
			return "", false
		}
		out.WriteString(val[1 : i+1])
		end = i + 2
	case '"':
		for i := 1; i < len(val); i++ {
			c := val[i]
			if c == '"' {
				end = i + 1
				break
			}
			if c != '\\' {
				out.WriteByte(c)
				continue
			}
			if i+1 >= len(val) {
				return "", false
			}
			i++
			switch val[i] {
			case 'b':
				out.WriteByte('\b')
			case 't':
				out.WriteByte('\t')
			case 'n':
				out.WriteByte('\n')
			case 'f':
				out.WriteByte('\f')
			case 'r':
				out.WriteByte('\r')
			case 'e':
				out.WriteByte(0x1b)
			case '"', '\\', '/':
				out.WriteByte(val[i])
			case 'x', 'u', 'U':
				n := map[byte]int{'x': 2, 'u': 4, 'U': 8}[val[i]]
				if i+n >= len(val) {
					return reasonixRawBasic(val)
				}
				r, err := strconv.ParseUint(val[i+1:i+1+n], 16, 32)
				// Check the range before converting: a uint64 above
				// unicode.MaxRune would wrap in the rune cast (gosec G115).
				if err != nil || r > uint64(unicode.MaxRune) || !utf8.ValidRune(rune(r)) {
					return reasonixRawBasic(val)
				}
				out.WriteRune(rune(r))
				i += n
			default:
				return reasonixRawBasic(val)
			}
		}
		if end < 0 {
			return "", false
		}
	default:
		return "", false
	}
	if rest := strings.TrimSpace(val[end:]); rest != "" && rest[0] != '#' {
		return "", false
	}
	return out.String(), true
}

// reasonixRawBasic reads a basic string that is not valid TOML as written, up
// to its next quote, with only a comment allowed after it.
func reasonixRawBasic(val string) (string, bool) {
	end := strings.IndexByte(val[1:], '"') + 1
	if end == 0 {
		return "", false
	}
	if rest := strings.TrimSpace(val[end+1:]); rest != "" && rest[0] != '#' {
		return "", false
	}
	return val[1:end], true
}

func expandReasonixDir(dir string) string {
	dir = os.ExpandEnv(strings.TrimSpace(dir))
	if dir == "~" {
		return Home()
	}
	if strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, `~\`) {
		return filepath.Join(Home(), dir[2:])
	}
	return filepath.Clean(dir)
}

// reasonixLegacyRoots are the pre-relocation roots Reasonix still imports
// from: ~/.reasonix where it is not the home (Windows), and the OS config
// directory the Go rewrite used first. A pinned home or state root is an
// isolation boundary in Reasonix's own importer, and deja respects it too.
func reasonixLegacyRoots() []string {
	if os.Getenv("DEJA_REASONIX_ROOT") != "" || os.Getenv("REASONIX_HOME") != "" || os.Getenv("REASONIX_STATE_HOME") != "" {
		return nil
	}
	cands := []string{filepath.Join(Home(), ".reasonix")}
	if runtime.GOOS == "darwin" {
		cands = append(cands, filepath.Join(Home(), "Library", "Application Support", "reasonix"))
	}
	if runtime.GOOS != "windows" {
		if x := ospaths.XDGConfigHome(); x != "" {
			cands = append(cands, filepath.Join(x, "reasonix"))
		}
		cands = append(cands, filepath.Join(Home(), ".config", "reasonix"))
	}
	current := filepath.Clean(ReasonixRoot())
	seen := map[string]bool{current: true}
	var out []string
	for _, c := range cands {
		c = filepath.Clean(c)
		if seen[c] {
			continue
		}
		seen[c] = true
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			out = append(out, c)
		}
	}
	return out
}

// ReasonixRoots is the current root and every legacy root still on disk.
func ReasonixRoots() []string {
	return append([]string{ReasonixRoot()}, reasonixLegacyRoots()...)
}

// LoadReasonix reads every Reasonix session on this machine.
func LoadReasonix() []model.Session {
	return parseFiles(ReasonixSessionFiles(), ParseReasonixFile)
}

// reasonixDialect is what Reasonix calls its tools (internal/tools/builtin).
// notebook_edit writes a cell's new_source unless its edit_mode is delete,
// delete_range and delete_symbol name the file they cut from, and move_file
// names two (reasonixMovePaths); delete_range's and delete_symbol's removed
// lines are in their result (reasonixRangeCalls) (#4541, #595).
var reasonixDialect = toolDialect{
	pathKey: "path",
	pathTools: map[string]bool{
		"read_file": true, "write_file": true, "edit_file": true, "multi_edit": true,
		"notebook_edit": true, "delete_range": true, "delete_symbol": true,
	},
	shellTool: "bash",
	editTools: map[string]bool{"edit_file": true, "multi_edit": true, "write_file": true, "notebook_edit": true},
	oldKey:    "old_string",
	newKeyAlt: "new_source",
}

// reasonixMeta is the union of the current `.jsonl.meta` and the v0.x
// `.meta.json`; each file fills only its own half.
type reasonixMeta struct {
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	Workspace   string    `json:"workspace_root"`
	CustomTitle string    `json:"custom_title"`
	TopicTitle  string    `json:"topic_title"`
	Name        string    `json:"name"`
	// v0.x
	LegacyWorkspace string `json:"workspace"`
	Summary         string `json:"summary"`
}

func readReasonixMeta(path string) reasonixMeta {
	var m reasonixMeta
	if b, err := os.ReadFile(path + ".meta"); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	if b, err := os.ReadFile(strings.TrimSuffix(path, ".jsonl") + ".meta.json"); err == nil {
		var legacy reasonixMeta
		if json.Unmarshal(b, &legacy) == nil {
			m.LegacyWorkspace, m.Summary = legacy.LegacyWorkspace, legacy.Summary
		}
	}
	return m
}

// ReasonixWorkspace is the directory a session was worked in, from its
// metadata, or "" when neither sidecar names one. For a 1.x session it is the
// directory `reasonix --resume` finds it from, or "" when there is none.
func ReasonixWorkspace(path string) string {
	if filepath.Base(path) == "events.frames" {
		return reasonixV4ResumeDir(path)
	}
	m := readReasonixMeta(path)
	if m.Workspace != "" {
		return m.Workspace
	}
	return m.LegacyWorkspace
}

// reasonixEventSpan is the first and last clock in a v0.x event log: `ts` on
// the v0.x events, `created_at` on the current ones.
func reasonixEventSpan(path string) (first, last time.Time) {
	events := strings.TrimSuffix(path, ".jsonl") + ".events.jsonl"
	_ = scanJSONLFromOffset(events, 0, func(m map[string]any) {
		t := parseTimeAny(m["ts"])
		if t.IsZero() {
			t = parseTimeAny(m["created_at"])
		}
		if t.IsZero() {
			return
		}
		if first.IsZero() || t.Before(first) {
			first = t
		}
		if t.After(last) {
			last = t
		}
	})
	return first, last
}

// ParseReasonixFile reads one transcript: a JSONL file, or a 1.x session
// directory's events.frames.
func ParseReasonixFile(path string) ([]model.Session, error) {
	if filepath.Base(path) == "events.frames" {
		return ParseReasonixV4(path)
	}
	meta := readReasonixMeta(path)
	s := model.Session{
		Harness: "reasonix",
		ID:      strings.TrimSuffix(filepath.Base(path), ".jsonl"),
		Path:    path,
	}
	for _, t := range []string{meta.CustomTitle, meta.TopicTitle, meta.Name, meta.Summary} {
		if t = firstLineTrim(t); t != "" {
			s.Title = t
			break
		}
	}
	ws := meta.Workspace
	if ws == "" {
		ws = meta.LegacyWorkspace
	}
	switch {
	case ws != "":
		s.Project = projectName(ws)
	case filepath.Base(filepath.Dir(filepath.Dir(filepath.Dir(path)))) == "projects":
		s.Project = claudeProjectName(filepath.Dir(filepath.Dir(path)))
	}

	start, end := meta.CreatedAt, meta.UpdatedAt
	if start.IsZero() || end.IsZero() {
		first, last := reasonixEventSpan(path)
		if start.IsZero() {
			start = first
		}
		if end.IsZero() {
			end = last
		}
	}
	if start.IsZero() && end.IsZero() {
		if fi, err := os.Stat(path); err == nil {
			start, end = fi.ModTime(), fi.ModTime()
		}
	}
	if start.IsZero() {
		start = end
	}

	err := scanJSONLFromOffset(path, 0, reasonixLineReader(&s, start))
	if len(s.Messages) == 0 {
		return nil, err
	}
	s.Touch(start)
	s.Touch(end)
	return []model.Session{s}, err
}

// ParseReasonixMessages reads Reasonix provider messages already in memory —
// the fold a compaction.prepare intercept hands an extension, which has the
// same {role, content, tool_calls} shape as a JSONL line.
func ParseReasonixMessages(lines [][]byte, at time.Time) model.Session {
	s := model.Session{Harness: "reasonix"}
	read := reasonixLineReader(&s, at)
	for _, line := range lines {
		var m map[string]any
		d := json.NewDecoder(strings.NewReader(string(line)))
		d.UseNumber()
		if d.Decode(&m) == nil {
			read(m)
		}
	}
	return s
}

// reasonixLineReader appends one line's messages to s. A line without
// createdAt sits one millisecond after the one before it, so two identical
// turns stay two records (#3333).
func reasonixLineReader(s *model.Session, start time.Time) func(map[string]any) {
	clock := start.Add(-time.Millisecond)
	ranges := reasonixRangeCalls{}
	return func(m map[string]any) {
		role, _ := m["role"].(string)
		if role == "" {
			return
		}
		if t := parseTimeAny(m["createdAt"]); !t.IsZero() {
			clock = t
		} else {
			clock = clock.Add(time.Millisecond)
		}
		ts := clock
		if host, _ := m["host_authored"].(bool); host {
			// The host composed it; the person did not say it.
			return
		}
		text := textFromContent(m["content"])
		if raw, _ := m["raw_content"].(string); strings.TrimSpace(raw) != "" && role != "assistant" {
			// The typed prompt before injected context, or the whole tool
			// result before it was cut for the model.
			text = strings.TrimSpace(raw)
		}
		switch role {
		case "user", "assistant":
			if text != "" {
				s.Touch(ts)
				s.Messages = append(s.Messages, model.Message{Role: role, Text: text, Time: ts})
			}
			if role == "assistant" {
				for _, rec := range reasonixWorkRecords(m["tool_calls"], ts) {
					s.Touch(ts)
					s.Messages = append(s.Messages, rec)
				}
				ranges.note(m["tool_calls"])
			}
		case "tool":
			id, _ := m["tool_call_id"].(string)
			for _, rec := range ranges.spans(id, text, ts) {
				s.Touch(ts)
				s.Messages = append(s.Messages, rec)
			}
			if text != "" && IndexToolOutput() {
				s.Touch(ts)
				s.Messages = append(s.Messages, model.Message{Role: RoleToolOutput, Text: capParsedMessage(text), Time: ts})
			}
		}
	}
}

// reasonixToolUses turns tool_calls into the tool_use blocks the dialect
// helpers read. The current store writes {id, name, arguments}; v0.x wrote
// OpenAI's {id, type, function: {name, arguments}}. arguments is a JSON string.
func reasonixToolUses(v any) []any {
	calls, _ := v.([]any)
	var out []any
	for _, c := range calls {
		m, ok := c.(map[string]any)
		if !ok {
			continue
		}
		if fn, ok := m["function"].(map[string]any); ok {
			m = fn
		}
		name, _ := m["name"].(string)
		var in map[string]any
		switch a := m["arguments"].(type) {
		case string:
			_ = json.Unmarshal([]byte(a), &in)
		case map[string]any:
			in = a
		}
		if name == "" || in == nil {
			continue
		}
		id, _ := c.(map[string]any)["id"].(string)
		out = append(out, map[string]any{"type": "tool_use", "id": id, "name": name, "input": in})
	}
	return out
}

func reasonixWorkRecords(v any, ts time.Time) []model.Message {
	blocks := reasonixToolUses(v)
	if len(blocks) == 0 {
		return nil
	}
	var out []model.Message
	if IndexToolPaths() {
		if p := reasonixMovePaths(blocks, toolPathsIn(blocks, reasonixDialect)); p != "" {
			out = append(out, model.Message{Role: RoleFiles, Text: p, Time: ts})
		}
	}
	if IndexWrites() {
		for _, w := range wroteRecordsIn(blocks, reasonixDialect) {
			out = append(out, model.Message{Role: RoleWrote, Text: w, Time: ts})
		}
	}
	if IndexEdits() {
		for _, span := range editSpansIn(blocks, reasonixDialect) {
			out = append(out, model.Message{Role: RoleEdit, Text: span, Time: ts})
		}
	}
	if IndexCommands() {
		for _, cmd := range commandsIn(blocks, reasonixDialect) {
			out = append(out, model.Message{Role: RoleCommand, Text: cmd, Time: ts})
		}
	}
	return out
}

// reasonixMovePaths adds both files of each move_file call {source_path,
// destination_path} to a files record (#4541).
func reasonixMovePaths(blocks []any, record string) string {
	paths := []string{}
	if record != "" {
		paths = strings.Split(record, "\n")
	}
	for _, it := range blocks {
		name, in, ok := toolPart(it, reasonixDialect)
		if !ok || name != "move_file" {
			continue
		}
		for _, k := range []string{"source_path", "destination_path"} {
			if p, _ := in[k].(string); p != "" && !strings.ContainsAny(p, "\n\r") && !slices.Contains(paths, p) {
				paths = append(paths, p)
			}
		}
	}
	return strings.Join(paths, "\n")
}

// reasonixRangeCalls is the file of each delete_range and delete_symbol call
// by call id. The call names only anchors, or a symbol; the unified diff its
// result carries holds the lines it removed (both return diff.Build's Diff,
// internal/tools/builtin/delete_range.go and delete_symbol.go), and a call
// that failed carries an error instead of a diff (#4541, #595).
type reasonixRangeCalls map[string]string

func (r reasonixRangeCalls) note(toolCalls any) {
	for _, it := range reasonixToolUses(toolCalls) {
		m, ok := it.(map[string]any)
		if !ok {
			continue
		}
		in, _ := m["input"].(map[string]any)
		id, _ := m["id"].(string)
		if p, _ := in["path"].(string); (m["name"] == "delete_range" || m["name"] == "delete_symbol") && id != "" && p != "" {
			r[id] = p
		}
	}
}

// spans is the edit records of the delete_range or delete_symbol call a
// result answers.
func (r reasonixRangeCalls) spans(callID, result string, ts time.Time) []model.Message {
	path, ok := r[callID]
	if !ok {
		return nil
	}
	delete(r, callID)
	if !IndexEdits() || strings.ContainsAny(path, "\n\r") {
		return nil
	}
	_, spans, _ := unifiedPatch(result, path, nil)
	var out []model.Message
	for _, span := range spans {
		out = append(out, model.Message{Role: RoleEdit, Text: span, Time: ts})
	}
	return out
}
