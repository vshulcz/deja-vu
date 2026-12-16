package sources

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

const freehandBOM = "\xef\xbb\xbf"

// writeFreeHandSession writes a FreeHand session folder with its transcript
// and, when non-empty, session.json and .state/meta.json, and returns the
// transcript path.
func writeFreeHandSession(tb testing.TB, dir, transcript, session, state string) string {
	tb.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".state"), 0o755); err != nil {
		tb.Fatal(err)
	}
	for name, body := range map[string]string{
		"session.json":                       session,
		filepath.Join(".state", "meta.json"): state,
	} {
		if body == "" {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			tb.Fatal(err)
		}
	}
	p := filepath.Join(dir, "transcript.json")
	if err := os.WriteFile(p, []byte(transcript), 0o600); err != nil {
		tb.Fatal(err)
	}
	return p
}

// A transcript, session.json or .state/meta.json saved with a UTF-8 BOM is
// read like one without: the BOM hid the opening [ or { of the transcript and
// failed the metadata decode.
func TestParseFreeHandSessionReadsBOMFiles(t *testing.T) {
	const session = `{"id":"sess-bom","cwd":"/work/bom-app","created":"2026-12-10T10:00:00Z"}`
	const state = `{"title":"Read BOM sessions"}`
	turns := `{"role":"user","timestamp":"2026-12-10T10:00:01Z","content":"How do I run tests?"},` +
		`{"role":"assistant","timestamp":"2026-12-10T10:00:05Z","content":"Run go test ./..."}`
	for name, transcript := range map[string]string{
		"array":  "[" + turns + "]",
		"object": `{"items":[` + turns + "]}",
	} {
		dir := filepath.Join(t.TempDir(), "sessions", "dir-"+name)
		p := writeFreeHandSession(t, dir, freehandBOM+"\n"+transcript, freehandBOM+session, freehandBOM+state)
		ss, err := ParseFreeHandSession(p)
		if err != nil || len(ss) != 1 {
			t.Fatalf("%s: ParseFreeHandSession = %v, %v, want one session", name, ss, err)
		}
		s := ss[0]
		if s.ID != "sess-bom" || s.Project != "bom-app" || s.Title != "Read BOM sessions" {
			t.Errorf("%s: id=%q project=%q title=%q, want the BOM metadata", name, s.ID, s.Project, s.Title)
		}
		if want := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC); !s.Started.Equal(want) {
			t.Errorf("%s: Started = %v, want session.json created %v", name, s.Started, want)
		}
		if len(s.Messages) != 2 || s.Messages[1].Text != "Run go test ./..." {
			t.Errorf("%s: messages = %+v, want both turns", name, s.Messages)
		}
	}
}

// Turns saved out of order must not move Updated back to an earlier turn, and
// with no created time Started is the earliest turn, not the first one.
func TestParseFreeHandSessionOutOfOrderTimestamps(t *testing.T) {
	const transcript = `[
		{"role":"user","timestamp":"2026-12-10T10:00:05Z","content":"second"},
		{"role":"assistant","timestamp":"2026-12-10T10:00:09Z","content":"latest"},
		{"role":"user","time":"2026-12-10T10:00:01Z","content":"earliest"},
		{"role":"assistant","created":"2026-12-10 10:00:03","content":"middle"},
		{"role":"user","timestamp":"not a time","content":"no time"}
	]`
	at := func(sec int) time.Time { return time.Date(2026, 12, 10, 10, 0, sec, 0, time.UTC) }

	p := writeFreeHandSession(t, filepath.Join(t.TempDir(), "sess-order"), transcript, "", "")
	ss, err := ParseFreeHandSession(p)
	if err != nil || len(ss) != 1 {
		t.Fatalf("ParseFreeHandSession = %v, %v, want one session", ss, err)
	}
	if !ss[0].Started.Equal(at(1)) || !ss[0].Updated.Equal(at(9)) {
		t.Errorf("Started, Updated = %v, %v, want %v, %v", ss[0].Started, ss[0].Updated, at(1), at(9))
	}
	if len(ss[0].Messages) != 5 {
		t.Errorf("messages = %d, want 5 in file order", len(ss[0].Messages))
	}

	// A created time in session.json still sets Started.
	p = writeFreeHandSession(t, filepath.Join(t.TempDir(), "sess-created"), transcript, `{"created":"2026-12-10T09:59:00Z"}`, "")
	ss, err = ParseFreeHandSession(p)
	if err != nil || len(ss) != 1 {
		t.Fatalf("ParseFreeHandSession with created = %v, %v, want one session", ss, err)
	}
	if want := time.Date(2026, 12, 10, 9, 59, 0, 0, time.UTC); !ss[0].Started.Equal(want) || !ss[0].Updated.Equal(at(9)) {
		t.Errorf("Started, Updated = %v, %v, want %v, %v", ss[0].Started, ss[0].Updated, want, at(9))
	}
}

// A content array can mix plain strings with {"text": ...} blocks. Neither
// kind drops the other, and any other value in the array is skipped.
func TestDecodeFreeHandContentMixedArray(t *testing.T) {
	for raw, want := range map[string]string{
		`["summary", {"type":"text","text":"details"}]`:            "summary\ndetails",
		`["first", "second"]`:                                      "first\nsecond",
		`[{"text":" padded "}, "  ", "", {"type":"tool_use"}]`:     "padded",
		`[42, null, true, ["nested"], {"text":7}, "kept"]`:         "kept",
		`[{"type":"text","text":"a"}, {"type":"text","text":"b"}]`: "a\nb",
		`[]`:                "",
		`"plain"`:           "plain",
		`{"text":"object"}`: "",
	} {
		if got := decodeFreeHandContent(json.RawMessage(raw)); got != want {
			t.Errorf("decodeFreeHandContent(%s) = %q, want %q", raw, got, want)
		}
	}

	p := writeFreeHandSession(t, filepath.Join(t.TempDir(), "sess-mixed"),
		`[{"role":"assistant","content":["summary",{"type":"text","text":"details"}]}]`, "", "")
	ss, err := ParseFreeHandSession(p)
	if err != nil || len(ss) != 1 || len(ss[0].Messages) != 1 {
		t.Fatalf("ParseFreeHandSession = %v, %v, want one message", ss, err)
	}
	if got := ss[0].Messages[0].Text; got != "summary\ndetails" {
		t.Errorf("message text = %q, want both array items", got)
	}
}

// sameFreeHandSessions compares two parses of one session written to two
// folders: everything but the path, with times compared as instants.
func sameFreeHandSessions(a, b []model.Session) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.ID != y.ID || x.Project != y.Project || x.Title != y.Title ||
			!x.Started.Equal(y.Started) || !x.Updated.Equal(y.Updated) || len(x.Messages) != len(y.Messages) {
			return false
		}
		for j, m := range x.Messages {
			if m.Role != y.Messages[j].Role || m.Text != y.Messages[j].Text || !m.Time.Equal(y.Messages[j].Time) {
				return false
			}
		}
	}
	return true
}

// FuzzParseFreeHandSession checks that a BOM in front of the transcript and
// session.json never changes the parse, that Updated is never before a turn,
// that with no created time Started is never after one, and that a string and
// a {"text": ...} block in one content array both count.
func FuzzParseFreeHandSession(f *testing.F) {
	f.Add(`[{"role":"user","timestamp":"2026-12-10T10:00:05Z","content":"b"},{"role":"assistant","timestamp":"2026-12-10T10:00:01Z","content":"a"}]`, ``)
	f.Add(`{"items":[{"role":"assistant","content":["summary",{"type":"text","text":"details"}]}]}`, `{"id":"sess","title":"t"}`)
	f.Add(`{"messages":[{"role":"user","time":"2026-12-10 10:00:00","content":"<context>x</context>hi"}]}`, `{"created":"2026-12-10T09:00:00+03:00"}`)
	f.Add(`[{"role":"user","timestamp":"2026-12-10T10:00:00.5-07:00","content":[1,"x",{"text":"y"}]}]`, `{"created":"bad"}`)
	f.Add(`[{"role":"user","content":null}]`, `not json`)
	f.Add(``, ``)
	f.Fuzz(func(t *testing.T, transcript, session string) {
		// Each parse below strips one BOM; any already there would be left.
		transcript = strings.TrimLeft(transcript, freehandBOM)
		session = strings.TrimLeft(session, freehandBOM)
		mtime := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		parse := func(prefix string) ([]model.Session, error) {
			meta := session
			if meta != "" {
				meta = prefix + meta
			}
			p := writeFreeHandSession(t, filepath.Join(t.TempDir(), "sess"), prefix+transcript, meta, "")
			if err := os.Chtimes(p, mtime, mtime); err != nil {
				t.Fatal(err)
			}
			return ParseFreeHandSession(p)
		}
		plain, err := parse("")
		bom, bomErr := parse(freehandBOM)
		if (err == nil) != (bomErr == nil) || !sameFreeHandSessions(plain, bom) {
			t.Fatalf("a BOM changed the parse:\n%+v, %v\nwant\n%+v, %v", bom, bomErr, plain, err)
		}

		var meta freehandSessionMeta
		_ = json.Unmarshal([]byte(session), &meta)
		created := parseFreeHandTimestamp(meta.Created)
		for _, s := range plain {
			if s.ID == "" || len(s.Messages) == 0 {
				t.Fatalf("session without id or messages: %+v", s)
			}
			for _, m := range s.Messages {
				if m.Time.IsZero() {
					continue
				}
				if m.Time.After(s.Updated) {
					t.Fatalf("Updated %v is before turn %v", s.Updated, m.Time)
				}
				if created.IsZero() && m.Time.Before(s.Started) {
					t.Fatalf("Started %v is after turn %v with no created time", s.Started, m.Time)
				}
			}
		}

		raw, err := json.Marshal([]any{transcript, map[string]string{"text": transcript}})
		if err != nil {
			t.Fatal(err)
		}
		var items []json.RawMessage
		var text string
		if err := json.Unmarshal(raw, &items); err != nil || json.Unmarshal(items[0], &text) != nil {
			t.Fatalf("round trip of %s: %v", raw, err)
		}
		want := strings.TrimSpace(text)
		if want != "" {
			want += "\n" + want
		}
		if got := decodeFreeHandContent(raw); got != want {
			t.Fatalf("decodeFreeHandContent(%s) = %q, want %q", raw, got, want)
		}
	})
}
