package sources

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCopilotAgentTranscriptPath(t *testing.T) {
	for _, tt := range []struct {
		name, parent, dir, file string
		want                    bool
	}{
		{"canonical", "GitHub.copilot-chat", "transcripts", "run.jsonl", true},
		{"folded", "github.copilot-chat", "Transcripts", "run.JSONL", true},
		{"normalized", "GitHub.copilot-chat", "transcripts", "run.jsonl" + string(filepath.Separator) + ".", true},
		{"other extension", "other.extension", "transcripts", "run.jsonl", false},
		{"other directory", "GitHub.copilot-chat", "chatSessions", "run.jsonl", false},
		{"other suffix", "GitHub.copilot-chat", "transcripts", "run.json", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := filepath.Join("workspaceStorage", "fixture", tt.parent, tt.dir) + string(filepath.Separator) + tt.file
			if got := copilotAgentTranscript(p); got != tt.want {
				t.Errorf("copilotAgentTranscript(%q) = %t, want %t", p, got, tt.want)
			}
		})
	}
}

func TestCopilotAgentTranscriptBOMKeepsStartForAgentOnlyRun(t *testing.T) {
	const stamp = "2026-09-06T15:14:41.310Z"
	const start = "\xEF\xBB\xBF" + `{"type":"session.start","data":{"sessionId":"saved-id","startTime":"` + stamp + `"}}`
	const reply = `{"type":"assistant.message","timestamp":"2026-09-06T15:14:42Z","data":{"content":"Checked the fixture."}}`
	p := filepath.Join(t.TempDir(), "GitHub.copilot-chat", "transcripts", "filename-id.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(start+"\n"+reply+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ss, err := ParseCopilotChatFile(p)
	if err != nil || len(ss) != 1 {
		t.Fatalf("parse: %v, %d sessions", err, len(ss))
	}
	s := ss[0]
	want := time.Date(2026, time.September, 6, 15, 14, 41, 310_000_000, time.UTC)
	if s.ID != "saved-id" || !s.Started.Equal(want) {
		t.Errorf("session start = %q at %v, want saved-id at %s", s.ID, s.Started, stamp)
	}
	if len(s.Messages) != 1 || s.Messages[0].Role != "assistant" || s.Messages[0].Text != "Checked the fixture." {
		t.Errorf("agent-only messages = %+v", s.Messages)
	}
}

func TestCopilotAgentTranscriptEditOutcomes(t *testing.T) {
	const events = `{"type":"tool.execution_start","data":{"toolCallId":"a","toolName":"replace_string_in_file","arguments":{"filePath":"fixture/saved.go","oldString":"var savedFixtureFlag = false","newString":"var savedFixtureFlag = true"}}}
{"type":"tool.execution_start","data":{"toolCallId":"b","toolName":"replace_string_in_file","arguments":{"filePath":"fixture/rejected.go","oldString":"var rejectedFixtureFlag = false","newString":"var rejectedFixtureFlag = true"}}}
{"type":"tool.execution_start","data":{"toolCallId":"c","toolName":"replace_string_in_file","arguments":{"filePath":"fixture/pending.go","oldString":"var pendingFixtureFlag = false","newString":"var pendingFixtureFlag = true"}}}
{"type":"tool.execution_complete","data":{"toolCallId":"b","success":false}}
{"type":"tool.execution_complete","data":{"toolCallId":"a","success":true}}
`
	p := filepath.Join(t.TempDir(), "GitHub.copilot-chat", "transcripts", "edits.jsonl")
	ss, err := parseCopilotAgentTranscript(p, []byte(events))
	if err != nil || len(ss) != 1 {
		t.Fatalf("parse: %v, %d sessions", err, len(ss))
	}
	var edits, writes []string
	for _, m := range ss[0].Messages {
		switch m.Role {
		case RoleEdit:
			edits = append(edits, m.Text)
		case RoleWrote:
			writes = append(writes, m.Text)
		}
	}
	// The unfinished call keeps its requested edit. The failed call is not an edit.
	if len(edits) != 2 || !strings.Contains(edits[0], "saved.go") || !strings.Contains(edits[1], "pending.go") {
		t.Errorf("edit records = %q, want saved and pending only, in that order", edits)
	}
	var matched []string
	for _, w := range writes {
		for _, name := range []string{"saved", "rejected", "pending"} {
			h, ok := HashWrittenLine("var " + name + "FixtureFlag = true")
			if !ok {
				t.Fatalf("invalid written-line fixture: %s", name)
			}
			if p, ok := WroteRecordHas(w, h); ok && filepath.Base(p) == name+".go" {
				matched = append(matched, name)
			}
		}
	}
	if len(writes) != 2 || !slices.Equal(matched, []string{"saved", "pending"}) {
		t.Errorf("written records = %q (%v), want saved and pending only, in that order", writes, matched)
	}
}
