package sources

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestFreeHandParserAndDiscovery(t *testing.T) {
	fhHome := filepath.Join(t.TempDir(), ".freehand")
	t.Setenv("FREEHAND_HOME", fhHome)

	// 1. Standard session under sessions/<id>/ with object {"items": [...]},
	// block content, and <context> wrapper on user turn.
	sessDir := filepath.Join(fhHome, "sessions", "sess-001")
	if err := os.MkdirAll(filepath.Join(sessDir, ".state"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessDir, "session.json"), []byte(`{
		"id": "sess-001",
		"cwd": "/work/alpha-app",
		"project": "alpha-app",
		"created": "2026-12-10T10:00:00Z",
		"interactive": true
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessDir, ".state", "meta.json"), []byte(`{
		"title": "Fix FreeHand parser"
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sessDir, "transcript.json"), []byte(`{
		"items": [
			{
				"role": "user",
				"timestamp": "2026-12-10T10:00:01Z",
				"content": "<context>\nrepo: alpha\n</context>\n\nHow do I run tests?"
			},
			{
				"role": "assistant",
				"timestamp": "2026-12-10T10:00:05Z",
				"content": [
					{"type": "text", "text": "Run go test ./..."},
					{"type": "tool_use", "text": ""}
				]
			}
		]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Workspace session under workspaces/<id>/ with bare [...] array and string content.
	wsDir := filepath.Join(fhHome, "workspaces", "ws-002")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "session.json"), []byte(`{
		"id": "ws-002",
		"cwd": "/work/scratch",
		"created": "2026-12-10T11:00:00Z"
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "transcript.json"), []byte(`[
		{"role": "user", "content": "<context>env</context>Summarize workspace"},
		{"role": "assistant", "content": "Done summarizing."}
	]`), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. Deleted session under trash/ must be ignored.
	trashDir := filepath.Join(fhHome, "trash", "dead-003")
	if err := os.MkdirAll(trashDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(trashDir, "transcript.json"), []byte(`[
		{"role": "user", "content": "should not be indexed"}
	]`), 0o600); err != nil {
		t.Fatal(err)
	}

	files := FreeHandSessionFiles()
	if len(files) != 2 {
		t.Fatalf("FreeHandSessionFiles() = %v, want 2 files (excluding trash)", files)
	}
	for _, f := range files {
		if strings.Contains(f, "trash") {
			t.Fatalf("trash file leaked into FreeHandSessionFiles: %s", f)
		}
	}

	sessions := LoadFreeHand()
	if len(sessions) != 2 {
		t.Fatalf("LoadFreeHand() returned %d sessions, want 2", len(sessions))
	}

	byID := map[string]int{}
	for i, s := range sessions {
		byID[s.ID] = i
		if s.Harness != "freehand" {
			t.Errorf("session %s Harness = %q, want freehand", s.ID, s.Harness)
		}
	}

	s1 := sessions[byID["sess-001"]]
	if s1.Project != "alpha-app" || s1.Title != "Fix FreeHand parser" {
		t.Errorf("sess-001 metadata mismatch: project=%q title=%q", s1.Project, s1.Title)
	}
	if len(s1.Messages) != 2 {
		t.Fatalf("sess-001 messages = %d, want 2", len(s1.Messages))
	}
	if s1.Messages[0].Text != "How do I run tests?" {
		t.Errorf("sess-001 user prompt = %q, want stripped <context>", s1.Messages[0].Text)
	}
	if s1.Messages[1].Text != "Run go test ./..." {
		t.Errorf("sess-001 assistant text = %q, want block text", s1.Messages[1].Text)
	}

	s2 := sessions[byID["ws-002"]]
	if s2.Project != "scratch" {
		t.Errorf("ws-002 project = %q, want scratch", s2.Project)
	}
	if len(s2.Messages) != 2 || s2.Messages[0].Text != "Summarize workspace" {
		t.Errorf("ws-002 messages = %+v, want stripped user prompt", s2.Messages)
	}
}

func TestParseFreeHandSessionTruncatesTitleOnRuneBoundary(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sessions", "ses_utf8")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 119 ASCII bytes + 2-byte UTF-8 rune ("é") + 2 ASCII bytes = 123 bytes.
	prompt := strings.Repeat("a", 119) + "ébc"
	transcriptPath := filepath.Join(dir, "transcript.json")
	if err := os.WriteFile(transcriptPath, []byte(`[{"role":"user","content":"`+prompt+`"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	sessions, err := ParseFreeHandSession(transcriptPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 {
		t.Fatalf("sessions = %d, want 1", len(sessions))
	}
	title := sessions[0].Title
	if !utf8.ValidString(title) {
		t.Fatalf("title is invalid UTF-8: %q", title)
	}
	if len(title) > 120 {
		t.Fatalf("len(title) = %d, want <= 120", len(title))
	}
	if title != strings.Repeat("a", 119) {
		t.Fatalf("title = %q, want 119 'a's", title)
	}
}
