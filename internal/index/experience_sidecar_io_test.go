package index

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/vault"
)

func readExperienceSidecarForTest(t *testing.T, path string) experienceSidecar {
	t.Helper()
	sc, err := readExperienceSidecar(path, nil)
	if err != nil {
		t.Fatalf("readExperienceSidecar(%s): %v", path, err)
	}
	return sc
}

func TestExperienceSidecarStreamedRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), experienceSidecarFile)
	want := experienceSidecar{
		Version:     experienceSidecarVersion,
		Generation:  "gen-1",
		RecordsSize: 4096,
		LogFP:       bytes.Repeat([]byte{0xab}, 32),
		Complete:    true,
		Sessions: map[string]experienceSessionCache{
			"claude:a": {
				UpdatedNano: 11,
				StartedNano: 10,
				Ord:         2,
				Words:       5,
				Path:        "/p/a.jsonl",
				Project:     "proj-a",
				SessionID:   "a",
				Touched:     []string{"a.go", "b.go"},
				Adopted:     []string{"x"},
				Settled:     []rawSettledExp{{Subject: "use-x", Display: "x", Why: "faster", Files: []string{"a.go"}, Symbols: []string{"X"}}},
				Abandoned:   []rawAbandonedExp{{Subject: "old", Display: "old", Replacement: "new", Why: "broken", Files: []string{"c.go"}, Symbols: []string{"Y"}}},
				Concepts:    []rawConceptExp{{Subject: "saga", Display: "saga", Why: "term", Files: []string{"d.go"}, Definitional: true}},
			},
			"codex:b":     {UpdatedNano: 21, Project: "proj-b", SessionID: "b"},
			"claude:skip": {Skipped: true},
		},
	}
	if err := writeExperienceSidecarAtomic(path, want); err != nil {
		t.Fatalf("writeExperienceSidecarAtomic: %v", err)
	}
	got := readExperienceSidecarForTest(t, path)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip mismatch:\n got %+v\nwant %+v", got, want)
	}
}

func TestExperienceSidecarFilteredReadKeepsOnlyMatchingSessions(t *testing.T) {
	path := filepath.Join(t.TempDir(), experienceSidecarFile)
	all := experienceSidecar{
		Version:     experienceSidecarVersion,
		Generation:  "gen-2",
		RecordsSize: 99,
		LogFP:       bytes.Repeat([]byte{0xcd}, 32),
		Complete:    true,
		Sessions: map[string]experienceSessionCache{
			"k-a1": {Project: "proj-a", SessionID: "a1", Touched: []string{"a.go"}},
			"k-a2": {Project: "proj-a", SessionID: "a2"},
			"k-b1": {Project: "proj-b", SessionID: "b1"},
		},
	}
	if err := writeExperienceSidecarAtomic(path, all); err != nil {
		t.Fatalf("writeExperienceSidecarAtomic: %v", err)
	}

	filtered, err := readExperienceSidecar(path, func(key string) bool {
		return key == "k-a1" || key == "k-a2"
	})
	if err != nil {
		t.Fatalf("readExperienceSidecar filtered: %v", err)
	}
	if len(filtered.Sessions) != 2 {
		t.Fatalf("filtered read retained %d sessions, want 2: %v", len(filtered.Sessions), filtered.Sessions)
	}
	if _, ok := filtered.Sessions["k-b1"]; ok {
		t.Fatal("filtered read retained an unkept session")
	}
	if filtered.Version != all.Version || filtered.Generation != all.Generation ||
		filtered.RecordsSize != all.RecordsSize || filtered.Complete != all.Complete ||
		!bytes.Equal(filtered.LogFP, all.LogFP) {
		t.Fatalf("filtered read changed header fields: %+v", filtered)
	}
	if got := filtered.Sessions["k-a1"]; !reflect.DeepEqual(got, all.Sessions["k-a1"]) {
		t.Fatalf("kept session changed: %+v", got)
	}

	got := readExperienceSidecarForTest(t, path)
	if len(got.Sessions) != 3 {
		t.Fatalf("unfiltered read retained %d sessions, want 3", len(got.Sessions))
	}

	none, err := readExperienceSidecar(path, func(string) bool { return false })
	if err != nil {
		t.Fatalf("readExperienceSidecar keeping nothing: %v", err)
	}
	if none.Sessions == nil || len(none.Sessions) != 0 {
		t.Fatalf("keeping nothing should yield an empty non-nil map, got %v", none.Sessions)
	}
}

func TestExperienceSidecarSealedRoundTrip(t *testing.T) {
	dir, _ := setupIndexVaultTest(t)
	if _, err := vault.Init(dir, "index-vault-pass", 0); err != nil {
		t.Fatalf("vault.Init: %v", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, experienceSidecarFile)
	want := experienceSidecar{
		Version:     experienceSidecarVersion,
		Generation:  "gen-sealed",
		RecordsSize: 12,
		LogFP:       bytes.Repeat([]byte{0x5a}, 32),
		Complete:    true,
		Sessions: map[string]experienceSessionCache{
			"claude:s1": {Project: "proj-s", SessionID: "s1", Touched: []string{"a.go"}},
			"claude:s2": {Project: "proj-t", SessionID: "s2"},
		},
	}
	if err := writeExperienceSidecarAtomic(path, want); err != nil {
		t.Fatalf("writeExperienceSidecarAtomic: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !vault.IsSealedBytes(raw) {
		t.Fatal("expected a sealed sidecar under the vault-encrypted index")
	}
	if bytes.Contains(raw, []byte("proj-s")) {
		t.Fatal("sealed sidecar holds plaintext session data")
	}
	if got := readExperienceSidecarForTest(t, path); !reflect.DeepEqual(got, want) {
		t.Fatalf("sealed round trip mismatch:\n got %+v\nwant %+v", got, want)
	}
	filtered, err := readExperienceSidecar(path, func(key string) bool { return key == "claude:s1" })
	if err != nil {
		t.Fatalf("filtered read of sealed sidecar: %v", err)
	}
	if len(filtered.Sessions) != 1 {
		t.Fatalf("filtered read of sealed sidecar retained %d sessions, want 1", len(filtered.Sessions))
	}
}

func TestExperienceSidecarRejectsLegacyAndGarbage(t *testing.T) {
	path := filepath.Join(t.TempDir(), experienceSidecarFile)
	legacy := experienceSidecar{
		Version:  experienceSidecarVersion - 1,
		Sessions: map[string]experienceSessionCache{"k": {Project: "p"}},
	}
	if err := writeGobAtomic(path, legacy); err != nil {
		t.Fatalf("writeGobAtomic legacy fixture: %v", err)
	}
	if _, err := readExperienceSidecar(path, nil); err == nil {
		t.Fatal("readExperienceSidecar accepted a whole-gob legacy sidecar")
	}
	for _, body := range [][]byte{
		nil,
		[]byte("torn-sidecar-bytes"),
		append([]byte(experienceSidecarMagic), 0xff, 0x00, 0x01),
	} {
		if err := os.WriteFile(path, body, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := readExperienceSidecar(path, nil); err == nil {
			t.Fatalf("readExperienceSidecar accepted garbage %q", body)
		}
	}
}

func TestExperienceCacheScopedLoadRetainsOnlyQueriedProjects(t *testing.T) {
	t.Setenv("DEJA_POLICY_FILE", filepath.Join(t.TempDir(), "policy.json"))
	dir := t.TempDir()
	t0 := time.Date(2026, 10, 6, 11, 0, 0, 0, time.UTC)
	sa := model.Session{
		Harness: "claude",
		ID:      "retain-a",
		Project: "proj-a",
		Path:    "/p/proj-a/sess.jsonl",
		Started: t0,
		Updated: t0.Add(time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Abandoned `fasthttp` because HTTP/2 streaming was missing.", Time: t0},
		},
	}
	sb := model.Session{
		Harness: "codex",
		ID:      "retain-b",
		Project: "proj-b",
		Path:    "/p/proj-b/sess.jsonl",
		Started: t0,
		Updated: t0.Add(2 * time.Minute),
		Messages: []model.Message{
			{Role: "assistant", Text: "Avoid `enzyme` in React 19 upgrade.", Time: t0},
		},
	}
	writeTestStore(t, dir, sa, sb)
	invalidateExperienceMemo(dir)

	// An all-projects query persists a fresh, complete sidecar holding both projects.
	if _, err := ProjectExperience(dir, nil); err != nil {
		t.Fatalf("ProjectExperience all: %v", err)
	}
	sidecarPath := filepath.Join(dir, experienceSidecarFile)
	if full := readExperienceSidecarForTest(t, sidecarPath); len(full.Sessions) != 2 || !full.Complete {
		t.Fatalf("expected a complete 2-session sidecar, got complete=%v sessions=%d", full.Complete, len(full.Sessions))
	}

	// A fresh process asking for one project must retain only that project's sessions.
	invalidateExperienceMemo(dir)
	m, err := readManifest(dir)
	if err != nil {
		t.Fatalf("readManifest: %v", err)
	}
	pol, excluded := metaIgnoredOrExcludedLoad()
	cache, capped := loadOrUpdateExperienceCacheMode(dir, m, []string{"proj-a"}, pol, excluded, true, 0)
	if capped {
		t.Fatal("a fresh sidecar should answer a scoped query without capping")
	}
	if _, ok := cache.Sessions[sa.Key()]; !ok {
		t.Fatalf("scoped load dropped the queried proj-a session %q", sa.Key())
	}
	if _, ok := cache.Sessions[sb.Key()]; ok {
		t.Fatalf("scoped load retained the unqueried proj-b session %q", sb.Key())
	}
	if len(cache.Sessions) != 1 {
		t.Fatalf("scoped load retained %d sessions, want 1", len(cache.Sessions))
	}
	experienceMemo.mu.Lock()
	memoLen := len(experienceMemo.cache.Sessions)
	experienceMemo.mu.Unlock()
	if memoLen != 1 {
		t.Fatalf("memo retained %d sessions after a scoped load, want 1", memoLen)
	}
	if cacheSatisfiesExperienceQuery(cache, m, nil, pol, excluded) {
		t.Fatal("a filtered cache must not satisfy an all-projects query")
	}

	// The filtered memo must not stop another project or all projects from answering.
	itemsB, err := ProjectExperience(dir, []string{"proj-b"})
	if err != nil {
		t.Fatalf("ProjectExperience proj-b: %v", err)
	}
	var sawB bool
	for _, it := range itemsB {
		if it.Subject == "enzyme" {
			sawB = true
		}
	}
	if !sawB {
		t.Fatalf("scoped query for proj-b after a proj-a load lost its items: %+v", itemsB)
	}
	invalidateExperienceMemo(dir)
	items, err := ProjectExperience(dir, nil)
	if err != nil {
		t.Fatalf("ProjectExperience all after scoped load: %v", err)
	}
	var sawA bool
	sawB = false
	for _, it := range items {
		if it.Subject == "fasthttp" {
			sawA = true
		}
		if it.Subject == "enzyme" {
			sawB = true
		}
	}
	if !sawA || !sawB {
		t.Fatalf("all-projects query lost items after a scoped load: %+v", items)
	}
}
