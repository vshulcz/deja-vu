package index

import (
	"os"
	"path/filepath"
	"testing"
)

func TestExportDeferredReceiptAndCommitEdgeBranches(t *testing.T) {
	t.Run("export error on invalid index dir", func(t *testing.T) {
		tmp := t.TempDir()
		badIndex := filepath.Join(tmp, "index-file")
		if err := os.WriteFile(badIndex, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ExportDeferredReceipt(badIndex, filepath.Join(tmp, "out1"), "laptop", false, false); err == nil {
			t.Fatal("ExportDeferredReceipt on regular-file index unexpectedly succeeded")
		}
	})

	t.Run("receipt write failure and commit validation", func(t *testing.T) {
		dir, tmp := syncPeerIndex(t, msgLine("2026-01-02T03:04:05Z", "receipt branch coverage"))

		badOut := filepath.Join(tmp, "not-a-dir")
		if err := os.WriteFile(badOut, []byte("file"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ExportDeferredReceipt(dir, badOut, "laptop", false, false); err == nil {
			t.Fatal("ExportDeferredReceipt into regular file unexpectedly succeeded")
		}

		goodOut := filepath.Join(tmp, "good-out")
		n, err := ExportDeferredReceipt(dir, goodOut, "laptop", false, false)
		if err != nil {
			t.Fatalf("ExportDeferredReceipt goodOut err = %v", err)
		}
		if n != 1 {
			t.Fatalf("ExportDeferredReceipt goodOut = %d, want 1", n)
		}

		if cerr := CommitExportReceipt("", filepath.Join(tmp, "no-such-batch")); cerr != nil {
			t.Fatalf("CommitExportReceipt missing receipt err = %v, want nil", cerr)
		}

		dirReceiptBatch := filepath.Join(tmp, "dir-receipt-batch")
		if mkErr := os.MkdirAll(filepath.Join(dirReceiptBatch, exportReceiptFile), 0o755); mkErr != nil {
			t.Fatal(mkErr)
		}
		if rerr := CommitExportReceipt(dir, dirReceiptBatch); rerr == nil {
			t.Fatal("CommitExportReceipt on directory receipt unexpectedly succeeded")
		}

		corruptBatch := filepath.Join(tmp, "corrupt-batch")
		if mkErr := os.MkdirAll(corruptBatch, 0o755); mkErr != nil {
			t.Fatal(mkErr)
		}
		if werr := os.WriteFile(filepath.Join(corruptBatch, exportReceiptFile), []byte("{bad"), 0o600); werr != nil {
			t.Fatal(werr)
		}
		if jerr := CommitExportReceipt(dir, corruptBatch); jerr == nil {
			t.Fatal("CommitExportReceipt on corrupt receipt unexpectedly succeeded")
		}

		badIndex := filepath.Join(tmp, "bad-commit-dir")
		if werr := os.WriteFile(badIndex, []byte("file"), 0o600); werr != nil {
			t.Fatal(werr)
		}
		if cerr := CommitExportReceipt(badIndex, goodOut); cerr == nil {
			t.Fatal("CommitExportReceipt into regular-file index unexpectedly succeeded")
		}

		if cerr := CommitExportReceipt(dir, goodOut); cerr != nil {
			t.Fatalf("CommitExportReceipt valid batch err = %v", cerr)
		}
		if _, statErr := os.Stat(filepath.Join(goodOut, exportReceiptFile)); !os.IsNotExist(statErr) {
			t.Fatalf("expected receipt file removed after CommitExportReceipt, statErr = %v", statErr)
		}

		nEmpty, errEmpty := ExportDeferredReceipt(dir, filepath.Join(tmp, "zero-out"), "laptop", false, false)
		if errEmpty != nil {
			t.Fatalf("ExportDeferredReceipt after watermark commit err = %v", errEmpty)
		}
		if nEmpty != 0 {
			t.Fatalf("ExportDeferredReceipt after watermark commit = %d, want 0", nEmpty)
		}
	})
}
