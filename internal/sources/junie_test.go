package sources

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var junieBOM = []byte{0xEF, 0xBB, 0xBF}

func writeJunieFile(t *testing.T, path string, body []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestJunieIndexForBOMFirstLine(t *testing.T) {
	root := t.TempDir()
	line := `{"sessionId":"s1","createdAt":1777629600000,"projectDir":"/work/proj","taskName":"fix it"}` + "\n"
	writeJunieFile(t, filepath.Join(root, "index.jsonl"), append(junieBOM, line...))
	got := junieIndexFor(filepath.Join(root, "s1"))
	if got.ProjectDir != "/work/proj" || got.TaskName != "fix it" {
		t.Fatalf("junieIndexFor with BOM index = %+v; want projectDir/taskName kept", got)
	}
}

func TestJunieHeadlessTaskBOMState(t *testing.T) {
	blob, err := json.Marshal(map[string]any{
		"lastAgentState": map[string]any{
			"issue": map[string]any{"description": "ship the fix"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := json.Marshal(map[string]any{
		"event": map[string]any{
			"agentEvent": map[string]any{"blob": string(blob)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "state.json")
	writeJunieFile(t, path, append(junieBOM, doc...))
	if got := junieHeadlessTask(path); got != "ship the fix" {
		t.Fatalf("junieHeadlessTask with BOM state = %q; want %q", got, "ship the fix")
	}
}

func TestJunieTimeStringTimestamps(t *testing.T) {
	want := time.UnixMilli(1777629600000)
	for _, v := range []any{
		json.Number("1777629600000"),
		float64(1777629600000),
		int64(1777629600000),
		"1777629600000",
		" 1777629600000 ",
	} {
		if got := junieTime(v); !got.Equal(want) {
			t.Fatalf("junieTime(%#v) = %v; want %v", v, got, want)
		}
	}
	rfc := "2026-05-01T10:00:00Z"
	if got := junieTime(rfc); got.Format(time.RFC3339) != rfc {
		t.Fatalf("junieTime(%q) = %v; want that instant", rfc, got)
	}
	for _, v := range []any{nil, "", "not-a-time", json.Number("0")} {
		if got := junieTime(v); !got.IsZero() {
			t.Fatalf("junieTime(%#v) = %v; want zero", v, got)
		}
	}
}

func TestJunieEnvNormalization(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("JUNIE_HOME", "  ~/junie-home/  ")
	t.Setenv("DEJA_JUNIE_ROOT", "")
	if got, want := JunieHome(), filepath.Join(home, "junie-home"); got != want {
		t.Fatalf("JunieHome = %q; want %q", got, want)
	}
	if got, want := JunieRoot(), filepath.Join(home, "junie-home", "sessions"); got != want {
		t.Fatalf("JunieRoot = %q; want %q", got, want)
	}
	t.Setenv("DEJA_JUNIE_ROOT", " ~/elsewhere/sessions/../sessions ")
	if got, want := JunieRoot(), filepath.Join(home, "elsewhere", "sessions"); got != want {
		t.Fatalf("JunieRoot override = %q; want %q", got, want)
	}
	t.Setenv("JUNIE_HOME", "   ")
	t.Setenv("DEJA_JUNIE_ROOT", "")
	if got, want := JunieHome(), filepath.Join(home, ".junie"); got != want {
		t.Fatalf("JunieHome whitespace-only = %q; want default %q", got, want)
	}
}

func TestJunieSessionEventsTraversal(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEJA_JUNIE_ROOT", root)
	writeJunieFile(t, filepath.Join(root, "s1", "events.jsonl"), []byte("{}\n"))
	if got := JunieSessionEvents("s1"); got == "" {
		t.Fatal("JunieSessionEvents(s1) = \"\"; want the events path")
	}
	for _, id := range []string{"", ".", "..", "../s1", `..\s1`, "a/b"} {
		if got := JunieSessionEvents(id); got != "" {
			t.Fatalf("JunieSessionEvents(%q) = %q; want \"\"", id, got)
		}
	}
}

func TestJunieParseHeadlessFallbackAndBeforeCutoff(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEJA_JUNIE_ROOT", root)
	dir := filepath.Join(root, "s1")
	writeJunieFile(t, filepath.Join(root, "index.jsonl"),
		[]byte(`{"sessionId":"s1","createdAt":1777629600000,"projectDir":"/work/proj","taskName":"headless task"}`+"\n"))
	events := `{"kind":"SessionA2uxEvent","timestampMs":1777629600000,"event":{"agentEvent":{"kind":"AgentTaskNameUpdatedEvent","name":"headless task"}}}` + "\n" +
		`{"kind":"UserPromptEvent","timestampMs":1777629700000,"prompt":"second turn"}` + "\n"
	writeJunieFile(t, filepath.Join(dir, "events.jsonl"), []byte(events))
	blob := `{"lastAgentState":{"issue":{"description":"the headless task"}}}`

	blobJSON, err := json.Marshal(blob)
	if err != nil {
		t.Fatal(err)
	}
	writeJunieFile(t, filepath.Join(dir, "state.json"),
		[]byte(`{"event":{"agentEvent":{"blob":`+string(blobJSON)+`}}}`))

	// before the second turn: only the headless prompt, recovered from
	// state.json and dated from the index.
	s, err := parseJunieEvents(filepath.Join(dir, "events.jsonl"), time.UnixMilli(1777629650000))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Messages) != 1 || s.Messages[0].Text != "the headless task" {
		t.Fatalf("before-cutoff messages = %+v; want only the headless task", s.Messages)
	}
	if !s.Messages[0].Time.Equal(time.UnixMilli(1777629600000)) {
		t.Fatalf("headless message time = %v; want the index createdAt", s.Messages[0].Time)
	}
}
