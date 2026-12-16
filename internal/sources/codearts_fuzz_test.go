package sources

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func codeartsTestEnv(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CODEARTS_HOME", "")
	t.Setenv("DEJA_CODEARTS_ROOT", "")
}

func TestCodeArtsReasoningAndStartedBounds(t *testing.T) {
	codeartsTestEnv(t)

	msg1Time := time.Date(2026, 10, 29, 10, 0, 0, 0, time.UTC)
	msg2Time := time.Date(2026, 10, 29, 10, 5, 0, 0, time.UTC)
	fileModTime := time.Date(2026, 10, 30, 18, 0, 0, 0, time.UTC)
	metaCreatedTime := time.Date(2026, 10, 29, 9, 55, 0, 0, time.UTC)

	tests := []struct {
		name        string
		meta        string
		history     string
		wantStarted time.Time
		wantMsgs    []struct{ role, text string }
	}{
		{
			name: "reasoning-only assistant turn is indexed and missing meta bounds Started to earliest message",
			meta: "",
			history: strings.Join([]string{
				`{"id":"m1","role":"User","content":{"SinglePart":{"Text":{"text":"plan the fix"}}},"timestamp":"2026-10-29T10:00:00Z"}`,
				`{"id":"m2","role":"Assistant","content":{"MultiPart":[]},"reasoning_content":"checking edge cases first","timestamp":"2026-10-29T10:05:00Z"}`,
			}, "\n") + "\n",
			wantStarted: msg1Time,
			wantMsgs: []struct{ role, text string }{
				{role: "user", text: "plan the fix"},
				{role: "assistant", text: "checking edge cases first"},
			},
		},
		{
			name: "meta.json without created_at bounds Started to earliest non-zero message timestamp",
			meta: `{"session_id":"sess-no-created","title":"No CreatedAt"}`,
			history: strings.Join([]string{
				`{"id":"m0","role":"User","content":{"SinglePart":{"Text":{"text":"unstamped prompt"}}}}`,
				`{"id":"m1","role":"Assistant","content":{"SinglePart":{"Text":{"text":""}}},"reasoning_content":"thought without text","timestamp":"2026-10-29T10:05:00Z"}`,
			}, "\n") + "\n",
			wantStarted: msg2Time,
			wantMsgs: []struct{ role, text string }{
				{role: "user", text: "unstamped prompt"},
				{role: "assistant", text: "thought without text"},
			},
		},
		{
			name: "missing meta.json and no message timestamps falls back to file ModTime",
			meta: "",
			history: strings.Join([]string{
				`{"id":"m1","role":"User","content":{"SinglePart":{"Text":{"text":"hello"}}}}`,
				`{"id":"m2","role":"Assistant","content":{"SinglePart":{"Text":{"text":"hi"}}}}`,
			}, "\n") + "\n",
			wantStarted: fileModTime,
			wantMsgs: []struct{ role, text string }{
				{role: "user", text: "hello"},
				{role: "assistant", text: "hi"},
			},
		},
		{
			name: "explicit created_at in meta.json takes precedence over message timestamps",
			meta: `{"session_id":"sess-explicit","created_at":"2026-10-29T09:55:00Z"}`,
			history: strings.Join([]string{
				`{"id":"m1","role":"User","content":{"SinglePart":{"Text":{"text":"ping"}}},"timestamp":"2026-10-29T10:00:00Z"}`,
			}, "\n") + "\n",
			wantStarted: metaCreatedTime,
			wantMsgs: []struct{ role, text string }{
				{role: "user", text: "ping"},
			},
		},
		{
			name: "assistant turn with both reasoning_content and Text indexes both in order",
			meta: `{"session_id":"sess-both","created_at":"2026-10-29T09:55:00Z"}`,
			history: strings.Join([]string{
				`{"id":"m1","role":"User","content":{"SinglePart":{"Text":{"text":"explain the bug"}}},"timestamp":"2026-10-29T10:00:00Z"}`,
				`{"id":"m2","role":"Assistant","reasoning_content":"  first analyze root cause  ","content":{"SinglePart":{"Text":{"text":"here is the fix"}}},"timestamp":"2026-10-29T10:05:00Z"}`,
			}, "\n") + "\n",
			wantStarted: metaCreatedTime,
			wantMsgs: []struct{ role, text string }{
				{role: "user", text: "explain the bug"},
				{role: "assistant", text: "first analyze root cause"},
				{role: "assistant", text: "here is the fix"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "bucket", "session-id")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if tt.meta != "" {
				if err := os.WriteFile(filepath.Join(dir, "meta.json"), []byte(tt.meta), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			histPath := filepath.Join(dir, "history.jsonl")
			if err := os.WriteFile(histPath, []byte(tt.history), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(histPath, fileModTime, fileModTime); err != nil {
				t.Fatal(err)
			}

			ss, err := ParseCodeArtsFile(histPath)
			if err != nil {
				t.Fatalf("ParseCodeArtsFile error: %v", err)
			}
			if len(ss) != 1 {
				t.Fatalf("got %d sessions, want 1", len(ss))
			}
			s := ss[0]
			if !s.Started.Equal(tt.wantStarted) {
				t.Fatalf("Started = %v, want %v", s.Started, tt.wantStarted)
			}
			if s.Updated.Before(s.Started) {
				t.Fatalf("invariant violated: Updated (%v) < Started (%v)", s.Updated, s.Started)
			}
			if len(s.Messages) != len(tt.wantMsgs) {
				t.Fatalf("got %d messages (%+v), want %d", len(s.Messages), s.Messages, len(tt.wantMsgs))
			}
			for i, want := range tt.wantMsgs {
				if s.Messages[i].Role != want.role || s.Messages[i].Text != want.text {
					t.Fatalf("message[%d] = (%q, %q), want (%q, %q)", i, s.Messages[i].Role, s.Messages[i].Text, want.role, want.text)
				}
			}
		})
	}
}

func FuzzCodeArtsDecode(f *testing.F) {
	f.Add(
		[]byte(`{"session_id":"s1","title":"demo"}`),
		[]byte(`{"id":"m1","role":"User","content":{"SinglePart":{"Text":{"text":"hi"}}},"timestamp":"2026-10-29T10:00:00Z"}`+"\n"+
			`{"id":"m2","role":"Assistant","content":{"MultiPart":[]},"reasoning_content":"step by step","timestamp":"2026-10-29T10:01:00Z"}`+"\n"),
	)
	f.Add(
		[]byte{},
		[]byte(`{"id":"m1","role":"Assistant","content":{"SinglePart":{"Text":{"text":"answer"}}},"reasoning_content":"thought","timestamp":"2026-10-29T10:02:00Z"}`+"\n"+
			`{truncated json`+"\n"),
	)
	f.Add(
		[]byte(`{"created_at":"not-a-timestamp","updated_at":"2020-01-01T00:00:00Z"}`),
		[]byte(`{"id":"m1","role":"User","content":{"SinglePart":{"Text":{"text":"hello"}}},"timestamp":"2026-10-29T12:00:00Z"}`+"\n"),
	)

	f.Fuzz(func(t *testing.T, metaBytes, historyBytes []byte) {
		codeartsTestEnv(t)
		dir := filepath.Join(t.TempDir(), "b", "s")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if len(metaBytes) > 0 {
			if err := os.WriteFile(filepath.Join(dir, "meta.json"), metaBytes, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		histPath := filepath.Join(dir, "history.jsonl")
		if err := os.WriteFile(histPath, historyBytes, 0o644); err != nil {
			t.Fatal(err)
		}

		ss, _ := ParseCodeArtsFile(histPath)
		for _, s := range ss {
			if !s.Started.IsZero() && !s.Updated.IsZero() && s.Updated.Before(s.Started) {
				t.Fatalf("Started <= Updated violated: Started=%v Updated=%v", s.Started, s.Updated)
			}
		}
	})
}
