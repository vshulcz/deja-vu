package index

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

// Cursor IDE writes an agent conversation to state.vscdb and mirrors its turns
// to ~/.cursor/projects/<project>/agent-transcripts/<id>/<id>.jsonl under the
// same composer id. On macOS `.cursor/` also sorts ahead of
// `Library/Application Support/Cursor/`, so path order filed IDE chats under
// the JSONL mirror instead of the database. The database owns the row in both
// arrival orders, while two files of the same kind still report a collision.
func TestCursorDualStoreAttribution(t *testing.T) {
	const id = "82f43769-b2e9-40ba-9f08-50f20c46e64c"
	macDB := filepath.FromSlash("/Users/u/Library/Application Support/Cursor/User/globalStorage/state.vscdb")
	macJSONL := filepath.FromSlash("/Users/u/.cursor/projects/app/agent-transcripts/" + id + "/" + id + ".jsonl")
	linuxDB := filepath.FromSlash("/home/u/.config/Cursor/User/globalStorage/state.vscdb")
	linuxJSONL := filepath.FromSlash("/home/u/.cursor/projects/app/agent-transcripts/" + id + "/" + id + ".jsonl")
	otherJSONL := filepath.FromSlash("/home/u/.cursor/projects/other/agent-transcripts/" + id + "/" + id + ".jsonl")
	wsDB := filepath.FromSlash("/home/u/.config/Cursor/User/workspaceStorage/ws1/state.vscdb")

	for _, tc := range []struct {
		name         string
		heldPath     string
		arrivingPath string
		wantOwns     bool
		wantCollided bool
	}{
		{"macOS JSONL then DB", macJSONL, macDB, true, false},
		{"macOS DB then JSONL", macDB, macJSONL, false, false},
		{"Linux JSONL then DB", linuxJSONL, linuxDB, true, false},
		{"Linux DB then JSONL", linuxDB, linuxJSONL, false, false},
		{"two JSONLs still collide", linuxJSONL, otherJSONL, false, true},
		{"two state.vscdb stores still collide", linuxDB, wsDB, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			held := SessionMeta{Harness: "cursor", ID: id, Path: tc.heldPath}
			owns, collided := attributeSession(held, model.Session{Harness: "cursor", ID: id, Path: tc.arrivingPath})
			if owns != tc.wantOwns || collided != tc.wantCollided {
				t.Fatalf("attributeSession(%q, %q) = (owns=%v, collided=%v), want (owns=%v, collided=%v)",
					tc.heldPath, tc.arrivingPath, owns, collided, tc.wantOwns, tc.wantCollided)
			}
		})
	}
}

func isolateCursorDualStoreEnv(t *testing.T) (tmp, userRoot, cliRoot string) {
	t.Helper()
	tmp = t.TempDir()
	setHome(t, tmp)
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(tmp, "claude"))
	t.Setenv("DEJA_CODEX_ROOT", filepath.Join(tmp, "codex"))
	t.Setenv("DEJA_OPENCODE_DB", filepath.Join(tmp, "none-opencode.db"))
	t.Setenv("DEJA_GOOSE_DB", filepath.Join(tmp, "none-goose.db"))
	t.Setenv("DEJA_GOOSE_ROOT", filepath.Join(tmp, "goose"))
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(tmp, "notes.jsonl"))
	// Name the CLI root so it sorts ahead of the IDE User root, exercising
	// macOS's `.cursor/` < `Library/Application Support/Cursor/` order on
	// every platform.
	cliRoot = filepath.Join(tmp, "a-cursor-cli")
	userRoot = filepath.Join(tmp, "z-cursor-user")
	t.Setenv("DEJA_CURSOR_CLI_ROOT", cliRoot)
	t.Setenv("DEJA_CURSOR_ROOT", userRoot)
	t.Setenv("CURSOR_CONFIG_DIR", cliRoot)
	return tmp, userRoot, cliRoot
}

func cursorSession(t *testing.T, dir, id string) model.Session {
	t.Helper()
	s, ok, err := FindByIdentity(dir, "cursor", id)
	if err != nil || !ok {
		t.Fatalf("cursor:%s is not in the index: ok=%v err=%v", id, ok, err)
	}
	return s
}

// Cursor IDE writes each agent conversation to globalStorage/state.vscdb and
// mirrors its turns to agent-transcripts/<id>/<id>.jsonl under the same id.
// Both stores merge into one row owned by state.vscdb without reporting an id
// collision, on both a full rebuild and a later incremental append to the
// JSONL mirror.
func TestCursorIDEStoreAndTranscriptMirrorAreNotACollision(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI not available")
	}
	tmp, userRoot, cliRoot := isolateCursorDualStoreEnv(t)

	const id = "82f43769-b2e9-40ba-9f08-50f20c46e64c"
	globalDir := filepath.Join(userRoot, "globalStorage")
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(globalDir, "state.vscdb")
	sql := `create table cursorDiskKV (key text primary key, value text);
insert into cursorDiskKV values ('composerData:` + id + `', '{"composerId":"` + id + `","name":"cursor dual-store title","createdAt":1767268800000,"lastUpdatedAt":1767269100000}');
insert into cursorDiskKV values ('bubbleId:` + id + `:b1', '{"type":1,"text":"initial cursor database prompt","timestamp":1767268800000,"workspaceProjectDir":"/tmp/app"}');
insert into cursorDiskKV values ('bubbleId:` + id + `:b2', '{"type":2,"text":"initial cursor database reply","timestamp":1767269100000,"workspaceProjectDir":"/tmp/app"}');`
	if out, err := exec.CommandContext(t.Context(), "sqlite3", db, sql).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 seed: %v %s", err, out)
	}

	transcriptDir := filepath.Join(cliRoot, "projects", "tmp-app", "agent-transcripts", id)
	if err := os.MkdirAll(transcriptDir, 0o755); err != nil {
		t.Fatal(err)
	}
	jsonlPath := filepath.Join(transcriptDir, id+".jsonl")
	initialJSONL := `{"role":"user","message":{"content":[{"type":"text","text":"initial cursor database prompt"}]}}` + "\n" +
		`{"role":"assistant","message":{"content":[{"type":"text","text":"mirror jsonl extra note"}]}}` + "\n"
	if err := os.WriteFile(jsonlPath, []byte(initialJSONL), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(tmp, "index.db")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	s := cursorSession(t, dir, id)
	if !strings.HasSuffix(s.Path, "state.vscdb") {
		t.Errorf("rebuild filed row under %q, want state.vscdb", s.Path)
	}
	if s.Title != "cursor dual-store title" {
		t.Errorf("rebuild title = %q, want %q", s.Title, "cursor dual-store title")
	}
	if n := ReportCollisions(); n != 0 {
		t.Errorf("rebuild counted dual-store cursor session as %d id collision(s)", n)
	}
	if shared := HarnessSharedCounts(dir)["cursor"]; shared != 0 {
		t.Errorf("rebuild doctor reports %d shared cursor session(s)", shared)
	}

	// Appending to the JSONL mirror on an incremental pass must keep state.vscdb
	// as the owner and must not mark the row shared.
	f, openErr := os.OpenFile(jsonlPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if openErr != nil {
		t.Fatal(openErr)
	}
	_, writeErr := f.WriteString(`{"role":"user","message":{"content":[{"type":"text","text":"followup mirror turn"}]}}` + "\n")
	closeErr := f.Close()
	if writeErr != nil {
		t.Fatal(writeErr)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}

	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	s = cursorSession(t, dir, id)
	if !strings.HasSuffix(s.Path, "state.vscdb") {
		t.Errorf("incremental pass filed row under %q, want state.vscdb", s.Path)
	}
	if n := ReportCollisions(); n != 0 {
		t.Errorf("incremental pass counted dual-store cursor session as %d id collision(s)", n)
	}
	if shared := HarnessSharedCounts(dir)["cursor"]; shared != 0 {
		t.Errorf("incremental doctor reports %d shared cursor session(s)", shared)
	}
	var joined strings.Builder
	for _, m := range s.Messages {
		joined.WriteString(m.Text)
		joined.WriteByte('\n')
	}
	for _, want := range []string{"initial cursor database prompt", "mirror jsonl extra note", "followup mirror turn"} {
		if !strings.Contains(joined.String(), want) {
			t.Errorf("merged cursor session missing %q; messages:\n%s", want, joined.String())
		}
	}
}

// Two Cursor JSONL transcripts sharing an id without state.vscdb remain a real
// collision and must still be reported.
func TestTwoCursorTranscriptsUnderOneIDStillCollide(t *testing.T) {
	tmp, _, cliRoot := isolateCursorDualStoreEnv(t)
	const id = "92d5d45c-8a21-4984-b3ee-6d5a30e2fef9"
	for _, proj := range []string{"proj-a", "proj-b"} {
		d := filepath.Join(cliRoot, "projects", proj, "agent-transcripts", id)
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		line := `{"role":"user","message":{"content":[{"type":"text","text":"hello from ` + proj + `"}]}}` + "\n"
		if err := os.WriteFile(filepath.Join(d, id+".jsonl"), []byte(line), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	dir := filepath.Join(tmp, "index.db")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	if n := ReportCollisions(); n != 1 {
		t.Errorf("two cursor JSONL files reported %d collision(s), want 1", n)
	}
	if shared := HarnessSharedCounts(dir)["cursor"]; shared != 1 {
		t.Errorf("doctor reports %d shared cursor session(s), want 1", shared)
	}
}

// When state.vscdb lacks a workspace path (Project == "-"), moving ownership
// from the JSONL mirror to state.vscdb must preserve the mirror's project on
// both a rebuild and a reverse incremental handover (JSONL indexed first,
// state.vscdb arriving in a later pass), while ignoring empty-window copies.
func TestCursorDualStorePreservesProjectAcrossHandover(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI not available")
	}
	tmp, userRoot, cliRoot := isolateCursorDualStoreEnv(t)

	const id = "7b698904-c7ad-4e49-b762-26aa1f91011c"
	transcriptDir := filepath.Join(cliRoot, "projects", "work-osel", "agent-transcripts", id)
	if err := os.MkdirAll(transcriptDir, 0o755); err != nil {
		t.Fatal(err)
	}
	jsonlPath := filepath.Join(transcriptDir, id+".jsonl")
	line := `{"role":"user","message":{"content":[{"type":"text","text":"mirror prompt before db arrives"}]}}` + "\n"
	if err := os.WriteFile(jsonlPath, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}

	// Pass 1: only the JSONL mirror exists.
	dir := filepath.Join(tmp, "index.db")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	s := cursorSession(t, dir, id)
	wantProject := s.Project
	if wantProject == "" || wantProject == "-" {
		t.Fatalf("pass 1 expected real project from JSONL mirror, got %q", wantProject)
	}

	// Pass 2: state.vscdb arrives with no workspaceProjectDir or workspaceIdentifier.
	globalDir := filepath.Join(userRoot, "globalStorage")
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(globalDir, "state.vscdb")
	sql := `create table cursorDiskKV (key text primary key, value text);
insert into cursorDiskKV values ('composerData:` + id + `', '{"composerId":"` + id + `","name":"handover title","createdAt":1767268800000,"lastUpdatedAt":1767269100000}');
insert into cursorDiskKV values ('bubbleId:` + id + `:b1', '{"type":1,"text":"mirror prompt before db arrives","timestamp":1767268800000}');
insert into cursorDiskKV values ('bubbleId:` + id + `:b2', '{"type":2,"text":"db reply after handover","timestamp":1767269100000}');`
	if out, err := exec.CommandContext(t.Context(), "sqlite3", db, sql).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 seed: %v %s", err, out)
	}

	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	s = cursorSession(t, dir, id)
	if !strings.HasSuffix(s.Path, "state.vscdb") {
		t.Errorf("incremental handover left Path=%q, want state.vscdb", s.Path)
	}
	if s.Title != "handover title" {
		t.Errorf("incremental handover Title=%q, want %q", s.Title, "handover title")
	}
	if s.Project != wantProject {
		t.Errorf("incremental handover Project=%q, want %q", s.Project, wantProject)
	}
	if n := ReportCollisions(); n != 0 {
		t.Errorf("incremental handover reported %d collision(s), want 0", n)
	}
	if shared := HarnessSharedCounts(dir)["cursor"]; shared != 0 {
		t.Errorf("incremental handover doctor reports %d shared cursor session(s)", shared)
	}

	// Rebuild with both present (plus an empty-window mirror) must match.
	emptyDir := filepath.Join(cliRoot, "projects", "empty-window", "agent-transcripts", "00000000-0000-0000-0000-000000000001")
	if err := os.MkdirAll(emptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(emptyDir, "00000000-0000-0000-0000-000000000001.jsonl"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	sqlEmpty := `insert into cursorDiskKV values ('composerData:00000000-0000-0000-0000-000000000001', '{"composerId":"00000000-0000-0000-0000-000000000001","name":"empty window chat","createdAt":1767268800000}');
insert into cursorDiskKV values ('bubbleId:00000000-0000-0000-0000-000000000001:b1', '{"type":1,"text":"mirror prompt before db arrives","timestamp":1767268800000}');`
	if out, err := exec.CommandContext(t.Context(), "sqlite3", db, sqlEmpty).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 seed empty-window: %v %s", err, out)
	}

	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	s = cursorSession(t, dir, id)
	if s.Project != wantProject {
		t.Errorf("rebuild Project=%q, want %q", s.Project, wantProject)
	}
	se := cursorSession(t, dir, "00000000-0000-0000-0000-000000000001")
	if se.Project != "-" {
		t.Errorf("empty-window mirror polluted Project=%q, want %q", se.Project, "-")
	}
}
