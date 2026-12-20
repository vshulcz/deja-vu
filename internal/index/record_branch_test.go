package index

import (
	"encoding/binary"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestRecordCodecBranchRoundTripAndCompat(t *testing.T) {
	when := time.Date(2026, 12, 1, 10, 0, 1, 0, time.UTC)

	t.Run("raw and deflated round-trip preserve branch", func(t *testing.T) {
		tbl := newRecordTables()
		for _, rec := range []Record{
			{Key: "codex:s1", SourcePath: "/tmp/s1.jsonl", Role: roleCommand, Text: "$ pytest -q  → exit 1", Time: when, Branch: "feat/auth-refresh"},
			{Key: "codex:s1", SourcePath: "/tmp/s1.jsonl", Role: roleCommand, Text: "$ pytest -q " + strings.Repeat("x", 300), Time: when, Branch: "main"},
			{Key: "codex:s1", SourcePath: "/tmp/s1.jsonl", Role: roleCommand, Text: "$ pytest -q  → exit 0", Time: when},
		} {
			raw, err := encodeRecordChecked(rec, tbl)
			if err != nil {
				t.Fatalf("encodeRecordChecked: %v", err)
			}
			if _, _, _, _, ok := recordPrefix(raw); !ok {
				t.Fatalf("recordPrefix rejected encoded record %+v", rec)
			}
			got, err := decodeRecord(raw, tbl)
			if err != nil {
				t.Fatalf("decodeRecord: %v", err)
			}
			if got.Branch != rec.Branch || got.Text != rec.Text || got.Role != rec.Role {
				t.Fatalf("decoded = %+v, want %+v", got, rec)
			}
		}
	})

	t.Run("pre-branch legacy payload without trailing branch decodes cleanly", func(t *testing.T) {
		tbl := newRecordTables()
		body := binary.LittleEndian.AppendUint64(nil, 1764583201000000000)
		body = appendField(body, "$ pytest -q")

		var frame []byte
		frame = binary.AppendUvarint(frame, tbl.intern("codex:old"))
		frame = binary.AppendUvarint(frame, tbl.intern("/tmp/old.jsonl"))
		frame = binary.AppendUvarint(frame, tbl.intern(roleCommand))
		frame = append(frame, recordRaw)
		frame = append(frame, body...)

		got, err := decodeRecord(frame, tbl)
		if err != nil {
			t.Fatalf("decodeRecord legacy: %v", err)
		}
		if got.Text != "$ pytest -q" || got.Branch != "" {
			t.Fatalf("legacy decoded = %+v, want empty branch", got)
		}
	})

	t.Run("corrupt truncated trailing branch fails cleanly", func(t *testing.T) {
		tbl := newRecordTables()
		body := binary.LittleEndian.AppendUint64(nil, 1764583201000000000)
		body = appendField(body, "$ pytest -q")
		body = binary.AppendUvarint(body, 20)
		body = append(body, "short"...)

		var frame []byte
		frame = binary.AppendUvarint(frame, tbl.intern("codex:bad"))
		frame = binary.AppendUvarint(frame, tbl.intern("/tmp/bad.jsonl"))
		frame = binary.AppendUvarint(frame, tbl.intern(roleCommand))
		frame = append(frame, recordRaw)
		frame = append(frame, body...)

		if _, _, _, _, ok := recordPrefix(frame); ok {
			t.Fatal("recordPrefix accepted truncated trailing branch")
		}
		if _, err := decodeRecord(frame, tbl); !errors.Is(err, errShortRecord) {
			t.Fatalf("decodeRecord corrupt branch err = %v, want errShortRecord", err)
		}
	})
}

func TestDropRepeatedMessagesKeepsDistinctBranches(t *testing.T) {
	when := time.Date(2026, 12, 1, 10, 0, 1, 0, time.UTC)
	msgs := []model.Message{
		{Role: roleCommand, Text: "$ pytest -q", Time: when, Branch: "feat/auth-refresh"},
		{Role: roleCommand, Text: "$ pytest -q", Time: when, Branch: "feat/auth-refresh"},
		{Role: roleCommand, Text: "$ pytest -q", Time: when},
	}
	got := dropRepeatedMessages(msgs)
	if len(got) != 2 {
		t.Fatalf("dropRepeatedMessages kept %d messages (%+v), want 2", len(got), got)
	}
}
