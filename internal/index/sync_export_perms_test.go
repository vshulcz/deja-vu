package index

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSyncExportWritesBatchFilesWith0600Mode(t *testing.T) {
	tmp := t.TempDir()
	claudeRoot := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	dir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", dir)

	proj := filepath.Join(claudeRoot, "-tmp-proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"user","sessionId":"s-perm","timestamp":"2026-01-02T03:04:05Z","message":{"role":"user","content":"export file permission needle"}}` + "\n"
	if err := os.WriteFile(filepath.Join(proj, "s-perm.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(tmp, "out")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	n, err := Export(dir, out)
	if err != nil || n != 1 {
		t.Fatalf("Export = %d, %v; want 1, nil", n, err)
	}
	batches, err := filepath.Glob(filepath.Join(out, "deja-sync-*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if len(batches) == 0 {
		t.Fatal("expected at least one deja-sync-*.jsonl batch file")
	}
	for _, b := range batches {
		info, err := os.Stat(b)
		if err != nil {
			t.Fatalf("stat %s: %v", b, err)
		}
		if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %o, want 0600", filepath.Base(b), info.Mode().Perm())
		}
	}
}
