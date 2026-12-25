package index

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/vshulcz/deja-vu/internal/query"
)

func TestClaudeProfileSymlinkSharedTranscripts(t *testing.T) {
	tmp := parityEnv(t, nil)
	t.Setenv("DEJA_CLAUDE_ROOT", "")
	t.Setenv("DEJA_STORES", "claude")
	t.Setenv("DEJA_HOME_ROOTS", "")
	t.Setenv("CLAUDE_CODE_PROJECT_DIR_NAME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(tmp, "profile-a"))
	t.Setenv("DEJA_CLAUDE_HISTORY_FILE", filepath.Join(tmp, "absent-history.jsonl"))
	t.Setenv("USERPROFILE", filepath.Join(tmp, "home"))
	t.Setenv("DEJA_CLAUDE_MEM_DB", filepath.Join(tmp, "absent-mem.db"))
	t.Setenv("DEJA_XCODE_CLAUDE_ROOT", filepath.Join(tmp, "absent-xcode"))
	t.Setenv("DEJA_CC_MIRROR_ROOT", filepath.Join(tmp, "absent-mirror"))
	store := filepath.Join(tmp, "shared")
	const total = 300
	for i := range total {
		id := fmt.Sprintf("shared-%d", i)
		write(t, filepath.Join(store, "-project", id+".jsonl"), claudeNoCWDMessages(id, "2026-03-01T10:00:00Z", "user", fmt.Sprintf("%q", fmt.Sprintf("shared needle%04d %s", i, id))))
	}
	for _, profile := range []string{"profile-a", "profile-b"} {
		dir := filepath.Join(tmp, profile)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(store, filepath.Join(dir, "projects")); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("creating directory symlink: %v", err)
			}
			t.Fatal(err)
		}
	}
	indexDir := filepath.Join(tmp, "index")
	indexPass(t, indexDir)
	t.Logf("A initial reads=%d", lastIngestFiles.Load())
	if got := lastIngestFiles.Load(); got != total {
		t.Fatalf("initial reads=%d, want %d", got, total)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(tmp, "profile-b"))
	lastIngestFiles.Store(0) // A fresh no-op does not enter an ingest pass.
	indexPass(t, indexDir)
	t.Logf("B unchanged reads=%d", lastIngestFiles.Load())
	m, err := readManifest(indexDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("B manifest files=%d, sessions=%d", len(m.Files), len(m.Sessions))
	if len(m.Files) != total || len(m.Sessions) != total {
		t.Errorf("shared manifests=%d, sessions=%d; want %d each", len(m.Files), len(m.Sessions), total)
	}
	if got := lastIngestFiles.Load(); got != 0 {
		t.Errorf("unchanged shared files reread=%d, want 0", got)
	}
	res, err := SearchDetailed(indexDir, query.Options{Query: "needle0001", All: true})
	if err != nil || len(res.Sessions) != 1 || res.Sessions[0].ID != "shared-1" {
		t.Fatalf("shared recall len=%d err=%v", len(res.Sessions), err)
	}
	appendTo(t, filepath.Join(store, "-project", "shared-1.jsonl"), claudeNoCWDMessages("shared-1", "2026-03-01T10:01:00Z", "assistant", `"new tail witness"`))
	indexPass(t, indexDir)
	if got := lastIngestFiles.Load(); got != 1 {
		t.Errorf("append reads=%d, want 1", got)
	}
	s, ok, err := FindByIdentity(indexDir, "claude", "shared-1")
	if err != nil || !ok || len(s.Messages) != 2 {
		t.Fatalf("append did not preserve both turns once: session=%#v err=%v", s, err)
	}
	matchesRebuild(t, indexDir, "claude", "shared-1")
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(tmp, "profile-c"))
	write(t, filepath.Join(tmp, "profile-c", "projects", "-other", "distinct.jsonl"), claudeNoCWDMessages("distinct", "2026-03-01T11:00:00Z", "user", `"distinct root witness"`))
	indexPass(t, indexDir)
	if got := lastIngestFiles.Load(); got != 1 {
		t.Errorf("distinct project reads=%d, want 1", got)
	}
	if _, found, err := FindByIdentity(indexDir, "claude", "distinct"); err != nil || !found {
		t.Fatalf("distinct root was collapsed: found=%v err=%v", found, err)
	}
}
