package index

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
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

func TestReadRecordsForKeysAndForgetDryRunAvoidFullScan(t *testing.T) {
	setHome(t, t.TempDir())

	dir := filepath.Join(t.TempDir(), "index.db")
	now := time.Now().UTC().Truncate(time.Second)
	writeTestStore(t, dir,
		model.Session{
			Harness: "claude", ID: "sess-keep", Project: "proj", Started: now, Updated: now,
			Messages: []model.Message{
				{Role: "user", Text: "unrelated session message", Time: now},
				{Role: "assistant", Text: "unrelated reply", Time: now.Add(time.Second)},
			},
		},
		model.Session{
			Harness: "codex", ID: "sess-target", Project: "proj", Started: now, Updated: now,
			Messages: []model.Message{
				{Role: "user", Text: "target message one", Time: now},
				{Role: "assistant", Text: "target message two", Time: now.Add(time.Second)},
			},
		},
		model.Session{
			Harness: model.NotesHarness, ID: "deja-2026-12-25", Project: "proj", Started: now, Updated: now,
			Messages: []model.Message{
				{Role: "user", Text: "remembered note for content key", Time: now},
			},
		},
	)

	allRecs, err := ReadRecords(dir)
	if err != nil {
		t.Fatalf("ReadRecords: %v", err)
	}
	wantKeys := map[string]bool{"codex:sess-target": true, "deja:deja-2026-12-25": true}
	var want []OffsetRecord
	for _, r := range allRecs {
		if wantKeys[r.Record.Key] {
			want = append(want, r)
		}
	}

	// Fast path via recoffsets.bin must match ReadRecords and not trigger a full log scan.
	scansBefore := RecordLogScans()
	got, err := ReadRecordsForKeys(dir, wantKeys)
	if err != nil {
		t.Fatalf("ReadRecordsForKeys: %v", err)
	}
	if RecordLogScans() != scansBefore {
		t.Fatal("ReadRecordsForKeys scanned full record log despite recoffsets.bin")
	}
	if len(got) != len(want) {
		t.Fatalf("got %d records, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Offset != want[i].Offset || got[i].Record.Key != want[i].Record.Key || got[i].Record.Text != want[i].Record.Text {
			t.Fatalf("record[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}

	// Empty keys and false-valued map entries return nil cleanly.
	if empty, rErr := ReadRecordsForKeys(dir, nil); rErr != nil || len(empty) != 0 {
		t.Fatalf("ReadRecordsForKeys(nil) = (%d, %v), want (0, nil)", len(empty), rErr)
	}
	if empty, rErr := ReadRecordsForKeys(dir, map[string]bool{"codex:sess-target": false}); rErr != nil || len(empty) != 0 {
		t.Fatalf("ReadRecordsForKeys(false) = (%d, %v), want (0, nil)", len(empty), rErr)
	}

	// Forget --dry-run must report exact message count without scanning the full log.
	scansBefore = RecordLogScans()
	res, err := Forget(dir, ForgetOptions{Session: "sess-target", DryRun: true})
	if err != nil {
		t.Fatalf("Forget dry-run: %v", err)
	}
	if res.Sessions != 1 || res.Messages != 2 {
		t.Fatalf("dry-run result = %+v, want 1 session and 2 messages", res)
	}
	if RecordLogScans() != scansBefore {
		t.Fatal("Forget --dry-run scanned full record log despite recoffsets.bin")
	}

	// Forget a day-note session with DeferRebuild must record its content tombstone.
	m, err := readManifest(dir)
	if err != nil {
		t.Fatalf("readManifest: %v", err)
	}
	var resNote ForgetResult
	gotContentKeys := forgetContentKeys(dir, m, map[string]bool{"deja:deja-2026-12-25": true}, &resNote)
	if resNote.Messages != 1 || len(gotContentKeys) != 1 {
		t.Fatalf("day-note forgetContentKeys = (%v, %+v), want 1 message and 1 content key", gotContentKeys, resNote)
	}

	// Removing recoffsets.bin must fall back to scanning and produce identical results.
	if rErr := os.Remove(filepath.Join(dir, recordOffsetsFile)); rErr != nil {
		t.Fatal(rErr)
	}
	gotFallback, err := ReadRecordsForKeys(dir, wantKeys)
	if err != nil {
		t.Fatalf("ReadRecordsForKeys fallback: %v", err)
	}
	if len(gotFallback) != len(want) {
		t.Fatalf("fallback got %d records, want %d", len(gotFallback), len(want))
	}
	var resFallback ForgetResult
	gotFallbackKeys := forgetContentKeys(dir, m, map[string]bool{"deja:deja-2026-12-25": true}, &resFallback)
	if !slices.Equal(gotFallbackKeys, gotContentKeys) || resFallback.Messages != resNote.Messages {
		t.Fatalf("fallback content keys = (%v, %d), want (%v, %d)", gotFallbackKeys, resFallback.Messages, gotContentKeys, resNote.Messages)
	}
}

func TestReadRecordsForKeysAndForgetSkipDeadOffsets(t *testing.T) {
	home := t.TempDir()
	setHome(t, home)
	claudeRoot := filepath.Join(home, "claude")
	proj := filepath.Join(claudeRoot, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)

	p := filepath.Join(proj, "s1.jsonl")
	line1 := `{"type":"user","sessionId":"s1","timestamp":"2026-12-25T10:00:00Z","message":{"role":"user","content":"version one"}}` + "\n"
	if err := os.WriteFile(p, []byte(line1), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "index.db")
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatalf("initial Ensure: %v", err)
	}

	line2 := `{"type":"user","sessionId":"s1","timestamp":"2026-12-25T10:00:00Z","message":{"role":"user","content":"v2"}}` + "\n"
	if err := os.WriteFile(p, []byte(line2), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(p, future, future); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatalf("replace Ensure: %v", err)
	}

	m, err := readManifest(dir)
	if err != nil {
		t.Fatalf("readManifest: %v", err)
	}
	if len(m.DeadRecords) == 0 {
		t.Fatal("expected non-empty DeadRecords after in-place transcript replacement")
	}

	recs, err := ReadRecordsForKeys(dir, map[string]bool{"claude:s1": true})
	if err != nil {
		t.Fatalf("ReadRecordsForKeys: %v", err)
	}
	if len(recs) != 1 || recs[0].Record.Text != "v2" {
		t.Fatalf("ReadRecordsForKeys with dead offsets = %+v, want 1 live record 'v2'", recs)
	}
	res, err := Forget(dir, ForgetOptions{Session: "s1", DryRun: true})
	if err != nil {
		t.Fatalf("Forget dry-run: %v", err)
	}
	if res.Messages != 1 {
		t.Fatalf("Forget dry-run messages = %d, want 1", res.Messages)
	}
}

func BenchmarkForgetDryRun(b *testing.B) {
	home := b.TempDir()
	b.Setenv("HOME", home)
	b.Setenv("USERPROFILE", home)
	b.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	b.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	claudeRoot := filepath.Join(home, "claude")
	proj := filepath.Join(claudeRoot, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		b.Fatal(err)
	}
	b.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	for i := range 200 {
		id := "sess-" + string(rune('a'+i/26)) + string(rune('a'+i%26))
		body := `{"type":"user","sessionId":"` + id + `","timestamp":"2026-12-25T10:00:00Z","message":{"role":"user","content":"benchmark prompt ` + id + `"}}` + "\n" +
			`{"type":"assistant","sessionId":"` + id + `","timestamp":"2026-12-25T10:00:01Z","message":{"role":"assistant","content":"benchmark response ` + id + `"}}` + "\n"
		if err := os.WriteFile(filepath.Join(proj, id+".jsonl"), []byte(body), 0o600); err != nil {
			b.Fatal(err)
		}
	}
	dir := filepath.Join(home, "index.db")
	if err := Ensure(dir, "", false, nil); err != nil {
		b.Fatalf("Ensure: %v", err)
	}

	b.ResetTimer()
	for b.Loop() {
		res, err := Forget(dir, ForgetOptions{Session: "sess-aa", DryRun: true})
		if err != nil || res.Messages != 2 {
			b.Fatalf("Forget dry-run = (%+v, %v)", res, err)
		}
	}
}
