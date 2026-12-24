package embed

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/search"
)

func TestClientReordersDataByIndexAndRejectsEmptyOrInvalid(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"index": 1, "embedding": []float32{0, 1}},
				{"index": 0, "embedding": []float32{1, 0}},
			},
		})
	}))
	defer srv.Close()

	c := &Client{URL: srv.URL, Model: "test", HTTP: srv.Client()}
	vecs, err := c.Embed(context.Background(), []string{"first", "second"})
	if err != nil {
		t.Fatalf("Embed: %v", err)
	}
	if len(vecs) != 2 || vecs[0][0] != 1 || vecs[1][1] != 1 {
		t.Fatalf("vectors out of order: %+v", vecs)
	}

	dupSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"index": 0, "embedding": []float32{1, 0}},
				{"index": 0, "embedding": []float32{0, 1}},
			},
		})
	}))
	defer dupSrv.Close()
	cDup := &Client{URL: dupSrv.URL, Model: "test", HTTP: dupSrv.Client()}
	if _, err := cDup.Embed(context.Background(), []string{"a", "b"}); err == nil {
		t.Fatal("expected error for duplicate index")
	}

	emptySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"index": 0, "embedding": []float32{}},
			},
		})
	}))
	defer emptySrv.Close()
	cEmpty := &Client{URL: emptySrv.URL, Model: "test", HTTP: emptySrv.Client()}
	if _, err := cEmpty.Embed(context.Background(), []string{"a"}); err == nil {
		t.Fatal("expected error for empty vector")
	}
}

func TestCosineRerankAndReadRejectNonFinite(t *testing.T) {
	nan := float32(math.NaN())
	inf := float32(math.Inf(1))
	if got := Cosine([]float32{nan, 1}, []float32{1, 1}); got != 0 {
		t.Fatalf("Cosine with NaN = %v, want 0", got)
	}
	if got := Cosine([]float32{inf, 1}, []float32{1, 1}); got != 0 {
		t.Fatalf("Cosine with Inf = %v, want 0", got)
	}
	if got := Cosine([]float32{1e30, 1e30}, []float32{1e30, 1e30}); math.IsNaN(got) || math.IsInf(got, 0) {
		t.Fatalf("Cosine with huge finite floats = %v", got)
	}

	hits := []search.Hit{
		{Session: model.Session{Harness: "claude", ID: "s1"}, Score: 2.0},
		{Session: model.Session{Harness: "claude", ID: "s2"}, Score: 1.0},
	}
	sc := Sidecar{
		Dim: 2,
		Vectors: []Vector{
			{Key: hits[0].Session.Key(), Values: []float32{nan, 1}},
		},
	}
	out := rerankWithQuery(hits, []float32{1, 0}, sc)
	if _, err := json.Marshal(out); err != nil {
		t.Fatalf("reranked hits not JSON-marshalable: %v", err)
	}

	// Corrupt sidecar float32 with NaN must be rejected on read.
	dir := t.TempDir()
	good := Sidecar{
		Dim:     2,
		Model:   "m",
		Covered: 1,
		Vectors: []Vector{{Offset: 0, Ident: 1, Key: "claude:s1", Values: []float32{1, 0}}},
	}
	if err := write(dir, good); err != nil {
		t.Fatalf("write: %v", err)
	}
	p := Path(dir)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	// Overwrite the last 4 bytes (second float32) with NaN.
	binary.LittleEndian.PutUint32(raw[len(raw)-4:], math.Float32bits(nan))
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if _, err := Read(dir); err == nil {
		t.Fatal("expected Read to reject sidecar containing NaN")
	}

	// Corrupt version and truncated sidecar bodies must be rejected cleanly.
	badVer := append([]byte(nil), raw...)
	badVer[4] = 99
	if err := os.WriteFile(p, badVer, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(dir); err == nil {
		t.Fatal("expected Read to reject unsupported sidecar version")
	}
	for _, cut := range []int{2, 5, 7, len(raw) - 24, len(raw) - 16, len(raw) - 4} {
		if cut <= 0 || cut >= len(raw) {
			continue
		}
		if err := os.WriteFile(p, raw[:cut], 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(dir); err == nil {
			t.Fatalf("expected Read to reject sidecar truncated at %d/%d bytes", cut, len(raw))
		}
	}
}

func TestClientRejectsInvalidURLAndDefaultsInputType(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"index": 0, "embedding": []float32{1, 0}},
			},
		})
	}))
	defer srv.Close()

	c := &Client{URL: srv.URL, Model: "test", HTTP: srv.Client()}
	if _, err := c.embed(context.Background(), []string{"hello"}, ""); err != nil {
		t.Fatalf("embed with empty inputType: %v", err)
	}
	bad := &Client{URL: "://bad-url", Model: "test", HTTP: srv.Client()}
	if _, err := bad.Embed(context.Background(), []string{"hello"}); err == nil {
		t.Fatal("expected error for malformed endpoint URL")
	}

	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint32(10))
	buf.WriteString("abc")
	sr := &sidecarReader{r: bufio.NewReader(&buf), rem: 100}
	if _, err := readString(sr); err == nil {
		t.Fatal("expected readString to reject short underlying reader")
	}
	sc := Sidecar{Dim: 2, Vectors: []Vector{{Key: "claude:s1", Values: []float32{1, 0}}}}
	hits := []search.Hit{{Session: model.Session{Harness: "claude", ID: "s1"}, Score: 1.0}}
	got, fused, err := RerankAndFuse(context.Background(), "", hits, search.Options{Query: "q"}, sc, c)
	if err != nil || fused || len(got) != 1 {
		t.Fatalf("RerankAndFuse with empty dir = (%d, %v, %v)", len(got), fused, err)
	}
	// Trigger RerankAndFuse empty-hits guard too.
	if gotEmpty, f, e := RerankAndFuse(context.Background(), "", nil, search.Options{Query: "q"}, sc, c); e != nil || f || len(gotEmpty) != 0 {
		t.Fatalf("RerankAndFuse empty = (%d, %v, %v)", len(gotEmpty), f, e)
	}
}

func TestAsyncBatchKeepsRemoteFilesWhenSidecarWriteFails(t *testing.T) {
	withFastBatchPoll(t)
	dir, _ := embedStore(t)
	srv := newMockOpenAIBatchServer(t)

	t.Setenv("DEJA_EMBED_ASYNC_BATCH", "1")
	t.Setenv("DEJA_EMBED_URL", srv.srv.URL+"/v1/embeddings")
	t.Setenv("DEJA_EMBED_KEY", "sk-batch-secret")
	t.Setenv("DEJA_EMBED_MODEL", "text-embedding-3-small")

	client, err := New()
	if err != nil {
		t.Fatalf("New() = %v", err)
	}

	// Place a non-empty directory at Path(dir) so atomicfile rename fails on sidecar write.
	blocker := filepath.Join(Path(dir), "blocker")
	if err = os.MkdirAll(blocker, 0o755); err != nil {
		t.Fatal(err)
	}

	if _, err = IndexContext(context.Background(), dir, client, nil); err == nil {
		t.Fatal("expected IndexContext to fail when sidecar path is a non-empty directory")
	}

	srv.mu.Lock()
	deleted := len(srv.deleted)
	srv.mu.Unlock()
	if deleted != 0 {
		t.Fatalf("remote files deleted before sidecar write succeeded: %d", deleted)
	}

	st, ok, err := readBatchState(dir)
	if err != nil || !ok {
		t.Fatalf("expected batch state preserved after write failure: ok=%v err=%v", ok, err)
	}
	if len(st.Shards) == 0 {
		t.Fatal("expected at least one shard in batch state")
	}
	for _, sh := range st.Shards {
		if sh.Done {
			t.Fatalf("shard %s marked done despite sidecar write failure", sh.BatchID)
		}
	}

	// Once the blocker is removed, retry succeeds and cleans up remote files and batch state.
	if err = os.RemoveAll(Path(dir)); err != nil {
		t.Fatal(err)
	}
	sidecar, err := IndexContext(context.Background(), dir, client, nil)
	if err != nil {
		t.Fatalf("retry IndexContext: %v", err)
	}
	if len(sidecar.Vectors) != 5 {
		t.Fatalf("retry vectors = %d, want 5", len(sidecar.Vectors))
	}
	if _, statErr := os.Stat(BatchStatePath(dir)); !os.IsNotExist(statErr) {
		t.Fatalf("expected batch state removed after retry, statErr=%v", statErr)
	}
	srv.mu.Lock()
	deletedAfter := len(srv.deleted)
	srv.mu.Unlock()
	if deletedAfter < 2 {
		t.Fatalf("expected remote files deleted after retry, got %d", deletedAfter)
	}
}
