package index

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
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
	frictionCacheMemo.mu.Lock()
	frictionCacheMemo.dir = ""
	frictionCacheMemo.cache = frictionSidecar{}
	frictionCacheMemo.mu.Unlock()

	if err := ScanFrictionSessions(dir, func(SessionMeta, FrictionSessionCache) {}); err != nil {
		t.Fatalf("warm ScanFrictionSessions: %v", err)
	}
	if frictionCacheScans.Load() != beforeScans+1 {
		t.Fatalf("warm ScanFrictionSessions scanned records.bin (scans=%d, want %d)", frictionCacheScans.Load(), beforeScans+1)
	}
}
