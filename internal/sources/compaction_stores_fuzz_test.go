package sources

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// TestCompactionStoreMessages covers the in-process hand-off read by
// ReadCompactionMessages: a BOM in the payload, whitespace around the session
// id, timestamps the host sent, string parts in a content list, and tool_calls
// sent as a JSON string rather than a list.
func TestCompactionStoreMessages(t *testing.T) {
	const bom = "\xEF\xBB\xBF"
	const callArray = `[{"id":"call_1","type":"function","function":{"name":"terminal","arguments":"{\"command\":\"go test ./parser/...\"}"}}]`

	t.Run("BOM-prefixed payload", func(t *testing.T) {
		raw := json.RawMessage(bom + `[{"role":"user","content":"fix the parser test"}]`)
		tr, err := ReadCompactionMessages("hermes", "h-1", "/w/proj", raw)
		if err != nil {
			t.Fatalf("BOM-prefixed payload rejected: %v", err)
		}
		if text := storeSessionText(tr); !strings.Contains(text, "user: fix the parser test") {
			t.Fatalf("BOM-prefixed payload text = %q", text)
		}
	})

	t.Run("session id is trimmed", func(t *testing.T) {
		raw := json.RawMessage(`[{"role":"user","content":"hi"}]`)
		tr, err := ReadCompactionMessages("hermes", "  h-1\t", "/w/proj", raw)
		if err != nil {
			t.Fatal(err)
		}
		if tr.Session.ID != "h-1" || tr.NativeSessionID != "h-1" {
			t.Fatalf("session id = %q, native = %q; want %q", tr.Session.ID, tr.NativeSessionID, "h-1")
		}
	})

	t.Run("numeric timestamp is kept", func(t *testing.T) {
		raw := json.RawMessage(`[{"role":"user","content":"hi","timestamp":1785000000}]`)
		tr, err := ReadCompactionMessages("hermes", "h-1", "/w/proj", raw)
		if err != nil {
			t.Fatal(err)
		}
		want := time.Unix(1785000000, 0).UTC()
		if len(tr.Session.Messages) != 1 || !tr.Session.Messages[0].Time.Equal(want) {
			t.Fatalf("message time = %v; want %v", tr.Session.Messages, want)
		}
	})

	t.Run("created_at timestamp is kept", func(t *testing.T) {
		raw := json.RawMessage(`[{"role":"user","content":"hi","created_at":1785000100}]`)
		tr, err := ReadCompactionMessages("hermes", "h-1", "/w/proj", raw)
		if err != nil {
			t.Fatal(err)
		}
		want := time.Unix(1785000100, 0).UTC()
		if len(tr.Session.Messages) != 1 || !tr.Session.Messages[0].Time.Equal(want) {
			t.Fatalf("message time = %v; want %v", tr.Session.Messages, want)
		}
	})

	t.Run("string parts in content list", func(t *testing.T) {
		raw := json.RawMessage(`[{"role":"assistant","content":[{"type":"text","text":"It fails."},"want 3, got 4"]}]`)
		tr, err := ReadCompactionMessages("hermes", "h-1", "/w/proj", raw)
		if err != nil {
			t.Fatal(err)
		}
		text := storeSessionText(tr)
		for _, want := range []string{"It fails.", "want 3, got 4"} {
			if !strings.Contains(text, want) {
				t.Errorf("content list lost %q:\n%s", want, text)
			}
		}
	})

	t.Run("non-JSON string tool_calls still reads", func(t *testing.T) {
		raw := json.RawMessage(`[{"role":"assistant","content":"ran it","tool_calls":"not json"}]`)
		tr, err := ReadCompactionMessages("hermes", "h-1", "/w/proj", raw)
		if err != nil {
			t.Fatalf("non-JSON string tool_calls rejected: %v", err)
		}
		if text := storeSessionText(tr); !strings.Contains(text, "ran it") {
			t.Fatalf("non-JSON string tool_calls lost content:\n%s", text)
		}
	})

	t.Run("string tool_calls read as the list form", func(t *testing.T) {
		listRaw := json.RawMessage(`[{"role":"assistant","content":"","tool_calls":` + callArray + `}]`)
		strRaw, err := json.Marshal([]map[string]any{{"role": "assistant", "content": "", "tool_calls": callArray}})
		if err != nil {
			t.Fatal(err)
		}
		listTr, err := ReadCompactionMessages("hermes", "h-1", "/w/proj", listRaw)
		if err != nil {
			t.Fatal(err)
		}
		strTr, err := ReadCompactionMessages("hermes", "h-1", "/w/proj", strRaw)
		if err != nil {
			t.Fatal(err)
		}
		listText, strText := storeSessionText(listTr), storeSessionText(strTr)
		if strText != listText {
			t.Fatalf("string tool_calls read differently:\nlist:\n%s\nstring:\n%s", listText, strText)
		}
		if !strings.Contains(strText, "go test ./parser/...") {
			t.Fatalf("string tool_calls lost the command:\n%s", strText)
		}
	})
}

// TestHermesMessageTimestamp covers the numeric kinds an in-process caller can
// put in a message map. JSON decoding only yields float64, so these cases are
// reached by calling the helper directly.
func TestHermesMessageTimestamp(t *testing.T) {
	now := time.Unix(1785000500, 0).UTC()
	cases := []struct {
		name string
		m    map[string]any
		want float64
	}{
		{"int timestamp", map[string]any{"timestamp": 1785000000}, 1785000000},
		{"int64 created_at", map[string]any{"created_at": int64(1785000100)}, 1785000100},
		{"json.Number timestamp", map[string]any{"timestamp": json.Number("1785000200")}, 1785000200},
		{"non-positive values fall back to now", map[string]any{"timestamp": 0, "created_at": int64(-1)}, float64(now.Unix())},
		{"unparsable json.Number falls back to now", map[string]any{"timestamp": json.Number("x")}, float64(now.Unix())},
		{"nothing sent uses now", map[string]any{}, float64(now.Unix())},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := hermesMessageTimestamp(c.m, now); got != c.want {
				t.Fatalf("hermesMessageTimestamp() = %v; want %v", got, c.want)
			}
		})
	}
}

// TestCompactionStoreMessagesRejectsBlankSession checks that a session id that
// is only whitespace is refused with the identity error.
func TestCompactionStoreMessagesRejectsBlankSession(t *testing.T) {
	raw := json.RawMessage(`[{"role":"user","content":"hi"}]`)
	_, err := ReadCompactionMessages("hermes", " \t ", "/w/proj", raw)
	if !errors.Is(err, ErrTranscriptIdentity) {
		t.Fatalf("blank session id error = %v; want ErrTranscriptIdentity", err)
	}
}

// FuzzReadCompactionMessages feeds arbitrary payloads to the in-process
// compaction reader. Whatever the bytes, it must not panic, and a successful
// read must keep a trimmed, non-empty session id and at least one message.
func FuzzReadCompactionMessages(f *testing.F) {
	seeds := []string{
		`[{"role":"user","content":"hi"}]`,
		`[{"role":"assistant","content":[{"type":"text","text":"It fails."},"want 3"]}]`,
		`[{"role":"user","content":"hi","timestamp":1785000000}]`,
		`[{"role":"user","content":"hi","created_at":1785000100}]`,
		`[{"role":"assistant","content":"","tool_calls":"[{\"id\":\"c\"}]"}]`,
		`[{"role":"assistant","content":"","tool_calls":"not json"}]`,
		`[{"role":"assistant","content":"","tool_calls":[{"id":"c"}]}]`,
		"\xEF\xBB\xBF[{\"role\":\"user\",\"content\":\"bom\"}]",
		`["not","objects"]`,
		`[]`,
		`null`,
	}
	for _, s := range seeds {
		f.Add([]byte(s), "h-1")
		f.Add([]byte(s), "  h-1\t")
	}
	f.Fuzz(func(t *testing.T, payload []byte, id string) {
		tr, err := ReadCompactionMessages("hermes", id, "/w/proj", json.RawMessage(payload))
		if err != nil {
			return
		}
		if tr.NativeSessionID != strings.TrimSpace(id) || tr.Session.ID != tr.NativeSessionID {
			t.Fatalf("session id = %q, native = %q; want trimmed %q", tr.Session.ID, tr.NativeSessionID, strings.TrimSpace(id))
		}
		if len(tr.Session.Messages) == 0 {
			t.Fatalf("successful read has no messages for payload %q", payload)
		}
	})
}
