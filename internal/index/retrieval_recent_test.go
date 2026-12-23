package index

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/query"
)

func TestLoadSessionsByMetasTailAndRoles(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	dir := filepath.Join(tmp, "idx")
	t0 := time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)

	msgs := make([]model.Message, 0, 120)
	for i := range 60 {
		ts := t0.Add(time.Duration(i*2) * time.Minute)
		msgs = append(msgs,
			model.Message{Role: "user", Text: "ask turn", Time: ts},
			model.Message{Role: "assistant", Text: "reply turn", Time: ts.Add(time.Second)},
		)
	}
	sess := model.Session{
		Harness:  "claude",
		ID:       "tail-role-1",
		Project:  "alex/proj",
		Path:     "/Users/alex/proj/tail-role-1.jsonl",
		Started:  t0,
		Updated:  t0.Add(2 * time.Hour),
		Messages: msgs,
	}
	writeCopyCheckTestIndex(t, dir, []model.Session{sess})

	metas, err := RecentProjectMetasUnder(dir, []string{"alex/proj"}, "/Users/alex/proj", time.Time{}, 10)
	if err != nil {
		t.Fatalf("RecentProjectMetasUnder: %v", err)
	}
	if len(metas) != 1 {
		t.Fatalf("expected 1 meta, got %d", len(metas))
	}

	tailLoaded, err := LoadSessionsByMetasTail(dir, metas, 50)
	if err != nil {
		t.Fatalf("LoadSessionsByMetasTail: %v", err)
	}
	if len(tailLoaded) != 1 || len(tailLoaded[0].Messages) != 50 {
		t.Fatalf("LoadSessionsByMetasTail len = %d msgs=%d, want 1 session with 50 msgs", len(tailLoaded), len(tailLoaded[0].Messages))
	}

	userLoaded, err := LoadSessionsByMetasRoles(dir, metas, []string{"user"})
	if err != nil {
		t.Fatalf("LoadSessionsByMetasRoles: %v", err)
	}
	if len(userLoaded) != 1 || len(userLoaded[0].Messages) != 60 {
		t.Fatalf("LoadSessionsByMetasRoles len = %d msgs=%d, want 1 session with 60 user msgs", len(userLoaded), len(userLoaded[0].Messages))
	}
	for i, m := range userLoaded[0].Messages {
		if m.Role != "user" {
			t.Fatalf("message[%d] role = %q, want user", i, m.Role)
		}
	}

	if _, recentErr := RecentProjectMetasUnder("", []string{"alex/proj"}, "", time.Time{}, 10); recentErr == nil {
		t.Fatal("expected error reading unbuilt default index")
	}

	freshMetas, err := RecentProjectMetasUnder(dir, []string{"alex/proj"}, "", t0.Add(time.Hour), 10)
	if err != nil {
		t.Fatalf("RecentProjectMetasUnder(since): %v", err)
	}
	if len(freshMetas) != 1 {
		t.Fatalf("RecentProjectMetasUnder(since) len = %d, want 1", len(freshMetas))
	}

	staleMetas, err := RecentProjectMetasUnder(dir, []string{"alex/proj"}, "", t0.Add(5*time.Hour), 10)
	if err != nil {
		t.Fatalf("RecentProjectMetasUnder(future): %v", err)
	}
	if len(staleMetas) != 0 {
		t.Fatalf("RecentProjectMetasUnder(future) len = %d, want 0", len(staleMetas))
	}

	if emptyTail, tailErr := LoadSessionsByMetasTail(dir, nil, 50); tailErr != nil || len(emptyTail) != 0 {
		t.Fatalf("LoadSessionsByMetasTail(nil) = (%v, %v), want nil", emptyTail, tailErr)
	}

	fullLoaded, err := LoadSessionsByMetas(dir, metas)
	if err != nil {
		t.Fatalf("LoadSessionsByMetas: %v", err)
	}
	if len(fullLoaded) != 1 || len(fullLoaded[0].Messages) != 120 {
		t.Fatalf("LoadSessionsByMetas len=%d msgs=%d, want 1 with 120 msgs", len(fullLoaded), len(fullLoaded[0].Messages))
	}

	allRoleLoaded, err := LoadSessionsByMetasRoles(dir, metas, []string{""})
	if err != nil {
		t.Fatalf("LoadSessionsByMetasRoles(empty role): %v", err)
	}
	if len(allRoleLoaded) != 1 || len(allRoleLoaded[0].Messages) != 120 {
		t.Fatalf("LoadSessionsByMetasRoles(empty role) len=%d msgs=%d, want 1 with 120 msgs", len(allRoleLoaded), len(allRoleLoaded[0].Messages))
	}
}

func TestReadRecordsAtAndLoadSessionsByMetasDropTombstoned(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	dir := filepath.Join(tmp, "idx")
	t0 := time.Date(2026, 10, 2, 9, 0, 0, 0, time.UTC)
	s1 := model.Session{
		Harness: "claude", ID: "vis-1", Project: "alex/proj",
		Path: "/Users/alex/proj/vis-1.jsonl", Started: t0, Updated: t0.Add(time.Minute),
		Messages: []model.Message{{Role: "user", Text: "visible note", Time: t0}},
	}
	s2 := model.Session{
		Harness: "claude", ID: "gone-2", Project: "alex/proj",
		Path: "/Users/alex/proj/gone-2.jsonl", Started: t0.Add(2 * time.Minute), Updated: t0.Add(3 * time.Minute),
		Messages: []model.Message{{Role: "user", Text: "forgotten secret", Time: t0.Add(2 * time.Minute)}},
	}
	writeCopyCheckTestIndex(t, dir, []model.Session{s1, s2})

	all, err := ReadRecords(dir)
	if err != nil || len(all) < 2 {
		t.Fatalf("ReadRecords = (%d, %v), want >= 2", len(all), err)
	}
	metas, err := RecentProjectMetasUnder(dir, []string{"alex/proj"}, "", time.Time{}, 10)
	if err != nil || len(metas) != 2 {
		t.Fatalf("RecentProjectMetasUnder = (%d, %v), want 2", len(metas), err)
	}
	offsets := make([]int64, 0, len(all))
	for _, rec := range all {
		offsets = append(offsets, rec.Offset)
	}

	// Partial tombstone: only vis-1 remains visible.
	if err = writeTombstones(map[string]bool{s2.Key(): true}); err != nil {
		t.Fatal(err)
	}
	invalidateTombstoneSnapshots()
	at, err := ReadRecordsAt(dir, offsets)
	if err != nil {
		t.Fatalf("ReadRecordsAt(partial): %v", err)
	}
	for _, rec := range at {
		if rec.Record.Key == s2.Key() {
			t.Fatalf("ReadRecordsAt leaked tombstoned key %q", rec.Record.Key)
		}
	}
	if len(at) == 0 {
		t.Fatal("ReadRecordsAt dropped visible session")
	}
	loaded, err := LoadSessionsByMetas(dir, metas)
	if err != nil || len(loaded) != 1 || loaded[0].ID != s1.ID {
		t.Fatalf("LoadSessionsByMetas(partial) = (%+v, %v), want [%s]", loaded, err, s1.ID)
	}
	tailed, err := LoadSessionsByMetasTail(dir, metas, 5)
	if err != nil || len(tailed) != 1 || tailed[0].ID != s1.ID {
		t.Fatalf("LoadSessionsByMetasTail(partial) = (%+v, %v), want [%s]", tailed, err, s1.ID)
	}
	roled, err := LoadSessionsByMetasRoles(dir, metas, []string{"user"})
	if err != nil || len(roled) != 1 || roled[0].ID != s1.ID {
		t.Fatalf("LoadSessionsByMetasRoles(partial) = (%+v, %v), want [%s]", roled, err, s1.ID)
	}

	// All sessions tombstoned: nothing returned.
	if err := writeTombstones(map[string]bool{s1.Key(): true, s2.Key(): true}); err != nil {
		t.Fatal(err)
	}
	invalidateTombstoneSnapshots()
	if got, err := ReadRecordsAt(dir, offsets); err != nil || len(got) != 0 {
		t.Fatalf("ReadRecordsAt(all dead) = (%d, %v), want (0, nil)", len(got), err)
	}
	if got, err := LoadSessionsByMetas(dir, metas); err != nil || len(got) != 0 {
		t.Fatalf("LoadSessionsByMetas(all dead) = (%d, %v), want (0, nil)", len(got), err)
	}
}

func TestErrorSigSearchRespectsExcludeFrom(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 2, 10, 0, 0, 0, time.UTC)
	const preErr = "worker.py:41: ModuleNotFoundError: No module named 'prepkg'"
	const postErr = "worker.py:99: ModuleNotFoundError: No module named 'postpkg'"
	s := model.Session{
		Harness: "claude",
		ID:      "err-cut-1",
		Project: "alex/proj",
		Path:    "/Users/alex/proj/err-cut-1.jsonl",
		Started: t0,
		Updated: t0.Add(15 * time.Minute),
		Messages: []model.Message{
			{Role: roleToolOutput, Text: preErr, Time: t0.Add(time.Minute)},
			{Role: "assistant", Text: "fixed pre error", Time: t0.Add(2 * time.Minute)},
			{Role: roleToolOutput, Text: postErr, Time: t0.Add(10 * time.Minute)},
			{Role: "assistant", Text: "post_live_error_secret", Time: t0.Add(11 * time.Minute)},
		},
	}
	writeTestStore(t, dir, s)
	m, err := readManifest(dir)
	if err != nil {
		t.Fatalf("readManifest: %v", err)
	}
	cutoff := t0.Add(5 * time.Minute)
	postRes, err := errorSigSearch(dir, m, query.Options{
		Query:       postErr,
		ExcludeFrom: map[string]time.Time{s.ID: cutoff},
	})
	if err != nil {
		t.Fatalf("errorSigSearch(post): %v", err)
	}
	if len(postRes.Sessions) != 0 {
		t.Fatalf("errorSigSearch leaked post-ExcludeFrom error record: %+v", postRes.Sessions)
	}
	preRes, err := errorSigSearch(dir, m, query.Options{
		Query:       preErr,
		ExcludeFrom: map[string]time.Time{s.ID: cutoff},
	})
	if err != nil {
		t.Fatalf("errorSigSearch(pre): %v", err)
	}
	if len(preRes.Sessions) != 1 || len(preRes.Sessions[0].Messages) == 0 {
		t.Fatalf("errorSigSearch dropped pre-cutoff error record: %+v", preRes.Sessions)
	}
	for _, msg := range preRes.Sessions[0].Messages {
		if msg.Text == "post_live_error_secret" || msg.Text == postErr {
			t.Fatalf("errorSigSearch leaked post-cutoff message: %+v", msg)
		}
	}
}
