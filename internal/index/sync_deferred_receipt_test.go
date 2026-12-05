package index

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestExportDeferredReceiptAndCommit(t *testing.T) {
	tmp := t.TempDir()
	claudeRoot := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	dir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", dir)
	proj := filepath.Join(claudeRoot, "-tmp-x")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"user","sessionId":"s1","timestamp":"2026-01-02T03:04:05Z","message":{"role":"user","content":"deferred receipt needle"}}` + "\n"
	if err := os.WriteFile(filepath.Join(proj, "s1.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(tmp, "out1")
	n, err := ExportDeferredReceipt(dir, out, "peer-a", false, false)
	if err != nil || n != 1 {
		t.Fatalf("ExportDeferredReceipt = %d, %v; want 1, nil", n, err)
	}
	receiptPath := filepath.Join(out, ".deja-export-receipt.json")
	info, err := os.Stat(receiptPath)
	if err != nil {
		t.Fatalf("expected receipt file %s: %v", receiptPath, err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("receipt file mode = %o, want 0600", info.Mode().Perm())
	}

	n2, err := ExportTo(dir, filepath.Join(tmp, "out2"), "peer-a")
	if err != nil || n2 != 1 {
		t.Fatalf("pre-ack ExportTo = %d, %v; want 1, nil (watermark must not advance before ack)", n2, err)
	}

	out3 := filepath.Join(tmp, "out3")
	n3, err := ExportDeferredReceipt(dir, out3, "peer-b", false, false)
	if err != nil || n3 != 1 {
		t.Fatalf("ExportDeferredReceipt(peer-b) = %d, %v; want 1, nil", n3, err)
	}
	if err := CommitExportReceipt(dir, out3); err != nil {
		t.Fatalf("CommitExportReceipt: %v", err)
	}
	if _, err := os.Stat(filepath.Join(out3, ".deja-export-receipt.json")); !os.IsNotExist(err) {
		t.Fatalf("expected receipt file to be removed after commit, stat err = %v", err)
	}

	// Missing receipt (e.g., 0-record export) must be a clean no-op.
	if err := CommitExportReceipt(dir, out3); err != nil {
		t.Fatalf("CommitExportReceipt on missing receipt: %v", err)
	}

	older := line + `{"type":"user","sessionId":"s1","timestamp":"2026-01-01T00:00:00Z","message":{"role":"user","content":"older than receipt watermark"}}` + "\n"
	if err := os.WriteFile(filepath.Join(proj, "s1.jsonl"), []byte(older), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	n4, err := ExportTo(dir, filepath.Join(tmp, "out4"), "peer-b")
	if err != nil {
		t.Fatal(err)
	}
	if n4 > 1 {
		t.Fatalf("post-ack ExportTo = %d; watermark was not committed (older record resent)", n4)
	}
}
