package index

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/vault"
)

func TestScanFrictionSessionsCachesAndReusesSidecar(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	dir := filepath.Join(tmp, "idx")
	if err := os.MkdirAll(filepath.Join(dir+".tmp", "buckets"), 0o700); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 8, 6, 9, 0, 0, 0, time.UTC)
	sessions := []model.Session{
		{
			Harness: "claude",
			ID:      "fric-fail",
			Project: "proj-a",
			Path:    "/work/proj-a/s1.jsonl",
			Started: base,
			Updated: base.Add(time.Minute),
			Messages: []model.Message{
				{Role: "user", Time: base, Text: "run linter"},
				{Role: "tool-output", Time: base.Add(10 * time.Second), Text: "bash: command not found: shellcheck"},
			},
		},
		{
			Harness: "claude",
			ID:      "fric-green",
			Project: "proj-b",
			Path:    "/work/proj-b/s2.jsonl",
			Started: base.Add(2 * time.Minute),
			Updated: base.Add(3 * time.Minute),
			Messages: []model.Message{
				{Role: "user", Time: base.Add(2 * time.Minute), Text: "run tests"},
				{Role: "tool-output", Time: base.Add(130 * time.Second), Text: "ok 12 tests passed"},
			},
		},
		{
			Harness: "claude",
			ID:      "fric-notool",
			Project: "proj-c",
			Path:    "/work/proj-c/s3.jsonl",
			Started: base.Add(4 * time.Minute),
			Updated: base.Add(5 * time.Minute),
			Messages: []model.Message{
				{Role: "user", Time: base.Add(4 * time.Minute), Text: "just chatting"},
				{Role: "assistant", Time: base.Add(5 * time.Minute), Text: "sure"},
			},
		},
	}
	if err := writeSessions(dir+".tmp", dir, sessions, nil, ""); err != nil {
		t.Fatal(err)
	}

	beforeScans := frictionCacheScans.Load()
	got := map[string]FrictionSessionCache{}
	if err := ScanFrictionSessions(dir, func(m SessionMeta, c FrictionSessionCache) {
		got[m.ID] = c
	}); err != nil {
		t.Fatalf("first ScanFrictionSessions: %v", err)
	}
	if frictionCacheScans.Load() != beforeScans+1 {
		t.Fatalf("scans after cold read = %d, want %d", frictionCacheScans.Load(), beforeScans+1)
	}
	if !got["fric-fail"].HasToolOutput || !got["fric-fail"].HasFriction || len(got["fric-fail"].Hits) != 1 {
		t.Fatalf("fric-fail = %+v, want HasToolOutput=true, HasFriction=true, 1 hit", got["fric-fail"])
	}
	if !got["fric-green"].HasToolOutput || got["fric-green"].HasFriction || len(got["fric-green"].Hits) != 0 {
		t.Fatalf("fric-green = %+v, want HasToolOutput=true, HasFriction=false, 0 hits", got["fric-green"])
	}
	if got["fric-notool"].HasToolOutput || got["fric-notool"].HasFriction {
		t.Fatalf("fric-notool = %+v, want HasToolOutput=false, HasFriction=false", got["fric-notool"])
	}

	// Clear the in-memory memo so the second call must reload from friction.gob
	// on disk without scanning records.bin.
	invalidateFrictionMemo(dir)

	if err := ScanFrictionSessions(dir, func(SessionMeta, FrictionSessionCache) {}); err != nil {
		t.Fatalf("warm ScanFrictionSessions: %v", err)
	}
	if frictionCacheScans.Load() != beforeScans+1 {
		t.Fatalf("warm ScanFrictionSessions scanned records.bin (scans=%d, want %d)", frictionCacheScans.Load(), beforeScans+1)
	}
}

func TestScanFrictionSessionsIncrementalAppendAndReplacePass(t *testing.T) {
	t.Setenv("DEJA_POLICY_FILE", filepath.Join(t.TempDir(), "policy.json"))
	env := newTwoWayEnv(t)
	env.put("projfric", "sess-a", hjson(map[string]any{
		"type":      "user",
		"sessionId": "sess-a",
		"timestamp": "2026-10-06T10:00:00Z",
		"message":   map[string]any{"role": "user", "content": "run build"},
	})+hjson(map[string]any{
		"type":      "user",
		"sessionId": "sess-a",
		"timestamp": "2026-10-06T10:01:00Z",
		"message": map[string]any{
			"role": "user",
			"content": []map[string]any{
				{"type": "tool_result", "is_error": true, "content": "bash: command not found: shellcheck"},
			},
		},
	}))

	dir := filepath.Join(env.tmp, "index.db")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("Ensure rebuild: %v", err)
	}
	if err := ScanFrictionSessions(dir, func(SessionMeta, FrictionSessionCache) {}); err != nil {
		t.Fatalf("seed ScanFrictionSessions: %v", err)
	}

	// Append a second session and run incremental Ensure.
	env.put("projfric", "sess-b", hjson(map[string]any{
		"type":      "user",
		"sessionId": "sess-b",
		"timestamp": "2026-10-06T10:05:00Z",
		"message":   map[string]any{"role": "user", "content": "hello"},
	})+hjson(map[string]any{
		"type":      "assistant",
		"sessionId": "sess-b",
		"timestamp": "2026-10-06T10:06:00Z",
		"message":   map[string]any{"role": "assistant", "content": "world"},
	}))
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatalf("Ensure append: %v", err)
	}

	var diskBefore frictionSidecar
	if gobErr := readGob(filepath.Join(dir, frictionSidecarFile), &diskBefore); gobErr != nil {
		t.Fatalf("readGob pre-append %s: %v", frictionSidecarFile, gobErr)
	}
	mAppended, mErr := readManifest(dir)
	if mErr != nil {
		t.Fatalf("readManifest post-append: %v", mErr)
	}
	if mAppended.RecordsSize <= diskBefore.RecordsSize {
		t.Fatalf("expected append to grow records.bin: before=%d after=%d", diskBefore.RecordsSize, mAppended.RecordsSize)
	}

	invalidateFrictionMemo(dir)
	got := map[string]FrictionSessionCache{}
	if scanErr := ScanFrictionSessions(dir, func(m SessionMeta, c FrictionSessionCache) {
		got[m.ID] = c
	}); scanErr != nil {
		t.Fatalf("incremental ScanFrictionSessions: %v", scanErr)
	}
	if !got["sess-a"].HasFriction || len(got["sess-a"].Hits) != 1 {
		t.Fatalf("sess-a lost cached friction after append: %+v", got["sess-a"])
	}
	if got["sess-b"].HasToolOutput || got["sess-b"].HasFriction {
		t.Fatalf("sess-b = %+v, want HasToolOutput=false, HasFriction=false", got["sess-b"])
	}

	// Rewrite an earlier line in sess-a to trigger replacePass (+ restamp + invalidateManifestCache).
	env.put("projfric", "sess-a", hjson(map[string]any{
		"type":      "user",
		"sessionId": "sess-a",
		"timestamp": "2026-10-06T10:00:00Z",
		"message":   map[string]any{"role": "user", "content": "run build again"},
	})+hjson(map[string]any{
		"type":      "user",
		"sessionId": "sess-a",
		"timestamp": "2026-10-06T10:01:00Z",
		"message": map[string]any{
			"role": "user",
			"content": []map[string]any{
				{"type": "tool_result", "is_error": true, "content": "bash: command not found: shellcheck"},
			},
		},
	}))
	if repErr := Ensure(dir, "", false, nil); repErr != nil {
		t.Fatalf("Ensure replacePass: %v", repErr)
	}

	postReplace := map[string]FrictionSessionCache{}
	if scanErr := ScanFrictionSessions(dir, func(m SessionMeta, c FrictionSessionCache) {
		postReplace[m.ID] = c
	}); scanErr != nil {
		t.Fatalf("ScanFrictionSessions post-replacePass: %v", scanErr)
	}
	if !postReplace["sess-a"].HasFriction {
		t.Fatalf("post-replacePass sess-a = %+v, want HasFriction=true", postReplace["sess-a"])
	}

	// Verify restamp updates friction.gob fingerprint and clears frictionCacheMemo.
	var beforeSidecar frictionSidecar
	sidecarPath := filepath.Join(dir, frictionSidecarFile)
	if gobErr := readGob(sidecarPath, &beforeSidecar); gobErr != nil {
		t.Fatalf("readGob %s: %v", frictionSidecarFile, gobErr)
	}
	var beforeFP, afterFP [32]byte
	copy(beforeFP[:], beforeSidecar.LogFP)
	afterFP = beforeFP
	afterFP[0] ^= 0xff
	if rErr := restamp(sidecarPath, beforeFP, afterFP); rErr != nil {
		t.Fatalf("restamp %s: %v", frictionSidecarFile, rErr)
	}
	frictionCacheMemo.mu.Lock()
	memoCleared := frictionCacheMemo.dir == ""
	frictionCacheMemo.mu.Unlock()
	if !memoCleared {
		t.Fatal("expected restamp on friction.gob to invalidate frictionCacheMemo")
	}
	var afterSidecar frictionSidecar
	if gobErr := readGob(sidecarPath, &afterSidecar); gobErr != nil {
		t.Fatalf("readGob post-restamp %s: %v", frictionSidecarFile, gobErr)
	}
	if !bytes.Equal(afterSidecar.LogFP, afterFP[:]) {
		t.Fatalf("restamp did not update LogFP: got %x, want %x", afterSidecar.LogFP, afterFP)
	}
}

func TestScanFrictionSessionsVaultEncryptedAndLocked(t *testing.T) {
	dir, _ := setupIndexVaultTest(t)
	if err := os.MkdirAll(filepath.Join(dir+".tmp", "buckets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Init(dir, "index-vault-pass", 0); err != nil {
		t.Fatal(err)
	}
	dek, dekErr := vault.CheckUnlocked(dir)
	if dekErr != nil || len(dek) == 0 {
		t.Fatalf("CheckUnlocked: %v", dekErr)
	}
	defer clear(dek)

	base := time.Date(2026, 8, 6, 11, 0, 0, 0, time.UTC)
	secretLine := "fatal: authentication failed for https://vault-secret.example/repo.git"
	sessions := []model.Session{
		{
			Harness: "claude",
			ID:      "vault-s1",
			Project: "proj-v",
			Path:    "/work/proj-v/v1.jsonl",
			Started: base,
			Updated: base.Add(time.Minute),
			Messages: []model.Message{
				{Role: "user", Time: base, Text: "push"},
				{Role: "tool-output", Time: base.Add(10 * time.Second), Text: secretLine},
			},
		},
	}
	if writeErr := writeSessions(dir+".tmp", dir, sessions, nil, ""); writeErr != nil {
		t.Fatal(writeErr)
	}

	if scanErr := ScanFrictionSessions(dir, func(SessionMeta, FrictionSessionCache) {}); scanErr != nil {
		t.Fatalf("unlocked ScanFrictionSessions: %v", scanErr)
	}

	rawSidecar, err := os.ReadFile(filepath.Join(dir, frictionSidecarFile))
	if err != nil {
		t.Fatalf("read friction.gob: %v", err)
	}
	if bytes.Contains(rawSidecar, []byte("vault-secret.example")) {
		t.Fatal("friction.gob contains plaintext tool output under vault index")
	}

	// Lock the vault and ensure a cold rebuild fails closed rather than writing plaintext.
	if err := os.Remove(filepath.Join(dir, frictionSidecarFile)); err != nil {
		t.Fatal(err)
	}
	invalidateFrictionMemo(dir)
	t.Setenv("DEJA_VAULT_PASSPHRASE", "")
	if err := vault.Lock(dir, "index-vault-pass"); err != nil {
		t.Fatal(err)
	}
	if err := ScanFrictionSessions(dir, func(SessionMeta, FrictionSessionCache) {}); !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("locked ScanFrictionSessions err = %v, want vault.ErrLocked", err)
	}
}
