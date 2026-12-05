package embed

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/vault"
)

type mockBatchState struct {
	id          string
	inputFileID string
	endpoint    string
	status      string
	polls       int
	completeAt  int
	terminalErr string
	outputID    string
	errorID     string
	canceled    bool
	items       []mockBatchReqLine
}

type mockBatchReqLine struct {
	CustomID string `json:"custom_id"`
	Method   string `json:"method"`
	URL      string `json:"url"`
	Body     struct {
		Model string `json:"model"`
		Input string `json:"input"`
	} `json:"body"`
}

type mockBatchServer struct {
	t           *testing.T
	srv         *httptest.Server
	mu          sync.Mutex
	seq         int
	files       map[string]string
	deleted     []string
	batches     map[string]*mockBatchState
	batchOrder  []string
	canceled    []string
	syncCalls   atomic.Int64
	uploadCalls atomic.Int64
	createCalls atomic.Int64
	postStatus  int // override status for POST /files or POST /batches
	batchPost   int // override status specifically for POST /batches
	completeAt  int // poll count on GET /batches/{id} before switching to completed
	terminalTo  string
	failAllErr  bool
	wantAuth    string
	onPoll      func(id string)
}

func newMockOpenAIBatchServer(t *testing.T) *mockBatchServer {
	t.Helper()
	m := &mockBatchServer{
		t:          t,
		files:      make(map[string]string),
		batches:    make(map[string]*mockBatchState),
		completeAt: 1,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/embeddings", func(w http.ResponseWriter, r *http.Request) {
		m.syncCalls.Add(1)
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		out := make([][]float32, len(req.Input))
		for i := range out {
			out[i] = []float32{0.6, 0.8}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": func() []map[string]any {
			rows := make([]map[string]any, len(out))
			for i, v := range out {
				rows[i] = map[string]any{"embedding": v}
			}
			return rows
		}()})
	})
	mux.HandleFunc("/v1/files", func(w http.ResponseWriter, r *http.Request) {
		if m.wantAuth != "" && r.Header.Get("Authorization") != m.wantAuth {
			http.Error(w, "unauthorized "+m.wantAuth, http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		m.uploadCalls.Add(1)
		if m.postStatus != 0 {
			http.Error(w, "upload unsupported", m.postStatus)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
		mr, err := r.MultipartReader()
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var (
			purpose string
			raw     []byte
			hasFile bool
		)
		for {
			part, pErr := mr.NextPart()
			if errors.Is(pErr, io.EOF) {
				break
			}
			if pErr != nil {
				http.Error(w, pErr.Error(), http.StatusBadRequest)
				return
			}
			data, rErr := io.ReadAll(part)
			_ = part.Close()
			if rErr != nil {
				http.Error(w, rErr.Error(), http.StatusBadRequest)
				return
			}
			switch part.FormName() {
			case "purpose":
				purpose = string(data)
			case "file":
				raw = data
				hasFile = true
			}
		}
		if purpose != "batch" {
			http.Error(w, "bad purpose", http.StatusBadRequest)
			return
		}
		if !hasFile {
			http.Error(w, "missing file", http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.seq++
		id := fmt.Sprintf("file-in-%d", m.seq)
		m.files[id] = string(raw)
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"id": id})
	})
	mux.HandleFunc("/v1/files/", func(w http.ResponseWriter, r *http.Request) {
		if m.wantAuth != "" && r.Header.Get("Authorization") != m.wantAuth {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, "/v1/files/")
		if strings.HasSuffix(rest, "/content") && r.Method == http.MethodGet {
			id := strings.TrimSuffix(rest, "/content")
			m.mu.Lock()
			content, ok := m.files[id]
			m.mu.Unlock()
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = io.WriteString(w, content)
			return
		}
		if r.Method == http.MethodDelete && !strings.Contains(rest, "/") {
			m.mu.Lock()
			delete(m.files, rest)
			m.deleted = append(m.deleted, rest)
			m.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"id": rest, "deleted": true})
			return
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("/v1/batches", func(w http.ResponseWriter, r *http.Request) {
		if m.wantAuth != "" && r.Header.Get("Authorization") != m.wantAuth {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		m.createCalls.Add(1)
		if m.batchPost != 0 {
			http.Error(w, "batches unsupported", m.batchPost)
			return
		}
		var req struct {
			InputFileID      string `json:"input_file_id"`
			Endpoint         string `json:"endpoint"`
			CompletionWindow string `json:"completion_window"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if req.Endpoint != "/v1/embeddings" || req.CompletionWindow != "24h" {
			http.Error(w, "invalid batch endpoint or window", http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		raw, ok := m.files[req.InputFileID]
		if !ok {
			m.mu.Unlock()
			http.Error(w, "missing input file", http.StatusBadRequest)
			return
		}
		var items []mockBatchReqLine
		sc := bufio.NewScanner(strings.NewReader(raw))
		for sc.Scan() {
			var line mockBatchReqLine
			if err := json.Unmarshal(sc.Bytes(), &line); err != nil {
				m.mu.Unlock()
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			items = append(items, line)
		}
		m.seq++
		id := fmt.Sprintf("batch_%d", m.seq)
		st := &mockBatchState{
			id:          id,
			inputFileID: req.InputFileID,
			endpoint:    req.Endpoint,
			status:      "validating",
			completeAt:  m.completeAt,
			items:       items,
			terminalErr: m.terminalTo,
		}
		m.batches[id] = st
		m.batchOrder = append(m.batchOrder, id)
		m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":            id,
			"status":        st.status,
			"input_file_id": st.inputFileID,
		})
	})
	mux.HandleFunc("/v1/batches/", func(w http.ResponseWriter, r *http.Request) {
		if m.wantAuth != "" && r.Header.Get("Authorization") != m.wantAuth {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, "/v1/batches/")
		if strings.HasSuffix(rest, "/cancel") && r.Method == http.MethodPost {
			id := strings.TrimSuffix(rest, "/cancel")
			m.mu.Lock()
			if b, ok := m.batches[id]; ok {
				b.canceled = true
				b.status = "cancelled"
				m.canceled = append(m.canceled, id)
			}
			m.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "status": "cancelling"})
			return
		}
		if r.Method == http.MethodGet && !strings.Contains(rest, "/") {
			m.mu.Lock()
			b, ok := m.batches[rest]
			if !ok {
				m.mu.Unlock()
				http.NotFound(w, r)
				return
			}
			b.polls++
			if !b.canceled && b.polls >= b.completeAt {
				switch {
				case b.terminalErr != "":
					b.status = b.terminalErr
					m.seq++
					errID := fmt.Sprintf("file-err-%d", m.seq)
					m.files[errID] = `{"custom_id":"x","response":{"status_code":429},"error":{"code":"batch_failed","message":"quota exceeded"}}` + "\n"
					b.errorID = errID
				case m.failAllErr:
					b.status = "completed"
					m.seq++
					errID := fmt.Sprintf("file-err-%d", m.seq)
					m.files[errID] = `{"custom_id":"x","response":{"status_code":400,"body":{"error":{"message":"invalid model"}}}}` + "\n"
					b.errorID = errID
				default:
					b.status = "completed"
					m.seq++
					outID := fmt.Sprintf("file-out-%d", m.seq)
					var buf strings.Builder
					for idx, item := range b.items {
						vec := []float32{float32(idx + 1), float32(len(item.Body.Input))}
						row, _ := json.Marshal(map[string]any{
							"custom_id": item.CustomID,
							"response": map[string]any{
								"status_code": 200,
								"body": map[string]any{
									"data": []map[string]any{{"embedding": vec}},
								},
							},
						})
						buf.Write(row)
						buf.WriteByte('\n')
					}
					m.files[outID] = buf.String()
					b.outputID = outID
				}
			} else if !b.canceled && b.status == "validating" {
				b.status = "in_progress"
			}
			resp := map[string]any{
				"id":             b.id,
				"status":         b.status,
				"input_file_id":  b.inputFileID,
				"output_file_id": b.outputID,
				"error_file_id":  b.errorID,
			}
			onPoll := m.onPoll
			m.mu.Unlock()
			if onPoll != nil {
				onPoll(rest)
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		http.NotFound(w, r)
	})
	m.srv = httptest.NewServer(mux)
	t.Cleanup(m.srv.Close)
	return m
}

func withFastBatchPoll(t *testing.T) {
	t.Helper()
	origMin, origMax := asyncBatchMinPoll, asyncBatchMaxPoll
	asyncBatchMinPoll, asyncBatchMaxPoll = 5*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() {
		asyncBatchMinPoll, asyncBatchMaxPoll = origMin, origMax
	})
}

func TestAsyncBatchNonBlockingStepLifecycle(t *testing.T) {
	dir, _ := embedStore(t)
	srv := newMockOpenAIBatchServer(t)
	srv.wantAuth = "Bearer sk-batch-secret"
	srv.completeAt = 2

	t.Setenv("DEJA_EMBED_ASYNC_BATCH", "1")
	t.Setenv("DEJA_EMBED_URL", srv.srv.URL+"/v1/embeddings")
	t.Setenv("DEJA_EMBED_KEY", "sk-batch-secret")
	t.Setenv("DEJA_EMBED_MODEL", "text-embedding-3-small")

	client, err := New()
	if err != nil {
		t.Fatalf("New() = %v", err)
	}
	if !client.AsyncBatch() {
		t.Fatal("client.AsyncBatch() = false, want true")
	}

	// Step 1: uploads JSONL and creates batch; returns pending=true without blocking.
	_, pending, err := IndexStep(context.Background(), dir, client, nil)
	if err != nil || !pending {
		t.Fatalf("step 1 IndexStep = (pending=%v, err=%v), want (true, nil)", pending, err)
	}
	if _, statErr := os.Stat(BatchStatePath(dir)); statErr != nil {
		t.Fatalf("expected %s to exist while pending: %v", BatchStatePath(dir), statErr)
	}
	if srv.uploadCalls.Load() != 1 || srv.createCalls.Load() != 1 || srv.syncCalls.Load() != 0 {
		t.Fatalf("step 1 calls = upload:%d create:%d sync:%d", srv.uploadCalls.Load(), srv.createCalls.Load(), srv.syncCalls.Load())
	}

	// Step 2: poll sees in_progress (poll 1 < completeAt 2) -> still pending, no re-upload.
	_, pending, err = IndexStep(context.Background(), dir, client, nil)
	if err != nil || !pending {
		t.Fatalf("step 2 IndexStep = (pending=%v, err=%v), want (true, nil)", pending, err)
	}
	if srv.uploadCalls.Load() != 1 || srv.createCalls.Load() != 1 {
		t.Fatalf("step 2 re-uploaded/created batch: upload=%d create=%d", srv.uploadCalls.Load(), srv.createCalls.Load())
	}

	// Step 3: poll reaches completeAt -> downloads output, deletes remote files, writes .vectors.bin, removes .embed-batch.
	sidecar, pending, err := IndexStep(context.Background(), dir, client, nil)
	if err != nil || pending {
		t.Fatalf("step 3 IndexStep = (pending=%v, err=%v), want (false, nil)", pending, err)
	}
	if len(sidecar.Vectors) != 5 || sidecar.Covered != 5 {
		t.Fatalf("sidecar vectors=%d covered=%d, want 5/5", len(sidecar.Vectors), sidecar.Covered)
	}
	if _, statErr := os.Stat(BatchStatePath(dir)); !os.IsNotExist(statErr) {
		t.Fatalf("expected %s removed after completion, statErr=%v", BatchStatePath(dir), statErr)
	}
	readBack, err := Read(dir)
	if err != nil || len(readBack.Vectors) != 5 {
		t.Fatalf("Read(dir) = (%d vectors, %v), want 5", len(readBack.Vectors), err)
	}
	if srv.syncCalls.Load() != 0 {
		t.Fatalf("sync /v1/embeddings called %d times, want 0", srv.syncCalls.Load())
	}
	srv.mu.Lock()
	deletedCount := len(srv.deleted)
	srv.mu.Unlock()
	if deletedCount < 2 {
		t.Fatalf("expected input and output remote files deleted, got %d deletions", deletedCount)
	}
}

func TestAsyncBatchContextCancelPreservesStateAndResumes(t *testing.T) {
	withFastBatchPoll(t)
	dir, _ := embedStore(t)
	srv := newMockOpenAIBatchServer(t)
	srv.completeAt = 4

	t.Setenv("DEJA_EMBED_ASYNC_BATCH", "1")
	client := &Client{URL: srv.srv.URL + "/v1/embeddings", Model: "text-embedding-3-small"}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv.mu.Lock()
	srv.onPoll = func(string) { cancel() }
	srv.mu.Unlock()
	if _, err := IndexContext(ctx, dir, client, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("IndexContext interrupted = %v, want context.Canceled", err)
	}
	if _, err := os.Stat(BatchStatePath(dir)); err != nil {
		t.Fatalf("expected .embed-batch preserved on cancel: %v", err)
	}

	// Resuming finishes using the same uploaded batch without creating a second batch.
	srv.mu.Lock()
	srv.onPoll = nil
	srv.batches[srv.batchOrder[0]].completeAt = 1
	srv.mu.Unlock()
	done, err := IndexContext(context.Background(), dir, client, nil)
	if err != nil {
		t.Fatalf("resumed IndexContext = %v", err)
	}
	if len(done.Vectors) != 5 {
		t.Fatalf("resumed vectors = %d, want 5", len(done.Vectors))
	}
	if srv.uploadCalls.Load() != 1 || srv.createCalls.Load() != 1 || srv.syncCalls.Load() != 0 {
		t.Fatalf("resume calls = upload:%d create:%d sync:%d", srv.uploadCalls.Load(), srv.createCalls.Load(), srv.syncCalls.Load())
	}
}

func TestAsyncBatchSplitsShardsByLinesAndBytes(t *testing.T) {
	withFastBatchPoll(t)

	for _, tc := range []struct {
		name     string
		maxLines int
		maxBytes int
		minShard int
	}{
		{"by_lines", 2, 100 << 20, 3},
		{"by_bytes", 50000, 350, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			origLines, origBytes := asyncBatchMaxLines, asyncBatchMaxBytes
			asyncBatchMaxLines, asyncBatchMaxBytes = tc.maxLines, tc.maxBytes
			t.Cleanup(func() {
				asyncBatchMaxLines, asyncBatchMaxBytes = origLines, origBytes
			})

			dir, _ := embedStore(t)
			srv := newMockOpenAIBatchServer(t)
			t.Setenv("DEJA_EMBED_ASYNC_BATCH", "1")
			client := &Client{URL: srv.srv.URL + "/v1/embeddings", Model: "text-embedding-3-small"}

			done, err := IndexContext(context.Background(), dir, client, nil)
			if err != nil {
				t.Fatalf("IndexContext = %v", err)
			}
			if len(done.Vectors) != 5 {
				t.Fatalf("vectors = %d, want 5", len(done.Vectors))
			}
			if int(srv.createCalls.Load()) < tc.minShard {
				t.Fatalf("batches created = %d, want >= %d", srv.createCalls.Load(), tc.minShard)
			}
		})
	}
}

func TestAsyncBatchErrorsNeverFallbackToSync(t *testing.T) {
	withFastBatchPoll(t)
	t.Setenv("DEJA_EMBED_ASYNC_BATCH", "1")

	for _, code := range []int{http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented} {
		t.Run(fmt.Sprintf("http_%d_files", code), func(t *testing.T) {
			dir, _ := embedStore(t)
			srv := newMockOpenAIBatchServer(t)
			srv.postStatus = code
			client := &Client{URL: srv.srv.URL + "/v1/embeddings", Model: "m"}
			if _, _, err := IndexStep(context.Background(), dir, client, nil); err == nil {
				t.Fatal("expected error when /files unsupported")
			}
			if srv.syncCalls.Load() != 0 {
				t.Fatalf("fell back to sync /v1/embeddings (%d calls)", srv.syncCalls.Load())
			}
		})
	}

	for _, status := range []string{"failed", "expired", "cancelled"} {
		t.Run("terminal_"+status, func(t *testing.T) {
			dir, _ := embedStore(t)
			srv := newMockOpenAIBatchServer(t)
			srv.terminalTo = status
			client := &Client{URL: srv.srv.URL + "/v1/embeddings", Model: "m"}
			_, err := IndexContext(context.Background(), dir, client, nil)
			if err == nil || !strings.Contains(err.Error(), status) {
				t.Fatalf("err = %v, want terminal status %q", err, status)
			}
			if srv.syncCalls.Load() != 0 {
				t.Fatalf("fell back to sync /v1/embeddings (%d calls)", srv.syncCalls.Load())
			}
			if _, statErr := os.Stat(BatchStatePath(dir)); !os.IsNotExist(statErr) {
				t.Fatalf("expected .embed-batch cleaned up on terminal %s, err=%v", status, statErr)
			}
		})
	}

	t.Run("completed_with_only_error_file", func(t *testing.T) {
		dir, _ := embedStore(t)
		srv := newMockOpenAIBatchServer(t)
		srv.failAllErr = true
		client := &Client{URL: srv.srv.URL + "/v1/embeddings", Model: "m"}
		_, err := IndexContext(context.Background(), dir, client, nil)
		if err == nil || !strings.Contains(err.Error(), "invalid model") {
			t.Fatalf("err = %v, want error detail from error_file_id", err)
		}
		if srv.syncCalls.Load() != 0 {
			t.Fatalf("fell back to sync /v1/embeddings")
		}
	})
}

func TestAsyncBatchConfigChangeCancelsOldBatchAndStartsFresh(t *testing.T) {
	withFastBatchPoll(t)
	dir, _ := embedStore(t)
	srv := newMockOpenAIBatchServer(t)
	srv.completeAt = 5

	t.Setenv("DEJA_EMBED_ASYNC_BATCH", "1")
	oldClient := &Client{URL: srv.srv.URL + "/v1/embeddings", Model: "model-v1", PassagePrefix: "old: "}
	_, pending, err := IndexStep(context.Background(), dir, oldClient, nil)
	if err != nil || !pending {
		t.Fatalf("initial step = (%v, %v)", pending, err)
	}
	firstBatch := srv.batchOrder[0]

	// Switching model/prefix cancels the queued batch and submits a fresh one.
	srv.completeAt = 1
	newClient := &Client{URL: srv.srv.URL + "/v1/embeddings", Model: "model-v2", PassagePrefix: "new: "}
	done, err := IndexContext(context.Background(), dir, newClient, nil)
	if err != nil {
		t.Fatalf("IndexContext after config change = %v", err)
	}
	if len(done.Vectors) != 5 {
		t.Fatalf("vectors = %d, want 5", len(done.Vectors))
	}
	srv.mu.Lock()
	canceled := append([]string(nil), srv.canceled...)
	batches := len(srv.batchOrder)
	srv.mu.Unlock()
	if len(canceled) != 1 || canceled[0] != firstBatch || batches != 2 {
		t.Fatalf("canceled=%v batches=%d, want [%s] and 2 batches", canceled, batches, firstBatch)
	}
}

func TestAsyncBatchEndpointChangeDoesNotLeakAPIKeyToOldHost(t *testing.T) {
	withFastBatchPoll(t)
	dir, _ := embedStore(t)
	t.Setenv("DEJA_EMBED_ASYNC_BATCH", "1")

	var oldPostSwitchReqs atomic.Int64
	var leakedNewKey atomic.Bool
	oldSrv := newMockOpenAIBatchServer(t)
	oldSrv.completeAt = 5

	oldClient := &Client{URL: oldSrv.srv.URL + "/v1/embeddings", Model: "model-v1", apiKey: "old-key"}
	if _, pending, err := IndexStep(context.Background(), dir, oldClient, nil); err != nil || !pending {
		t.Fatalf("initial step = (%v, %v)", pending, err)
	}

	// Wrap a listener URL pointing at an instrumented server written into .embed-batch
	// so any HTTP call after endpoint switch is caught with its Authorization header.
	trapSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oldPostSwitchReqs.Add(1)
		if strings.Contains(r.Header.Get("Authorization"), "new-secret-key") {
			leakedNewKey.Store(true)
		}
		http.Error(w, "unexpected cleanup request", http.StatusGone)
	}))
	t.Cleanup(trapSrv.Close)

	st, ok, err := readBatchState(dir)
	if err != nil || !ok {
		t.Fatalf("readBatchState = (%v, %v)", ok, err)
	}
	st.URL = trapSrv.URL + "/v1/embeddings"
	if err := writeBatchState(dir, st); err != nil {
		t.Fatalf("writeBatchState: %v", err)
	}

	newSrv := newMockOpenAIBatchServer(t)
	newSrv.wantAuth = "Bearer new-secret-key"
	newSrv.completeAt = 1
	newClient := &Client{URL: newSrv.srv.URL + "/v1/embeddings", Model: "model-v1", apiKey: "new-secret-key"}
	done, err := IndexContext(context.Background(), dir, newClient, nil)
	if err != nil {
		t.Fatalf("IndexContext on new host = %v", err)
	}
	if len(done.Vectors) != 5 {
		t.Fatalf("vectors = %d, want 5", len(done.Vectors))
	}
	if leakedNewKey.Load() {
		t.Fatal("new API key was leaked to previous endpoint during batch cleanup")
	}
	if got := oldPostSwitchReqs.Load(); got != 0 {
		t.Fatalf("previous endpoint received %d requests after URL change, want 0", got)
	}
}

func TestEmbedQueryRemainsSynchronousWhenAsyncBatchEnabled(t *testing.T) {
	srv := newMockOpenAIBatchServer(t)
	t.Setenv("DEJA_EMBED_ASYNC_BATCH", "1")
	client := &Client{URL: srv.srv.URL + "/v1/embeddings", Model: "text-embedding-3-small"}

	hits := []search.Hit{{Session: session("a"), Score: 10}, {Session: session("b"), Score: 0}}
	sidecar := Sidecar{Vectors: []Vector{{Key: "claude:a", Values: []float32{0.6, 0.8}}, {Key: "claude:b", Values: []float32{0, 1}}}}
	out, err := Rerank(context.Background(), hits, "unique sync query", sidecar, client)
	if err != nil || len(out) != 2 {
		t.Fatalf("Rerank = (%d, %v)", len(out), err)
	}
	if srv.syncCalls.Load() != 1 || srv.uploadCalls.Load() != 0 || srv.createCalls.Load() != 0 {
		t.Fatalf("calls = sync:%d upload:%d create:%d, want 1/0/0", srv.syncCalls.Load(), srv.uploadCalls.Load(), srv.createCalls.Load())
	}
}

func TestAsyncBatchVaultSealsStateAndFailsClosedWhenLocked(t *testing.T) {
	vault.ClearCache()
	t.Cleanup(vault.ClearCache)
	origIter := vault.KDFIterations
	vault.KDFIterations = 1000
	t.Cleanup(func() { vault.KDFIterations = origIter })

	dir, _ := threeSessionStore(t)
	tmp := filepath.Dir(dir)
	t.Setenv("DEJA_VAULT_FILE", filepath.Join(tmp, "vault.json"))
	t.Setenv("DEJA_VAULT_BACKEND", "passphrase")
	t.Setenv("DEJA_VAULT_PASSPHRASE", "batch-vault-pass")
	if _, err := vault.Init(dir, "batch-vault-pass", 0); err != nil {
		t.Fatalf("vault.Init: %v", err)
	}

	srv := newMockOpenAIBatchServer(t)
	srv.completeAt = 3
	t.Setenv("DEJA_EMBED_ASYNC_BATCH", "1")
	client := &Client{URL: srv.srv.URL + "/v1/embeddings", Model: "text-embedding-3-small"}

	_, pending, err := IndexStep(context.Background(), dir, client, nil)
	if err != nil || !pending {
		t.Fatalf("IndexStep = (%v, %v)", pending, err)
	}
	raw, err := os.ReadFile(BatchStatePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	if !vault.IsSealedBytes(raw) {
		t.Fatalf("expected %s to be vault-sealed on disk", BatchStatePath(dir))
	}
	if bytes.Contains(raw, []byte("batch_")) || bytes.Contains(raw, []byte("file-in-")) {
		t.Fatalf("sealed .embed-batch leaked plaintext batch/file IDs")
	}

	// Lock vault: reading/resuming must fail closed with vault.ErrLocked without calling remote endpoints.
	t.Setenv("DEJA_VAULT_PASSPHRASE", "")
	if err := vault.Lock(dir, "batch-vault-pass"); err != nil {
		t.Fatalf("vault.Lock: %v", err)
	}
	if _, _, err := IndexStep(context.Background(), dir, client, nil); !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("locked IndexStep = %v, want vault.ErrLocked", err)
	}
}

func TestAsyncBatchUnitHelpers(t *testing.T) {
	if got := (&batchHTTPError{op: "get batch", status: 500, detail: "server broke"}).Error(); !strings.Contains(got, "500") || !strings.Contains(got, "server broke") {
		t.Fatalf("batchHTTPError.Error(detail) = %q", got)
	}
	if got := (&batchHTTPError{op: "get batch", status: 404}).Error(); !strings.Contains(got, "404") || strings.HasSuffix(got, ": ") {
		t.Fatalf("batchHTTPError.Error(no detail) = %q", got)
	}

	if isUnsupportedOrMissingBatch(nil) {
		t.Fatal("isUnsupportedOrMissingBatch(nil) = true")
	}
	if isUnsupportedOrMissingBatch(errors.New("plain")) {
		t.Fatal("isUnsupportedOrMissingBatch(plain) = true")
	}
	for _, code := range []int{http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented} {
		if !isUnsupportedOrMissingBatch(fmt.Errorf("wrap: %w", &batchHTTPError{status: code})) {
			t.Fatalf("isUnsupportedOrMissingBatch(%d) = false", code)
		}
	}
	if isUnsupportedOrMissingBatch(&batchHTTPError{status: http.StatusBadGateway}) {
		t.Fatal("isUnsupportedOrMissingBatch(502) = true")
	}

	for _, bad := range []string{"", "://bad", "http://", "/relative/v1/embeddings"} {
		if _, err := batchBaseURL(bad); err == nil {
			t.Fatalf("batchBaseURL(%q) succeeded, want error", bad)
		}
	}
	if got, err := batchBaseURL("https://api.example.com/v1/embeddings?api-version=1"); err != nil || got != "https://api.example.com/v1" {
		t.Fatalf("batchBaseURL(embeddings) = (%q, %v)", got, err)
	}
	if got, err := batchBaseURL("https://api.example.com/custom"); err != nil || got != "https://api.example.com/custom" {
		t.Fatalf("batchBaseURL(custom) = (%q, %v)", got, err)
	}

	if got := redactKey("Bearer sk-secret ok", "sk-secret"); got != "Bearer <redacted> ok" {
		t.Fatalf("redactKey = %q", got)
	}
	if got := redactKey("plain", ""); got != "plain" {
		t.Fatalf("redactKey(empty) = %q", got)
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepContext(canceled, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("sleepContext(canceled) = %v, want context.Canceled", err)
	}
	if err := sleepContext(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("sleepContext(1ms) = %v", err)
	}

	if err := cancelBatch(context.Background(), &Client{}, "https://api.example.com/v1", ""); err != nil {
		t.Fatalf("cancelBatch(empty) = %v", err)
	}
	if err := deleteRemoteFile(context.Background(), &Client{}, "https://api.example.com/v1", ""); err != nil {
		t.Fatalf("deleteRemoteFile(empty) = %v", err)
	}
	cleanupRemoteShards(context.Background(), &Client{}, "://bad", []asyncBatchShard{{BatchID: "b1", InputFileID: "f1"}})

	var nilClient *Client
	t.Setenv("DEJA_EMBED_ASYNC_BATCH", "0")
	if nilClient.AsyncBatch() {
		t.Fatal("nilClient.AsyncBatch() = true with env 0")
	}
	t.Setenv("DEJA_EMBED_ASYNC_BATCH", "1")
	if !nilClient.AsyncBatch() {
		t.Fatal("nilClient.AsyncBatch() = false with env 1")
	}
	disabled := false
	if (&Client{asyncBatch: &disabled}).AsyncBatch() {
		t.Fatal("override AsyncBatch(false) = true")
	}

	t.Setenv("HOME", t.TempDir())
	t.Setenv("DEJA_CONFIG_FILE", filepath.Join(t.TempDir(), "missing.toml"))
	t.Setenv("DEJA_EMBED_URL", "off")
	if _, err := NewContext(context.Background()); err == nil {
		t.Fatal("NewContext(DEJA_EMBED_URL=off) succeeded, want error")
	}

	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/files/err-long/content":
			_, _ = w.Write([]byte(strings.Repeat("x", 320)))
		case "/v1/files/err-json/content":
			_, _ = w.Write([]byte(`{"error":{"message":"quota exceeded"}}`))
		case "/v1/files/err-empty/content":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(errSrv.Close)
	c := &Client{URL: errSrv.URL + "/v1/embeddings", Model: "m"}

	var inlineBatch batchResponse
	if uErr := json.Unmarshal([]byte(`{"status":"failed","errors":{"data":[{"code":"bad_req","message":"inline error"}]}}`), &inlineBatch); uErr != nil {
		t.Fatal(uErr)
	}
	if msg := terminalBatchError(context.Background(), c, errSrv.URL+"/v1", inlineBatch); !strings.Contains(msg, "inline error") {
		t.Fatalf("terminalBatchError(inline) = %q", msg)
	}
	if msg := terminalBatchError(context.Background(), c, errSrv.URL+"/v1", batchResponse{Status: "expired"}); msg != "" {
		t.Fatalf("terminalBatchError(expired without error detail) = %q, want empty", msg)
	}
	if got := readErrorFileSummary(context.Background(), c, errSrv.URL+"/v1", ""); got != "" {
		t.Fatalf("readErrorFileSummary(empty id) = %q", got)
	}
	if got := readErrorFileSummary(context.Background(), c, errSrv.URL+"/v1", "err-missing"); got != "" {
		t.Fatalf("readErrorFileSummary(404) = %q", got)
	}
	if got := readErrorFileSummary(context.Background(), c, errSrv.URL+"/v1", "err-empty"); got != "" {
		t.Fatalf("readErrorFileSummary(empty body) = %q", got)
	}
	if got := readErrorFileSummary(context.Background(), c, errSrv.URL+"/v1", "err-json"); !strings.Contains(got, "quota exceeded") {
		t.Fatalf("readErrorFileSummary(json) = %q", got)
	}
	if got := readErrorFileSummary(context.Background(), c, errSrv.URL+"/v1", "err-long"); len(got) != 200 || got != strings.Repeat("x", 200) {
		t.Fatalf("readErrorFileSummary(long) = %q (len=%d), want 200 x", got, len(got))
	}

	tmpDir := filepath.Join(t.TempDir(), "index")
	if err := os.MkdirAll(tmpDir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(BatchStatePath(tmpDir), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readBatchState(tmpDir); err == nil {
		t.Fatal("readBatchState(corrupt) succeeded, want error")
	}
	if err := os.WriteFile(BatchStatePath(tmpDir), []byte(`{"version":99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := readBatchState(tmpDir); err == nil && ok {
		t.Fatalf("readBatchState(bad version) = (ok=%v, err=%v)", ok, err)
	}
	badStateDir := filepath.Join(t.TempDir(), "missing", "sub", "index")
	if err := writeBatchState(badStateDir, asyncBatchState{Version: asyncBatchStateVersion, URL: "http://x", StoredModel: "m"}); err == nil {
		t.Fatal("writeBatchState(missing parent) succeeded, want error")
	}
}

func TestAsyncBatchStepBranchesAndPartialFlush(t *testing.T) {
	withFastBatchPoll(t)

	// 1. Sync fallback when DEJA_EMBED_ASYNC_BATCH=0 for both IndexContext and IndexStep.
	dirSync, _ := embedStore(t)
	var syncCalls atomic.Int32
	syncSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			http.NotFound(w, r)
			return
		}
		syncCalls.Add(1)
		var req struct {
			Input []string `json:"input"`
		}
		if dErr := json.NewDecoder(r.Body).Decode(&req); dErr != nil {
			http.Error(w, dErr.Error(), http.StatusBadRequest)
			return
		}
		vecs := make([][]float32, len(req.Input))
		for i := range vecs {
			vecs[i] = []float32{1, float32(i + 1)}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": vecs})
	}))
	t.Cleanup(syncSrv.Close)

	t.Setenv("DEJA_EMBED_ASYNC_BATCH", "0")
	syncClient := &Client{URL: syncSrv.URL + "/v1/embeddings", Model: "m"}
	if done, err := IndexContext(context.Background(), dirSync, syncClient, nil); err != nil || len(done.Vectors) != 5 {
		t.Fatalf("sync IndexContext = (vecs=%d, err=%v)", len(done.Vectors), err)
	}
	if _, pending, err := IndexStep(context.Background(), dirSync, syncClient, nil); err != nil || pending {
		t.Fatalf("sync IndexStep = (pending=%v, err=%v)", pending, err)
	}
	if syncCalls.Load() == 0 {
		t.Fatal("expected sync /v1/embeddings call")
	}

	// 2. IndexStep early errors and zero-pending stale state cleanup.
	t.Setenv("DEJA_EMBED_ASYNC_BATCH", "1")
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := IndexStep(canceled, dirSync, syncClient, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled IndexStep = %v, want context.Canceled", err)
	}
	if _, _, err := IndexStep(context.Background(), dirSync, &Client{URL: "://bad", Model: "m"}, nil); err == nil {
		t.Fatal("invalid URL IndexStep succeeded, want error")
	}
	if _, _, err := IndexStep(context.Background(), filepath.Join(t.TempDir(), "missing"), syncClient, nil); err == nil {
		t.Fatal("missing dir IndexStep succeeded, want error")
	}

	// Already covered store removes stale empty/completed batch state and finishes without pending.
	if wErr := os.WriteFile(BatchStatePath(dirSync), []byte("{bad"), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	if _, _, err := IndexStep(context.Background(), dirSync, syncClient, nil); err == nil {
		t.Fatal("corrupt .embed-batch IndexStep succeeded, want error")
	}
	if wErr := writeBatchState(dirSync, asyncBatchState{
		Version:     asyncBatchStateVersion,
		URL:         syncClient.URL,
		StoredModel: syncClient.Model,
		Shards:      []asyncBatchShard{},
	}); wErr != nil {
		t.Fatal(wErr)
	}
	if s, pending, err := IndexStep(context.Background(), dirSync, syncClient, nil); err != nil || pending || s.Covered == 0 {
		t.Fatalf("covered IndexStep with empty shards = (covered=%d, pending=%v, err=%v)", s.Covered, pending, err)
	}

	// 3. Protocol and shard submission errors (bad file upload, batch creation 405 cleanup, empty batch response).
	t.Run("submit_and_protocol_errors", func(t *testing.T) {
		var mode atomic.Int32 // 0=bad file json, 1=empty file id, 2=create 405, 3=bad create json, 4=empty batch id
		var deletes atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/v1/files":
				_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 4<<20))
				switch mode.Load() {
				case 0:
					_, _ = w.Write([]byte("{bad"))
				case 1:
					_, _ = w.Write([]byte(`{}`))
				default:
					_, _ = w.Write([]byte(`{"id":"in-1"}`))
				}
			case r.Method == http.MethodPost && r.URL.Path == "/v1/batches":
				switch mode.Load() {
				case 2:
					http.Error(w, "nope", http.StatusMethodNotAllowed)
				case 3:
					_, _ = w.Write([]byte("{bad"))
				default:
					_, _ = w.Write([]byte(`{}`))
				}
			case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/files/"):
				deletes.Add(1)
				w.WriteHeader(http.StatusOK)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)

		c := &Client{URL: srv.URL + "/v1/embeddings", Model: "m"}
		for tc := range int32(5) {
			mode.Store(tc)
			dir, _ := embedStore(t)
			if _, _, err := IndexStep(context.Background(), dir, c, nil); err == nil {
				t.Fatalf("mode %d IndexStep succeeded, want error", tc)
			}
		}
		if deletes.Load() == 0 {
			t.Fatal("expected cleanup DELETE /v1/files after batch creation failures")
		}
	})

	// 4. 2-shard partial completion, partial flush on disk, shard.Done skip, and partial flush on terminal/missing/unknown status.
	for _, endMode := range []string{"failed", "missing_404", "mystery"} {
		t.Run("partial_flush_then_"+endMode, func(t *testing.T) {
			origLines := asyncBatchMaxLines
			asyncBatchMaxLines = 3
			t.Cleanup(func() { asyncBatchMaxLines = origLines })

			var mu sync.Mutex
			shardIDs := map[string][]string{}
			var seq atomic.Int32
			var b1Polls, b2Polls atomic.Int32

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/v1/files":
					r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
					mr, mrErr := r.MultipartReader()
					if mrErr != nil {
						http.Error(w, mrErr.Error(), http.StatusBadRequest)
						return
					}
					var ids []string
					for {
						part, pErr := mr.NextPart()
						if errors.Is(pErr, io.EOF) {
							break
						}
						if pErr != nil {
							http.Error(w, pErr.Error(), http.StatusBadRequest)
							return
						}
						sc := bufio.NewScanner(io.LimitReader(part, 2<<20))
						for sc.Scan() {
							var row batchRequestLine
							if jErr := json.Unmarshal(sc.Bytes(), &row); jErr == nil && row.CustomID != "" {
								ids = append(ids, row.CustomID)
							}
						}
						_ = part.Close()
					}
					n := seq.Add(1)
					fid := fmt.Sprintf("in-%d", n)
					mu.Lock()
					shardIDs[fid] = ids
					mu.Unlock()
					_ = json.NewEncoder(w).Encode(map[string]any{"id": fid})

				case r.Method == http.MethodPost && r.URL.Path == "/v1/batches":
					var req struct {
						InputFileID string `json:"input_file_id"`
					}
					if dErr := json.NewDecoder(r.Body).Decode(&req); dErr != nil {
						http.Error(w, dErr.Error(), http.StatusBadRequest)
						return
					}
					bid := "batch-" + strings.TrimPrefix(req.InputFileID, "in-")
					_ = json.NewEncoder(w).Encode(map[string]any{"id": bid, "status": "validating", "input_file_id": req.InputFileID})

				case r.Method == http.MethodGet && r.URL.Path == "/v1/batches/batch-1":
					b1Polls.Add(1)
					_ = json.NewEncoder(w).Encode(map[string]any{"id": "batch-1", "status": "completed", "output_file_id": "out-1"})

				case r.Method == http.MethodGet && r.URL.Path == "/v1/batches/batch-2":
					if b2Polls.Add(1) == 1 {
						_ = json.NewEncoder(w).Encode(map[string]any{"id": "batch-2", "status": "in_progress"})
						return
					}
					switch endMode {
					case "failed":
						_ = json.NewEncoder(w).Encode(map[string]any{"id": "batch-2", "status": "failed", "error_file_id": "err-2"})
					case "missing_404":
						http.NotFound(w, r)
					default:
						_ = json.NewEncoder(w).Encode(map[string]any{"id": "batch-2", "status": "mystery"})
					}

				case r.Method == http.MethodGet && r.URL.Path == "/v1/files/out-1/content":
					mu.Lock()
					ids := append([]string(nil), shardIDs["in-1"]...)
					mu.Unlock()
					for _, cid := range ids {
						line := map[string]any{
							"custom_id": cid,
							"response": map[string]any{
								"status_code": 200,
								"body":        map[string]any{"embeddings": [][]float32{{0.25, 0.75}}},
							},
						}
						b, _ := json.Marshal(line)
						_, _ = w.Write(append(b, '\n'))
					}

				case r.Method == http.MethodGet && r.URL.Path == "/v1/files/err-2/content":
					_, _ = w.Write([]byte("shard 2 failed"))

				case r.Method == http.MethodDelete, r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cancel"):
					w.WriteHeader(http.StatusOK)

				default:
					http.NotFound(w, r)
				}
			}))
			t.Cleanup(srv.Close)

			dir, _ := embedStore(t)
			c := &Client{URL: srv.URL + "/v1/embeddings", Model: "m"}

			// Pass 1: submit 2 shards.
			if _, pending, err := IndexStep(context.Background(), dir, c, nil); err != nil || !pending {
				t.Fatalf("pass 1 IndexStep = (pending=%v, err=%v)", pending, err)
			}
			// Pass 2: batch-1 completed -> partial vectors flushed to sidecar, batch-2 still in_progress.
			if _, pending, err := IndexStep(context.Background(), dir, c, nil); err != nil || !pending {
				t.Fatalf("pass 2 IndexStep = (pending=%v, err=%v)", pending, err)
			}
			if s, rErr := Read(dir); rErr != nil || s.Covered != 3 {
				t.Fatalf("partial sidecar after pass 2 = (Covered=%d, err=%v), want Covered=3", s.Covered, rErr)
			}
			// Pass 3: batch-1 is skipped because shard.Done==true; batch-2 hits endMode error after flushing.
			pollsBefore := b1Polls.Load()
			if _, _, err := IndexStep(context.Background(), dir, c, nil); err == nil {
				t.Fatalf("pass 3 (%s) succeeded, want error", endMode)
			}
			if b1Polls.Load() != pollsBefore {
				t.Fatalf("batch-1 polled again after Done=true (%d -> %d)", pollsBefore, b1Polls.Load())
			}
		})
	}

	// 5. absorbCompletedShard & fetchBatchVectors error paths + mergeResolvedVectors dimension mismatch.
	t.Run("absorb_fetch_and_merge_errors", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/files/out-empty/content":
				w.WriteHeader(http.StatusOK)
			case "/v1/files/err-zero/content":
				_, _ = w.Write([]byte("zero rows returned"))
			case "/v1/files/out-malformed/content":
				_, _ = w.Write([]byte("{not-json}\n"))
			case "/v1/files/out-bad-cid/content":
				_, _ = w.Write([]byte(`{"custom_id":"bad-id","response":{"status_code":200,"body":{"data":[{"embedding":[1,2]}]}}}` + "\n"))
			case "/v1/files/out-row-err/content":
				_, _ = w.Write([]byte(`{"custom_id":"rec-1","error":{"message":"row fail"}}` + "\n"))
			default:
				http.Error(w, "boom", http.StatusInternalServerError)
			}
		}))
		t.Cleanup(srv.Close)

		c := &Client{URL: srv.URL + "/v1/embeddings", Model: "m"}
		base := srv.URL + "/v1"

		if _, err := fetchBatchVectors(context.Background(), c, base, "out-500"); err == nil {
			t.Fatal("fetchBatchVectors(500) succeeded, want error")
		}
		if _, err := fetchBatchVectors(context.Background(), c, base, "out-malformed"); err == nil {
			t.Fatal("fetchBatchVectors(malformed) succeeded, want error")
		}
		if vecs, err := fetchBatchVectors(context.Background(), c, base, "out-bad-cid"); err != nil || len(vecs) != 0 {
			t.Fatalf("fetchBatchVectors(bad custom_id) = (%v, %v), want empty map", vecs, err)
		}

		shNoOut := asyncBatchShard{BatchID: "b1", Status: "completed"}
		if err := absorbCompletedShard(context.Background(), c, base, &shNoOut, map[uint64][]float32{}); err == nil {
			t.Fatal("absorbCompletedShard(no output_file_id) succeeded, want error")
		}
		shEmptyOut := asyncBatchShard{BatchID: "b2", Status: "completed", OutputFileID: "out-empty", ErrorFileID: "err-zero"}
		if err := absorbCompletedShard(context.Background(), c, base, &shEmptyOut, map[uint64][]float32{}); err == nil {
			t.Fatal("absorbCompletedShard(empty output) succeeded, want error")
		}
		shRowErr := asyncBatchShard{BatchID: "b3", Status: "completed", OutputFileID: "out-row-err"}
		if err := absorbCompletedShard(context.Background(), c, base, &shRowErr, map[uint64][]float32{}); err != nil {
			t.Fatalf("absorbCompletedShard(empty vecs without error_file_id) = %v, want nil", err)
		}

		dir, _ := embedStore(t)
		recs, gen, old, covered, pErr := prepareSidecar(dir, c, nil)
		if pErr != nil || len(recs) < 2 {
			t.Fatalf("prepareSidecar = (len=%d, err=%v)", len(recs), pErr)
		}
		id0 := RecordIdent(recs[0].Record)
		id1 := RecordIdent(recs[1].Record)
		old.Dim = 2
		old.Vectors = []Vector{{Offset: recs[0].Offset, Ident: id0, Values: []float32{1, 0}}}
		covered[id0] = true
		if mErr := mergeResolvedVectors(&old, recs, covered, map[uint64][]float32{id1: {1, 2, 3}}); mErr == nil {
			t.Fatal("mergeResolvedVectors(dim mismatch 3 vs 2) succeeded, want error")
		}
		partialOld := Sidecar{Model: c.Model, Generation: gen}
		flushPartialVectors(dir, c.Model, gen, &partialOld, recs, map[uint64]bool{}, map[uint64][]float32{id1: {0.5, 0.5}})
		if s, rErr := Read(dir); rErr != nil || s.Covered != 1 {
			t.Fatalf("flushPartialVectors Read = (Covered=%d, err=%v), want Covered=1", s.Covered, rErr)
		}
	})
}

func TestEmbedIndexReturnsBusyAcrossConcurrentWriters(t *testing.T) {
	dir, _ := embedStore(t)

	inEmbed := make(chan struct{})
	releaseEmbed := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() {
			close(inEmbed)
			<-releaseEmbed
		})
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		vecs := make([][]float32, len(req.Input))
		for i := range vecs {
			vecs[i] = []float32{1, 0}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": vecs})
	}))
	defer srv.Close()

	client := &Client{URL: srv.URL + "/api/embed", Model: "m", HTTP: srv.Client()}
	firstErr := make(chan error, 1)
	go func() {
		_, err := EmbedIndex(dir, client, nil)
		firstErr <- err
	}()

	<-inEmbed
	_, secondErr := EmbedIndex(dir, client, nil)
	close(releaseEmbed)
	if err := <-firstErr; err != nil {
		t.Fatalf("first EmbedIndex failed: %v", err)
	}
	if !errors.Is(secondErr, ErrIndexBusy) {
		t.Fatalf("concurrent EmbedIndex err = %v, want errors.Is(ErrIndexBusy)", secondErr)
	}
}

func TestIndexStepAsyncReturnsBusyWhenLocked(t *testing.T) {
	dir, _ := embedStore(t)
	srv := newMockOpenAIBatchServer(t)
	defer srv.srv.Close()
	on := true
	client := &Client{
		URL:        srv.srv.URL + "/v1/embeddings",
		Model:      "m",
		apiKey:     "k",
		asyncBatch: &on,
		HTTP:       srv.srv.Client(),
	}

	release, ok, _ := atomicfile.TakeAdvisoryLock(Path(dir)+".lock", false)
	if !ok {
		t.Fatalf("failed to acquire embed test lock for %s", dir)
	}
	defer release()

	_, _, err := IndexStep(context.Background(), dir, client, nil)
	if !errors.Is(err, ErrIndexBusy) {
		t.Fatalf("IndexStep while locked err = %v, want errors.Is(ErrIndexBusy)", err)
	}
}
