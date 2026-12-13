package index

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/vault"
)

func TestReadStatsManifestLoadSessionsAndSpans(t *testing.T) {
	tmp := hermeticIndexEnv(t)

	if _, err := ReadStatsManifest(""); err == nil {
		t.Fatal("expected error reading unbuilt default stats manifest")
	}
	if _, err := LoadSessionsForKeys("", []string{"claude:missing"}, query.Options{}); err == nil {
		t.Fatal("expected error loading keys from unbuilt default index")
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

	emptySpans, err := SpanInventoryForKeys(dir, nil)
	if err != nil || len(emptySpans) != 0 {
		t.Fatalf("SpanInventoryForKeys(nil) = (%v, %v), want empty", emptySpans, err)
	}

	spans, err := SpanInventoryForKeys(dir, []string{key1, "missing:key"})
	if err != nil {
		t.Fatalf("SpanInventoryForKeys: %v", err)
	}
	if len(spans) != 1 {
		t.Fatalf("SpanInventoryForKeys len = %d, want 1", len(spans))
	}
	if got := spans[key1]; got.Spans != 4 || !slices.Equal(got.Files, []string{"a.go", "b.go"}) {
		t.Fatalf("spans[key1] = %+v, want Spans=4 Files=[a.go b.go]", got)
	}

	if got, loadErr := LoadSessionsForKeys(dir, nil, query.Options{}); loadErr != nil || len(got) != 0 {
		t.Fatalf("LoadSessionsForKeys(nil) = (%v, %v), want nil", got, loadErr)
	}
	if got, loadErr := LoadSessionsForKeys(dir, []string{"missing:key"}, query.Options{}); loadErr != nil || len(got) != 0 {
		t.Fatalf("LoadSessionsForKeys(missing) = (%v, %v), want nil", got, loadErr)
	}

	loaded, err := LoadSessionsForKeys(dir, []string{key1}, query.Options{})
	if err != nil {
		t.Fatalf("LoadSessionsForKeys(key1): %v", err)
	}
	if len(loaded) != 1 || loaded[0].ID != "st-1" {
		t.Fatalf("LoadSessionsForKeys(key1) = %+v, want [st-1]", loaded)
	}

	if truncErr := os.Truncate(filepath.Join(dir, "records.bin"), 1); truncErr != nil {
		t.Fatal(truncErr)
	}
	if _, manifestErr := ReadStatsManifest(dir); !IsCorrupt(manifestErr) {
		t.Fatalf("ReadStatsManifest after truncate err = %v, want IsCorrupt", manifestErr)
	}
	if _, loadErr := LoadSessionsForKeys(dir, []string{key1}, query.Options{}); !IsCorrupt(loadErr) {
		t.Fatalf("LoadSessionsForKeys after truncate err = %v, want IsCorrupt", loadErr)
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
