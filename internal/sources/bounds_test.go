package sources

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestDeltaInvalidCursorFallsBackToFullScan(t *testing.T) {
	t.Run("openclaw", func(t *testing.T) {
		db := vocabSQL(t, `
create table session_windows (session_id text not null, session_key text not null, created_at integer not null, spawned_by text, parent_session_key text, primary key (session_id));
create table transcript_events (session_id text not null, seq integer not null, event_json text, created_at integer not null, primary key (session_id, seq));
insert into session_windows values('oc1','agent:main:w1',1786000000000,null,null);
insert into transcript_events values('oc1',0,'{"type":"session","version":3,"id":"oc1","timestamp":"2026-08-10T09:00:00Z","cwd":"/Users/alex/work/oc"}',1786000001000);
insert into transcript_events values('oc1',1,'{"type":"message","id":"u1","timestamp":"2026-08-10T09:00:01Z","message":{"role":"user","content":"hello oc"}}',1786000002000);
`)
		ss, next, err := ParseOpenClawDBDelta(db, time.UnixMilli(1786000099000), "bad-cursor")
		if err != nil || len(ss) != 1 || next == "" {
			t.Fatalf("ParseOpenClawDBDelta = %d sessions, cursor=%q, err=%v; want 1 session", len(ss), next, err)
		}
	})

	t.Run("hermes", func(t *testing.T) {
		db := vocabSQL(t, `
create table sessions (id text primary key, source text, parent_session_id text, cwd text, model_config text);
create table messages (id integer primary key autoincrement, session_id text, role text, content text, timestamp real);
insert into sessions values ('h1','cli',null,'/Users/alex/work/h1','{}');
insert into messages (session_id,role,content,timestamp) values ('h1','user','hermes init',1785000000.0);
`)
		ss, next, err := ParseHermesDBDelta(db, time.Unix(1785000099, 0), "bad-cursor")
		if err != nil || len(ss) != 1 || next == "" {
			t.Fatalf("ParseHermesDBDelta = %d sessions, cursor=%q, err=%v; want 1 session", len(ss), next, err)
		}
	})

	t.Run("cursor", func(t *testing.T) {
		db := vocabSQL(t, `
create table cursorDiskKV (key text primary key, value text);
create table ItemTable (key text primary key, value text);
insert into cursorDiskKV values ('composerData:c1', '{"composerId":"c1","name":"Cursor 1","createdAt":1780000000000,"lastUpdatedAt":1780000001000}');
insert into cursorDiskKV values ('bubbleId:c1:b1', '{"type":1,"text":"hello cursor","timestamp":1780000001000,"workspaceProjectDir":"/Users/alex/work/c1"}');
`)
		ss, next, err := ParseCursorDBDelta(db, time.UnixMilli(1780000099000), "{bad")
		if err != nil || len(ss) != 1 || next == "" {
			t.Fatalf("ParseCursorDBDelta = %d sessions, cursor=%q, err=%v; want 1 session", len(ss), next, err)
		}
	})

	t.Run("opencode", func(t *testing.T) {
		db := vocabSQL(t, `
create table session (id text primary key, directory text, time_created integer, time_updated integer);
create table message (id text primary key, session_id text, time_created integer, time_updated integer, data text);
create table part (id text primary key, message_id text, session_id text, time_created integer, time_updated integer, data text);
insert into session values ('s1','/Users/alex/work/oc',1790000000000,1790000001000);
insert into message values ('m1','s1',1790000001000,1790000001000,'{"role":"user","time":{"created":1790000001000}}');
insert into part values ('p1','m1','s1',1790000001000,1790000001000,'{"type":"text","text":"hello opencode"}');
`)
		ss, next, err := ParseOpencodeDBDelta(db, time.UnixMilli(1790000099000), "bad-cursor")
		if err != nil || len(ss) != 1 || next == "" {
			t.Fatalf("ParseOpencodeDBDelta = %d sessions, cursor=%q, err=%v; want 1 session", len(ss), next, err)
		}
	})
}

func TestOpenClawInflateMissingZstdAndBatchCap(t *testing.T) {
	t.Run("missing-zstd", func(t *testing.T) {
		saved := DiagSave()
		t.Cleanup(func() { DiagRestore(saved) })
		t.Setenv("PATH", t.TempDir())
		db := filepath.Join(t.TempDir(), "openclaw-agent.sqlite")
		rows := []openclawEventRow{{SessionID: "s1", Zstd: "28b52ffd00", RawBytes: 10}}
		err := openclawInflate(db, rows)
		if !errors.Is(err, errNoZstd) {
			t.Fatalf("openclawInflate err = %v, want errNoZstd", err)
		}
		if !DiagNoZstdPaths()[db] {
			t.Fatalf("DiagNoZstdPaths did not record %s", db)
		}
	})

	t.Run("batch-cap-fallback", func(t *testing.T) {
		if _, err := exec.LookPath("zstd"); err != nil {
			t.Skip("zstd not installed")
		}
		payload := `{"type":"message","id":"u1","message":{"role":"user","content":"compressed"}}`
		cmd := exec.CommandContext(t.Context(), "zstd", "-q", "-c")
		cmd.Stdin = strings.NewReader(payload)
		frame, err := cmd.Output()
		if err != nil {
			t.Fatalf("zstd compress: %v", err)
		}
		hx := hex.EncodeToString(frame)
		rows := []openclawEventRow{
			{SessionID: "s1", Zstd: hx, RawBytes: -1},
			{SessionID: "s1", Zstd: hx, RawBytes: maxOpenClawBatchRawBytes + 1},
		}
		if err := openclawInflate("openclaw-agent.sqlite", rows); err != nil {
			t.Fatalf("openclawInflate err = %v", err)
		}
		for i, r := range rows {
			if r.Event != payload {
				t.Fatalf("rows[%d].Event = %q, want %q", i, r.Event, payload)
			}
		}
	})
}

type memByteSrc struct {
	b      []byte
	pos    int
	unread bool
	last   byte
}

func (s *memByteSrc) readByte() (byte, error) {
	if s.unread {
		s.unread = false
		return s.last, nil
	}
	if s.pos >= len(s.b) {
		return 0, io.EOF
	}
	c := s.b[s.pos]
	s.pos++
	s.last = c
	return c, nil
}

func (s *memByteSrc) unreadByte() { s.unread = true }

func TestLimitedBufferAndStreamDecoderCaps(t *testing.T) {
	t.Run("limited-buffer-error", func(t *testing.T) {
		b := limitedBuffer{limit: 4}
		if n, err := b.Write([]byte("abc")); err != nil || n != 3 {
			t.Fatalf("Write(abc) = %d, %v", n, err)
		}
		n, err := b.Write([]byte("de"))
		if !errors.Is(err, errOutputLimit) || n != 1 || !b.exceeded || b.buf.String() != "abcd" {
			t.Fatalf("Write(de) = %d, %v, exceeded=%v, buf=%q", n, err, b.exceeded, b.buf.String())
		}
	})

	t.Run("limited-buffer-truncate", func(t *testing.T) {
		b := limitedBuffer{limit: 4, truncate: true}
		n, err := b.Write([]byte("abcdef"))
		if err != nil || n != 6 || !b.exceeded || b.buf.String() != "abcd" {
			t.Fatalf("Write(abcdef) = %d, %v, exceeded=%v, buf=%q", n, err, b.exceeded, b.buf.String())
		}
	})

	t.Run("stream-decoder-valid", func(t *testing.T) {
		m, ok, empty := decodeStreamedLine(&memByteSrc{b: []byte(`{"a":[1,2]}`)})
		if !ok || empty || m == nil {
			t.Fatalf("decodeStreamedLine valid = %v, %v, %v", m, ok, empty)
		}
	})

	t.Run("stream-decoder-array-cap", func(t *testing.T) {
		var buf bytes.Buffer
		buf.WriteString(`{"a":[`)
		for i := range maxStreamContainerEntries + 1 {
			if i > 0 {
				buf.WriteByte(',')
			}
			buf.WriteByte('0')
		}
		buf.WriteString(`]}`)
		if _, ok, _ := decodeStreamedLine(&memByteSrc{b: buf.Bytes()}); ok {
			t.Fatal("expected array exceeding maxStreamContainerEntries to fail")
		}
	})

	t.Run("stream-decoder-object-cap", func(t *testing.T) {
		var buf bytes.Buffer
		buf.WriteByte('{')
		for i := range maxStreamContainerEntries + 1 {
			if i > 0 {
				buf.WriteByte(',')
			}
			buf.WriteString(`"k`)
			buf.WriteString(strconv.Itoa(i))
			buf.WriteString(`":0`)
		}
		buf.WriteByte('}')
		if _, ok, _ := decodeStreamedLine(&memByteSrc{b: buf.Bytes()}); ok {
			t.Fatal("expected object exceeding maxStreamContainerEntries to fail")
		}
	})

	t.Run("stream-decoder-total-values-cap", func(t *testing.T) {
		var buf bytes.Buffer
		buf.WriteByte('{')
		for group := range 3 {
			if group > 0 {
				buf.WriteByte(',')
			}
			buf.WriteString(`"g`)
			buf.WriteString(strconv.Itoa(group))
			buf.WriteString(`":[`)
			for i := range 90_000 {
				if i > 0 {
					buf.WriteByte(',')
				}
				buf.WriteByte('0')
			}
			buf.WriteByte(']')
		}
		buf.WriteByte('}')
		if _, ok, _ := decodeStreamedLine(&memByteSrc{b: buf.Bytes()}); ok {
			t.Fatal("expected payload exceeding maxStreamTotalValues to fail")
		}
	})
}

func TestParseHermesPGDecodesNDJSONAndArray(t *testing.T) {
	ndjson := "{\"session_id\":\"s1\",\"role\":\"user\",\"content\":\"hi\",\"timestamp\":1785000001}\n" +
		"{\"session_id\":\"s1\",\"role\":\"assistant\",\"content\":\"yo\",\"timestamp\":1785000002}\n"
	array := `[{"session_id":"s1","role":"user","content":"hi","timestamp":1785000001}]`
	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{"ndjson", ndjson, 1},
		{"array", array, 1},
		{"empty", "   \n", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sawRowToJSON bool
			t.Cleanup(SetHermesPGRunner(func(_, sql string) ([]byte, error) {
				if strings.Contains(sql, "row_to_json(m)") {
					sawRowToJSON = true
					return []byte(tc.body), nil
				}
				return []byte("[]"), nil
			}))
			ss, err := ParseHermesPG("postgres://alex@203.0.113.1/hermes", 0)
			if err != nil {
				t.Fatalf("ParseHermesPG err = %v", err)
			}
			if !sawRowToJSON {
				t.Fatal("expected messages query to use row_to_json(m)")
			}
			if len(ss) != tc.want {
				t.Fatalf("got %d sessions, want %d", len(ss), tc.want)
			}
		})
	}
}

func TestNotesTopicResumesAndIDCollisionResistance(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.jsonl")
	t.Setenv("DEJA_NOTES_FILE", path)

	writeLine := func(m map[string]any) string {
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return string(b) + "\n"
	}

	prefix := writeLine(map[string]any{
		"ts":      "2026-10-02T10:00:00Z",
		"project": "proj",
		"text":    "new decision",
		"tags":    []string{"topic:Auth/Flow"},
	})
	tailBackdated := writeLine(map[string]any{
		"ts":      "2026-10-01T10:00:00Z",
		"project": "proj",
		"text":    "old decision",
		"tags":    []string{"TOPIC:auth/flow"},
	})
	if err := os.WriteFile(path, []byte(prefix+tailBackdated), 0o600); err != nil {
		t.Fatal(err)
	}
	offset := int64(len(prefix))

	tags := noteTopicTags(map[string]any{"tags": []any{"TOPIC:auth/flow"}})
	if len(tags) != 1 || tags[0] != FormatTopicTag("topic:Auth/Flow") {
		t.Fatalf("noteTopicTags = %v, want [%s]", tags, FormatTopicTag("topic:Auth/Flow"))
	}
	if notesResumes(path, offset) {
		t.Fatal("notesResumes returned true when tail shares (project, topicTag) with prefix")
	}
	ss, err := ParseNotesFileFromOffset(path, offset)
	if err != nil {
		t.Fatalf("ParseNotesFileFromOffset err = %v", err)
	}
	if len(ss) != 0 {
		t.Fatalf("expected backdated tail topic note to be dropped, got %d sessions", len(ss))
	}

	tailNoTopic := writeLine(map[string]any{
		"ts":      "2026-10-03T10:00:00Z",
		"project": "proj",
		"text":    "plain note",
		"tags":    []string{"misc"},
	})
	if err := os.WriteFile(path, []byte(prefix+tailNoTopic), 0o600); err != nil {
		t.Fatal(err)
	}
	if !notesResumes(path, offset) {
		t.Fatal("notesResumes returned false when tail has no topic tag")
	}

	if got := noteIDProject("tz"); got != "tz" {
		t.Fatalf("noteIDProject(tz) = %q, want tz", got)
	}
	inputs := []string{"team/api", "team-api", "team:api", "../../etc", "etc"}
	seen := map[string]string{}
	for _, in := range inputs {
		got := noteIDProject(in)
		if strings.ContainsAny(got, `/\:`) || strings.Contains(got, "..") {
			t.Fatalf("noteIDProject(%q) = %q contains unsafe path characters", in, got)
		}
		if prev, dup := seen[got]; dup {
			t.Fatalf("noteIDProject collision: %q and %q both mapped to %q", prev, in, got)
		}
		seen[got] = in
	}
}
