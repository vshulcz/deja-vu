package embed

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
)

func TestIndexAsyncContextAndLockErrorBranches(t *testing.T) {
	dir, _ := embedStore(t)
	on := true
	off := false
	asyncClient := &Client{URL: "https://api.openai.com/v1/embeddings", Model: "m", asyncBatch: &on}
	syncClient := &Client{URL: "http://127.0.0.1:0/api/embed", Model: "m", asyncBatch: &off}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := IndexContext(canceledCtx, dir, asyncClient, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("IndexContext(canceled) = %v, want context.Canceled", err)
	}
	if _, _, err := IndexStep(canceledCtx, dir, asyncClient, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("IndexStep(canceled) = %v, want context.Canceled", err)
	}

	release, ok, _ := atomicfile.TakeAdvisoryLock(Path(dir)+".lock", false)
	if !ok {
		t.Fatalf("failed to acquire test lock for %s", dir)
	}
	if _, err := IndexContext(context.Background(), dir, asyncClient, nil); !errors.Is(err, ErrIndexBusy) {
		release()
		t.Fatalf("IndexContext(locked) = %v, want ErrIndexBusy", err)
	}
	release()

	regFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(regFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := EmbedIndex(filepath.Join(regFile, "index.db"), syncClient, nil); err == nil || errors.Is(err, ErrIndexBusy) {
		t.Fatalf("EmbedIndex under regular file = %v, want non-busy error", err)
	}

	dirLockDir := filepath.Join(t.TempDir(), "index.db")
	if err := os.MkdirAll(Path(dirLockDir)+".lock", 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := EmbedIndex(dirLockDir, syncClient, nil); err == nil || !strings.Contains(err.Error(), "lock embed sidecar") {
		t.Fatalf("EmbedIndex with directory lock = %v, want lock embed sidecar error", err)
	}
}
