package app

import (
	"bytes"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestLooksLikeSessionID(t *testing.T) {
	cases := []struct {
		name string
		q    string
		want bool
	}{
		{name: "empty", q: "", want: false},
		{name: "too short with mark", q: "abc-1", want: false},
		{name: "too short utf8 multibyte", q: "é-123", want: false},
		{name: "space inside", q: "abc-12 34", want: false},
		{name: "tab inside", q: "abc-12\t34", want: false},
		{name: "newline inside", q: "abc-12\n34", want: false},
		{name: "plain word timeout", q: "timeout", want: false},
		{name: "plain word wiring", q: "wiring", want: false},
		{name: "plain letters", q: "qwertyzxcvbnm", want: false},
		{name: "slash rejects", q: "abc/1234", want: false},
		{name: "dot rejects", q: "abc.1234", want: false},
		{name: "colon rejects", q: "ses:1234", want: false},
		{name: "non-latin letter rejects", q: "café-12", want: false},
		{name: "hyphenated hex", q: "abc-12", want: true},
		{name: "underscored id", q: "ses_01cbcf", want: true},
		{name: "timestamp id", q: "1784846110172_0h0xw", want: true},
		{name: "trimmed whitespace", q: "  abc-12  ", want: true},
		{name: "uppercase letters and digits", q: "ABCDEF1", want: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := LooksLikeSessionID(tc.q); got != tc.want {
				t.Fatalf("LooksLikeSessionID(%q) = %v, want %v", tc.q, got, tc.want)
			}
		})
	}
}

func TestFormatSliceWindowNote(t *testing.T) {
	cases := []struct {
		name     string
		offset   int
		returned int
		total    int
		want     string
	}{
		{
			name:     "empty session",
			offset:   0,
			returned: 0,
			total:    0,
			want:     "deja: this session has no messages to show",
		},
		{
			name:     "empty session ignores offset",
			offset:   5,
			returned: 0,
			total:    0,
			want:     "deja: this session has no messages to show",
		},
		{
			name:     "full session silent",
			offset:   0,
			returned: 20,
			total:    20,
			want:     "",
		},
		{
			name:     "negative offset full session silent",
			offset:   -1,
			returned: 5,
			total:    5,
			want:     "",
		},
		{
			name:     "past end single total",
			offset:   1,
			returned: 0,
			total:    1,
			want:     "deja: --offset 1 is past the end — the session has 1 message",
		},
		{
			name:     "past end plural total",
			offset:   16,
			returned: 0,
			total:    16,
			want:     "deja: --offset 16 is past the end — the session has 16 messages",
		},
		{
			name:     "last slice plural",
			offset:   15,
			returned: 5,
			total:    20,
			want:     "deja: showing messages 16-20 of 20 — the end of the session",
		},
		{
			name:     "last slice singular",
			offset:   19,
			returned: 1,
			total:    20,
			want:     "deja: showing message 20-20 of 20 — the end of the session",
		},
		{
			name:     "middle slice plural",
			offset:   0,
			returned: 5,
			total:    20,
			want:     "deja: showing messages 1-5 of 20 — `--offset 5` reads the next slice",
		},
		{
			name:     "middle slice singular",
			offset:   2,
			returned: 1,
			total:    5,
			want:     "deja: showing message 3-3 of 5 — `--offset 3` reads the next slice",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := FormatSliceWindowNote(tc.offset, tc.returned, tc.total); got != tc.want {
				t.Fatalf("FormatSliceWindowNote(%d, %d, %d) = %q, want %q", tc.offset, tc.returned, tc.total, got, tc.want)
			}
		})
	}
}

func TestFormatClippedMessageNote(t *testing.T) {
	cases := []struct {
		name          string
		fileClipped   int
		sessionCounts map[string]int
		sessionID     string
		want          string
	}{
		{
			name:        "zero file clipped",
			fileClipped: 0,
			sessionID:   "s1",
			want:        "",
		},
		{
			name:        "negative file clipped",
			fileClipped: -2,
			sessionID:   "s1",
			want:        "",
		},
		{
			name:          "legacy nil map singular",
			fileClipped:   1,
			sessionCounts: nil,
			sessionID:     "s1",
			want:          "deja: one message was stored short of what the transcript holds — the rest of it is in the file itself",
		},
		{
			name:          "legacy nil map plural",
			fileClipped:   3,
			sessionCounts: nil,
			sessionID:     "s1",
			want:          "deja: 3 messages were stored short of what the transcript holds — the rest of them is in the file itself",
		},
		{
			name:          "per-session missing id",
			fileClipped:   4,
			sessionCounts: map[string]int{"other": 4},
			sessionID:     "s1",
			want:          "",
		},
		{
			name:          "per-session zero count",
			fileClipped:   4,
			sessionCounts: map[string]int{"s1": 0, "other": 4},
			sessionID:     "s1",
			want:          "",
		},
		{
			name:          "per-session singular",
			fileClipped:   4,
			sessionCounts: map[string]int{"s1": 1, "other": 3},
			sessionID:     "s1",
			want:          "deja: one message was stored short of what the transcript holds — the rest of it is in the file itself",
		},
		{
			name:          "per-session plural",
			fileClipped:   5,
			sessionCounts: map[string]int{"s1": 2, "other": 3},
			sessionID:     "s1",
			want:          "deja: 2 messages were stored short of what the transcript holds — the rest of them is in the file itself",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FormatClippedMessageNote(tc.fileClipped, tc.sessionCounts, tc.sessionID)
			if got != tc.want {
				t.Fatalf("FormatClippedMessageNote(%d, %v, %q) = %q, want %q", tc.fileClipped, tc.sessionCounts, tc.sessionID, got, tc.want)
			}
		})
	}
}

func TestContextDigestCutAndFit(t *testing.T) {
	t.Run("empty id uses placeholder", func(t *testing.T) {
		got := ContextDigestCut("")
		if !strings.Contains(got, "`deja show <id>`") {
			t.Fatalf("ContextDigestCut(\"\") = %q, want `<id>` placeholder", got)
		}
	})

	t.Run("sanitizes newlines in id", func(t *testing.T) {
		got := ContextDigestCut("abc-123\ninjected")
		inner := strings.TrimSuffix(strings.TrimPrefix(got, "\n"), "\n")
		if strings.ContainsAny(inner, "\r\n") {
			t.Fatalf("ContextDigestCut kept raw line break: %q", got)
		}
		if !strings.Contains(inner, "deja show abc-123") {
			t.Fatalf("ContextDigestCut missing id: %q", got)
		}
	})

	t.Run("within budget unchanged", func(t *testing.T) {
		raw := "short digest\nsecond line"
		if got := FitContextDigest(raw, "digest", "ses-1234", len(raw)); got != raw {
			t.Fatalf("FitContextDigest = %q, want %q", got, raw)
		}
	})

	t.Run("tight budget trims valid utf8 without marker", func(t *testing.T) {
		raw := strings.Repeat("Ж", 40) // 80 bytes
		budget := 15
		got := FitContextDigest(raw, "", "ses-1234", budget)
		if len(got) > budget {
			t.Fatalf("len(got) = %d > budget %d", len(got), budget)
		}
		if !utf8.ValidString(got) {
			t.Fatalf("tight budget trim broke UTF-8: %q", got)
		}
		if strings.Contains(got, "[digest trimmed") {
			t.Fatalf("tight budget unexpectedly included cut marker: %q", got)
		}
	})

	t.Run("cuts at nearby newline when query word stays intact", func(t *testing.T) {
		id := "ses-1234"
		cut := ContextDigestCut(id)
		head := "alpha migration details here\n"
		raw := head + strings.Repeat("x", len(cut)+100)
		budget := len(cut) + len(head) + 20
		got := FitContextDigest(raw, "migration", id, budget)
		want := strings.TrimSuffix(head, "\n") + cut
		if got != want {
			t.Fatalf("got = %q, want %q", got, want)
		}
		if len(got) > budget {
			t.Fatalf("len(got) = %d > budget %d", len(got), budget)
		}
	})

	t.Run("keeps ragged end when backing up drops query word", func(t *testing.T) {
		id := "ses-1234"
		cut := ContextDigestCut(id)
		head := "intro section only\n"
		raw := head + "rollback procedure " + strings.Repeat("y", len(cut)+100)
		bodyBudget := len(head) + len("rollback procedure ") + 10
		budget := len(cut) + bodyBudget
		got := FitContextDigest(raw, "rollback", id, budget)
		if !strings.Contains(got, "rollback") {
			t.Fatalf("dropped query word on newline backup: %q", got)
		}
		if !strings.HasSuffix(got, cut) {
			t.Fatalf("missing cut suffix: %q", got)
		}
		if len(got) > budget {
			t.Fatalf("len(got) = %d > budget %d", len(got), budget)
		}
	})

	t.Run("ignores short query words under 3 bytes when backing up", func(t *testing.T) {
		id := "ses-1234"
		cut := ContextDigestCut(id)
		head := "alpha details\n"
		raw := head + "to " + strings.Repeat("z", len(cut)+100)
		budget := len(cut) + len(head) + 30
		got := FitContextDigest(raw, "to", id, budget)
		want := strings.TrimSuffix(head, "\n") + cut
		if got != want {
			t.Fatalf("got = %q, want %q", got, want)
		}
	})

	t.Run("does not back up farther than 400 bytes", func(t *testing.T) {
		id := "ses-1234"
		cut := ContextDigestCut(id)
		head := "first line\n"
		raw := head + strings.Repeat("a", len(cut)+450)
		bodyBudget := len(head) + 410
		budget := len(cut) + bodyBudget
		got := FitContextDigest(raw, "", id, budget)
		want := raw[:bodyBudget] + cut
		if got != want {
			t.Fatalf("backed up past 400B threshold: len(got)=%d want %d", len(got), len(want))
		}
	})
}

func TestBucketDayNote(t *testing.T) {
	saved := time.Local
	t.Cleanup(func() { time.Local = saved })

	at := time.Date(2026, 8, 4, 6, 30, 0, 0, time.UTC)

	t.Run("non-deja harness returns empty", func(t *testing.T) {
		time.Local = time.FixedZone("west", -7*60*60)
		s := model.Session{
			Harness:  "claude",
			ID:       "deja-2026-08-04-app",
			Messages: []model.Message{{Time: at}},
		}
		if got := BucketDayNote(s); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})

	t.Run("non-bucket id returns empty", func(t *testing.T) {
		time.Local = time.FixedZone("west", -7*60*60)
		s := model.Session{
			Harness:  "deja",
			ID:       "deja-note-123",
			Messages: []model.Message{{Time: at}},
		}
		if got := BucketDayNote(s); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})

	t.Run("malformed short bucket id returns empty", func(t *testing.T) {
		time.Local = time.FixedZone("west", -7*60*60)
		s := model.Session{
			Harness:  "deja",
			ID:       "deja-2026-08",
			Messages: []model.Message{{Time: at}},
		}
		if got := BucketDayNote(s); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})

	t.Run("skips zero time and stays silent on matching local day", func(t *testing.T) {
		time.Local = time.UTC
		s := model.Session{
			Harness: "deja",
			ID:      "deja-2026-08-04-app",
			Messages: []model.Message{
				{Time: time.Time{}},
				{Time: at},
			},
		}
		if got := BucketDayNote(s); got != "" {
			t.Fatalf("got %q, want empty", got)
		}
	})

	t.Run("explains day when local timezone differs", func(t *testing.T) {
		time.Local = time.FixedZone("west", -7*60*60)
		s := model.Session{
			Harness: "deja",
			ID:      "deja-2026-08-04-app",
			Messages: []model.Message{
				{Time: time.Time{}},
				{Time: at},
			},
		}
		got := BucketDayNote(s)
		if !strings.Contains(got, "2026-08-04") || !strings.Contains(got, "day the index was built in") {
			t.Fatalf("got %q, want bucket day explanation", got)
		}
	})
}

func TestFormatSpawnEdges(t *testing.T) {
	t.Run("fork parent uses quote callback and falls back when nil", func(t *testing.T) {
		s := model.Session{ID: "fork-1", Kind: "fork", Parent: "01a0fb73-70b2-7572-bae8-690bebe8820f"}
		var buf bytes.Buffer
		FormatSpawnEdges(&buf, s, nil, func(id string) string { return "<" + id + ">" })
		got := buf.String()
		if !strings.Contains(got, "forked from 01a0fb73") || !strings.Contains(got, "`deja show <01a0fb73") {
			t.Fatalf("got %q", got)
		}

		buf.Reset()
		FormatSpawnEdges(&buf, s, nil, nil)
		if !strings.Contains(buf.String(), "`deja show 01a0fb73") {
			t.Fatalf("nil quote fallback got %q", buf.String())
		}
	})

	t.Run("spawned parent with and without agent", func(t *testing.T) {
		var buf bytes.Buffer
		FormatSpawnEdges(&buf, model.Session{
			ID:     "child-1",
			Kind:   "subagent",
			Parent: "01a00a65-7a72-7102-9574-0de51ab0d0ee",
			Agent:  "reviewer",
		}, nil, nil)
		if got := buf.String(); !strings.Contains(got, "spawned from 01a00a65") || !strings.Contains(got, " as reviewer ") {
			t.Fatalf("with agent got %q", got)
		}

		buf.Reset()
		FormatSpawnEdges(&buf, model.Session{
			ID:     "child-2",
			Parent: "01a00a65-7a72-7102-9574-0de51ab0d0ee",
		}, nil, nil)
		if got := buf.String(); !strings.Contains(got, "spawned from 01a00a65") || strings.Contains(got, " as ") {
			t.Fatalf("without agent got %q", got)
		}
	})

	t.Run("imported and local kind without parent", func(t *testing.T) {
		var buf bytes.Buffer
		FormatSpawnEdges(&buf, model.Session{
			ID:      "imp-1",
			Project: model.ImportedPrefix + "peer/app",
			Kind:    "subagent",
		}, nil, nil)
		if got := buf.String(); got != "deja: subagent session from another machine\n" {
			t.Fatalf("imported kind got %q", got)
		}

		buf.Reset()
		FormatSpawnEdges(&buf, model.Session{
			ID:   "orphan-1",
			Kind: "subagent",
		}, nil, nil)
		if got := buf.String(); got != "deja: subagent session — the harness records no parent for it\n" {
			t.Fatalf("orphan kind got %q", got)
		}
	})

	t.Run("headless sessions omit parent edge note", func(t *testing.T) {
		var buf bytes.Buffer
		FormatSpawnEdges(&buf, model.Session{
			ID:   "hl-local",
			Kind: model.KindHeadless,
		}, nil, nil)
		if got := buf.String(); got != "" {
			t.Fatalf("local headless got %q, want empty", got)
		}

		buf.Reset()
		FormatSpawnEdges(&buf, model.Session{
			ID:      "hl-imported",
			Project: model.ImportedPrefix + "peer/app",
			Kind:    model.KindHeadless,
		}, nil, nil)
		if got := buf.String(); got != "" {
			t.Fatalf("imported headless got %q, want empty", got)
		}

		buf.Reset()
		FormatSpawnEdges(&buf, model.Session{
			ID:   "hl-parent",
			Kind: model.KindHeadless,
		}, []model.Session{{ID: "child-1"}}, nil)
		if got := buf.String(); got != "deja: spawned 1 session: child-1\n" {
			t.Fatalf("headless parent got %q", got)
		}
	})

	t.Run("children counts singular, couple, capped and plain zero", func(t *testing.T) {
		var buf bytes.Buffer
		FormatSpawnEdges(&buf, model.Session{ID: "plain"}, nil, nil)
		if buf.Len() != 0 {
			t.Fatalf("plain session wrote %q", buf.String())
		}

		FormatSpawnEdges(&buf, model.Session{ID: "p1"}, []model.Session{{ID: "child-a"}}, nil)
		if got := buf.String(); got != "deja: spawned 1 session: child-a\n" {
			t.Fatalf("1 child got %q", got)
		}

		buf.Reset()
		FormatSpawnEdges(&buf, model.Session{ID: "p2"}, []model.Session{
			{ID: "c1"}, {ID: "c2"}, {ID: "c3"}, {ID: "c4"}, {ID: "c5"},
		}, nil)
		want := "deja: spawned 5 sessions: c1, c2, c3 and 2 more\n"
		if got := buf.String(); got != want {
			t.Fatalf("5 children got %q, want %q", got, want)
		}
	})
}
