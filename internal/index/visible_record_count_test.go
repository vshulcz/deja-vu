package index

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestVisibleRecordCountMatchesReadRecords(t *testing.T) {
	setHome(t, t.TempDir())

	dir := filepath.Join(t.TempDir(), "index.db")
	now := time.Now().UTC().Truncate(time.Second)
	writeTestStore(t, dir,
		model.Session{
			Harness: "claude", ID: "s1", Project: "proj", Started: now, Updated: now,
			Messages: []model.Message{
				{Role: "user", Text: "first question", Time: now},
				{Role: "assistant", Text: "first answer", Time: now.Add(time.Second)},
			},
		},
		model.Session{
			Harness: "codex", ID: "s2", Project: "proj", Started: now, Updated: now,
			Messages: []model.Message{
				{Role: "user", Text: "second question", Time: now},
			},
		},
	)

	wantRecs, err := ReadRecords(dir)
	if err != nil {
		t.Fatalf("ReadRecords: %v", err)
	}

	scansBefore := RecordLogScans()
	got, err := VisibleRecordCount(dir)
	if err != nil {
		t.Fatalf("VisibleRecordCount: %v", err)
	}
	if got != len(wantRecs) {
		t.Fatalf("VisibleRecordCount = %d, want %d", got, len(wantRecs))
	}
	if RecordLogScans() != scansBefore {
		t.Fatalf("VisibleRecordCount scanned full record log despite recoffsets.bin")
	}

	// Tombstone one session with deferred rebuild and confirm count drops.
	if _, fErr := Forget(dir, ForgetOptions{Session: "s2", DeferRebuild: true}); fErr != nil {
		t.Fatalf("Forget: %v", fErr)
	}
	wantAfterForget, err := ReadRecords(dir)
	if err != nil {
		t.Fatalf("ReadRecords after forget: %v", err)
	}
	gotAfterForget, err := VisibleRecordCount(dir)
	if err != nil {
		t.Fatalf("VisibleRecordCount after forget: %v", err)
	}
	if gotAfterForget != len(wantAfterForget) {
		t.Fatalf("VisibleRecordCount after forget = %d, want %d", gotAfterForget, len(wantAfterForget))
	}

	// Removing recoffsets.bin exercises the streaming fallback.
	if rErr := os.Remove(filepath.Join(dir, recordOffsetsFile)); rErr != nil {
		t.Fatal(rErr)
	}
	gotFallback, err := VisibleRecordCount(dir)
	if err != nil {
		t.Fatalf("VisibleRecordCount fallback: %v", err)
	}
	if gotFallback != len(wantAfterForget) {
		t.Fatalf("VisibleRecordCount fallback = %d, want %d", gotFallback, len(wantAfterForget))
	}

	// Tombstoning the last session returns 0.
	if _, fErr := Forget(dir, ForgetOptions{Session: "s1", DeferRebuild: true}); fErr != nil {
		t.Fatalf("Forget last: %v", fErr)
	}
	gotEmpty, err := VisibleRecordCount(dir)
	if err != nil {
		t.Fatalf("VisibleRecordCount empty: %v", err)
	}
	if gotEmpty != 0 {
		t.Fatalf("VisibleRecordCount empty = %d, want 0", gotEmpty)
	}
}

func TestVisibleRecordCountSkipsDeadOffsets(t *testing.T) {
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

	// Rewrite the transcript in place with a smaller/modified body so incremental
	// replacement records dead offsets in the manifest without rebuilding recoffsets.bin.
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

	wantRecs, err := ReadRecords(dir)
	if err != nil {
		t.Fatalf("ReadRecords: %v", err)
	}
	scansBefore := RecordLogScans()
	got, err := VisibleRecordCount(dir)
	if err != nil {
		t.Fatalf("VisibleRecordCount: %v", err)
	}
	if got != len(wantRecs) {
		t.Fatalf("VisibleRecordCount with dead offsets = %d, want %d", got, len(wantRecs))
	}
	if RecordLogScans() != scansBefore {
		t.Fatal("VisibleRecordCount scanned full record log instead of using recoffsets.bin")
	}
}
