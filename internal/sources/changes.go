package sources

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/vshulcz/deja-vu/internal/model"
)

// Change is one edit a session made to a file, both sides as text: what was
// there and what the session left. The index keeps the written side only as
// line hashes (RoleWrote), so the code a session came to is read back from its
// transcript when a reader asks for that session, never stored a second time.
type Change struct {
	Path string
	Old  string
	New  string
	// Created marks a whole-file write: a file the session brought into being
	// rather than one it edited.
	Created bool
	// Reverted marks a later revert/deletion of Path, used by FinalChanges to
	// drop reverted edits for that path.
	Reverted bool
	// TestFailed marks edits whose subsequent test run in the session failed.
	TestFailed bool
	// call is the tool call that made the change, to drop it when the
	// harness reports that call failed.
	call string
	// git marks a `git add` of Path ("" is every file) or a `git commit`, not
	// an edit. staged and committed are set on the edits those covered, and
	// toCommit on a revert that leaves committed edits in place.
	git                         string
	staged, committed, toCommit bool
}

// withoutFailed drops the changes whose tool call came back an error: an
// edit refused, denied or aimed at text that was not there changed nothing.
func withoutFailed(cs []Change, failed map[string]bool) []Change {
	if len(failed) == 0 {
		return cs
	}
	out := cs[:0]
	for _, c := range cs {
		if c.call == "" || !failed[c.call] {
			out = append(out, c)
		}
	}
	return out
}

// Changes reads the edits a session made back from its transcript, in the
// order they were made, with paths relative to the directory it ran in. Nil
// for a harness whose transcript it cannot read edits from, or when the file
// is gone.
func Changes(s model.Session) []Change {
	if s.Path == "" {
		return nil
	}
	switch s.Harness {
	case "claude":
		return claudeChanges(s.Path, s.ID)
	case "codex":
		return codexChanges(s.Path)
	case "antigravity":
		return antigravityChanges(s.Path)
	}
	return genericChanges(s)
}

const antigravityChangesMaxTailBytes = 32 << 20

func decodeAntigravityChangeLine(res jsonLine) map[string]any {
	if res.long {
		if res.ok {
			return res.m
		}
		return nil
	}
	if len(res.raw) == 0 {
		return nil
	}
	raw := res.raw
	hasEdit := bytes.Contains(raw, []byte(`"edit_file"`)) ||
		bytes.Contains(raw, []byte(`"write_file"`)) ||
		bytes.Contains(raw, []byte(`"write_to_file"`))
	hasCwd := bytes.Contains(raw, []byte(`"Cwd"`)) || bytes.Contains(raw, []byte(`"cwd"`))
	hasTrunc := bytes.Contains(raw, []byte(`"truncated_fields"`)) && bytes.Contains(raw, []byte(`"tool_calls"`))
	if !hasEdit && !hasCwd && !hasTrunc {
		return nil
	}
	if decoded, ok, _ := decodeJSONObjectLine(raw); ok {
		return decoded
	}
	return nil
}

func antigravityChanges(file string) []Change {
	f, err := os.Open(file)
	if err != nil && filepath.Base(file) == "transcript.jsonl" {
		full := filepath.Join(filepath.Dir(file), "transcript_full.jsonl")
		if f2, err2 := os.Open(full); err2 == nil {
			f = f2
			file = full
			err = nil
		}
	}
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		return nil
	}
	trimmedTail := false
	if fi.Size() > antigravityChangesMaxTailBytes {
		if _, serr := f.Seek(fi.Size()-antigravityChangesMaxTailBytes, io.SeekStart); serr != nil {
			return nil
		}
		trimmedTail = true
	}
	r := jsonlReader()
	r.Reset(f)
	defer func() {
		r.Reset(nil)
		jsonlReaders.Put(r)
	}()
	if trimmedTail {
		for {
			_, serr := r.ReadSlice('\n')
			if !errors.Is(serr, bufio.ErrBufferFull) {
				if serr != nil {
					return nil
				}
				break
			}
		}
	}
	var fullLog *antigravityFullLog
	defer func() {
		fullLog.Close()
	}()
	type editWithCwd struct {
		ch  Change
		cwd string
	}
	var entries []editWithCwd
	var cwds []string
	cwd := ""
	for {
		res, rerr := readJSONLine(r)
		m := decodeAntigravityChangeLine(res)
		if m != nil && str(m["source"]) == "MODEL" && str(m["type"]) == "PLANNER_RESPONSE" {
			if slices.Contains(antigravityHydrateFields(m), "tool_calls") {
				if fullLog == nil {
					fullLog = newAntigravityFullLog(file)
				}
				fullLog.hydrate(m)
			}
			toolCalls, _ := m["tool_calls"].([]any)
			for _, raw := range toolCalls {
				call, _ := raw.(map[string]any)
				args, _ := call["args"].(map[string]any)
				if c := firstNonEmpty(antigravityArg(args, "Cwd"), antigravityArg(args, "cwd")); c != "" {
					cwd = c
					if !slices.Contains(cwds, c) {
						cwds = append(cwds, c)
					}
				}
				if args["ArtifactMetadata"] != nil {
					continue
				}
				p := antigravityArgPath(firstNonEmpty(antigravityArg(args, "TargetFile"), antigravityArg(args, "Path")))
				if p == "" || strings.ContainsAny(p, "\n\r") {
					continue
				}
				var ch Change
				switch str(call["name"]) {
				case "edit_file":
					ch = Change{Path: p, Old: antigravityArg(args, "Target"), New: antigravityArg(args, "Replacement")}
				case "write_file":
					ch = Change{Path: p, New: antigravityArg(args, "Content"), Created: true}
				case "write_to_file":
					ch = Change{Path: p, New: antigravityArg(args, "CodeContent"), Created: true}
				default:
					continue
				}
				entries = append(entries, editWithCwd{ch: ch, cwd: cwd})
			}
		}
		if rerr != nil {
			break
		}
	}
	if len(entries) == 0 {
		return nil
	}
	bestRel := func(preferred, p string) string {
		if preferred != "" {
			if r := relTo(preferred, p); r != p && !absPath(r) && r != ".." && !strings.HasPrefix(r, "../") {
				return r
			}
		}
		bestRoot := ""
		bestOut := p
		for _, c := range cwds {
			r := relTo(c, p)
			if r == p || absPath(r) || r == ".." || strings.HasPrefix(r, "../") {
				continue
			}
			if len(c) > len(bestRoot) {
				bestRoot = c
				bestOut = r
			}
		}
		return bestOut
	}
	rawChanges := make([]Change, len(entries))
	for i, e := range entries {
		rawChanges[i] = e.ch
	}
	fallbackCwd := commonDir(rawChanges)
	out := make([]Change, 0, len(entries))
	seen := map[Change]bool{}
	for _, e := range entries {
		ch := e.ch
		rel := bestRel(e.cwd, ch.Path)
		if rel == ch.Path && fallbackCwd != "" {
			rel = relTo(fallbackCwd, ch.Path)
		}
		ch.Path = rel
		if !seen[ch] {
			seen[ch] = true
			out = append(out, ch)
		}
	}
	return finalizeSessionPaths(out)
}

type claudeMsgPart struct {
	inline    bool
	typ       string
	id        string
	name      string
	input     json.RawMessage
	toolUseID string
	isErr     bool
	text      string
}

func decodeClaudeMsgParts(raw json.RawMessage) []claudeMsgPart {
	trimmed := trimJSONSpace(raw)
	if len(trimmed) == 0 {
		return nil
	}
	var out []claudeMsgPart
	appendInline := func(s string) {
		for _, blk := range parseInlineBlocks(s) {
			switch blk.typ {
			case "tool_use":
				out = append(out, claudeMsgPart{
					inline: true,
					typ:    "tool_use",
					name:   blk.name,
					input:  blk.input,
				})
			case "tool_result":
				out = append(out, claudeMsgPart{
					inline: true,
					typ:    "tool_result",
					isErr:  blk.isErr,
					text:   blk.text,
				})
			}
		}
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			appendInline(s)
		}
		return out
	}
	var elems []json.RawMessage
	if json.Unmarshal(trimmed, &elems) != nil {
		return nil
	}
	for _, el := range elems {
		et := trimJSONSpace(el)
		if len(et) == 0 {
			continue
		}
		if et[0] == '"' {
			var s string
			if json.Unmarshal(et, &s) == nil {
				appendInline(s)
			}
			continue
		}
		var obj struct {
			Type      string          `json:"type"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
			Text      string          `json:"text"`
			ToolUseID string          `json:"tool_use_id"`
			IsError   bool            `json:"is_error"`
			Content   json.RawMessage `json:"content"`
		}
		if json.Unmarshal(et, &obj) != nil {
			continue
		}
		switch obj.Type {
		case "tool_use":
			out = append(out, claudeMsgPart{
				typ:   "tool_use",
				id:    obj.ID,
				name:  obj.Name,
				input: obj.Input,
			})
		case "tool_result":
			txt := claudeResultText(obj.Content)
			if txt == "" {
				txt = obj.Text
			}
			out = append(out, claudeMsgPart{
				typ:       "tool_result",
				toolUseID: obj.ToolUseID,
				isErr:     obj.IsError || strings.HasPrefix(strings.TrimSpace(txt), "<tool_use_error>"),
				text:      txt,
			})
		case "", "text":
			txt := obj.Text
			if txt == "" {
				txt = claudeResultText(obj.Content)
			}
			if txt != "" {
				appendInline(txt)
			}
		}
	}
	return out
}

func claudeResultText(raw json.RawMessage) string {
	trimmed := trimJSONSpace(raw)
	if len(trimmed) == 0 {
		return ""
	}
	if trimmed[0] == '"' {
		var s string
		if json.Unmarshal(trimmed, &s) == nil {
			return s
		}
		return ""
	}
	var arr []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(trimmed, &arr) == nil {
		var parts []string
		for _, a := range arr {
			if a.Text != "" {
				parts = append(parts, a.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

type pendingInlineKind uint8

const (
	pendingOther pendingInlineKind = iota
	pendingEdit
	pendingBash
)

type pendingInlineCall struct {
	kind        pendingInlineKind
	callID      string
	revertPaths []Change
	isTest      bool
	editEnd     int
}

type claudeChangeTracker struct {
	out           []Change
	cwd           string
	failed        map[string]bool
	structRevert  map[string][]Change
	structTest    map[string]int
	inlinePending []pendingInlineCall
	inlineSeq     int
}

func (t *claudeChangeTracker) applyTestResult(endIdx int, failedTest bool) {
	limit := min(endIdx, len(t.out))
	for i := range limit {
		t.out[i].TestFailed = failedTest
	}
}

func (t *claudeChangeTracker) handleWriteEdit(p claudeMsgPart) {
	var in struct {
		FilePath  string `json:"file_path"`
		OldString string `json:"old_string"`
		NewString string `json:"new_string"`
		Content   string `json:"content"`
		Edits     []struct {
			OldString string `json:"old_string"`
			NewString string `json:"new_string"`
		} `json:"edits"`
	}
	if json.Unmarshal(p.input, &in) != nil || in.FilePath == "" || strings.ContainsAny(in.FilePath, "\n\r") {
		if p.inline {
			t.inlinePending = append(t.inlinePending, pendingInlineCall{kind: pendingOther})
		}
		return
	}
	callID := p.id
	if p.inline || callID == "" || callID == inlineToolID {
		t.inlineSeq++
		callID = "__inline_" + strconv.Itoa(t.inlineSeq)
	}
	rel := cleanRepoPath(relTo(t.cwd, in.FilePath))
	before := len(t.out)
	switch p.name {
	case "Write":
		t.out = append(t.out, Change{Path: rel, New: in.Content, Created: true, call: callID})
	case "Edit":
		t.out = append(t.out, Change{Path: rel, Old: in.OldString, New: in.NewString, call: callID})
	case "MultiEdit":
		for _, e := range in.Edits {
			t.out = append(t.out, Change{Path: rel, Old: e.OldString, New: e.NewString, call: callID})
		}
	}
	if !p.inline {
		return
	}
	if len(t.out) > before {
		t.inlinePending = append(t.inlinePending, pendingInlineCall{kind: pendingEdit, callID: callID})
	} else {
		t.inlinePending = append(t.inlinePending, pendingInlineCall{kind: pendingOther})
	}
}

func (t *claudeChangeTracker) handleBash(p claudeMsgPart) {
	var in struct {
		Command string `json:"command"`
	}
	if json.Unmarshal(p.input, &in) != nil {
		if p.inline {
			t.inlinePending = append(t.inlinePending, pendingInlineCall{kind: pendingOther})
		}
		return
	}
	command := in.Command
	if p.name == "PowerShell" {
		// PowerShell escapes with a backtick, so a backslash is a path separator.
		command = strings.ReplaceAll(command, `\`, "/")
	}
	reverts := parseShellRevert(command)
	isTest := len(t.out) > 0 && isTestCommand(command)
	if p.inline || p.id == "" || p.id == inlineToolID {
		kind := pendingOther
		if len(reverts) > 0 || isTest {
			kind = pendingBash
		}
		t.inlinePending = append(t.inlinePending, pendingInlineCall{
			kind:        kind,
			revertPaths: reverts,
			isTest:      isTest,
			editEnd:     len(t.out),
		})
		return
	}
	if len(reverts) > 0 {
		t.structRevert[p.id] = reverts
	}
	if isTest {
		t.structTest[p.id] = len(t.out)
	}
}

func (t *claudeChangeTracker) handleToolUse(p claudeMsgPart) {
	switch p.name {
	case "Write", "Edit", "MultiEdit":
		t.handleWriteEdit(p)
	default:
		if claudeShellTools[p.name] {
			t.handleBash(p)
		} else if p.inline {
			t.inlinePending = append(t.inlinePending, pendingInlineCall{kind: pendingOther})
		}
	}
}

func (t *claudeChangeTracker) handleToolResult(p claudeMsgPart) {
	if !p.inline && p.toolUseID != "" && p.toolUseID != inlineToolID {
		if p.isErr {
			t.failed[p.toolUseID] = true
		}
		if rps, ok := t.structRevert[p.toolUseID]; ok {
			delete(t.structRevert, p.toolUseID)
			if !p.isErr {
				t.out = append(t.out, marksIn(t.cwd, rps)...)
			}
		}
		if endIdx, ok := t.structTest[p.toolUseID]; ok {
			delete(t.structTest, p.toolUseID)
			t.applyTestResult(endIdx, p.isErr || testOutputFailed(p.text))
		}
		return
	}
	if len(t.inlinePending) == 0 {
		return
	}
	pend := t.inlinePending[0]
	t.inlinePending = t.inlinePending[1:]
	switch pend.kind {
	case pendingEdit:
		if p.isErr && pend.callID != "" {
			t.failed[pend.callID] = true
		}
	case pendingBash:
		if !p.isErr {
			t.out = append(t.out, marksIn(t.cwd, pend.revertPaths)...)
		}
		if pend.isTest {
			t.applyTestResult(pend.editEnd, p.isErr || testOutputFailed(p.text))
		}
	case pendingOther:
		// Non-edit, non-revert/test inline call leaves no change state.
	}
}

func claudeChanges(file, id string) []Change {
	t := claudeChangeTracker{
		failed:       map[string]bool{},
		structRevert: map[string][]Change{},
		structTest:   map[string]int{},
	}

	_ = scanJSONLBytes(file, 0, func(line []byte) {
		hasFilePath := bytes.Contains(line, []byte("file_path"))
		hasToolUse := bytes.Contains(line, []byte("tool_use"))
		hasCommand := len(t.out) > 0 && bytes.Contains(line, []byte("command"))
		hasResult := (len(t.out) > 0 || len(t.inlinePending) > 0) &&
			(bytes.Contains(line, []byte("tool_result")) || bytes.Contains(line, []byte("is_error")))
		if !hasFilePath && !hasToolUse && !hasCommand && !hasResult && (t.cwd != "" || !bytes.Contains(line, []byte(`"cwd"`))) {
			return
		}
		var v struct {
			Type      string `json:"type"`
			SessionID string `json:"sessionId"`
			Cwd       string `json:"cwd"`
			Message   struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &v) != nil || (v.Type != "assistant" && v.Type != "user") {
			return
		}
		if id != "" && v.SessionID != "" && v.SessionID != id {
			return
		}
		if v.Cwd != "" {
			t.cwd = v.Cwd
		}
		for _, p := range decodeClaudeMsgParts(v.Message.Content) {
			switch p.typ {
			case "tool_use":
				t.handleToolUse(p)
			case "tool_result":
				t.handleToolResult(p)
			}
		}
	})
	return finalizeSessionPaths(withoutFailed(t.out, t.failed))
}

// relTo is p relative to the directory the session ran in, when it is under
// it; otherwise p as written. Paths are compared in slash form, so a
// transcript reads the same whichever OS wrote it and whichever reads it.
func relTo(cwd, p string) string {
	if cwd == "" {
		return p
	}
	base := path.Clean(strings.ReplaceAll(cwd, `\`, "/"))
	full := strings.ReplaceAll(p, `\`, "/")
	if !absPath(full) {
		full = base + "/" + full
	}
	full = path.Clean(full)
	if full == base {
		return p
	}
	if r, ok := strings.CutPrefix(full, strings.TrimSuffix(base, "/")+"/"); ok {
		return r
	}
	return p
}

// absPath reports whether p, in slash form, is absolute on any OS: rooted, or
// with a drive letter.
func absPath(p string) bool {
	return strings.HasPrefix(p, "/") || len(p) >= 3 && p[1] == ':' && p[2] == '/'
}

// marksIn is the marks of a command run in cwd, with paths as edits have them.
func marksIn(cwd string, marks []Change) []Change {
	for i := range marks {
		marks[i].Path = cleanRepoPath(relTo(cwd, marks[i].Path))
	}
	return marks
}

// unreverted is the edits in cs that no later revert threw away.
func unreverted(cs []Change) []Change {
	var out []Change
	added := false
	for _, c := range cs {
		switch {
		case c.Reverted:
			out = slices.DeleteFunc(out, func(o Change) bool { return o.Path == c.Path && (!c.toCommit || !o.committed) })
		case c.git == "add":
			added = true
			for i, o := range out {
				// The suffix is for a path given from a subdirectory.
				if c.Path == "" || strings.HasPrefix(o.Path+"/", c.Path+"/") || strings.HasSuffix(o.Path, "/"+c.Path) {
					out[i].staged = true
				}
			}
		case c.git == "commit":
			// With no add seen, the files were staged out of view: any may be in.
			for i := range out {
				out[i].committed = out[i].committed || out[i].staged || !added
			}
			added = false
		default:
			out = append(out, c)
		}
	}
	return out
}

// FinalChanges is what a session's edits came to: an edit that rewrites text
// an earlier edit put in is folded into that earlier one, so each change reads
// from the code as it was to the code as the session left it, and files the
// agent wrote for itself — a reproduction script, a debug print, its own
// notes — are left out. Non-test changes appear newest-first, followed by test
// changes ordered newest-first.
func FinalChanges(cs []Change) []Change {
	var kept []Change
	var keptOrd []int
	for idx, c := range unreverted(cs) {
		if scratchFile(c, cs) {
			continue
		}
		folded := false
		for i := len(kept) - 1; i >= 0 && c.Old != ""; i-- {
			if kept[i].Path == c.Path && strings.Contains(kept[i].New, c.Old) {
				kept[i].New = strings.Replace(kept[i].New, c.Old, c.New, 1)
				if c.TestFailed {
					kept[i].TestFailed = true
				}
				keptOrd[i] = idx
				folded = true
				break
			}
		}
		if !folded {
			kept = append(kept, c)
			keptOrd = append(keptOrd, idx)
		}
	}
	type orderedChange struct {
		c   Change
		ord int
	}
	var code, tests []orderedChange
	for i, c := range kept {
		item := orderedChange{c: c, ord: keptOrd[i]}
		if testPath(c.Path) {
			tests = append(tests, item)
		} else {
			code = append(code, item)
		}
	}
	sortNewest := func(items []orderedChange) {
		for i := 1; i < len(items); i++ {
			cur := items[i]
			j := i - 1
			for j >= 0 && items[j].ord < cur.ord {
				items[j+1] = items[j]
				j--
			}
			items[j+1] = cur
		}
	}
	sortNewest(code)
	sortNewest(tests)
	out := make([]Change, 0, len(code)+len(tests))
	for _, item := range code {
		out = append(out, item.c)
	}
	for _, item := range tests {
		out = append(out, item.c)
	}
	return out
}

// scratchFile is a file the session created to try something out rather than
// a change to the project: outside the directory it ran in, under a temporary
// directory, or a new file whose name says it is a reproduction, a debug aid
// or the agent's notes.
func scratchFile(c Change, all []Change) bool {
	if c.Reverted {
		return true
	}
	p := strings.TrimPrefix(strings.ReplaceAll(c.Path, `\`, "/"), "./")
	low := strings.ToLower(p)
	if strings.Contains(low, "site-packages/") || strings.Contains(low, "swebench_") {
		return true
	}
	if absPath(p) || strings.HasPrefix(p, "..") || strings.Contains(p, "/tmp/") || strings.HasPrefix(p, "tmp/") {
		return true
	}
	created := c.Created
	for _, o := range all {
		if o.Path == p && o.Created {
			created = true
		}
	}
	if !created {
		return false
	}
	base := strings.ToLower(path.Base(p))
	for _, pre := range []string{"reproduce", "repro_", "debug", "scratch", "verify_", "check_"} {
		if strings.HasPrefix(base, pre) {
			return true
		}
	}
	if strings.HasSuffix(base, ".md") {
		switch base {
		case "readme.md", "changelog.md", "contributing.md":
			return false
		}
		return !strings.Contains(p, "docs/")
	}
	// A test file the agent made beside the code rather than in the
	// project's tests is a check it ran, not one it kept.
	return (strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.py")) && !testDir(p)
}

// cleanRepoPath normalizes transcript paths and strips container /testbed/ prefixes.
func cleanRepoPath(p string) string {
	s := strings.TrimSpace(strings.ReplaceAll(p, `\`, "/"))
	s = strings.TrimPrefix(s, "./")
	if s == "" {
		return ""
	}
	if i := strings.Index(s, "/testbed/"); i >= 0 {
		s = s[i+len("/testbed/"):]
	} else if rest, ok := strings.CutPrefix(s, "testbed/"); ok {
		s = rest
	}
	s = path.Clean(s)
	if s == "." {
		return ""
	}
	return s
}

func finalizeSessionPaths(cs []Change) []Change {
	if len(cs) == 0 {
		return cs
	}
	var absCandidates []Change
	for i := range cs {
		cs[i].Path = cleanRepoPath(cs[i].Path)
		low := strings.ToLower(cs[i].Path)
		if !absPath(cs[i].Path) || strings.Contains(low, "site-packages/") || strings.Contains(low, "swebench_") || strings.Contains(low, "/tmp/") {
			continue
		}
		absCandidates = append(absCandidates, cs[i])
	}
	if dir := commonDir(absCandidates); dir != "" && strings.Count(strings.Trim(dir, "/"), "/") >= 1 {
		prefix := strings.TrimSuffix(dir, "/") + "/"
		for i := range cs {
			if rest, ok := strings.CutPrefix(cs[i].Path, prefix); ok && rest != "" {
				cs[i].Path = rest
			}
		}
	}
	return cs
}

func splitShellSegments(cmd string) [][]string {
	var segs [][]string
	var cur []string
	var tok strings.Builder
	inToken := false
	var quote byte
	flushTok := func() {
		if inToken {
			cur = append(cur, tok.String())
			tok.Reset()
			inToken = false
		}
	}
	flushSeg := func() {
		flushTok()
		if len(cur) > 0 {
			segs = append(segs, cur)
			cur = nil
		}
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if quote != 0 {
			switch {
			case c == quote:
				quote = 0
			case c == '\\' && quote == '"' && i+1 < len(cmd):
				i++
				tok.WriteByte(cmd[i])
			default:
				tok.WriteByte(c)
			}
			inToken = true
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
			inToken = true
		case '\\':
			if i+1 < len(cmd) {
				i++
				tok.WriteByte(cmd[i])
				inToken = true
			}
		case ' ', '\t', '\r':
			flushTok()
		case '\n', ';':
			flushSeg()
		case '|', '&':
			if i+1 < len(cmd) && cmd[i+1] == c {
				i++
				flushSeg()
			} else {
				flushSeg()
			}
		default:
			tok.WriteByte(c)
			inToken = true
		}
	}
	flushSeg()
	return segs
}

func trimShellPrefixes(args []string) []string {
	for len(args) > 0 {
		a := args[0]
		if a == "env" || a == "command" {
			args = args[1:]
			continue
		}
		if a == "timeout" && len(args) >= 2 {
			args = args[2:]
			continue
		}
		if eq := strings.IndexByte(a, '='); eq > 0 && !strings.HasPrefix(a, "-") && !strings.Contains(a[:eq], "/") {
			args = args[1:]
			continue
		}
		break
	}
	return args
}

func stripRedirections(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == ">" || a == ">>" || a == "2>" || a == "&>" || a == "<" {
			i++
			continue
		}
		if strings.HasPrefix(a, "2>") || strings.HasPrefix(a, ">") || strings.HasPrefix(a, "1>") || strings.HasPrefix(a, "&>") {
			continue
		}
		out = append(out, a)
	}
	return out
}

func parseRmRevert(args []string, addPath func(string)) {
	pastFlags := false
	for _, a := range args {
		if a == "--" {
			pastFlags = true
			continue
		}
		if !pastFlags && strings.HasPrefix(a, "-") {
			continue
		}
		addPath(a)
	}
}

func parseGitCheckoutRevert(rest []string, addPath func(string)) {
	if dash := slicesIndex(rest, "--"); dash >= 0 {
		for _, a := range rest[dash+1:] {
			addPath(a)
		}
		return
	}
	candidates := make([]string, 0, 8)
	for _, a := range rest {
		if a == "-b" || a == "-B" || a == "--orphan" || a == "--track" {
			return
		}
		if !strings.HasPrefix(a, "-") && strings.Contains(a, ".") {
			candidates = append(candidates, a)
		}
	}
	for _, c := range candidates {
		addPath(c)
	}
}

func parseGitRestoreRevert(rest []string, addPath func(string)) {
	stagedOnly := false
	worktree := false
	dash := -1
	for idx, a := range rest {
		if a == "--" {
			dash = idx
			break
		}
		if a == "-S" || a == "--staged" {
			stagedOnly = true
		}
		if a == "-W" || a == "--worktree" {
			worktree = true
		}
	}
	if stagedOnly && !worktree {
		return
	}
	start := 0
	if dash >= 0 {
		start = dash + 1
	}
	for j := start; j < len(rest); j++ {
		a := rest[j]
		if dash < 0 {
			if a == "-s" || a == "--source" {
				j++
				continue
			}
			if strings.HasPrefix(a, "-") {
				continue
			}
		}
		addPath(a)
	}
}

// gitSubcommand is the subcommand after git's own options, and its arguments.
func gitSubcommand(args []string) (string, []string) {
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "-C" || a == "-c" || a == "--git-dir" || a == "--work-tree" {
			i += 2
			continue
		}
		if strings.HasPrefix(a, "-") {
			i++
			continue
		}
		break
	}
	if i >= len(args) {
		return "", nil
	}
	return args[i], args[i+1:]
}

var (
	gitAllFlag   = regexp.MustCompile(`^-[^-m]*[aAu]|^--(all|update)$`)
	gitValueFlag = regexp.MustCompile(`^-[^-mFCct]*[mFCct]$|^--(message|file|author|date|fixup|trailer)$`)
)

// parseGitSave reads what a `git add` or `git commit` covers: an add mark for
// each path it names, "" for every file or when the path cannot be told.
func parseGitSave(sub string, rest []string) []Change {
	var out []Change
	all := false
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		all = all || gitAllFlag.MatchString(a)
		switch {
		case sub == "commit" && gitValueFlag.MatchString(a):
			i++
			if i < len(rest) && strings.HasPrefix(rest[i], "$(") {
				i = len(rest) // a heredoc message, which its own quotes may have split
			}
		case strings.ContainsAny(a, "*?[$:"):
			out = append(out, Change{git: "add"})
		case !strings.HasPrefix(a, "-"):
			out = append(out, Change{Path: a, git: "add"})
		}
	}
	if all && len(out) == 0 {
		out = append(out, Change{git: "add"})
	}
	if sub == "commit" {
		out = append(out, Change{git: "commit"})
	}
	return out
}

// namesSource reports whether a checkout or restore names a commit to take the
// file from, which may be older than what the session committed.
func namesSource(sub string, rest []string) bool {
	dash := slicesIndex(rest, "--")
	for i, a := range rest {
		if i == dash {
			break
		}
		if sub == "restore" && (a == "-s" || strings.HasPrefix(a, "--source")) ||
			sub == "checkout" && a != "HEAD" && !strings.HasPrefix(a, "-") && (dash >= 0 || !strings.Contains(a, ".")) {
			return true
		}
	}
	return false
}

// parseShellRevert extracts repo file paths explicitly reverted or deleted by
// shell commands such as `git checkout -- ...`, `git restore ...`, or `rm ...`,
// and the `git add` and `git commit` marks between them, in order.
func parseShellRevert(cmd string) []Change {
	var out []Change
	toCommit := false
	addPath := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || p == "." || p == ".." || strings.HasPrefix(p, "-") {
			return
		}
		out = append(out, Change{Path: p, Reverted: true, toCommit: toCommit})
	}
	for _, seg := range splitShellSegments(cmd) {
		args := stripRedirections(trimShellPrefixes(seg))
		if len(args) < 2 {
			continue
		}
		bin := path.Base(strings.ReplaceAll(args[0], `\`, "/"))
		switch bin {
		case "rm":
			toCommit = false
			parseRmRevert(args[1:], addPath)
		case "git":
			sub, rest := gitSubcommand(args[1:])
			toCommit = !namesSource(sub, rest)
			switch sub {
			case "checkout":
				parseGitCheckoutRevert(rest, addPath)
			case "restore":
				parseGitRestoreRevert(rest, addPath)
			case "add", "commit":
				out = append(out, parseGitSave(sub, rest)...)
			}
		}
	}
	return out
}

func slicesIndex(xs []string, want string) int {
	for i, x := range xs {
		if x == want {
			return i
		}
	}
	return -1
}

// isTestCommand reports whether a shell command invokes a test runner.
func isTestCommand(cmd string) bool {
	for _, seg := range splitShellSegments(cmd) {
		args := stripRedirections(trimShellPrefixes(seg))
		if len(args) == 0 {
			continue
		}
		rawBin := strings.ReplaceAll(args[0], `\`, "/")
		bin := path.Base(rawBin)
		switch bin {
		case "pytest", "py.test", "unittest", "tox", "nox", "jest", "vitest", "mocha", "rspec", "phpunit", "ctest":
			return true
		case "runtests.py":
			return true
		case "go", "cargo":
			if len(args) >= 2 && args[1] == "test" {
				return true
			}
		case "npm", "pnpm", "yarn", "bun", "mvn", "gradle", "gradlew":
			if len(args) >= 2 && args[1] == "test" {
				return true
			}
		case "npx", "uv", "poetry", "pipenv":
			for _, a := range args[1:min(len(args), 4)] {
				ab := path.Base(a)
				if ab == "pytest" || ab == "unittest" || ab == "jest" || ab == "vitest" {
					return true
				}
			}
		case "manage.py":
			if len(args) >= 2 && args[1] == "test" {
				return true
			}
		case "test":
			if strings.HasSuffix(rawBin, "bin/test") {
				return true
			}
		}
		if bin == "python" || strings.HasPrefix(bin, "python3") || bin == "python2" {
			for i := 1; i < len(args); i++ {
				a := args[i]
				if a == "-c" {
					break
				}
				if a == "-m" && i+1 < len(args) {
					mod := args[i+1]
					if mod == "pytest" || mod == "unittest" {
						return true
					}
					i++
					continue
				}
				if strings.HasPrefix(a, "-") {
					continue
				}
				sb := path.Base(strings.ReplaceAll(a, `\`, "/"))
				if sb == "runtests.py" || strings.HasPrefix(sb, "test_") || strings.HasSuffix(sb, "_test.py") {
					return true
				}
				if sb == "manage.py" && i+1 < len(args) && args[i+1] == "test" {
					return true
				}
				break
			}
		}
	}
	return false
}

// testOutputFailed reports whether stdout/stderr from a test command indicates
// a failure, ignoring passing zero-failure summaries and benign Python site.py
// .pth startup warnings.
func testOutputFailed(text string) bool {
	if text == "" {
		return false
	}
	if strings.Contains(text, "<tool_use_error>") {
		return true
	}
	inSitePthWarning := false
	for line := range strings.SplitSeq(text, "\n") {
		tr := strings.TrimSpace(line)
		if tr == "" {
			continue
		}
		if strings.HasPrefix(tr, "Error processing line ") && strings.Contains(tr, ".pth:") {
			inSitePthWarning = true
			continue
		}
		if inSitePthWarning {
			if tr == "Remainder of file ignored" {
				inSitePthWarning = false
			}
			continue
		}
		if code, ok := statusCode(tr, "Exit code ", ""); ok && code != 0 {
			return true
		}
		if code, ok := statusCode(tr, "Exit code: ", ""); ok && code != 0 {
			return true
		}
		if strings.HasPrefix(tr, "FAILED ") || tr == "FAILED" || strings.HasPrefix(tr, "FAILED(") ||
			strings.HasPrefix(tr, "--- FAIL:") || strings.HasPrefix(tr, "FAIL\t") ||
			strings.HasPrefix(tr, "test result: FAILED") || strings.HasPrefix(tr, "FAIL (") ||
			strings.HasPrefix(tr, "Traceback (most recent call last):") ||
			strings.Contains(tr, "=== FAILURES ===") || strings.Contains(tr, "=== ERRORS ===") ||
			strings.Contains(tr, "FAILURES!") {
			return true
		}
		if hasNonzeroCountBefore(tr, " failed") || hasNonzeroFailureKV(tr) {
			return true
		}
	}
	return false
}

func hasNonzeroCountBefore(s, suffix string) bool {
	idx := 0
	for {
		pos := strings.Index(s[idx:], suffix)
		if pos < 0 {
			return false
		}
		end := idx + pos
		start := end
		for start > 0 && s[start-1] >= '0' && s[start-1] <= '9' {
			start--
		}
		if start < end {
			n, err := strconv.Atoi(s[start:end])
			if err == nil && n > 0 {
				return true
			}
		}
		idx = end + len(suffix)
	}
}

func hasNonzeroFailureKV(s string) bool {
	for _, key := range []string{"failures=", "errors="} {
		idx := strings.Index(s, key)
		if idx < 0 {
			continue
		}
		start := idx + len(key)
		end := start
		for end < len(s) && s[end] >= '0' && s[end] <= '9' {
			end++
		}
		if end > start {
			if n, err := strconv.Atoi(s[start:end]); err == nil && n > 0 {
				return true
			}
		}
	}
	return false
}

func testPath(p string) bool {
	base := path.Base(p)
	return testDir(p) || strings.HasPrefix(base, "test_") || strings.HasSuffix(base, "_test.go") || strings.HasSuffix(base, "_test.py") || strings.Contains(base, ".test.") || strings.Contains(base, ".spec.")
}

func testDir(p string) bool {
	return strings.HasPrefix(p, "tests/") || strings.HasPrefix(p, "test/") || strings.Contains(p, "/tests/") || strings.Contains(p, "/test/") || strings.Contains(p, "__tests__/")
}
