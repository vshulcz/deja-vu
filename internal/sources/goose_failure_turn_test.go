package sources

import (
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestGooseTurnKeepsNewestEditAcrossReads(t *testing.T) {
	if !SQLite3Available() {
		t.Skip("sqlite3 not installed")
	}
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	db := filepath.Join(root, "sessions.db")
	t.Setenv("DEJA_GOOSE_DB", db)

	const sql = `CREATE TABLE messages(id INTEGER PRIMARY KEY, session_id TEXT, role TEXT, content_json TEXT, created_timestamp INTEGER);
INSERT INTO messages VALUES
(1,'s','assistant','[{"type":"toolRequest","toolCall":{"value":{"name":"write","arguments":{"path":"before","content":"old turn"}}}}]',1),
(2,'s','user','[{"type":"text","text":"try again"}]',2),
(3,'s','assistant','[
  {"type":"toolRequest","toolCall":{"value":{"name":"edit","arguments":{"path":"a","old_text":"first","new_text":"middle"}}}},
  {"type":"toolRequest","toolCall":{"value":{"name":"developer__edit","arguments":{"path":"a","old_text":"middle","new_text":"last"}}}},
  {"type":"toolRequest","toolCall":{"value":{"name":"write","arguments":{"path":"b","content":"written"}}}}
]',3),
(4,'s','assistant','[
  {"type":"toolRequest","toolCall":{"value":{"name":"developer__text_editor","arguments":{"path":"a","command":"view"}}}},
  {"type":"toolRequest","toolCall":{"value":{"name":"read_file","arguments":{"file_path":"notes"}}}}
]',4),
(5,'s','user','[
  {"type":"toolResponse","toolResult":{"value":{"content":[{"type":"text","text":"earlier"}],"structuredContent":{"exit_code":1}}}},
  {"type":"toolResponse","toolResult":{"value":{"content":[{"type":"text","text":"latest"}],"structuredContent":{"exit_code":2}}}}
]',5);`
	if out, err := exec.CommandContext(t.Context(), "sqlite3", db, sql).CombinedOutput(); err != nil {
		t.Fatalf("create db: %v: %s", err, out)
	}
	got := GooseTurn("s")
	if got.Failure != "latest" {
		t.Errorf("failure = %q, want latest", got.Failure)
	}
	if !slices.Equal(got.Edits, []string{"notes", "a", "b"}) {
		t.Errorf("paths = %v, want [notes a b]", got.Edits)
	}
	want := []EditCall{
		{ToolName: "write", FilePath: "b", NewString: "written"},
		{ToolName: "edit", FilePath: "a", OldString: "middle", NewString: "last"},
	}
	if !slices.Equal(got.EditCalls, want) {
		t.Errorf("edit calls = %+v, want %+v", got.EditCalls, want)
	}
}

func TestGooseEditCallMutations(t *testing.T) {
	for _, tc := range []struct {
		name, command string
		mutates       bool
	}{
		{"developer__read", "", false},
		{"read_file", "", false},
		{"view_file", "", false},
		{"developer__text_editor", "view", false},
		{"edit", "", true},
		{"developer__write", "", true},
		{"text_editor", "insert", true},
		{"text_editor", "write", true},
		{"developer__text_editor", "str_replace", true},
	} {
		args := map[string]any{"path": "a", "command": tc.command}
		value := map[string]any{"name": tc.name, "arguments": args}
		got := gooseEditCall(map[string]any{"toolCall": map[string]any{"value": value}})
		if got.FilePath != "a" || got.mutates != tc.mutates {
			t.Errorf("%s %s: got %+v, want path a and mutates=%t", tc.name, tc.command, got, tc.mutates)
		}
	}
}
