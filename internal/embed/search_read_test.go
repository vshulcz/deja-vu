//go:build linux || darwin

package embed

import (
	"errors"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/search"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestSearchReadDoesNotCopyPlaintextValues(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "index.db")
	if err := write(dir, Sidecar{Model: "m", Generation: "g", Dim: 2, Covered: 2, Vectors: []Vector{
		{Offset: 1, Ident: 2, Key: "claude:abc", Values: []float32{1, 0}},
		{Offset: 3, Ident: 4, Key: "claude:defg", Values: []float32{0, 1}},
	}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ReleaseMemo)
	car, release, err := ReadSearch(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if len(car.Vectors) != 2 {
		t.Fatalf("got %d vectors", len(car.Vectors))
	}
	for _, v := range car.Vectors {
		if len(v.Values) != 0 {
			t.Fatal("plaintext search holds a private heap copy of vector values")
		}
	}
}

func TestSearchReadPreservesScoresAndSnapshot(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "index.db")
	old := Sidecar{Model: "m", Generation: "g", Dim: 2, Covered: 2, Vectors: []Vector{
		{Offset: 1, Ident: 2, Key: "claude:abc", Values: []float32{1, 0}},
		{Offset: 3, Ident: 4, Key: "claude:defg", Values: []float32{0, 1}},
	}}
	if err := write(dir, old); err != nil {
		t.Fatal(err)
	}
	car, release, err := ReadSearch(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for i, v := range car.Vectors {
		want := old.Vectors[i]
		if v.Offset != want.Offset || v.Ident != want.Ident || v.Key != want.Key {
			t.Fatalf("mapped metadata mismatch: %+v", v)
		}
		for _, q := range [][]float32{{1, 0}, {0, 1}, {1, 1}, {-1, 0}, {0, 0}, {1}, nil} {
			if got, expected := car.similarity(v, q), Cosine(q, want.Values); got != expected {
				t.Fatalf("score %v = %v, want %v", q, got, expected)
			}
		}
	}
	next := old
	next.Vectors = []Vector{{Offset: 1, Ident: 2, Key: "claude:abc", Values: []float32{0, 1}}}
	if err = write(dir, next); err != nil {
		t.Fatal(err)
	}
	if got := car.similarity(car.Vectors[0], []float32{1, 0}); got != 1 {
		t.Fatalf("old snapshot changed: %v", got)
	}
	fresh, done, err := ReadSearch(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if len(fresh.Vectors) != 1 || fresh.similarity(fresh.Vectors[0], []float32{1, 0}) != 0 {
		t.Fatal("new read did not see replacement")
	}
	release()
	release()
}

func TestSearchReadRejectsCorruption(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "index.db")
	s := Sidecar{Model: "m", Generation: "g", Dim: 2, Covered: 1, Vectors: []Vector{{Offset: 1, Ident: 2, Key: "claude:a", Values: []float32{1, 0}}}}
	if err := write(dir, s); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, 1, 5, 8, len(raw) - 1} {
		if err := os.WriteFile(Path(dir), raw[:n], 0o600); err != nil {
			t.Fatal(err)
		}
		if _, release, err := ReadSearch(dir); err == nil {
			release()
			t.Fatalf("truncated sidecar length %d accepted", n)
		}
	}
	s.Vectors[0].Values[0] = float32(math.NaN())
	if err := write(dir, s); err != nil {
		t.Fatal(err)
	}
	if _, release, err := ReadSearch(dir); err == nil {
		release()
		t.Fatal("NaN accepted")
	}
}
func BenchmarkSearchRead(b *testing.B) {
	dir := filepath.Join(b.TempDir(), "index.db")
	s := Sidecar{Model: "m", Generation: "g", Dim: 512, Covered: 20000}
	values := make([]float32, s.Dim)
	values[0] = 1
	for i := range s.Covered {
		s.Vectors = append(s.Vectors, Vector{Offset: int64(i), Ident: uint64(i + 1), Key: "claude:" + strconv.Itoa(i), Values: values})
	}
	if err := write(dir, s); err != nil {
		b.Fatal(err)
	}
	for _, mapped := range []bool{false, true} {
		name := "heap"
		if mapped {
			name = "mapped"
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				ReleaseMemo()
				var car Sidecar
				var release func()
				var err error
				if mapped {
					car, release, err = ReadSearch(dir)
				} else {
					car, err = Read(dir)
					release = func() {}
				}
				if err != nil {
					b.Fatal(err)
				}
				if len(car.Vectors) != s.Covered {
					b.Fatal("vector count changed")
				}
				if got := car.similarity(car.Vectors[0], values); got != 1 {
					b.Fatalf("unexpected score: %v", got)
				}
				runtime.KeepAlive(car)
				release()
			}
			ReleaseMemo()
		})
	}
}

func TestSearchReadSharedGroupKeepsHeapReader(t *testing.T) {
	t.Setenv("DEJA_SHARED_GROUP", "1")
	dir := filepath.Join(t.TempDir(), "index.db")
	if err := write(dir, Sidecar{Model: "m", Generation: "g", Dim: 1, Covered: 1, Vectors: []Vector{{Offset: 1, Ident: 2, Key: "claude:a", Values: []float32{1}}}}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ReleaseMemo)
	car, release, err := ReadSearch(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if len(car.Vectors) != 1 || len(car.Vectors[0].Values) != 1 || car.similarity(car.Vectors[0], []float32{1}) != 1 {
		t.Fatal("shared writable store should use the heap reader")
	}
}

func TestSearchReadLegacyVersions(t *testing.T) {
	for _, ver := range []uint16{1, 2, 3} {
		key := "claude:odd"
		values := []float32{0.5, -0.25}
		raw := buildSidecarBytes(ver, 2, "m", "g+1", 1, 1, buildSidecarVector(ver, 128, 42, key, values))
		car, err := decodeMappedSearch(raw)
		if err != nil {
			t.Fatal(err)
		}
		if car.Version != ver || car.Dim != 2 || len(car.Vectors) != 1 {
			t.Fatalf("bad version %d: %+v", ver, car)
		}
		wantIdent := uint64(42)
		if ver == 1 {
			wantIdent = 0
		}
		v := car.Vectors[0]
		if v.Offset != 128 || v.Ident != wantIdent || v.Key != key || car.similarity(v, values) != Cosine(values, values) {
			t.Fatalf("bad vector for version %d: %+v", ver, v)
		}
	}
}

func TestSearchReadConcurrentPublish(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "index.db")
	makeCar := func(i int) Sidecar {
		value := float32(1)
		if i%2 != 0 {
			value = -1
		}
		return Sidecar{Model: "m", Generation: "g", Dim: 1, Covered: 1, Vectors: []Vector{
			{Offset: int64(i), Ident: 1, Key: "claude:a", Values: []float32{value}},
		}}
	}
	if err := write(dir, makeCar(0)); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 4 {
		wg.Go(func() {
			<-start
			for range 20 {
				car, release, err := ReadSearch(dir)
				if err != nil {
					t.Error(err)
					return
				}
				if len(car.Vectors) != 1 {
					release()
					t.Error("unexpected vector count")
					return
				}
				v := car.Vectors[0]
				score := car.similarity(v, []float32{1})
				release()
				want := 1.0
				if v.Offset%2 != 0 {
					want = -1
				}
				if score != want {
					t.Errorf("offset %d: score %g, want %g", v.Offset, score, want)
					return
				}
			}
		})
	}
	close(start)
	for i := 1; i <= 10; i++ {
		if err := write(dir, makeCar(i)); err != nil {
			t.Error(err)
			break
		}
	}
	wg.Wait()
}

func TestSearchReadWritableByOtherUsersKeepsHeapReader(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "index.db")
	if err := write(dir, Sidecar{Model: "m", Generation: "g", Dim: 1, Covered: 1, Vectors: []Vector{{Offset: 1, Ident: 2, Key: "claude:a", Values: []float32{1}}}}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(Path(dir), 0o660); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ReleaseMemo)
	car, release, err := ReadSearch(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if len(car.Vectors) != 1 || len(car.Vectors[0].Values) != 1 {
		t.Fatal("group-writable file should use the heap reader")
	}
}

func TestSearchReadMetadataReuse(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "index.db")
	t.Cleanup(ReleaseMemo)
	car := Sidecar{Model: "m", Generation: "g", Dim: 1, Covered: 1, Vectors: []Vector{{Offset: 1, Ident: 1, Key: "claude:s1", Values: []float32{1}}}}
	if err := write(dir, car); err != nil {
		t.Fatal(err)
	}
	first, release, err := ReadSearch(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	second, done, err := ReadSearch(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if &first.Vectors[0] != &second.Vectors[0] {
		t.Fatal("same file reparsed metadata")
	}
	if first.similarity(first.Vectors[0], []float32{1}) != 1 || second.similarity(second.Vectors[0], []float32{1}) != 1 {
		t.Fatal("score mismatch")
	}
	searchMetadataMemo.Lock()
	if searchMetadataMemo.sidecar.searchData != nil || searchMetadataMemo.sidecar.searchValidate != nil {
		t.Error("idle metadata holds mapping")
	}
	searchMetadataMemo.Unlock()
	car.Vectors[0].Values[0] = -1
	if err = write(dir, car); err != nil {
		t.Fatal(err)
	}
	next, finish, err := ReadSearch(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	if &first.Vectors[0] == &next.Vectors[0] || next.similarity(next.Vectors[0], []float32{1}) != -1 {
		t.Fatal("replacement reused stale metadata")
	}
	if first.similarity(first.Vectors[0], []float32{1}) != 1 || first.validateSearch() != nil {
		t.Fatal("atomic replacement invalidated old snapshot")
	}
}

func TestSearchReadMappedEntrypoints(t *testing.T) {
	dir, records := threeSessionStore(t)
	t.Setenv("DEJA_VAULT_FILE", filepath.Join(t.TempDir(), "vault.json"))
	t.Cleanup(ReleaseMemo)
	gen, err := index.Generation(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := Sidecar{Model: "m", Generation: gen, Dim: 2}
	for _, r := range records {
		s.Vectors = append(s.Vectors, Vector{Offset: r.Offset, Ident: RecordIdent(r.Record), Key: r.Record.Key, Values: []float32{1, 0}})
	}
	s.Covered = len(s.Vectors)
	if err = write(dir, s); err != nil {
		t.Fatal(err)
	}
	car, release, err := ReadSearch(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	client := fakeEmbedClient(t)
	o := search.Options{Query: "anything", All: true}
	semantic, err := SemanticSearch(t.Context(), dir, o, car, client)
	if err != nil || len(semantic) == 0 {
		t.Fatalf("mapped semantic: %v, %d hits", err, len(semantic))
	}
	lex := []search.Hit{{Session: semantic[0].Session, Score: 1}}
	out, err := Rerank(t.Context(), lex, o.Query, car, client)
	if err != nil || len(out) != 1 {
		t.Fatalf("mapped rerank: %v", err)
	}
	if _, _, err = RerankAndFuse(t.Context(), dir, lex, o, car, client); err != nil {
		t.Fatal(err)
	}
	// Simulated invalidation at the final validation, after scoring: discard all
	// computed output and preserve the original lexical order and scores.
	for _, entry := range []string{"rerank", "fusion", "semantic"} {
		t.Run(entry, func(t *testing.T) {
			for _, failAt := range []int{1, 2} {
				check := car
				calls := 0
				check.searchValidate = func() error {
					calls++
					if calls >= failAt {
						return errSearchSnapshotChanged
					}
					return nil
				}
				before := lex[0].Score
				var got []search.Hit
				var err error
				switch entry {
				case "rerank":
					got, err = Rerank(t.Context(), lex, o.Query, check, client)
				case "fusion":
					got, _, err = RerankAndFuse(t.Context(), dir, lex, o, check, client)
				case "semantic":
					got, err = SemanticSearch(t.Context(), dir, o, check, client)
				}
				if !errors.Is(err, errSearchSnapshotChanged) || got != nil || lex[0].Score != before {
					t.Fatalf("%s: explicit invalidation failed (%v)", entry, err)
				}
			}
		})
	}
}

func TestSearchReadMetadataIdleAndFileChange(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "index.db")
	t.Setenv("DEJA_VAULT_FILE", filepath.Join(t.TempDir(), "vault.json"))
	t.Cleanup(ReleaseMemo)
	s := Sidecar{Model: "m", Generation: "g", Dim: 1, Covered: 1, Vectors: []Vector{{Offset: 1, Ident: 1, Key: "claude:s1", Values: []float32{1}}}}
	if err := write(dir, s); err != nil {
		t.Fatal(err)
	}
	searchMetadataMemo.Lock()
	oldIdle := searchMetadataIdle
	searchMetadataIdle = 10 * time.Millisecond
	searchMetadataMemo.Unlock()
	t.Cleanup(func() { searchMetadataMemo.Lock(); searchMetadataIdle = oldIdle; searchMetadataMemo.Unlock() })
	car, release, err := ReadSearch(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	deadline := time.Now().Add(time.Second)
	for {
		searchMetadataMemo.Lock()
		cleared := searchMetadataMemo.info == nil
		searchMetadataMemo.Unlock()
		if cleared {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("idle metadata did not expire")
		}
		time.Sleep(time.Millisecond)
	}
	if car.similarity(car.Vectors[0], []float32{1}) != 1 {
		t.Fatal("metadata eviction changed active lease")
	}
	// Overwrite without truncation, as vault shredding does. An otherwise valid
	// active mapping must fail validation if the file changed in place.
	f, err := os.OpenFile(Path(dir), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteAt([]byte{0, 0, 0, 0}, car.Vectors[0].encodedStart)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if err = car.validateSearch(); !errors.Is(err, errSearchSnapshotChanged) {
		t.Fatalf("in-place overwrite not detected: %v", err)
	}
}
