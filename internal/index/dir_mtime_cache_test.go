package index

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/query"
)

func writeClaudeJSONL(t *testing.T, dir, sid, text string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, sid+".jsonl")
	body := fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":"2026-08-01T10:00:00Z","message":{"role":"user","content":%q}}`+"\n"+
		`{"type":"assistant","sessionId":%q,"timestamp":"2026-08-01T10:00:01Z","message":{"role":"assistant","content":[{"type":"text","text":"ok"}]}}`+"\n",
		sid, text, sid)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func chtimesAll(t *testing.T, when time.Time, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if err := os.Chtimes(p, when, when); err != nil {
			t.Fatalf("chtimes %s: %v", p, err)
		}
	}
}

func setupDirMTimeEnv(t *testing.T) (tmp, claudeRoot, idxDir string) {
	t.Helper()
	tmp = t.TempDir()
	setHome(t, filepath.Join(tmp, "home"))
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	claudeRoot = filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	t.Setenv("DEJA_CODEX_ROOT", filepath.Join(tmp, "codex"))
	t.Setenv("DEJA_OPENCODE_DB", filepath.Join(tmp, "opencode.db"))
	idxDir = filepath.Join(tmp, "index.db")
	return tmp, claudeRoot, idxDir
}

func pinWalkNow(t *testing.T, now time.Time) {
	t.Helper()
	prev := walkNow
	walkNow = func() time.Time { return now }
	t.Cleanup(func() { walkNow = prev })
}

func TestColdDirMTimeCacheSkipsListingAndSurvivesAppend(t *testing.T) {
	_, claudeRoot, idxDir := setupDirMTimeEnv(t)
	now := time.Now().Truncate(time.Second)
	coldTime := now.Add(-48 * time.Hour)
	pinWalkNow(t, now)

	coldProj := filepath.Join(claudeRoot, "-Users-alex-cold")
	coldFile := writeClaudeJSONL(t, coldProj, "cold-1", "cold session text")
	chtimesAll(t, coldTime, coldFile, coldProj, claudeRoot)

	if err := Ensure(idxDir, "", true, nil); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	m, err := readManifest(idxDir)
	if err != nil {
		t.Fatalf("readManifest: %v", err)
	}
	if m.Dirs[coldProj] == 0 {
		t.Fatalf("manifest missing cold dir %s: %+v", coldProj, m.Dirs)
	}

	coldDirSkips.Store(0)
	stale, _, _, err := walkForSearchStale(idxDir, query.Options{}, nil)
	if err != nil || stale {
		t.Fatalf("walkForSearchStale = (stale=%v, err=%v), want (false, nil)", stale, err)
	}
	if coldDirSkips.Load() == 0 {
		t.Fatal("expected cold directory walk skip on fresh staleness check")
	}

	// Add a separate hot project; appending it must keep coldProj cached in m.Dirs.
	hotProj := filepath.Join(claudeRoot, "-Users-alex-hot")
	hotFile := writeClaudeJSONL(t, hotProj, "hot-1", "hot session text")
	hotTime := now.Add(-5 * time.Minute)
	chtimesAll(t, hotTime, hotFile, hotProj)

	stale, _, _, err = walkForSearchStale(idxDir, query.Options{}, nil)
	if err != nil || stale {
		t.Fatalf("walkForSearchStale after hot add = (stale=%v, err=%v), want (false, nil)", stale, err)
	}
	m2, err := readManifest(idxDir)
	if err != nil {
		t.Fatalf("readManifest after append: %v", err)
	}
	if m2.Dirs[coldProj] == 0 || m2.Dirs[hotProj] == 0 {
		t.Fatalf("m2.Dirs lost entries: cold=%d hot=%d", m2.Dirs[coldProj], m2.Dirs[hotProj])
	}
	if _, ok := m2.Sessions["claude:cold-1"]; !ok {
		t.Fatal("missing claude:cold-1 after append")
	}
	if _, ok := m2.Sessions["claude:hot-1"]; !ok {
		t.Fatal("missing claude:hot-1 after append")
	}

	// With hotProj active, coldProj sibling must still skip listing.
	coldDirSkips.Store(0)
	stale, _, _, err = walkForSearchStale(idxDir, query.Options{}, nil)
	if err != nil || stale {
		t.Fatalf("second walkForSearchStale = (stale=%v, err=%v), want (false, nil)", stale, err)
	}
	if coldDirSkips.Load() == 0 {
		t.Fatal("expected cold sibling dir to stay skipped while hot sibling is active")
	}
}

func TestColdDirMTimeCacheFindsAppendToExistingTranscript(t *testing.T) {
	_, root, dir := setupDirMTimeEnv(t)
	now := time.Now().Truncate(time.Second)
	pinWalkNow(t, now)
	cold := now.Add(-48 * time.Hour)
	project := filepath.Join(root, "-Users-alex-cold")
	path := writeClaudeJSONL(t, project, "cold-1", "original turn")
	chtimesAll(t, cold, path, project, root)
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	appendTo(t, path, claudeLine("cold-1", "2026-08-01T10:05:00Z", "resumed quartz"))
	chtimesAll(t, cold, project, root)
	coldDirSkips.Store(0)
	opts := query.Options{Query: "quartz"}
	if stale, _, _, err := walkForSearchStale(dir, opts, nil); err != nil || stale {
		t.Fatalf("walk after append: stale=%v err=%v", stale, err)
	}
	if coldDirSkips.Load() == 0 {
		t.Fatal("expected the cold directory listing to be reused")
	}
	got, err := Search(dir, opts)
	if err != nil || len(got) != 1 {
		t.Fatalf("search for appended turn: got %d sessions, err=%v, want 1", len(got), err)
	}
	if got[0].ID != "cold-1" {
		t.Fatalf("appended turn found in %q, want cold-1", got[0].ID)
	}
}

func TestColdDirMTimeCacheInvalidatesOnGrandchildChange(t *testing.T) {
	_, claudeRoot, idxDir := setupDirMTimeEnv(t)
	now := time.Now().Truncate(time.Second)
	coldTime := now.Add(-48 * time.Hour)
	pinWalkNow(t, now)

	child := filepath.Join(claudeRoot, "-Users-alex-child")
	empty := filepath.Join(claudeRoot, "-Users-alex-empty")
	childFile := writeClaudeJSONL(t, child, "c1", "original child message")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	chtimesAll(t, coldTime, childFile, child, empty, claudeRoot)

	if err := Ensure(idxDir, "", true, nil); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	coldDirSkips.Store(0)
	if stale, _, _, err := walkForSearchStale(idxDir, query.Options{}, nil); err != nil || stale {
		t.Fatalf("warm walkForSearchStale = (stale=%v, err=%v)", stale, err)
	}
	if coldDirSkips.Load() == 0 {
		t.Fatal("expected cold tree skip before grandchild mutation")
	}

	// Create a file inside the initially empty grandchild dir while restoring parent mtime.
	newFile := writeClaudeJSONL(t, empty, "e1", "brand new grandchild message")
	chtimesAll(t, coldTime, newFile)
	chtimesAll(t, coldTime, claudeRoot)
	chtimesAll(t, coldTime.Add(time.Minute), empty)

	stale, _, _, err := walkForSearchStale(idxDir, query.Options{}, nil)
	if err != nil || stale {
		t.Fatalf("walkForSearchStale after grandchild create = (stale=%v, err=%v)", stale, err)
	}
	m2, err := readManifest(idxDir)
	if err != nil {
		t.Fatalf("readManifest: %v", err)
	}
	if _, ok := m2.Sessions["claude:e1"]; !ok {
		t.Fatalf("grandchild session claude:e1 was missed despite empty dir mtime bump")
	}

	// Re-cool tree, then atomically replace child/c1.jsonl while restoring parent mtime.
	chtimesAll(t, coldTime, newFile, empty, claudeRoot)
	if err = Ensure(idxDir, "", true, nil); err != nil {
		t.Fatalf("Ensure after cool: %v", err)
	}
	tmpFile := childFile + ".tmp"
	replaced := `{"type":"user","sessionId":"c1","timestamp":"2026-08-01T10:00:00Z","message":{"role":"user","content":"replaced child message with extra bytes"}}` + "\n" +
		`{"type":"assistant","sessionId":"c1","timestamp":"2026-08-01T10:00:02Z","message":{"role":"assistant","content":[{"type":"text","text":"updated"}]}}` + "\n"
	if err = os.WriteFile(tmpFile, []byte(replaced), 0o644); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(tmpFile, childFile); err != nil {
		t.Fatal(err)
	}
	chtimesAll(t, coldTime, childFile, claudeRoot)
	chtimesAll(t, coldTime.Add(2*time.Minute), child)

	stale, _, _, err = walkForSearchStale(idxDir, query.Options{}, nil)
	if err != nil {
		t.Fatalf("walkForSearchStale after atomic replace: %v", err)
	}
	if !stale {
		t.Fatal("expected atomic replacement in cold grandchild to trigger stale/reindex")
	}
}

func TestColdDirMTimeCacheNeverSkipsActiveOrSQLiteDirs(t *testing.T) {
	tmp, claudeRoot, idxDir := setupDirMTimeEnv(t)
	now := time.Now().Truncate(time.Second)
	coldTime := now.Add(-48 * time.Hour)
	pinWalkNow(t, now)

	activeProj := filepath.Join(claudeRoot, "-Users-alex-active")
	activeFile := writeClaudeJSONL(t, activeProj, "act-1", "initial turn")
	activeTime := now.Add(-1 * time.Hour)
	chtimesAll(t, activeTime, activeFile, activeProj, claudeRoot)

	if err := Ensure(idxDir, "", true, nil); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	// Append in place without changing activeProj's mtime.
	f, err := os.OpenFile(activeFile, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString(`{"type":"user","sessionId":"act-1","timestamp":"2026-08-01T10:05:00Z","message":{"role":"user","content":"appended turn"}}` + "\n"); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	chtimesAll(t, activeTime, activeProj, claudeRoot)

	coldDirSkips.Store(0)
	stale, _, _, err := walkForSearchStale(idxDir, query.Options{}, nil)
	if err != nil || stale {
		t.Fatalf("walkForSearchStale on active append = (stale=%v, err=%v)", stale, err)
	}
	if coldDirSkips.Load() != 0 {
		t.Fatalf("active directory was skipped (%d times)", coldDirSkips.Load())
	}
	m, err := readManifest(idxDir)
	if err != nil {
		t.Fatalf("readManifest: %v", err)
	}
	fi, err := os.Stat(activeFile)
	if err != nil {
		t.Fatal(err)
	}
	if m.Files[activeFile].Size != fi.Size() {
		t.Fatalf("manifest size = %d, want %d after in-place append", m.Files[activeFile].Size, fi.Size())
	}

	// SQLite/WAL-backed entries must mark their parent dirs ineligible even when old.
	dbDir := filepath.Join(tmp, "sqlite-store")
	dbPath := filepath.Join(dbDir, "store.sqlite")
	if err := os.MkdirAll(dbDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbPath, []byte("sqlite"), 0o644); err != nil {
		t.Fatal(err)
	}
	chtimesAll(t, coldTime, dbPath, dbDir)
	old := map[string]FileState{
		dbPath: {Path: dbPath, Size: 6, MTime: coldTime.UnixNano(), WALMTime: coldTime.UnixNano()},
	}
	oldDirs := map[string]int64{
		dbDir: coldTime.UnixNano(),
	}
	coldDirSkips.Store(0)
	_ = currentFilesReusingDirs("", old, oldDirs, nil, nil, now)
	if coldDirSkips.Load() != 0 {
		t.Fatalf("sqlite/wal directory was skipped (%d times)", coldDirSkips.Load())
	}
}

func TestColdDirMTimeCacheInvalidatesOnChmod(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permission mode bits are not enforced for root or Windows")
	}
	_, claudeRoot, idxDir := setupDirMTimeEnv(t)
	now := time.Now().Truncate(time.Second)
	coldTime := now.Add(-48 * time.Hour)
	pinWalkNow(t, now)

	coldProj := filepath.Join(claudeRoot, "-Users-alex-perm")
	coldFile := writeClaudeJSONL(t, coldProj, "perm-1", "permission test")
	chtimesAll(t, coldTime, coldFile, coldProj, claudeRoot)

	if err := Ensure(idxDir, "", true, nil); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(coldProj, 0o755) })

	for _, mode := range []os.FileMode{0o000, 0o400} {
		if err := os.Chmod(coldProj, mode); err != nil {
			t.Fatal(err)
		}
		chtimesAll(t, coldTime, claudeRoot)

		coldDirSkips.Store(0)
		stale, _, _, err := walkForSearchStale(idxDir, query.Options{}, nil)
		if err != nil {
			t.Fatalf("mode %04o walkForSearchStale: %v", mode, err)
		}
		if coldDirSkips.Load() != 0 {
			t.Fatalf("mode %04o skipped locked directory %s", mode, coldProj)
		}
		if !stale && len(walkFailed()) == 0 {
			t.Fatalf("mode %04o did not surface walk failure or stale state", mode)
		}

		if err = os.Chmod(coldProj, 0o755); err != nil {
			t.Fatal(err)
		}
		chtimesAll(t, coldTime, coldProj, claudeRoot)
		if err = Ensure(idxDir, "", true, nil); err != nil {
			t.Fatalf("Ensure after restore from %04o: %v", mode, err)
		}
		m, err := readManifest(idxDir)
		if err != nil {
			t.Fatal(err)
		}
		if m.IngestFiles[coldProj].Error != "" {
			t.Fatalf("mode %04o left stale walk error after restore: %+v", mode, m.IngestFiles[coldProj])
		}
	}
}

func TestColdDirMTimeCacheInvalidatesOnRemoveAll(t *testing.T) {
	_, claudeRoot, idxDir := setupDirMTimeEnv(t)
	now := time.Now().Truncate(time.Second)
	coldTime := now.Add(-48 * time.Hour)
	pinWalkNow(t, now)

	delProj := filepath.Join(claudeRoot, "-Users-alex-del")
	keepProj := filepath.Join(claudeRoot, "-Users-alex-keep")
	delFile := writeClaudeJSONL(t, delProj, "del-1", "deleted session")
	keepFile := writeClaudeJSONL(t, keepProj, "keep-1", "kept session")
	chtimesAll(t, coldTime, delFile, delProj, keepFile, keepProj, claudeRoot)

	if err := Ensure(idxDir, "", true, nil); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	if err := os.RemoveAll(delProj); err != nil {
		t.Fatal(err)
	}
	// Restore parent mtime to prove childDirsUnder catches the deleted directory.
	chtimesAll(t, coldTime, claudeRoot)

	stale, _, _, err := walkForSearchStale(idxDir, query.Options{}, nil)
	if err != nil {
		t.Fatalf("walkForSearchStale after RemoveAll: %v", err)
	}
	if !stale {
		t.Fatal("expected deleted cold directory to invalidate cache and report stale")
	}
	if err = Ensure(idxDir, "", false, nil); err != nil {
		t.Fatalf("Ensure after RemoveAll: %v", err)
	}
	m, err := readManifest(idxDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, stillCached := m.Dirs[delProj]; stillCached {
		t.Fatalf("deleted directory %s still present in m.Dirs", delProj)
	}
	if st, stillInFiles := m.Files[delFile]; stillInFiles {
		t.Fatalf("deleted directory file %s still present in m.Files: %+v", delFile, st)
	}
	if _, stillSession := m.Sessions["claude:del-1"]; stillSession {
		t.Fatal("deleted directory session claude:del-1 still present in m.Sessions")
	}
	if m.Dirs[keepProj] == 0 {
		t.Fatalf("live sibling directory %s missing from m.Dirs", keepProj)
	}
	if _, ok := m.Sessions["claude:keep-1"]; !ok {
		t.Fatal("live sibling session claude:keep-1 missing from m.Sessions")
	}
}
