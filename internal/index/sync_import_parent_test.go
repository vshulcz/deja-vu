package index

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestImportPreservesParentID(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, filepath.Join(tmp, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(tmp, "claude"))
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(tmp, "notes.jsonl"))

	rec := SyncRecord{
		Harness:   "claude",
		SessionID: "child-1",
		Parent:    "parent-1",
		Kind:      "subagent",
		Project:   "work/app",
		Role:      "user",
		Text:      "child task spawned by parent",
		Time:      time.Date(2026, 7, 20, 10, 0, 0, 0, time.UTC),
	}
	batch := filepath.Join(tmp, "batch")
	if err := os.MkdirAll(batch, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if wErr := os.WriteFile(filepath.Join(batch, "deja-sync.jsonl"), append(raw, '\n'), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	dir := filepath.Join(tmp, "index.db")
	if _, impErr := Import(dir, batch); impErr != nil {
		t.Fatalf("Import: %v", impErr)
	}
	metas, err := AllMeta(dir)
	if err != nil {
		t.Fatalf("AllMeta: %v", err)
	}
	wantParent := ImportedSessionID("claude", "parent-1")
	var found bool
	for _, m := range metas {
		if m.OrigID == "child-1" {
			found = true
			if m.Parent != wantParent {
				t.Fatalf("meta.Parent = %q, want %q", m.Parent, wantParent)
			}
			if m.ParentKey() != "claude:"+wantParent {
				t.Fatalf("meta.ParentKey() = %q, want %q", m.ParentKey(), "claude:"+wantParent)
			}
		}
	}
	if !found {
		t.Fatalf("imported child-1 session not found in %d metas", len(metas))
	}
}
