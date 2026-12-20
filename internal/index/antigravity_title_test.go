package index

import (
	"path/filepath"
	"testing"
)

// The row takes the name Antigravity gave the conversation, and a later name
// reaches it with the next message, without a rebuild (#6800).
func TestAntigravityRowTakesTheConversationTitle(t *testing.T) {
	tmp := parityEnv(t, map[string]string{"DEJA_ANTIGRAVITY_ROOT": "agy"})
	indexDir := filepath.Join(tmp, "idx")
	db := filepath.Join(tmp, "agy", "conversation_summaries.db")
	path := filepath.Join(tmp, "agy", "brain", "ag-title-1", ".system_generated", "logs", "transcript.jsonl")
	const key = "antigravity:ag-title-1"

	parityWrite(t, path, `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","created_at":"2026-12-18T10:00:00Z","content":"@[/work/app/desktop/start-server.ps1] why does it exit early"}`+"\n", false)
	paritySQL(t, db, `create table conversation_summaries(conversation_id text primary key, title text);
insert into conversation_summaries values('ag-title-1','Launcher script repair');`)
	parityPass(t, indexDir, false)
	if got := metaByKey(t, indexDir)[key].Title; got != "Launcher script repair" {
		t.Fatalf("title = %q, want the conversation's own", got)
	}

	paritySQL(t, db, `update conversation_summaries set title='Port conflict on startup';`)
	parityWrite(t, path, `{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","created_at":"2026-12-18T10:00:05Z","content":"The port is in use."}`+"\n", true)
	parityPass(t, indexDir, false)
	if got := metaByKey(t, indexDir)[key].Title; got != "Port conflict on startup" {
		t.Errorf("title after a rename and a new message = %q", got)
	}
}
