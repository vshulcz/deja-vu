package sources

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/vshulcz/deja-vu/internal/model"
)

// genericChangesMaxBytes bounds the transcript the generic reader walks: it
// decodes every JSON value in it, and the nested JSON strings inside those.
const genericChangesMaxBytes = 64 << 20

// Field names the agents put on an edit call. Most coding agents took their
// edit tool's shape from one another — a path, the text replaced and the text
// it became — and differ only in spelling (Kimi and Cursor write old_string,
// Copilot CLI old_str, opencode oldString).
var (
	editPathKeys    = []string{"file_path", "filePath", "path", "absolute_path", "target_file", "filename"}
	editOldKeys     = []string{"old_string", "oldString", "old_str", "old_text", "oldText"}
	editNewKeys     = []string{"new_string", "newString", "new_str", "new_text", "newText"}
	editContentKeys = []string{"content", "file_text", "contents"}
	editCwdKeys     = []string{"cwd", "workdir", "working_directory", "workingDirectory", "projectRoot", "project_root", "workspace_root"}
	toolNameKeys    = []string{"name", "toolName", "tool_name", "tool", "function"}
	// toolArgKeys hold a tool call's arguments beside its name. An edit is
	// only taken from inside one: the same shape in a system prompt, a tool
	// schema or a read result is not a change the session made.
	toolArgKeys     = map[string]bool{"input": true, "arguments": true, "args": true, "parameters": true, "params": true, "rawInput": true, "raw_input": true}
	toolArgKeySlice = []string{"input", "arguments", "args", "parameters", "params", "rawInput", "raw_input"}
	// callStatusKeys name the field a harness marks a failed call with.
	callStatusKeys = []string{"status", "callStatus", "toolStatus", "resultStatus"}
)

// writeToolName is a tool that writes a whole file. A path with content is
// also what a read returns, so a whole-file write is only taken from a call
// named as one.
var writeToolName = regexp.MustCompile(`(?i)write|create|save|new_?file`).MatchString

// genericChanges reads the edits out of a JSON or JSONL transcript whose
// harness has no reader of its own here: every object shaped like an edit
// call, every apply_patch text, in the order the file holds them. Only for a
// file that holds this one session — read back from a store that keeps many
// sessions in one file, one session would show another's code — so the file
// is parsed by its own harness first and must come back as one session.
func genericChanges(s model.Session) []Change {
	ext := genericTranscriptExt(s.Path)
	if ext != ".json" && ext != ".jsonl" {
		return nil
	}
	fi, err := os.Stat(s.Path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > genericChangesMaxBytes {
		return nil
	}
	k, ok := KindForPathKind(s.Path)
	if !ok || k.Parse == nil {
		return nil
	}
	w := &editWalker{seen: map[Change]bool{}}
	walkedJSONL := false
	if ext == ".jsonl" {
		walkedJSONL = walkGenericJSONL(s.Path, w)
	}
	if !walkedJSONL && !walkGenericJSON(s.Path, w) {
		return nil
	}
	if len(w.out) == 0 {
		return nil
	}
	if ss, parseErr := k.Parse(s.Path, 0); parseErr != nil || len(ss) != 1 {
		return nil
	}
	cwd := w.cwd
	if cwd == "" && s.Harness == "gemini" {
		cwd = GeminiProjectDir(s.Path)
	}
	if cwd == "" {
		cwd = commonDir(w.out)
	}
	for i := range w.out {
		w.out[i].Path = relTo(cwd, w.out[i].Path)
	}
	return w.out
}

// genericTranscriptExt is the transcript's extension, lower-cased. A Windows
// path is read with its backslashes as separators, so a dot in a parent
// directory (C:\repo.v1\session\transcript) is not taken for one.
func genericTranscriptExt(p string) string {
	return strings.ToLower(path.Ext(strings.ReplaceAll(p, `\`, "/")))
}

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// walkGenericJSON walks a file of one or more JSON values, a leading UTF-8 BOM
// skipped. It reports false when the file cannot be opened.
func walkGenericJSON(file string, w *editWalker) bool {
	f, err := os.Open(file)
	if err != nil {
		return false
	}
	defer f.Close()
	r := bufio.NewReader(f)
	if head, _ := r.Peek(len(utf8BOM)); bytes.Equal(head, utf8BOM) {
		_, _ = r.Discard(len(utf8BOM))
	}
	dec := json.NewDecoder(r)
	for {
		var v any
		if decErr := dec.Decode(&v); decErr != nil {
			if decErr == io.EOF {
				break
			}
			// A line that is not JSON ends the walk where it stands; what
			// was read before it still counts.
			break
		}
		w.walk(v, "", false, false, 0)
	}
	return true
}

func walkGenericJSONL(file string, w *editWalker) bool {
	stopped := false
	lineNo := 0
	fallback := false
	_ = scanJSONLBytes(file, 0, func(line []byte) {
		if stopped || fallback {
			return
		}
		lineNo++
		if lineNo == 1 {
			var probe any
			if json.Unmarshal(line, &probe) != nil {
				fallback = true
				return
			}
			if lineMayCarryEditOrCwd(line, w.cwd != "") {
				w.walk(probe, "", false, false, 0)
			}
			return
		}
		// The session's directory is looked for until it is found, however far
		// down the transcript names it.
		if !lineMayCarryEditOrCwd(line, w.cwd != "") {
			return
		}
		var v any
		if json.Unmarshal(line, &v) != nil {
			stopped = true
			return
		}
		w.walk(v, "", false, false, 0)
	})
	return !fallback
}

func lineMayCarryEditOrCwd(line []byte, hasCwd bool) bool {
	if !hasCwd && (lineContainsAny(line, editCwdKeys) || bytes.Contains(line, []byte(`"directories"`))) {
		return true
	}
	if !lineContainsAny(line, toolArgKeySlice) {
		return false
	}
	if bytes.Contains(line, []byte("Begin Patch")) {
		return true
	}
	if !lineContainsAny(line, editPathKeys) {
		return false
	}
	return lineContainsAny(line, editOldKeys) || lineContainsAny(line, editContentKeys)
}

func lineContainsAny(line []byte, keys []string) bool {
	for _, k := range keys {
		if bytes.Contains(line, []byte(k)) {
			return true
		}
	}
	return false
}

type editWalker struct {
	out  []Change
	seen map[Change]bool
	cwd  string
}

func (w *editWalker) add(c Change) {
	if c.Path == "" || strings.ContainsAny(c.Path, "\n\r") || w.seen[c] {
		return
	}
	w.seen[c] = true
	w.out = append(w.out, c)
}

// walk visits v. call is the tool call whose arguments v sits in, "" outside
// any: edits, writes and patches are only read inside one, and the call's name
// is what tells a write from a read.
func (w *editWalker) walk(v any, call string, failed bool, inArgs bool, depth int) {
	if depth > 16 {
		return
	}
	switch t := v.(type) {
	case string:
		if s := strings.TrimSpace(t); len(s) < 4<<20 && (strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[")) {
			var inner any
			if json.Unmarshal([]byte(s), &inner) == nil {
				w.walk(inner, call, failed, inArgs, depth+1)
				return
			}
		}
		if !inArgs || failed {
			return
		}
		for _, patch := range patchTexts(t, 0) {
			for _, c := range parseApplyPatch(patch) {
				w.add(c)
			}
		}
	case []any:
		for _, x := range t {
			w.walk(x, call, failed, inArgs, depth+1)
		}
	case map[string]any:
		if !inArgs && w.cwd == "" {
			if c := firstStringField(t, editCwdKeys); absPath(strings.ReplaceAll(c, `\`, "/")) {
				w.cwd = c
			} else if dirs, ok := t["directories"].([]any); ok && len(dirs) > 0 {
				if d, _ := dirs[0].(string); absPath(strings.ReplaceAll(d, `\`, "/")) {
					w.cwd = d
				}
			}
		}
		if inArgs {
			w.edit(t, call, failed)
		}
		name := firstStringField(t, toolNameKeys)
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if name != "" && toolArgKeys[k] {
				// A tool call object may carry its own status beside the
				// arguments: Gemini marks a refused call "error" there.
				w.walk(t[k], name, failedCall(firstStringField(t, callStatusKeys)), true, depth+1)
				continue
			}
			w.walk(t[k], call, failed, inArgs, depth+1)
		}
	}
}

// failedCall reports whether a tool call's status marks it as having changed
// nothing: an error, a cancellation, a refusal.
func failedCall(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "error", "cancelled", "canceled", "failed", "refused", "denied":
		return true
	}
	return false
}

// edit takes the change an argument object describes, if it describes one.
func (w *editWalker) edit(t map[string]any, call string, failed bool) {
	p := firstStringField(t, editPathKeys)
	if p == "" || failed {
		return
	}
	old, oldOK := firstStringFieldOK(t, editOldKeys)
	nw, newOK := firstStringFieldOK(t, editNewKeys)
	switch {
	case oldOK && newOK:
		w.add(Change{Path: p, Old: old, New: nw})
	case writeToolName(call):
		if body, ok := firstStringFieldOK(t, editContentKeys); ok {
			w.add(Change{Path: p, New: body, Created: true})
		}
	}
	if edits, ok := t["edits"].([]any); ok {
		for _, e := range edits {
			if m, ok := e.(map[string]any); ok {
				old, oldOK := firstStringFieldOK(m, editOldKeys)
				nw, newOK := firstStringFieldOK(m, editNewKeys)
				if oldOK && newOK {
					w.add(Change{Path: p, Old: old, New: nw})
				}
			}
		}
	}
}

func firstStringField(m map[string]any, keys []string) string {
	s, _ := firstStringFieldOK(m, keys)
	return s
}

func firstStringFieldOK(m map[string]any, keys []string) (string, bool) {
	for _, k := range keys {
		if s, ok := m[k].(string); ok {
			return s, true
		}
	}
	return "", false
}

// commonDir is the directory every absolute edit path sits under, for a
// transcript that never names the directory it ran in.
func commonDir(cs []Change) string {
	dir := ""
	for _, c := range cs {
		p := strings.ReplaceAll(c.Path, `\`, "/")
		if !absPath(p) {
			continue
		}
		d := path.Dir(p)
		if dir == "" {
			dir = d
			continue
		}
		for dir != "/" && dir != "." && !driveRoot(dir) && d != dir && !strings.HasPrefix(d, dir+"/") {
			dir = path.Dir(dir)
		}
	}
	// A bare drive (C:) shared by sibling directories is no project directory,
	// as "/" is not.
	if dir == "/" || dir == "." || driveRoot(dir) {
		return ""
	}
	return dir
}

// driveRoot reports whether d is a bare Windows drive, like C:.
func driveRoot(d string) bool {
	return len(d) == 2 && d[1] == ':' && ('a' <= d[0]|0x20 && d[0]|0x20 <= 'z')
}
