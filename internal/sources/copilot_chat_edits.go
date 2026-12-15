package sources

import (
	"encoding/json"
	"maps"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

// Copilot Chat's edit tools keep both sides of a change in their arguments,
// which VS Code stores with the request: chatSessions carry them under
// result.metadata.toolCallRounds[].toolCalls[] as {name, arguments, id}, the
// arguments a JSON string, and the agent transcripts under tool.execution_start.
// The textEditGroup part the reader took before has the written text only, so
// restore and the replaced-span rule of blame had nothing from this harness
// (#595). Names and keys are the extension's: replace_string_in_file
// {filePath, oldString, newString}, multi_replace_string_in_file
// {replacements: [{filePath, oldString, newString}]}, create_file {filePath,
// content}, and apply_patch {input} in codex's patch format.
// insert_edit_into_file {explanation, filePath, code} sends the changed
// stretches with "...existing code..." standing for the rest
// (src/extension/tools/node/insertEditTool.tsx IEditFileParams), so it has a
// written side and no replaced one.
var copilotChatDialect = toolDialect{
	pathKey:   "filePath",
	pathTools: map[string]bool{"replace_string_in_file": true, "create_file": true},
	editTools: map[string]bool{"replace_string_in_file": true, "create_file": true},
	oldKey:    "oldString",
	newKey:    "newString",
}

// copilotChatChange is what one edit call did: the files it names, the spans
// it replaced, and what it wrote.
type copilotChatChange struct {
	files, spans, wrote []string
}

// copilotChatCallChange reads one edit call. A call that is not an edit
// returns nothing.
func copilotChatCallChange(name string, args map[string]any) copilotChatChange {
	var c copilotChatChange
	if args == nil {
		return c
	}
	if name == "apply_patch" {
		if in, _ := args["input"].(string); in != "" {
			c.files, c.spans, c.wrote = applyPatch(in, func(p string) string { return chatResourcePath(p) })
		}
		return c
	}
	if name == "insert_edit_into_file" {
		// An insert whose code is empty, or only "...existing code..."
		// markers, wrote nothing, so it names no file either. One that wrote
		// only lines too short to hash (a lone "}") still names its file.
		p, _ := args["filePath"].(string)
		code, _ := args["code"].(string)
		code = withoutElisions(code)
		if p = chatResourcePath(p); p != "" && !strings.ContainsAny(p, "\n\r") && strings.TrimSpace(code) != "" {
			c.files = []string{p}
			if rec := WroteRecord(p, code); rec != "" {
				c.wrote = []string{rec}
			}
		}
		return c
	}
	var calls []any
	switch name {
	case "multi_replace_string_in_file":
		for _, r := range copilotChatSlice(args["replacements"]) {
			if m, ok := r.(map[string]any); ok {
				calls = append(calls, copilotChatEditCall("replace_string_in_file", m))
			}
		}
	case "replace_string_in_file", "create_file":
		calls = append(calls, copilotChatEditCall(name, args))
	default:
		return c
	}
	if p := toolPathsIn(calls, copilotChatDialect); p != "" {
		c.files = strings.Split(p, "\n")
	}
	c.spans = editSpansIn(calls, copilotChatDialect)
	c.wrote = wroteRecordsIn(calls, copilotChatDialect)
	return c
}

// copilotChatEditCall is one call in the tool_use shape the shared extractors
// read, its path made a plain path when VS Code wrote a URI.
func copilotChatEditCall(name string, args map[string]any) map[string]any {
	in := args
	if p, _ := args["filePath"].(string); p != "" {
		if plain := chatResourcePath(p); plain != p {
			in = make(map[string]any, len(args))
			maps.Copy(in, args)
			in["filePath"] = plain
		}
	}
	return map[string]any{"type": "tool_use", "name": name, "input": in}
}

// copilotChatRoundEdits reads the replaced side of the edits a chatSessions
// request made, from its toolCallRounds. A call whose result says it failed
// changed nothing and is skipped. The written side and the files already come
// from the response's textEditGroup parts, so only the spans are added here.
func copilotChatRoundEdits(req map[string]any, t time.Time) []model.Message {
	if !IndexEdits() {
		return nil
	}
	result, _ := req["result"].(map[string]any)
	meta, _ := result["metadata"].(map[string]any)
	if meta == nil {
		return nil
	}
	results, _ := meta["toolCallResults"].(map[string]any)
	var out []model.Message
	for _, r := range copilotChatSlice(meta["toolCallRounds"]) {
		round, _ := r.(map[string]any)
		for _, c := range copilotChatSlice(round["toolCalls"]) {
			call, _ := c.(map[string]any)
			name, _ := call["name"].(string)
			args := copilotChatCallArgs(call["arguments"])
			if name == "" || args == nil {
				continue
			}
			id, _ := call["id"].(string)
			if copilotChatCallFailed(results[id]) {
				continue
			}
			for _, span := range copilotChatCallChange(name, args).spans {
				out = append(out, model.Message{Role: RoleEdit, Text: span, Time: t})
			}
		}
	}
	return out
}

// copilotChatCallArgs is a stored call's arguments: a JSON string, as VS Code
// writes them, or an object already decoded. nil when there are none.
func copilotChatCallArgs(v any) map[string]any {
	switch a := v.(type) {
	case map[string]any:
		return a
	case string:
		var args map[string]any
		if a == "" || json.Unmarshal([]byte(a), &args) != nil {
			return nil
		}
		return args
	}
	return nil
}

// copilotChatCallFailed reports whether a stored tool result is the extension
// refusing the call: "ERROR: Your input to the tool was invalid", "ERROR while
// calling tool: File already exists", "Applying patch failed with error", in
// any case, or a result flagged isError or hasError.
func copilotChatCallFailed(res any) bool {
	m, _ := res.(map[string]any)
	if b, _ := m["isError"].(bool); b {
		return true
	}
	if b, _ := m["hasError"].(bool); b {
		return true
	}
	for _, p := range copilotChatSlice(m["content"]) {
		part, _ := p.(map[string]any)
		v, _ := part["value"].(string)
		v = strings.TrimSpace(v)
		if hasPrefixFold(v, "error") || hasPrefixFold(v, "applying patch failed") {
			return true
		}
	}
	return false
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// copilotChatChangeRecords turns one call's change into the edit and wrote
// records, for the store that has no textEditGroup to take the written side
// from.
func copilotChatChangeRecords(c copilotChatChange, t time.Time) []model.Message {
	var out []model.Message
	if IndexEdits() {
		for _, span := range c.spans {
			out = append(out, model.Message{Role: RoleEdit, Text: span, Time: t})
		}
	}
	if IndexWrites() {
		for _, w := range c.wrote {
			out = append(out, model.Message{Role: RoleWrote, Text: w, Time: t})
		}
	}
	return out
}
