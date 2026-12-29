package sources

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPiDesktopRead(t *testing.T) {
	root := isolateIngestioConformanceEnv(t)
	t.Setenv("DEJA_PI_DESKTOP_ROOT", filepath.Join(root, "sessions"))
	data, err := os.ReadFile("../../fixtures/registry/pi-desktop/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(PiDesktopRoot(), "session.jsonl")
	mustWriteFile(t, path, append(data, []byte("{\"type\":")...))
	mustWriteFile(t, filepath.Join(PiDesktopRoot(), "ignored.inflight.json"), data)
	mustWriteFile(t, filepath.Join(PiDesktopRoot(), "archive", "old.jsonl"), data)
	files := PiDesktopSessionFiles()
	if len(files) != 1 || files[0] != path {
		t.Fatalf("discovery: %v", files)
	}
	ss := LoadPiDesktop()
	if len(ss) != 1 || ss[0].ID != "session" {
		t.Fatalf("session: %#v", ss)
	}
	texts := make([]string, 0, len(ss[0].Messages))
	for _, m := range ss[0].Messages {
		texts = append(texts, m.Text)
	}
	got := strings.Join(texts, "\n")
	for _, needle := range []string{"Repair synthetic parser example", "Synthetic fix complete", "Synthetic compaction summary", "test result: passed", "go test ./..."} {
		if !strings.Contains(got, needle) {
			t.Errorf("missing %q in %s", needle, got)
		}
	}
	for _, needle := range []string{"IGNORE_", "Old superseded response"} {
		if strings.Contains(got, needle) {
			t.Errorf("unexpected %q in %s", needle, got)
		}
	}
}

func TestPiDesktopMetadata(t *testing.T) {
	if !SQLite3Available() {
		t.Skip("sqlite3 not installed")
	}
	root := isolateIngestioConformanceEnv(t)
	t.Setenv("PI_DESKTOP_DATA_DIR", root)
	data, err := os.ReadFile("../../fixtures/registry/pi-desktop/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(PiDesktopRoot(), "session.jsonl")
	mustWriteFile(t, p, data)
	db := filepath.Join(root, "pi.sqlite")
	run := func(sql string) {
		t.Helper()
		if out, sqlErr := exec.CommandContext(t.Context(), "sqlite3", db, sql).CombinedOutput(); sqlErr != nil {
			t.Fatalf("sqlite3: %v: %s", sqlErr, out)
		}
	}
	run("CREATE TABLE projects(id INTEGER PRIMARY KEY,path TEXT); CREATE TABLE sessions(id TEXT PRIMARY KEY,title TEXT,project_id INTEGER,deleted_at INTEGER); INSERT INTO projects VALUES(1,'/work/demo'); INSERT INTO sessions VALUES('session','Demo',1,NULL),('other','Other',1,NULL);")
	parse := func() {
		t.Helper()
		ss, parseErr := ParsePiDesktopFile(p)
		if parseErr != nil || len(ss) != 1 || ss[0].Project != "work/demo" {
			t.Fatalf("parse metadata: %#v %v", ss, parseErr)
		}
	}
	parse()
	size, stamp := piDesktopSidecar(p)
	run("UPDATE sessions SET title='Different' WHERE id='other';")
	if n, m := piDesktopSidecar(p); n != size || m != stamp {
		t.Fatal("unrelated session invalidated metadata")
	}
	run("UPDATE sessions SET title='Renamed' WHERE id='session';")
	if n, m := piDesktopSidecar(p); n == size && m == stamp {
		t.Fatal("renamed session did not invalidate")
	}
	ss, err := ParsePiDesktopFile(p)
	if err != nil || len(ss) != 1 || ss[0].Title != "Renamed" {
		t.Fatalf("renamed: %#v %v", ss, err)
	}
	run("UPDATE sessions SET deleted_at=1 WHERE id='session';")
	if ss, err := ParsePiDesktopFile(p); err != nil || len(ss) != 0 {
		t.Fatalf("deleted: %#v %v", ss, err)
	}
}

func BenchmarkPiDesktopMetadata(b *testing.B) {
	root := b.TempDir()
	b.Setenv("HOME", root)
	b.Setenv("USERPROFILE", root)
	b.Setenv("PI_DESKTOP_DATA_DIR", root)
	b.Setenv("DEJA_PI_DESKTOP_ROOT", "")
	if !SQLite3Available() {
		b.Skip("sqlite3 not installed")
	}
	db := filepath.Join(root, "pi.sqlite")
	query := "SELECT json_object('ID',s.id,'Title',s.title,'Cwd',coalesce(p.path,''),'Deleted',s.deleted_at IS NOT NULL) FROM sessions s LEFT JOIN projects p ON s.project_id=p.id"
	create := "CREATE TABLE projects(id INTEGER PRIMARY KEY,path TEXT); CREATE TABLE sessions(id TEXT PRIMARY KEY,title TEXT,project_id INTEGER,deleted_at INTEGER); INSERT INTO projects VALUES(1,'/work/demo'); WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<1000) INSERT INTO sessions SELECT printf('session%d',i),'Demo',1,NULL FROM n;"
	if out, err := exec.CommandContext(b.Context(), "sqlite3", db, create).CombinedOutput(); err != nil {
		b.Fatalf("sqlite3: %v %s", err, out)
	}
	p := filepath.Join(root, "sessions", "session1.jsonl")
	if piDesktopMetadata(p).Cwd != "/work/demo" {
		b.Fatal("metadata unavailable")
	}
	b.Run("cached", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			if piDesktopMetadata(p).Cwd == "" {
				b.Fatal("metadata absent")
			}
		}
	})
	b.Run("direct_per_session", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			if _, err := sqliteOutput(db, query+" WHERE s.id='session1'"); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkPiDesktopAbsent(b *testing.B) {
	root := b.TempDir()
	b.Setenv("HOME", root)
	b.Setenv("USERPROFILE", root)
	b.Setenv("PI_DESKTOP_DATA_DIR", "")
	b.Setenv("DEJA_PI_DESKTOP_ROOT", "")
	b.ReportAllocs()
	for range b.N {
		if len(PiDesktopSessionFiles()) != 0 {
			b.Fatal("unexpected transcripts")
		}
	}
}

func TestPiDesktopSwitchesAndLongRow(t *testing.T) {
	root := isolateIngestioConformanceEnv(t)
	t.Setenv("PI_DESKTOP_DATA_DIR", root)
	t.Setenv("DEJA_INDEX_TOOL_OUTPUT", "0")
	t.Setenv("DEJA_INCLUDE_SUBAGENTS", "0")
	header := `{"type":"session","schema":2,"sessionId":"large","createdAt":"2026-12-01T09:00:00Z"}` + "\n"
	long := `{"type":"message","id":"m1","role":"assistant","createdAt":"2026-12-01T09:00:01Z","blocks":[{"type":"thinking","text":"` + strings.Repeat("secret", 300000) + `"},{"type":"text","text":"visible answer"}],"meta":{"providerReplay":{"payload":"` + strings.Repeat("opaque", 300000) + `"}}}` + "\n"
	tool := `{"type":"message","id":"m2","role":"tool","createdAt":"2026-12-01T09:00:02Z","toolName":"Bash","blocks":[{"type":"tool_call","callId":"c1","arguments":{"command":"go test"},"result":{"text":"IGNORED_OUTPUT","details":{"exitCode":0}}}]}` + "\n"
	child := `{"type":"message","id":"m3","role":"assistant","createdAt":"2026-12-01T09:00:03Z","blocks":[{"type":"text","text":"IGNORED_CHILD"}],"meta":{"parentToolCallId":"delegate-1"}}` + "\n"
	p := filepath.Join(PiDesktopRoot(), "large.jsonl")
	mustWriteFile(t, p, []byte(header+long+tool+child))
	ss, err := ParsePiDesktopFile(p)
	if err != nil || len(ss) != 1 {
		t.Fatalf("parse large: %v, %d", err, len(ss))
	}
	texts := make([]string, 0, len(ss[0].Messages))
	for _, m := range ss[0].Messages {
		texts = append(texts, m.Text)
	}
	got := strings.Join(texts, "\n")
	if !strings.Contains(got, "visible answer") || !strings.Contains(got, "go test") || strings.Contains(got, "secret") || strings.Contains(got, "opaque") || strings.Contains(got, "IGNORED_") {
		t.Fatal("long row or switches not honoured")
	}
}

func TestPiDesktopBoundedCompactionPlan(t *testing.T) {
	root := isolateIngestioConformanceEnv(t)
	t.Setenv("DEJA_PI_DESKTOP_ROOT", filepath.Join(root, "sessions"))
	p := filepath.Join(PiDesktopRoot(), "session.jsonl")
	data, err := os.ReadFile("../../fixtures/registry/pi-desktop/session.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	mustWriteFile(t, p, data)
	got, stats := compactionCandidatesByIDObserved("pi-desktop", "session")
	if len(got) != 1 || got[0].path != p || stats.DirEntries != 0 || stats.ProbeBytes != 0 {
		t.Fatalf("lookup=%#v stats=%#v", got, stats)
	}
	if got, _ := compactionCandidatesByIDObserved("pi-desktop", "../session"); len(got) != 0 {
		t.Fatalf("unexpected path traversal match")
	}
}

func TestPiDesktopLegacySchema(t *testing.T) {
	root := isolateIngestioConformanceEnv(t)
	t.Setenv("DEJA_PI_DESKTOP_ROOT", filepath.Join(root, "sessions"))
	data, err := os.ReadFile("../../fixtures/registry/pi-desktop/legacy.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(PiDesktopRoot(), "legacy.jsonl")
	mustWriteFile(t, p, data)
	ss, err := ParsePiDesktopFile(p)
	if err != nil || len(ss) != 1 || ss[0].ID != "legacy" || len(ss[0].Messages) != 2 {
		t.Fatalf("legacy parse: %#v %v", ss, err)
	}
	if ss[0].Messages[0].Text != "Synthetic legacy question" || ss[0].Messages[1].Text != "Synthetic legacy response" {
		t.Fatal("legacy block ordering or visible text not preserved")
	}
	candidates, stats := compactionCandidatesByIDObserved("pi-desktop", "legacy")
	if len(candidates) != 1 || candidates[0].path != p || stats.DirEntries != 0 || stats.ProbeBytes != 0 {
		t.Fatalf("legacy direct lookup: %#v stats=%#v", candidates, stats)
	}
	tr, err := ReadCompactionSession("pi-desktop", "legacy", "", "")
	if err != nil || tr.Session.ID != "legacy" || len(tr.Session.Messages) != 2 {
		t.Fatalf("legacy bounded capture: %#v %v", tr, err)
	}
	// Do not treat unsupported future headers or headerless rows as legacy.
	for _, bad := range []string{
		strings.Replace(string(data), `"schema":1`, `"schema":999`, 1),
		strings.SplitN(string(data), "\n", 2)[1],
	} {
		mustWriteFile(t, p, []byte(bad))
		if ss, err := ParsePiDesktopFile(p); err != nil || len(ss) != 0 {
			t.Fatalf("unsupported input accepted: %#v %v", ss, err)
		}
	}
}
