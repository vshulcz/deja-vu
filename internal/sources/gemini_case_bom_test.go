package sources

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestGeminiParseBOMAndUppercaseExtensions(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	root := t.TempDir()
	t.Setenv("DEJA_GEMINI_ROOT", root)
	t.Setenv("GEMINI_CLI_HOME", "")

	bom := "\xef\xbb\xbf"
	workA := filepath.Join(home, "work", "alpha")
	workB := filepath.Join(home, "work", "beta")

	// Project A resolves via BOM-prefixed .project_root and holds a BOM-prefixed .JSON chat
	// plus uppercase sidecars.
	projA := filepath.Join(root, "tmp", "proj-a")
	chatsA := filepath.Join(projA, "chats")
	if err := os.MkdirAll(chatsA, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projA, ".project_root"), []byte(bom+workA+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projA, "LOGS.JSON"), []byte(`[]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projA, "checkpoint-save.JSON"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	jsonDoc := bom + `{
  "sessionId": "bom-json-1",
  "startTime": "2026-10-01T10:00:00Z",
  "lastUpdated": "2026-10-01T10:01:00Z",
  "messages": [
    {"id":"u1","timestamp":"2026-10-01T10:00:00Z","type":"user","content":[{"text":"check bom handling"}]},
    {"id":"a1","timestamp":"2026-10-01T10:01:00Z","type":"gemini","content":"bom stripped"}
  ]
}`
	upperJSON := filepath.Join(chatsA, "session-2026-10-01T10-00-bom1.JSON")
	if err := os.WriteFile(upperJSON, []byte(jsonDoc), 0o600); err != nil {
		t.Fatal(err)
	}

	// Project B resolves via BOM-prefixed projects.json and holds an uppercase .JSONL chat.
	regBytes, err := json.Marshal(map[string]any{
		"projects": map[string]string{workB: "proj-b"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "projects.json"), append([]byte(bom), regBytes...), 0o600); err != nil {
		t.Fatal(err)
	}
	chatsB := filepath.Join(root, "tmp", "proj-b", "chats")
	if err := os.MkdirAll(chatsB, 0o750); err != nil {
		t.Fatal(err)
	}
	jsonlDoc := bom + `{"sessionId":"upper-jsonl-1","startTime":"2026-10-02T10:00:00Z","lastUpdated":"2026-10-02T10:01:00Z","kind":"main"}` + "\n" +
		`{"id":"u1","timestamp":"2026-10-02T10:00:00Z","type":"user","content":[{"text":"check uppercase jsonl"}]}` + "\n" +
		`{"id":"a1","timestamp":"2026-10-02T10:01:00Z","type":"gemini","content":"parsed via jsonl"}` + "\n"
	upperJSONL := filepath.Join(chatsB, "session-2026-10-02T10-00-up1.JSONL")
	if err := os.WriteFile(upperJSONL, []byte(jsonlDoc), 0o600); err != nil {
		t.Fatal(err)
	}

	files := GeminiChatFiles()
	if !slices.Contains(files, upperJSON) || !slices.Contains(files, upperJSONL) {
		t.Fatalf("GeminiChatFiles() = %v, want both %q and %q", files, upperJSON, upperJSONL)
	}

	sidecars := GeminiSidecarFiles()
	wantLogs := filepath.Join(projA, "LOGS.JSON")
	wantCheckpoint := filepath.Join(projA, "checkpoint-save.JSON")
	if !slices.Contains(sidecars, wantLogs) || !slices.Contains(sidecars, wantCheckpoint) {
		t.Fatalf("GeminiSidecarFiles() = %v, want %q and %q", sidecars, wantLogs, wantCheckpoint)
	}

	ssJSON, err := ParseGeminiFile(upperJSON)
	if err != nil || len(ssJSON) != 1 {
		t.Fatalf("ParseGeminiFile(.JSON with BOM) = %#v, err=%v", ssJSON, err)
	}
	if ssJSON[0].ID != "bom-json-1" || ssJSON[0].Project != "work/alpha" || len(ssJSON[0].Messages) != 2 {
		t.Fatalf("parsed .JSON session = %#v", ssJSON[0])
	}

	ssJSONL, err := ParseGeminiFile(upperJSONL)
	if err != nil || len(ssJSONL) != 1 {
		t.Fatalf("ParseGeminiFile(.JSONL with BOM) = %#v, err=%v", ssJSONL, err)
	}
	if ssJSONL[0].ID != "upper-jsonl-1" || ssJSONL[0].Project != "work/beta" || len(ssJSONL[0].Messages) != 2 {
		t.Fatalf("parsed .JSONL session = %#v", ssJSONL[0])
	}
}

func TestGeminiDedupeUppercaseExtensions(t *testing.T) {
	msgs := func(n int) []model.Message { return make([]model.Message, n) }
	cases := []struct {
		name     string
		jsonPath string
		jsonl    string
	}{
		{name: "both uppercase", jsonPath: "/a/session-w.JSON", jsonl: "/a/session-w.JSONL"},
		{name: "lower json upper jsonl", jsonPath: "/a/session-w.json", jsonl: "/a/session-w.JSONL"},
		{name: "upper json lower jsonl", jsonPath: "/a/session-w.JSON", jsonl: "/a/session-w.jsonl"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, in := range [][]model.Session{
				{
					{Harness: "gemini", ID: "w", Path: tc.jsonPath, Messages: msgs(6)},
					{Harness: "gemini", ID: "w", Path: tc.jsonl, Messages: msgs(3)},
				},
				{
					{Harness: "gemini", ID: "w", Path: tc.jsonl, Messages: msgs(3)},
					{Harness: "gemini", ID: "w", Path: tc.jsonPath, Messages: msgs(6)},
				},
			} {
				out := dedupeGeminiSessions(in)
				if len(out) != 1 || out[0].Path != tc.jsonl {
					t.Fatalf("dedupeGeminiSessions(%v) = %#v, want only %q", in, out, tc.jsonl)
				}
			}
		})
	}

	// Two uppercase .JSONL transcripts under the same id are both kept.
	out := dedupeGeminiSessions([]model.Session{
		{Harness: "gemini", ID: "r", Path: "/a/session-1.JSONL", Messages: msgs(5)},
		{Harness: "gemini", ID: "r", Path: "/a/session-2.JSONL", Messages: msgs(1)},
	})
	if len(out) != 2 {
		t.Fatalf("kept %d of two uppercase .JSONL sessions, want 2", len(out))
	}
}
