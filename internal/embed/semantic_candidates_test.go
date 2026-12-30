package embed

import (
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/search"
)

// Keep every score below the floor so the measurement includes scoring and
// grouping, but excludes record reads, snippet generation and network calls.
func candidateStore(tb testing.TB) (string, Sidecar) {
	tb.Helper()
	dir, records := multiSessionStore(tb, 16)
	gen, err := index.Generation(dir)
	if err != nil {
		tb.Fatal(err)
	}
	const n = 16_384
	vectors := make([]Vector, n)
	values := []float32{0, 1}
	for i := range vectors {
		r := records[i%len(records)]
		vectors[i] = Vector{Key: r.Record.Key, Offset: int64(n - i), Values: values}
	}
	return dir, Sidecar{Generation: gen, Dim: 2, Vectors: vectors}
}

func TestSemanticCandidateMemory(t *testing.T) {
	dir, sidecar := candidateStore(t)
	for _, role := range []string{"", "user"} {
		opts := search.Options{All: true, Role: role}
		allocated := measureAllocs(func() {
			hits, err := semanticHitsForQuery(dir, opts, sidecar, []float32{1, 0})
			if err != nil || len(hits) != 0 {
				t.Fatalf("role %q: hits=%d, err=%v", role, len(hits), err)
			}
		})
		// Allow for session metadata and slice growth, while catching a full
		// match per vector (over 1 KiB per candidate including slice growth).
		if allocated > 256*uint64(len(sidecar.Vectors)) {
			t.Errorf("role %q: allocated %d bytes for %d candidates", role, allocated, len(sidecar.Vectors))
		}
	}
}

func BenchmarkSemanticCandidates(b *testing.B) {
	dir, sidecar := candidateStore(b)
	for _, tc := range []struct{ name, role string }{{"offset", ""}, {"keys", "user"}} {
		b.Run(tc.name, func(b *testing.B) {
			opts := search.Options{All: true, Role: tc.role}
			b.ReportAllocs()
			for b.Loop() {
				hits, err := semanticHitsForQuery(dir, opts, sidecar, []float32{1, 0})
				if err != nil || len(hits) != 0 {
					b.Fatalf("hits=%d, err=%v", len(hits), err)
				}
			}
		})
	}
}

// The offset reader can reject a candidate before discovering an identity
// mismatch. The key reader must still see the original per-session ordering.
func TestSemanticCandidateFallback(t *testing.T) {
	dir, records := multiSessionStore(t, 1)
	gen, err := index.Generation(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 || records[0].Record.Role != "user" || records[1].Record.Role != "assistant" {
		t.Fatal("expected a user message followed by a reply")
	}
	user, reply := records[0], records[1]
	// The higher score is excluded. The reply points at the same offset, so
	// it can only be found by identity when the key reader retries.
	sc := Sidecar{Generation: gen, Version: 3, Dim: 2, Vectors: []Vector{
		{Key: reply.Record.Key, Offset: user.Offset, Ident: RecordIdent(reply.Record), Values: []float32{0.8, 0.6}},
		{Key: user.Record.Key, Offset: user.Offset, Ident: RecordIdent(user.Record), Values: []float32{1, 0}},
	}}
	opts := search.Options{All: true, Query: "storage", ExcludeUpTo: map[string]time.Time{"sess-00": user.Record.Time}}
	query := []float32{1, 0}
	want := legacySemanticHits(t, dir, opts, sc, query)
	got, err := semanticHitsForQuery(dir, opts, sc, query)
	if err != nil || len(want) != 1 || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, err %v, want %+v", got, err, want)
	}
}

// Equal scores must pick the earlier log offset, regardless of sidecar order
// or whether the reader resolves the record by offset or identity.
func TestSemanticCandidateTie(t *testing.T) {
	dir, records := multiSessionStore(t, 1)
	gen, err := index.Generation(dir)
	if err != nil {
		t.Fatal(err)
	}
	vectors := make([]Vector, 0, len(records))
	for _, r := range slices.Backward(records) {
		vectors = append(vectors, Vector{Key: r.Record.Key, Offset: r.Offset, Ident: RecordIdent(r.Record), Values: []float32{1, 0}})
	}
	opts := search.Options{All: true, Query: "kernel"}
	for _, generation := range []string{gen, "drifted"} {
		sc := Sidecar{Generation: generation, Version: 3, Dim: 2, Vectors: vectors}
		got, err := semanticHitsForQuery(dir, opts, sc, []float32{1, 0})
		if err != nil || len(got) != 1 || !reflect.DeepEqual(got[0].Snippets, []string{search.Snippet(records[0].Record.Text, opts.Query)}) {
			t.Fatalf("generation %q: got %+v, err %v", generation, got, err)
		}
	}
}
