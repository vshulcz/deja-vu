package index

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
)

func TestSessionCachesIgnoreUncommittedAppend(t *testing.T) {
	proj, dir := replaceStore(t, 10)
	path := filepath.Join(proj, "s003.jsonl")
	// Include the tool-output role in the committed string table.
	parityWrite(t, path, parityClaudeLine("s003", "10:00Z", "user", `[{"type":"tool_result","content":"all checks passed"}]`), true)
	parityPass(t, dir, false)
	parityWrite(t, path, parityClaudeLine("s003", "11:00Z", "user", `[{"type":"tool_result","is_error":true,"content":"bash: command not found: shellcheck"}]`)+
		parityClaudeLine("s003", "12:00Z", "assistant", "\"We settled on `pgxpool` because connection multiplexing eliminated pool starvation under burst load.\""), true)
	killTailCommit(t, func() error { return Ensure(dir, "", false, io.Discard) })
	m, readErr := readVisibleManifest(dir)
	if readErr != nil {
		t.Fatal(readErr)
	}
	logPath := filepath.Join(dir, "records.bin")
	fi, statErr := os.Stat(logPath)
	if statErr != nil || fi.Size() <= m.RecordsSize {
		t.Fatalf("missing uncommitted tail: %v, %v", fi, statErr)
	}
	if err := os.Remove(filepath.Join(dir, experienceSidecarFile)); err != nil {
		t.Fatal(err)
	}
	invalidateExperienceMemo(dir)

	check := func(stage string, committed bool) {
		t.Helper()
		var friction FrictionSessionCache
		if err := ScanFrictionSessions(dir, func(meta SessionMeta, c FrictionSessionCache) {
			if meta.ID == "s003" {
				friction = c
			}
		}); err != nil {
			t.Fatal(err)
		}
		if !friction.HasToolOutput || friction.HasFriction != committed || (len(friction.Hits) > 0) != committed {
			t.Errorf("%s: friction = %+v", stage, friction)
		}
		exp, _ := loadOrUpdateExperienceCacheMode(dir, m, nil, policy.Policy{}, nil, true, 0)
		entry := exp.Sessions[model.SessionKey("claude", "s003")]
		if entry.SessionID != "s003" || (len(entry.Settled) > 0) != committed {
			t.Errorf("%s: session = %q, settled = %+v", stage, entry.SessionID, entry.Settled)
		}
		var disk frictionSidecar
		if err := readGob(filepath.Join(dir, frictionSidecarFile), &disk); err != nil {
			t.Fatal(err)
		}
		if disk.RecordsSize != m.RecordsSize || !frictionLogPrefixIs(logPath, m.RecordsSize, disk.LogFP) ||
			exp.RecordsSize != m.RecordsSize || !experienceLogPrefixIs(logPath, m.RecordsSize, exp.LogFP) {
			t.Errorf("%s: invalid fingerprints or sizes: friction %d, experience %d, committed %d", stage, disk.RecordsSize, exp.RecordsSize, m.RecordsSize)
		}
	}
	check("pending", false)
	frScans, expScans := frictionCacheScans.Load(), experienceRecordScans.Load()
	recoverTail(dir)
	check("recovered", false)
	invalidateExperienceMemo(dir)
	invalidateFrictionMemo(dir)
	check("reloaded", false)
	if frictionCacheScans.Load() != frScans || experienceRecordScans.Load() != expScans {
		t.Fatal("recovery invalidated a cache of the same committed prefix")
	}
	parityPass(t, dir, false)
	m, readErr = readVisibleManifest(dir)
	if readErr != nil {
		t.Fatal(readErr)
	}
	check("committed", true)
}

func TestSessionCachesRespectRecordSizeStamp(t *testing.T) {
	dir := t.TempDir()
	setHome(t, dir)
	s := model.Session{Harness: "claude", ID: "snapshot", Project: "proj", Messages: []model.Message{
		{Role: "tool-output", Text: "bash: command not found: shellcheck"},
		{Role: "assistant", Text: "Dropped `live_stream_pkg` in favor of stdlib."},
	}}
	writeTestStore(t, dir, s)
	m, readErr := readManifest(dir)
	if readErr != nil {
		t.Fatal(readErr)
	}
	size := m.RecordsSize
	m.RecordsSize = 0
	for _, format := range []int{0, 1} {
		// Legacy zero means no stamp. A modern zero is an empty prefix,
		// even with a newer table and populated sidecars on disk.
		m.Format = format
		fr, err := loadOrUpdateFrictionCache(dir, m)
		if err != nil {
			t.Fatal(err)
		}
		exp, _ := loadOrUpdateExperienceCacheMode(dir, m, nil, policy.Policy{}, nil, false, 0)
		want := format == 0
		if fr.Sessions[s.Key()].HasFriction != want || (len(exp.Sessions[s.Key()].Abandoned) > 0) != want {
			t.Fatalf("format %d: friction = %+v, experience = %+v", format, fr.Sessions[s.Key()], exp.Sessions[s.Key()].Abandoned)
		}
	}

	// With a damaged table the fallback walk must stop at a complete
	// record, and must reject truncation within the committed prefix.
	if err := os.WriteFile(filepath.Join(dir, recordOffsetsFile), []byte("broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join(dir, "records.bin"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	keys := map[string]bool{s.Key(): true}
	tbl := tablesFromManifest(m)
	offs, err := cacheRecordOffsets(dir, f, tbl, keys, size)
	if err != nil || len(offs[s.Key()]) != 2 {
		t.Fatalf("full walk: %v, %v", offs, err)
	}
	end := offs[s.Key()][1]
	if got, err := cacheRecordOffsets(dir, f, tbl, keys, end); err != nil || len(got[s.Key()]) != 1 {
		t.Fatalf("bounded walk: %v, %v", got, err)
	}
	// A later replacement can leave a valid table that omits the first
	// record, even though that record is still live in this snapshot.
	newer := tablesFromManifest(m)
	newer.dead = []int64{0}
	if err := writeRecordOffsets(dir, newer, size); err != nil {
		t.Fatal(err)
	}
	if got, err := cacheRecordOffsets(dir, f, tbl, keys, end); err != nil || len(got[s.Key()]) != 1 {
		t.Fatalf("newer table hid a committed record: %v, %v", got, err)
	}
	for _, bad := range []int64{-1, end - 1, size + 1} {
		if _, err := cacheRecordOffsets(dir, f, tbl, keys, bad); err == nil {
			t.Errorf("accepted invalid committed size %d", bad)
		}
	}
}
