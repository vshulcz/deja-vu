package index

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/vault"
)

func TestReadStatsManifestLoadSessionsAndSpans(t *testing.T) {
	tmp := hermeticIndexEnv(t)

	if _, err := ReadStatsManifest(""); err == nil {
		t.Fatal("expected error reading unbuilt default stats manifest")
	}

	dir := filepath.Join(tmp, "idx")
	t0 := time.Date(2026, 9, 15, 10, 0, 0, 0, time.UTC)
	sessions := []model.Session{
		{
			Harness: "claude",
			ID:      "st-1",
			Project: "alex/one",
			Path:    "/Users/alex/one/s1.jsonl",
			Started: t0,
			Updated: t0.Add(time.Minute),
			Messages: []model.Message{
				{Role: "user", Time: t0, Text: "edit two files"},
				{Role: roleEdit, Time: t0.Add(5 * time.Second), Text: "b.go\n+2"},
				{Role: roleEdit, Time: t0.Add(6 * time.Second), Text: "a.go\n+1"},
				{Role: roleEdit, Time: t0.Add(7 * time.Second), Text: "a.go\n+3"},
				{Role: roleEdit, Time: t0.Add(8 * time.Second), Text: "no-newline-span"},
				{Role: "assistant", Time: t0.Add(time.Minute), Text: "done"},
			},
		},
		{
			Harness: "codex",
			ID:      "st-2",
			Project: "alex/two",
			Path:    "/Users/alex/two/s2.jsonl",
			Started: t0.Add(2 * time.Minute),
			Updated: t0.Add(3 * time.Minute),
			Messages: []model.Message{
				{Role: "user", Time: t0.Add(2 * time.Minute), Text: "question"},
				{Role: "assistant", Time: t0.Add(3 * time.Minute), Text: "answer"},
			},
		},
	}
	writeCopyCheckTestIndex(t, dir, sessions)

	sm, err := ReadStatsManifest(dir)
	if err != nil {
		t.Fatalf("ReadStatsManifest: %v", err)
	}
	if sm.RecordsSize <= 0 {
		t.Fatalf("RecordsSize = %d, want > 0", sm.RecordsSize)
	}
	if len(sm.Sessions) != 2 || len(sm.Stamps) != 2 {
		t.Fatalf("sessions=%d stamps=%d, want 2 each", len(sm.Sessions), len(sm.Stamps))
	}

	if keys, ok := sm.AppendedKeys(sm.StatsLog); !ok || len(keys) != 0 {
		t.Fatalf("unchanged log: keys=%v ok=%v", keys, ok)
	}
	prev := sm.StatsLog
	prev.RecordsSize = 0
	keys, ok := sm.AppendedKeys(prev)
	slices.Sort(keys)
	if !ok || !slices.Equal(keys, []string{"claude:st-1", "codex:st-2"}) {
		t.Fatalf("append: keys=%v ok=%v", keys, ok)
	}
	for _, change := range []func(*StatsLog){
		func(p *StatsLog) { p.Generation = "old" },
		func(p *StatsLog) { p.DeadRecords++ },
		func(p *StatsLog) { p.RecordsSize++ },
		func(p *StatsLog) { p.RecordsSize-- },
	} {
		prev := sm.StatsLog
		change(&prev)
		if _, ok := sm.AppendedKeys(prev); ok {
			t.Errorf("reused invalid prefix %+v", prev)
		}
	}

	var key1, key2 string
	for k, meta := range sm.Sessions {
		switch meta.ID {
		case "st-1":
			key1 = k
		case "st-2":
			key2 = k
		}
	}
	if key1 == "" || key2 == "" {
		t.Fatalf("missing expected keys in manifest: %+v", sm.Sessions)
	}
	if st := sm.Stamps[key1]; st.ID != "st-1" || st.Updated == 0 || st.Counted == 0 || st.SharedUpdated != 0 {
		t.Fatalf("unexpected stamp for st-1: %+v", st)
	}

	if sz := effectiveRecordsSize(dir, Manifest{}); sz <= 0 {
		t.Fatalf("effectiveRecordsSize fallback = %d, want > 0", sz)
	}
	if sz := effectiveRecordsSize(filepath.Join(tmp, "absent"), Manifest{}); sz != 0 {
		t.Fatalf("effectiveRecordsSize(absent) = %d, want 0", sz)
	}

	_, emptySpans, err := sm.LoadSessions(nil)
	if err != nil || len(emptySpans) != 0 {
		t.Fatalf("LoadSessions(nil) = (%v, %v), want empty spans", emptySpans, err)
	}

	loaded, spans, err := sm.LoadSessions([]string{key1, "missing:key"})
	if err != nil {
		t.Fatalf("LoadSessions: %v", err)
	}
	if len(spans) != 1 {
		t.Fatalf("LoadSessions len = %d, want 1", len(spans))
	}
	if got := spans[key1]; got.Spans != 4 || !slices.Equal(got.Files, []string{"a.go", "b.go"}) {
		t.Fatalf("spans[key1] = %+v, want Spans=4 Files=[a.go b.go]", got)
	}

	if got, _, loadErr := sm.LoadSessions(nil); loadErr != nil || len(got) != 0 {
		t.Fatalf("LoadSessions(nil) = (%v, %v), want nil", got, loadErr)
	}
	if got, _, loadErr := sm.LoadSessions([]string{"missing:key"}); loadErr != nil || len(got) != 0 {
		t.Fatalf("LoadSessions(missing) = (%v, %v), want nil", got, loadErr)
	}

	if len(loaded) != 1 || loaded[0].ID != "st-1" || len(loaded[0].Messages) != 2 ||
		loaded[0].Messages[0].Role != "user" || loaded[0].Messages[1].Role != "assistant" {
		t.Fatalf("LoadSessions(key1) = %+v, want [st-1]", loaded)
	}

	if err := os.Truncate(filepath.Join(dir, "records.bin"), sm.RecordsSize+1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sm.LoadSessions([]string{key1}); !errors.Is(err, ErrStatsChanged) {
		t.Fatalf("uncommitted tail: got %v, want ErrStatsChanged", err)
	}

	if truncErr := os.Truncate(filepath.Join(dir, "records.bin"), 1); truncErr != nil {
		t.Fatal(truncErr)
	}
	if _, manifestErr := ReadStatsManifest(dir); !IsCorrupt(manifestErr) {
		t.Fatalf("ReadStatsManifest after truncate err = %v, want IsCorrupt", manifestErr)
	}
	if _, _, loadErr := sm.LoadSessions([]string{key1}); !IsCorrupt(loadErr) {
		t.Fatalf("LoadSessions after truncate err = %v, want IsCorrupt", loadErr)
	}
}

func TestSidecarGobPlainDefaultDirAndVault(t *testing.T) {
	_ = hermeticIndexEnv(t)
	type sidecarPayload struct {
		Version int
		Note    string
	}
	wantDefault := sidecarPayload{Version: 2, Note: "default-dir-ok"}
	if err := os.MkdirAll(DefaultDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteSidecarGob("", "stats-test.gob", wantDefault); err != nil {
		t.Fatalf("WriteSidecarGob(\"\"): %v", err)
	}
	var gotDefault sidecarPayload
	if err := ReadSidecarGob("", "stats-test.gob", &gotDefault); err != nil {
		t.Fatalf("ReadSidecarGob(\"\"): %v", err)
	}
	if gotDefault != wantDefault {
		t.Fatalf("default sidecar round-trip = %+v, want %+v", gotDefault, wantDefault)
	}

	vdir, _ := setupIndexVaultTest(t)
	if err := os.MkdirAll(vdir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Init(vdir, "index-vault-pass", 0); err != nil {
		t.Fatal(err)
	}
	dek, err := vault.CheckUnlocked(vdir)
	if err != nil || len(dek) == 0 {
		t.Fatalf("CheckUnlocked: %v", err)
	}
	defer clear(dek)

	wantVault := sidecarPayload{Version: 2, Note: "vault-sidecar-payload.example"}
	if writeErr := WriteSidecarGob(vdir, "stats-cache.gob", wantVault); writeErr != nil {
		t.Fatalf("WriteSidecarGob(unlocked): %v", writeErr)
	}
	raw, err := os.ReadFile(filepath.Join(vdir, "stats-cache.gob"))
	if err != nil {
		t.Fatalf("ReadFile stats-cache.gob: %v", err)
	}
	if bytes.Contains(raw, []byte("vault-sidecar-payload.example")) {
		t.Fatal("stats-cache.gob contains plaintext payload under vault index")
	}
	var gotVault sidecarPayload
	if readErr := ReadSidecarGob(vdir, "stats-cache.gob", &gotVault); readErr != nil {
		t.Fatalf("ReadSidecarGob(unlocked): %v", readErr)
	}
	if gotVault != wantVault {
		t.Fatalf("vault sidecar round-trip = %+v, want %+v", gotVault, wantVault)
	}

	t.Setenv("DEJA_VAULT_PASSPHRASE", "")
	if lockErr := vault.Lock(vdir, "index-vault-pass"); lockErr != nil {
		t.Fatal(lockErr)
	}
	var lockedOut sidecarPayload
	if readErr := ReadSidecarGob(vdir, "stats-cache.gob", &lockedOut); !errors.Is(readErr, vault.ErrLocked) {
		t.Fatalf("ReadSidecarGob(locked) err = %v, want vault.ErrLocked", readErr)
	}
	if writeErr := WriteSidecarGob(vdir, "stats-cache.gob", wantVault); !errors.Is(writeErr, vault.ErrLocked) {
		t.Fatalf("WriteSidecarGob(locked) err = %v, want vault.ErrLocked", writeErr)
	}
}

func TestLoadStatsSessionsUsesAddressedOffsets(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, filepath.Join(tmp, "home"))
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	claudeRoot := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	t.Setenv("DEJA_CODEX_ROOT", filepath.Join(tmp, "codex"))
	t.Setenv("DEJA_OPENCODE_DB", filepath.Join(tmp, "opencode.db"))

	proj := filepath.Join(claudeRoot, "-tmp-span-proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range 10 {
		sid := fmt.Sprintf("sess-%02d", i)
		var toolUses string
		switch i {
		case 1:
			toolUses = `[{"type":"tool_use","id":"tu1","name":"Edit","input":{"file_path":"b.go","old_string":"o1","new_string":"n1"}},` +
				`{"type":"tool_use","id":"tu2","name":"Edit","input":{"file_path":"a.go","old_string":"o2","new_string":"n2"}},` +
				`{"type":"tool_use","id":"tu3","name":"Edit","input":{"file_path":"a.go","old_string":"o3","new_string":"n3"}}]`
		case 5:
			toolUses = `[{"type":"text","text":"no edits here"}]`
		default:
			toolUses = fmt.Sprintf(`[{"type":"tool_use","id":"tu1","name":"Edit","input":{"file_path":"f%02d.go","old_string":"old","new_string":"new"}}]`, i)
		}
		body := fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":"2026-08-01T10:0%d:00Z","message":{"role":"user","content":"q-%02d"}}`+"\n"+
			`{"type":"assistant","sessionId":%q,"timestamp":"2026-08-01T10:0%d:01Z","message":{"role":"assistant","content":%s}}`+"\n",
			sid, i, i, sid, i, toolUses)
		if err := os.WriteFile(filepath.Join(proj, sid+".jsonl"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	dir := filepath.Join(tmp, "index.db")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	sm, err := ReadStatsManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Empty and missing-only calls must return without opening records.bin.
	scansBefore := RecordLogScans()
	if _, gotEmpty, errEmpty := sm.LoadSessions(nil); errEmpty != nil || len(gotEmpty) != 0 {
		t.Fatalf("LoadSessions(nil) = (%v, %v), want empty", gotEmpty, errEmpty)
	}
	if _, gotMissing, errMissing := sm.LoadSessions([]string{"missing:key"}); errMissing != nil || len(gotMissing) != 0 {
		t.Fatalf("LoadSessions(missing) = (%v, %v), want empty", gotMissing, errMissing)
	}
	if RecordLogScans() != scansBefore {
		t.Fatalf("empty/missing LoadSessions opened records.bin (scansDelta=%d)", RecordLogScans()-scansBefore)
	}

	// Request 3 of 10 sessions (plus a duplicate and a missing key): old
	// EachRecordOfRoleWhere falls back to a full log walk past 1/offsetsWalkShare.
	// eachRecordForKeysInRolesWindowedHeadTail bumps recordLogScans once per
	// batched call and recordOffsetReads once when recoffsets.bin answers.
	scansBefore = RecordLogScans()
	offBefore := atomic.LoadInt64(&recordOffsetReads)
	_, got, err := sm.LoadSessions([]string{"claude:sess-01", "claude:sess-01", "claude:sess-03", "claude:sess-05", "missing:key"})
	if err != nil {
		t.Fatalf("LoadSessions: %v", err)
	}
	if delta := atomic.LoadInt64(&recordOffsetReads) - offBefore; delta != 1 {
		t.Fatalf("LoadSessions recoffsets.bin reads = %d, want 1", delta)
	}
	if delta := RecordLogScans() - scansBefore; delta != 1 {
		t.Fatalf("LoadSessions keyed passes = %d, want 1", delta)
	}
	if len(got) != 2 {
		t.Fatalf("len(got) = %d, want 2: %+v", len(got), got)
	}
	if sp := got["claude:sess-01"]; sp.Spans != 3 || !slices.Equal(sp.Files, []string{"a.go", "b.go"}) {
		t.Fatalf("sess-01 = %+v, want Spans=3 Files=[a.go b.go]", sp)
	}
	if sp := got["claude:sess-03"]; sp.Spans != 1 || !slices.Equal(sp.Files, []string{"f03.go"}) {
		t.Fatalf("sess-03 = %+v, want Spans=1 Files=[f03.go]", sp)
	}
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sm.LoadSessions([]string{"claude:sess-01"}); !errors.Is(err, ErrStatsChanged) {
		t.Fatalf("load with pre-rebuild manifest: got %v, want ErrStatsChanged", err)
	}
}

func TestLoadSessionsLargeStubToolOutputAndEnsureNoteNoWait(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	notesPath := filepath.Join(tmp, "notes.jsonl")
	t.Setenv("DEJA_NOTES_FILE", notesPath)

	dir := filepath.Join(tmp, "idx")
	t0 := time.Date(2026, 9, 20, 12, 0, 0, 0, time.UTC)
	// Pseudo-random incompressible bytes well past stubReadPrefix (512B).
	var big strings.Builder
	var x uint64 = 0x9e3779b97f4a7c15
	for i := range 6000 {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		big.WriteByte('a' + byte(x%26))
		if i%80 == 79 {
			big.WriteByte('\n')
		}
	}
	sessions := []model.Session{
		{
			Harness: "claude",
			ID:      "big-tool",
			Project: "alex/one",
			Path:    "/Users/alex/one/big.jsonl",
			Started: t0,
			Updated: t0.Add(2 * time.Minute),
			Messages: []model.Message{
				{Role: "user", Time: t0, Text: "run test suite"},
				{Role: roleToolOutput, Time: t0.Add(30 * time.Second), Text: big.String()},
				{Role: roleEdit, Time: t0.Add(45 * time.Second), Text: "worker.go\n+1"},
				{Role: "assistant", Time: t0.Add(2 * time.Minute), Text: "tests passed"},
			},
		},
	}
	writeCopyCheckTestIndex(t, dir, sessions)
	// Drop recoffsets.bin so LoadSessions exercises walkOffsetRecordsForKeysFile seek-skip.
	_ = os.Remove(filepath.Join(dir, recordOffsetsFile))

	sm, err := ReadStatsManifest(dir)
	if err != nil {
		t.Fatalf("ReadStatsManifest: %v", err)
	}
	loaded, spans, err := sm.LoadSessions([]string{"claude:big-tool"})
	if err != nil {
		t.Fatalf("LoadSessions without recoffsets: %v", err)
	}
	if len(loaded) != 1 || len(loaded[0].Messages) != 3 {
		t.Fatalf("loaded = %+v, want 1 session with 3 non-edit messages", loaded)
	}
	msgs := loaded[0].Messages
	if msgs[0].Text != "run test suite" || msgs[2].Text != "tests passed" {
		t.Fatalf("unexpected user/assistant messages: %+v", msgs)
	}
	if msgs[1].Role != roleToolOutput || msgs[1].Text != "" || !msgs[1].Time.Equal(t0.Add(30*time.Second)) {
		t.Fatalf("tool stub mismatch: role=%q len=%d time=%v", msgs[1].Role, len(msgs[1].Text), msgs[1].Time)
	}
	if sp := spans["claude:big-tool"]; sp.Spans != 1 || !slices.Equal(sp.Files, []string{"worker.go"}) {
		t.Fatalf("spans = %+v, want Spans=1 Files=[worker.go]", sp)
	}

	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if err := sources.AppendNote("alex/app", "cap retries at three backoff_marker_99", t0.Add(5*time.Minute)); err != nil {
		t.Fatalf("AppendNote: %v", err)
	}
	walksBefore := storeWalks.Load()
	busy, err := EnsureNoteNoWait(dir, nil)
	if err != nil || busy {
		t.Fatalf("EnsureNoteNoWait = (busy=%v, err=%v), want (false, nil)", busy, err)
	}
	if delta := storeWalks.Load() - walksBefore; delta != 1 {
		t.Fatalf("EnsureNoteNoWait storeWalks delta = %d, want 1", delta)
	}
	hits, err := Search(dir, query.Options{Query: "backoff_marker_99"})
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) != 1 {
		t.Fatalf("Search(backoff_marker_99) returned %d sessions, want 1", len(hits))
	}
}
