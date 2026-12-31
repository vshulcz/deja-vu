package index

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/query"
)

func TestEachRecordOfRoleWhereUsesOffsetsWhenScoped(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	dir := filepath.Join(tmp, "idx")
	if err := os.MkdirAll(filepath.Join(dir+".tmp", "buckets"), 0o700); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 8, 5, 10, 0, 0, 0, time.UTC)
	sessions := make([]model.Session, 0, 6)
	sessions = append(sessions, model.Session{
		Harness: "claude",
		ID:      "scoped-target",
		Project: "proj-target",
		Path:    "/work/proj-target/t1.jsonl",
		Started: base,
		Updated: base.Add(time.Minute),
		Messages: []model.Message{
			{Role: "user", Time: base, Text: "run targeted unit tests"},
			{Role: "command", Time: base.Add(10 * time.Second), Text: "$ go test ./internal/index"},
			{Role: "assistant", Time: base.Add(time.Minute), Text: "ok"},
		},
	})
	for i := range 5 {
		sessions = append(sessions, model.Session{
			Harness: "claude",
			ID:      fmt.Sprintf("scoped-other-%d", i),
			Project: fmt.Sprintf("proj-other-%d", i),
			Path:    fmt.Sprintf("/work/proj-other-%d/s.jsonl", i),
			Started: base.Add(time.Duration(i+1) * time.Minute),
			Updated: base.Add(time.Duration(i+1)*time.Minute + time.Second),
			Messages: []model.Message{
				{Role: "user", Time: base, Text: "unrelated project work"},
				{Role: "command", Time: base.Add(5 * time.Second), Text: "$ make build"},
			},
		})
	}
	if err := writeSessions(dir+".tmp", dir, sessions, nil, ""); err != nil {
		t.Fatal(err)
	}

	before := atomic.LoadInt64(&recordOffsetReads)
	var got []string
	err := EachRecordOfRoleWhere(dir, "command", func(m SessionMeta) bool {
		return m.Project == "proj-target"
	}, func(m SessionMeta, r Record) {
		got = append(got, m.ID+"|"+r.Text)
	})
	if err != nil {
		t.Fatalf("EachRecordOfRoleWhere: %v", err)
	}
	if atomic.LoadInt64(&recordOffsetReads) == before {
		t.Fatal("scoped EachRecordOfRoleWhere walked the log instead of reading recordoffsets.bin")
	}
	if len(got) != 1 || got[0] != "scoped-target|$ go test ./internal/index" {
		t.Fatalf("got = %v, want [scoped-target|$ go test ./internal/index]", got)
	}
}

func TestRoleFilteredWalkShareFallsBackOverCutoff(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	dir := filepath.Join(tmp, "idx")
	if err := os.MkdirAll(filepath.Join(dir+".tmp", "buckets"), 0o700); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 8, 5, 11, 0, 0, 0, time.UTC)
	mkMsgs := func(n int) []model.Message {
		msgs := make([]model.Message, 0, n)
		for i := range n {
			msgs = append(msgs, model.Message{
				Role: "command",
				Time: base.Add(time.Duration(i) * time.Millisecond),
				Text: "$ go test",
			})
		}
		return msgs
	}
	sessions := make([]model.Session, 0, 9)
	sessions = append(sessions,
		model.Session{Harness: "claude", ID: "heavy-a", Project: "heavy", Path: "/work/heavy/a.jsonl", Started: base, Updated: base, Messages: mkMsgs(4200)},
		model.Session{Harness: "claude", ID: "heavy-b", Project: "heavy", Path: "/work/heavy/b.jsonl", Started: base, Updated: base, Messages: mkMsgs(4200)},
	)
	for i := range 7 {
		sessions = append(sessions, model.Session{
			Harness:  "claude",
			ID:       fmt.Sprintf("light-%d", i),
			Project:  fmt.Sprintf("light-%d", i),
			Path:     fmt.Sprintf("/work/light-%d/c.jsonl", i),
			Started:  base,
			Updated:  base,
			Messages: mkMsgs(200),
		})
	}
	if err := writeSessions(dir+".tmp", dir, sessions, nil, ""); err != nil {
		t.Fatal(err)
	}

	before := atomic.LoadInt64(&recordOffsetReads)
	var count int
	err := EachRecordOfRoleWhere(dir, "command", func(m SessionMeta) bool {
		return m.Project == "heavy"
	}, func(SessionMeta, Record) {
		count++
	})
	if err != nil {
		t.Fatalf("EachRecordOfRoleWhere: %v", err)
	}
	if count != 8400 {
		t.Fatalf("count = %d, want 8400", count)
	}
	// len(want)=2, offs=8400 > maxAddressedOffsets (8192) and 8400 > 8500/4:
	// role-filtered queries must also obey the sequential walk cutoff.
	if atomic.LoadInt64(&recordOffsetReads) != before {
		t.Fatalf("expected role-filtered >25%% cutoff read to walk sequentially, but recordOffsetReads incremented")
	}
}

func TestScanRecordsTextMissesUsesOffsetsWhenScoped(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	dir := filepath.Join(tmp, "idx")
	if err := os.MkdirAll(filepath.Join(dir+".tmp", "buckets"), 0o700); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 8, 6, 10, 0, 0, 0, time.UTC)
	sessions := make([]model.Session, 0, 7)
	sessions = append(sessions, model.Session{
		Harness: "claude",
		ID:      "miss-target",
		Project: "proj-alpha",
		Path:    "/work/proj-alpha/a.jsonl",
		Started: base,
		Updated: base.Add(time.Minute),
		Messages: []model.Message{
			{Role: "user", Time: base, Text: "needle phrase in alpha"},
			{Role: "assistant", Time: base.Add(time.Minute), Text: "acknowledged"},
		},
	})
	for i := range 6 {
		sessions = append(sessions, model.Session{
			Harness: "claude",
			ID:      fmt.Sprintf("miss-other-%d", i),
			Project: fmt.Sprintf("proj-beta-%d", i),
			Path:    fmt.Sprintf("/work/proj-beta-%d/b.jsonl", i),
			Started: base.Add(time.Duration(i+1) * time.Minute),
			Updated: base.Add(time.Duration(i+1)*time.Minute + time.Second),
			Messages: []model.Message{
				{Role: "user", Time: base, Text: "needle phrase in other project"},
			},
		})
	}
	if err := writeSessions(dir+".tmp", dir, sessions, nil, ""); err != nil {
		t.Fatal(err)
	}

	m, err := readVisibleManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	before := atomic.LoadInt64(&recordOffsetReads)
	got, _, err := scanRecordsTextMisses(dir, m, query.Options{
		Query:   "needle phrase",
		Project: "proj-alpha",
	}, nil, nil)
	if err != nil {
		t.Fatalf("scanRecordsTextMisses: %v", err)
	}
	if atomic.LoadInt64(&recordOffsetReads) == before {
		t.Fatal("scoped scanRecordsTextMisses without postings walked the log instead of reading recordoffsets.bin")
	}
	if len(got) != 1 || got[0].ID != "miss-target" {
		t.Fatalf("got = %+v, want [miss-target]", got)
	}
}

func TestScanUnaddressedRecordsSkipsEmptyKeep(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	t.Setenv("DEJA_POLICY_FILE", filepath.Join(tmp, "policy.json"))
	dir := filepath.Join(tmp, "idx")
	now := time.Date(2026, 8, 6, 12, 0, 0, 0, time.UTC)
	writeTestStore(t, dir,
		model.Session{
			Harness: "claude",
			ID:      "sess-alpha",
			Project: "proj-alpha",
			Path:    "/work/proj-alpha/a.jsonl",
			Started: now.Add(-time.Hour),
			Updated: now.Add(-time.Hour),
			Messages: []model.Message{
				{Role: "user", Time: now.Add(-time.Hour), Text: "needle alpha payload"},
			},
		},
		model.Session{
			Harness: "codex",
			ID:      "sess-beta",
			Project: "proj-beta",
			From:    "remote-box",
			Path:    "/work/proj-beta/b.jsonl",
			Started: now.Add(-2 * time.Hour),
			Updated: now.Add(-2 * time.Hour),
			Messages: []model.Message{
				{Role: "user", Time: now.Add(-2 * time.Hour), Text: "needle beta payload"},
			},
		},
	)

	// Phase 1: wholeLogScanned test hook still observes the full log, and
	// scanRecordsTextMisses's add callback enforces o.Session via sessionMetaMatches.
	scanned := 0
	wholeLogScanned = func() { scanned++ }
	t.Cleanup(func() { wholeLogScanned = nil })

	hookRes, hookErr := SearchDetailed(dir, query.Options{
		Query:   "needle.*",
		Regex:   true,
		Project: "no-such-project",
	})
	if hookErr != nil {
		t.Fatalf("SearchDetailed with wholeLogScanned (project miss): %v", hookErr)
	}
	if len(hookRes.Sessions) != 0 {
		t.Fatalf("got %d sessions, want 0", len(hookRes.Sessions))
	}
	if scanned != 2 {
		t.Fatalf("wholeLogScanned count = %d, want 2", scanned)
	}

	scanned = 0
	sessRes, sessErr := SearchDetailed(dir, query.Options{
		Query:   "needle.*",
		Regex:   true,
		Session: "sess-alpha",
	})
	if sessErr != nil {
		t.Fatalf("SearchDetailed with wholeLogScanned (session filter): %v", sessErr)
	}
	if scanned != 2 {
		t.Fatalf("wholeLogScanned count = %d, want 2", scanned)
	}
	if len(sessRes.Sessions) != 1 || sessRes.Sessions[0].ID != "sess-alpha" {
		t.Fatalf("got sessions %+v, want [sess-alpha]", sessRes.Sessions)
	}
	wholeLogScanned = nil

	// Phase 2: corrupt the first record header length in records.bin while
	// keeping the file size equal to m.RecordsSize so recordsReadable passes.
	// Any real record read fails with IsCorrupt; empty-keep queries must skip
	// reading records.bin altogether.
	rp := filepath.Join(dir, "records.bin")
	raw, readErr := os.ReadFile(rp)
	if readErr != nil {
		t.Fatalf("read records.bin: %v", readErr)
	}
	if len(raw) < 4 {
		t.Fatalf("records.bin too short: %d bytes", len(raw))
	}
	binary.LittleEndian.PutUint32(raw[:4], maxRecordSize+1)
	if writeErr := os.WriteFile(rp, raw, 0o600); writeErr != nil {
		t.Fatalf("write corrupt records.bin: %v", writeErr)
	}

	if _, ctrlErr := SearchDetailed(dir, query.Options{
		Query:   "needle.*",
		Regex:   true,
		Project: "proj-alpha",
	}); ctrlErr == nil || !IsCorrupt(ctrlErr) {
		t.Fatalf("positive control SearchDetailed err = %v, want IsCorrupt", ctrlErr)
	}

	cases := []struct {
		name string
		opts query.Options
	}{
		{
			name: "project miss",
			opts: query.Options{Query: "needle.*", Regex: true, Project: "no-such-project"},
		},
		{
			name: "harness miss",
			opts: query.Options{Query: "needle.*", Regex: true, Harness: "gemini"},
		},
		{
			name: "session miss",
			opts: query.Options{Query: "needle.*", Regex: true, Session: "no-such-session"},
		},
		{
			name: "from miss",
			opts: query.Options{Query: "needle.*", Regex: true, From: "no-such-host"},
		},
		{
			name: "since miss",
			opts: query.Options{Query: "needle.*", Regex: true, Since: 10 * time.Minute, Now: now},
		},
		{
			name: "exclude all sessions",
			opts: query.Options{
				Query:           "needle.*",
				Regex:           true,
				ExcludeSessions: map[string]bool{"sess-alpha": true, "sess-beta": true},
			},
		},
		{
			name: "keyless filter-only miss",
			opts: query.Options{Project: "no-such-project"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scansBefore := RecordLogScans()
			offsetsBefore := atomic.LoadInt64(&recordOffsetReads)
			res, searchErr := SearchDetailed(dir, tc.opts)
			if searchErr != nil {
				t.Fatalf("SearchDetailed(%s): %v", tc.name, searchErr)
			}
			if len(res.Sessions) != 0 {
				t.Fatalf("SearchDetailed(%s) returned %d sessions, want 0", tc.name, len(res.Sessions))
			}
			if delta := RecordLogScans() - scansBefore; delta != 0 {
				t.Fatalf("RecordLogScans delta = %d, want 0", delta)
			}
			if delta := atomic.LoadInt64(&recordOffsetReads) - offsetsBefore; delta != 0 {
				t.Fatalf("recordOffsetReads delta = %d, want 0", delta)
			}
		})
	}

	m, manErr := readVisibleManifest(dir)
	if manErr != nil {
		t.Fatalf("readVisibleManifest: %v", manErr)
	}
	directScansBefore := RecordLogScans()
	directOffsetsBefore := atomic.LoadInt64(&recordOffsetReads)
	directGot, scanErr := scanRecords(dir, m, query.Options{Project: "no-such-project"}, nil)
	if scanErr != nil {
		t.Fatalf("scanRecords empty keep: %v", scanErr)
	}
	if len(directGot) != 0 {
		t.Fatalf("scanRecords empty keep returned %d sessions, want 0", len(directGot))
	}
	if delta := RecordLogScans() - directScansBefore; delta != 0 {
		t.Fatalf("scanRecords RecordLogScans delta = %d, want 0", delta)
	}
	if delta := atomic.LoadInt64(&recordOffsetReads) - directOffsetsBefore; delta != 0 {
		t.Fatalf("scanRecords recordOffsetReads delta = %d, want 0", delta)
	}

	if _, missingErr := scanRecords(filepath.Join(tmp, "missing-dir"), m, query.Options{Project: "no-such-project"}, nil); !errors.Is(missingErr, fs.ErrNotExist) {
		t.Fatalf("scanRecords missing records.bin err = %v, want fs.ErrNotExist", missingErr)
	}
}
