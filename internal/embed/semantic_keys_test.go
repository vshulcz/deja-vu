package embed

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/search"
)

// legacySemanticHits mirrors the previous full-log ReadRecords + rankVectors
// implementation so tests can assert field-by-field equivalence.
func legacySemanticHits(t *testing.T, dir string, o search.Options, sidecar Sidecar, query []float32) []search.Hit {
	t.Helper()
	if Stale(dir, sidecar) {
		return nil
	}
	metaSessions, err := index.RecentMatching(dir, 0, o)
	if err != nil {
		t.Fatal(err)
	}
	byKey := make(map[string]model.Session, len(metaSessions))
	for _, s := range metaSessions {
		byKey[s.Key()] = s
	}
	gen, err := index.Generation(dir)
	if err != nil {
		t.Fatal(err)
	}
	records, err := index.ReadRecords(dir)
	if err != nil {
		t.Fatal(err)
	}
	lookup := newRecordLookup(records, sameLayout(sidecar.Generation, gen), identOf(sidecar.Version))
	candidates := make(map[string]match)
	for _, vector := range sidecar.Vectors {
		session, ok := byKey[vector.Key]
		if !ok {
			continue
		}
		found, ok := lookup.find(vector)
		if !ok || !index.RecordServable(found.Record.Role, found.Record.Time, session.ID, o) {
			continue
		}
		score := Cosine(query, vector.Values)
		if old, ok := candidates[vector.Key]; !ok || score > old.score {
			candidates[vector.Key] = match{session: session, vector: vector, record: found.Record, score: score}
		}
	}
	floor := effectiveSemanticFloor(sidecar.Model, candidates)
	out := make([]search.Hit, 0, len(candidates))
	for _, found := range candidates {
		if found.score < floor {
			continue
		}
		out = append(out, search.Hit{
			Session:    found.session,
			Count:      0,
			Snippets:   []string{search.Snippet(found.record.Text, o.Query)},
			Score:      found.score,
			Tier:       search.TierSemantic,
			TierDetail: fmt.Sprintf("%.2f", found.score),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if !out[i].Session.Updated.Equal(out[j].Session.Updated) {
			return out[i].Session.Updated.After(out[j].Session.Updated)
		}
		return out[i].Session.ID < out[j].Session.ID
	})
	if len(out) > semanticLimit {
		out = out[:semanticLimit]
	}
	return out
}

func multiSessionStore(t *testing.T, n int) (string, []index.OffsetRecord) {
	t.Helper()
	tmp := t.TempDir()
	root := filepath.Join(tmp, "claude")
	proj := filepath.Join(root, "project")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range n {
		id := fmt.Sprintf("sess-%02d", i)
		day := (i % 20) + 1
		// Pairs share timestamps so tie-breaking by ID is exercised too.
		if i%3 == 0 && i > 0 {
			day = ((i - 1) % 20) + 1
		}
		u := fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":"2026-01-%02dT10:00:00Z","message":{"role":"user","content":"user question %02d about kernel memory"}}`+"\n", id, day, i)
		a := fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":"2026-01-%02dT10:01:00Z","message":{"role":"assistant","content":"assistant answer %02d about storage index"}}`+"\n", id, day, i)
		if err := os.WriteFile(filepath.Join(proj, id+".jsonl"), []byte(u+a), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for key, value := range map[string]string{
		"HOME": tmp, "USERPROFILE": tmp, "XDG_CONFIG_HOME": filepath.Join(tmp, ".config"), "DEJA_CLAUDE_ROOT": root,
		"DEJA_CODEX_ROOT": filepath.Join(tmp, "codex"), "DEJA_OPENCODE_DB": filepath.Join(tmp, "open.db"),
		"DEJA_AIDER_ROOTS": filepath.Join(tmp, "aider"), "DEJA_GEMINI_ROOT": filepath.Join(tmp, "gemini"),
		"DEJA_CURSOR_ROOT": filepath.Join(tmp, "cursor"), "DEJA_CURSOR_CLI_ROOT": filepath.Join(tmp, "cursor-cli"),
		"DEJA_ANTIGRAVITY_ROOT": filepath.Join(tmp, "antigravity"), "DEJA_GROK_ROOT": filepath.Join(tmp, "grok"),
		"DEJA_QWEN_ROOT": filepath.Join(tmp, "qwen"),
	} {
		t.Setenv(key, value)
	}
	dir := filepath.Join(tmp, "index.db")
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	records, err := index.ReadRecords(dir)
	if err != nil {
		t.Fatal(err)
	}
	return dir, records
}

func unitVec(angle float64) []float32 {
	return []float32{float32(math.Cos(angle)), float32(math.Sin(angle))}
}

func TestSemanticHitsByKeysDriftedRoleAndEarlyStop(t *testing.T) {
	dir, records := multiSessionStore(t, 24)
	// Build a drifted sidecar: wrong generation AND bogus offsets, but valid
	// v3 RecordIdent hashes so every vector resolves by identity after drift.
	vecs := make([]Vector, 0, len(records))
	for i, r := range records {
		// Give assistant messages slightly higher scores than user messages on
		// even sessions so --role user forces candidate demotion across batches.
		sessIdx := i / 2
		angle := 0.05 + float64(sessIdx)*0.04
		if r.Record.Role == "user" && sessIdx%2 == 0 {
			angle += 0.35
		}
		// Tie scores on sessions 2 and 3 to exercise tie-breaking.
		if sessIdx == 3 {
			angle = 0.05 + float64(2)*0.04
			if r.Record.Role == "user" {
				angle += 0.35
			}
		}
		vecs = append(vecs, Vector{
			Offset: r.Offset + 999999, // drifted offset
			Key:    r.Record.Key,
			Ident:  RecordIdent(r.Record),
			Values: unitVec(angle),
		})
	}
	// Use a fixed-floor model family so floor is independent of role filtering.
	sidecar := Sidecar{
		Model:      "text-embedding-3-small",
		Generation: "drifted-old-gen:123",
		Dim:        2,
		Vectors:    vecs,
		Version:    3,
	}
	query := []float32{1, 0}

	// Tombstone one high-scoring session to verify forgotten sessions are skipped
	// and real post-Forget offset drift resolves by identity.
	if _, err := index.Forget(dir, index.ForgetOptions{Sessions: []string{"sess-00"}}); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		opts search.Options
	}{
		{name: "drifted_all_roles", opts: search.Options{Query: "kernel", All: true}},
		{name: "drifted_role_user", opts: search.Options{Query: "kernel", All: true, Role: "user"}},
		{name: "drifted_role_assistant", opts: search.Options{Query: "storage", All: true, Role: "assistant"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := legacySemanticHits(t, dir, tc.opts, sidecar, query)
			if len(want) == 0 {
				t.Fatal("expected non-empty semantic hits")
			}
			scansBefore := index.RecordLogScans()
			got, err := semanticHitsForQuery(dir, tc.opts, sidecar, query)
			if err != nil {
				t.Fatal(err)
			}
			if scansAfter := index.RecordLogScans(); scansAfter != scansBefore {
				t.Errorf("drifted semantic search walked full log: scans %d -> %d", scansBefore, scansAfter)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("hits mismatch:\ngot:  %+v\nwant: %+v", got, want)
			}
		})
	}

	// Zero-hit query: query orthogonal/opposite to all vectors -> zero hits, zero scans.
	zeroQuery := []float32{-1, 0}
	scansBefore := index.RecordLogScans()
	gotZero, err := semanticHitsForQuery(dir, search.Options{Query: "unrelated", All: true}, sidecar, zeroQuery)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotZero) != 0 {
		t.Fatalf("expected 0 hits, got %d", len(gotZero))
	}
	if index.RecordLogScans() != scansBefore {
		t.Errorf("zero-hit query should not scan records.bin")
	}

	// Missing recoffsets.bin fallback on drifted sidecar still matches legacy exactly.
	if rmErr := os.Remove(filepath.Join(dir, "recoffsets.bin")); rmErr != nil {
		t.Fatal(rmErr)
	}
	wantFallback := legacySemanticHits(t, dir, search.Options{Query: "kernel", All: true, Role: "user"}, sidecar, query)
	gotFallback, err := semanticHitsForQuery(dir, search.Options{Query: "kernel", All: true, Role: "user"}, sidecar, query)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotFallback, wantFallback) {
		t.Fatalf("fallback hits mismatch:\ngot:  %+v\nwant: %+v", gotFallback, wantFallback)
	}
}

func TestSemanticHitsByKeysUnindexedWorstCaseSingleScan(t *testing.T) {
	dir, records := multiSessionStore(t, 50)
	// Put all 50 high-scoring vectors on assistant records so a --role user query
	// rejects every single candidate across all 50 sessions.
	vecs := make([]Vector, 0, len(records))
	for _, r := range records {
		if r.Record.Role != "assistant" {
			continue
		}
		vecs = append(vecs, Vector{
			Offset: r.Offset + 999999,
			Key:    r.Record.Key,
			Ident:  RecordIdent(r.Record),
			Values: []float32{1, 0},
		})
	}
	sidecar := Sidecar{
		Model:      "text-embedding-3-small",
		Generation: "drifted-old-gen:123",
		Dim:        2,
		Vectors:    vecs,
		Version:    3,
	}
	if rmErr := os.Remove(filepath.Join(dir, "recoffsets.bin")); rmErr != nil {
		t.Fatal(rmErr)
	}
	opts := search.Options{Query: "kernel", All: true, Role: "user"}
	scansBefore := index.RecordLogScans()
	got, err := semanticHitsForQuery(dir, opts, sidecar, []float32{1, 0})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("expected 0 hits when all candidates are filtered by role, got %d", len(got))
	}
	if delta := index.RecordLogScans() - scansBefore; delta > 1 {
		t.Fatalf("unindexed worst-case semantic search scanned record log %d times, want <= 1", delta)
	}
}
