package index

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func buildTestIndexWithSessions(t *testing.T, specs []struct {
	id   string
	text string
}) string {
	t.Helper()
	setHome(t, t.TempDir())
	dir := filepath.Join(t.TempDir(), "index.db")
	now := time.Now().UTC().Truncate(time.Second)
	sessions := make([]model.Session, 0, len(specs))
	for i, s := range specs {
		ts := now.Add(time.Duration(i) * time.Minute)
		sessions = append(sessions, model.Session{
			Harness: "claude",
			ID:      s.id,
			Project: "proj",
			Started: ts,
			Updated: ts.Add(time.Second),
			Messages: []model.Message{
				{Role: "user", Text: s.text, Time: ts},
				{Role: "assistant", Text: "reply: " + s.text, Time: ts.Add(time.Second)},
			},
		})
	}
	writeTestStore(t, dir, sessions...)
	return dir
}

func TestReadRecordsForKeysMatchesReadRecordsAndFallsBack(t *testing.T) {
	dir := buildTestIndexWithSessions(t, []struct {
		id   string
		text string
	}{
		{id: "s1", text: "alpha vault rotation"},
		{id: "s2", text: "beta kafka consumer"},
		{id: "s3", text: "gamma scheduler retry"},
		{id: "s4", text: "delta cache eviction"},
	})

	all, err := ReadRecords(dir)
	if err != nil {
		t.Fatal(err)
	}
	wantKeys := map[string]bool{"claude:s2": true, "claude:s4": true}
	var expected []OffsetRecord
	for _, r := range all {
		if wantKeys[r.Record.Key] {
			expected = append(expected, r)
		}
	}
	if len(expected) == 0 {
		t.Fatal("expected non-empty records for selected keys")
	}

	// Empty keys, false-valued keys, and unknown keys return nil without error.
	if got, emptyErr := ReadRecordsForKeys(dir, nil); emptyErr != nil || len(got) != 0 {
		t.Fatalf("empty keys: got %d records, err=%v", len(got), emptyErr)
	}
	if got, falseErr := ReadRecordsForKeys(dir, map[string]bool{"claude:s1": false}); falseErr != nil || len(got) != 0 {
		t.Fatalf("false-valued key: got %d records, err=%v", len(got), falseErr)
	}
	if got, missErr := ReadRecordsForKeys(dir, map[string]bool{"claude:missing": true}); missErr != nil || len(got) != 0 {
		t.Fatalf("missing keys: got %d records, err=%v", len(got), missErr)
	}

	// Fast path via recoffsets.bin: should match expected exactly without scanning the log.
	scansBefore := RecordLogScans()
	got, err := ReadRecordsForKeys(dir, wantKeys)
	if err != nil {
		t.Fatal(err)
	}
	if scansAfter := RecordLogScans(); scansAfter != scansBefore {
		t.Errorf("ReadRecordsForKeys walked full log with recoffsets.bin present: scans %d -> %d", scansBefore, scansAfter)
	}
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("fast path mismatch:\ngot:  %+v\nwant: %+v", got, expected)
	}

	// Missing recoffsets.bin fallback: remove recoffsets.bin and verify identical OffsetRecords.
	if rmErr := os.Remove(filepath.Join(dir, recordOffsetsFile)); rmErr != nil {
		t.Fatal(rmErr)
	}
	scansBefore = RecordLogScans()
	gotFallback, err := ReadRecordsForKeys(dir, wantKeys)
	if err != nil {
		t.Fatal(err)
	}
	if scansAfter := RecordLogScans(); scansAfter != scansBefore+1 {
		t.Errorf("fallback path did not record log scan: scans %d -> %d", scansBefore, scansAfter)
	}
	if !reflect.DeepEqual(gotFallback, expected) {
		t.Fatalf("fallback mismatch:\ngot:  %+v\nwant: %+v", gotFallback, expected)
	}
}

func TestReadRecordsForKeysRespectsTombstones(t *testing.T) {
	dir := buildTestIndexWithSessions(t, []struct {
		id   string
		text string
	}{
		{id: "keep", text: "visible session"},
		{id: "drop", text: "forgotten session"},
	})
	if _, err := Forget(dir, ForgetOptions{Sessions: []string{"drop"}, DeferRebuild: true}); err != nil {
		t.Fatal(err)
	}
	got, err := ReadRecordsForKeys(dir, map[string]bool{"claude:keep": true, "claude:drop": true})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 {
		t.Fatal("expected records for kept session")
	}
	for _, r := range got {
		if r.Record.Key == "claude:drop" {
			t.Fatalf("returned tombstoned session record: %+v", r)
		}
	}
}
