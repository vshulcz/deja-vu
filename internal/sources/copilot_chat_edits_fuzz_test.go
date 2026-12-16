package sources

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

const copilotEditsPool = "/work/projA/internal/pool/pool.go"

// An insert whose code is empty or only elision markers wrote nothing, so it
// names no file. One that wrote even a short line still names its file.
func TestCopilotChatInsertEditNamesAFileOnlyWhenItWrote(t *testing.T) {
	insert := func(code string) copilotChatChange {
		return copilotChatCallChange("insert_edit_into_file", map[string]any{
			"explanation": "x", "filePath": copilotEditsPool, "code": code,
		})
	}
	for name, args := range map[string]map[string]any{
		"empty":         {"filePath": copilotEditsPool, "code": ""},
		"blank":         {"filePath": copilotEditsPool, "code": " \n\t\n"},
		"elisions only": {"filePath": copilotEditsPool, "code": "// ...existing code...\n\n// ...existing code above Acquire..."},
		"html elision":  {"filePath": copilotEditsPool, "code": "<!-- ...existing code... -->"},
		"no code":       {"filePath": copilotEditsPool},
	} {
		c := copilotChatCallChange("insert_edit_into_file", args)
		if len(c.files) != 0 || len(c.wrote) != 0 {
			t.Errorf("%s: files = %q, wrote = %q; want nothing", name, c.files, c.wrote)
		}
	}

	c := insert("// ...existing code...\n\tdeadline, cancel := context.WithTimeout(ctx, p.acquireTimeout)\n// ...existing code...")
	if len(c.files) != 1 || c.files[0] != copilotEditsPool || len(c.wrote) != 1 {
		t.Fatalf("a real insert: files = %q, wrote = %q", c.files, c.wrote)
	}
	c = insert("// ...existing code...\n}\n")
	if len(c.files) != 1 || c.files[0] != copilotEditsPool {
		t.Fatalf("an insert of a lone brace lost its file: files = %q", c.files)
	}
}

// VS Code writes a call's arguments as a JSON string; an already decoded
// object reads the same.
func TestCopilotChatRoundEditsAcceptsDecodedArguments(t *testing.T) {
	args := map[string]any{"filePath": copilotEditsPool, "oldString": "func (p *Pool) Acquire() (*Conn, error) {", "newString": "func (p *Pool) Acquire(ctx context.Context) (*Conn, error) {"}
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	req := func(arguments any) map[string]any {
		return map[string]any{"result": map[string]any{"metadata": map[string]any{
			"toolCallRounds": []any{map[string]any{"toolCalls": []any{
				map[string]any{"name": "replace_string_in_file", "id": "c1", "arguments": arguments},
			}}},
		}}}
	}
	want := copilotEditsPool + "\nfunc (p *Pool) Acquire() (*Conn, error) {"
	at := time.Unix(1763727104, 0)
	for name, arguments := range map[string]any{"string": string(raw), "object": args} {
		got := copilotChatRoundEdits(req(arguments), at)
		if len(got) != 1 || got[0].Text != want || got[0].Role != RoleEdit {
			t.Errorf("%s arguments: edits = %#v, want %q", name, got, want)
		}
	}
	for name, arguments := range map[string]any{"empty string": "", "bad json": "{", "number": 3, "nil": nil, "array": []any{args}} {
		if got := copilotChatRoundEdits(req(arguments), at); len(got) != 0 {
			t.Errorf("%s arguments: edits = %#v, want none", name, got)
		}
	}
}

// A refused call is known by its flags as well as its text, and the text in
// any case.
func TestCopilotChatCallFailedReadsFlagsAndAnyCase(t *testing.T) {
	text := func(v string) map[string]any {
		return map[string]any{"content": []any{map[string]any{"kind": "text", "value": v}}}
	}
	failed := map[string]any{
		"ERROR prefix":        text("ERROR: Your input to the tool was invalid"),
		"lowercase error:":    text("error: file not found"),
		"mixed case":          text("Error while calling tool: File already exists"),
		"leading space":       text("  ERROR while calling tool"),
		"patch failed":        text("Applying patch failed with error: no match"),
		"patch failed, lower": text("applying patch failed with error"),
		"isError":             map[string]any{"isError": true},
		"hasError":            map[string]any{"hasError": true, "content": []any{map[string]any{"value": "ok"}}},
		"isError and text":    map[string]any{"isError": true, "content": []any{map[string]any{"value": "The file was edited"}}},
		"second part refuses": map[string]any{"content": []any{map[string]any{"value": "note"}, map[string]any{"value": "error: x"}}},
	}
	for name, res := range failed {
		if !copilotChatCallFailed(res) {
			t.Errorf("%s: not read as failed", name)
		}
	}
	ok := map[string]any{
		"success text":   text("The following files were successfully edited: pool.go"),
		"flags false":    map[string]any{"isError": false, "hasError": false, "content": []any{map[string]any{"value": "done"}}},
		"flag as string": map[string]any{"isError": "true"},
		"error mid-text": text("Fixed the error in pool.go"),
		"nil":            nil,
		"not a map":      "ERROR",
		"empty":          map[string]any{},
		"short value":    text("err"),
	}
	for name, res := range ok {
		if copilotChatCallFailed(res) {
			t.Errorf("%s: read as failed", name)
		}
	}
}

// A refused call in a stored request adds no edit, whichever way it says so.
func TestCopilotChatRoundEditsSkipsFlaggedFailures(t *testing.T) {
	args := `{"filePath":"` + copilotEditsPool + `","oldString":"const acquireTimeout = 0","newString":"const acquireTimeout = time.Second"}`
	req := map[string]any{"result": map[string]any{"metadata": map[string]any{
		"toolCallRounds": []any{map[string]any{"toolCalls": []any{
			map[string]any{"name": "replace_string_in_file", "id": "a", "arguments": args},
			map[string]any{"name": "replace_string_in_file", "id": "b", "arguments": args},
			map[string]any{"name": "replace_string_in_file", "id": "c", "arguments": args},
		}}},
		"toolCallResults": map[string]any{
			"a": map[string]any{"isError": true},
			"b": map[string]any{"content": []any{map[string]any{"value": "error: no match"}}},
			"c": map[string]any{"content": []any{map[string]any{"value": "ok"}}},
		},
	}}}
	got := copilotChatRoundEdits(req, time.Unix(0, 0))
	if len(got) != 1 {
		t.Fatalf("edits = %#v, want only call c's", got)
	}
}

func FuzzCopilotChatEdits(f *testing.F) {
	f.Add("insert_edit_into_file", `{"filePath":"/w/a.go","code":"// ...existing code...\nx := 1\n"}`, `{"isError":true}`)
	f.Add("insert_edit_into_file", `{"filePath":"/w/a.go","code":"// ...existing code..."}`, `{}`)
	f.Add("replace_string_in_file", `{"filePath":"/w/a.go","oldString":"a := 1","newString":"a := 2"}`, `{"content":[{"value":"Error: x"}]}`)
	f.Add("multi_replace_string_in_file", `{"replacements":[{"filePath":"file:///w/b.go","oldString":"b := 1","newString":"b := 2"}]}`, `{"hasError":false}`)
	f.Add("apply_patch", `{"input":"*** Begin Patch\n*** Update File: /w/c.go\n@@\n-c := 1\n+c := 2\n*** End Patch"}`, `{"content":[{"value":"applying patch failed"}]}`)
	f.Add("create_file", `"not an object"`, `null`)
	f.Fuzz(func(t *testing.T, name, argsJSON, resultJSON string) {
		var args map[string]any
		_ = json.Unmarshal([]byte(argsJSON), &args)
		var result any
		_ = json.Unmarshal([]byte(resultJSON), &result)

		c := copilotChatCallChange(name, args)
		for _, p := range c.files {
			if p == "" || strings.ContainsAny(p, "\n\r") {
				t.Fatalf("file %q is not one line", p)
			}
		}
		if name == "insert_edit_into_file" {
			code, _ := args["code"].(string)
			if strings.TrimSpace(withoutElisions(code)) == "" && len(c.files) != 0 {
				t.Fatalf("an insert that wrote nothing named %q", c.files)
			}
			if len(c.wrote) > 0 && len(c.files) != 1 {
				t.Fatalf("an insert wrote %q with files %q", c.wrote, c.files)
			}
		}

		// The same call stored with its arguments as a string and as an
		// object gives the same edits, and a failed result gives none.
		req := func(arguments any) map[string]any {
			return map[string]any{"result": map[string]any{"metadata": map[string]any{
				"toolCallRounds":  []any{map[string]any{"toolCalls": []any{map[string]any{"name": name, "id": "x", "arguments": arguments}}}},
				"toolCallResults": map[string]any{"x": result},
			}}}
		}
		at := time.Unix(0, 0)
		fromString := copilotChatRoundEdits(req(argsJSON), at)
		if args != nil {
			fromObject := copilotChatRoundEdits(req(args), at)
			if len(fromString) != len(fromObject) {
				t.Fatalf("string arguments gave %d edits, object %d", len(fromString), len(fromObject))
			}
			for i := range fromString {
				if fromString[i].Text != fromObject[i].Text {
					t.Fatalf("edit %d: %q vs %q", i, fromString[i].Text, fromObject[i].Text)
				}
			}
		}
		if copilotChatCallFailed(result) && len(fromString) != 0 {
			t.Fatalf("a failed call added %d edits", len(fromString))
		}
	})
}
