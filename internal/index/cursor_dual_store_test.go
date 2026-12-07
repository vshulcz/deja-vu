package index

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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

func cursorManifestMeta(t *testing.T, dir, id string) SessionMeta {
	t.Helper()
	m, err := readManifest(dir)
	if err != nil {
		t.Fatalf("readManifest: %v", err)
	}
	meta, ok := m.Sessions["cursor:"+id]
	if !ok {
		t.Fatalf("cursor:%s missing from manifest", id)
	}
	return meta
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
	line := `{"role":"user","message":{"content":[{"type":"text","text":"mirror prompt before db arrives"}]}}` + "\n" +
		`{"role":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"path":"/w/app/main.go"}},{"type":"tool_use","name":"StrReplace","input":{"path":"/w/app/main.go","old_string":"old","new_string":"new"}},{"type":"tool_use","name":"Shell","input":{"command":"go test ./..."}},{"type":"text","text":"Updated main.go and verified all tests pass."}]}}` + "\n" +
		`{"type":"turn_ended"}` + "\n"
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
	handoverMeta := cursorManifestMeta(t, dir, id)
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
	rebuildMeta := cursorManifestMeta(t, dir, id)
	if s.Project != wantProject {
		t.Errorf("rebuild Project=%q, want %q", s.Project, wantProject)
	}
	if handoverMeta.Counted != rebuildMeta.Counted || handoverMeta.Words != rebuildMeta.Words {
		t.Errorf("incremental handover (Counted=%d, Words=%d) != rebuild (Counted=%d, Words=%d)",
			handoverMeta.Counted, handoverMeta.Words, rebuildMeta.Counted, rebuildMeta.Words)
	}
	if !slices.Equal(handoverMeta.Touched, rebuildMeta.Touched) || !slices.Equal(handoverMeta.TouchHits, rebuildMeta.TouchHits) {
		t.Errorf("incremental handover Touched=%v (%v) != rebuild Touched=%v (%v)",
			handoverMeta.Touched, handoverMeta.TouchHits, rebuildMeta.Touched, rebuildMeta.TouchHits)
	}
	if !handoverMeta.RanCommand || !rebuildMeta.RanCommand {
		t.Errorf("RanCommand dropped: handover=%v rebuild=%v", handoverMeta.RanCommand, rebuildMeta.RanCommand)
	}
	if handoverMeta.Settled == "" || handoverMeta.Settled != rebuildMeta.Settled {
		t.Errorf("Settled mismatch: handover=%q rebuild=%q", handoverMeta.Settled, rebuildMeta.Settled)
	}
	se := cursorSession(t, dir, "00000000-0000-0000-0000-000000000001")
	if se.Project != "-" {
		t.Errorf("empty-window mirror polluted Project=%q, want %q", se.Project, "-")
	}

	// Updating state.vscdb (still without workspaceProjectDir) via replacePass
	// must keep the mirror's project while the JSONL copy remains live.
	sqlUpd := `update cursorDiskKV set value='{"composerId":"` + id + `","name":"handover title","createdAt":1767268800000,"lastUpdatedAt":1767269400000}' where key='composerData:` + id + `';
insert into cursorDiskKV values ('bubbleId:` + id + `:b3', '{"type":2,"text":"db followup without workspace dir","timestamp":1767269400000}');`
	if out, err := exec.CommandContext(t.Context(), "sqlite3", db, sqlUpd).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 update handover: %v %s", err, out)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(db, future, future); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	if got := cursorManifestMeta(t, dir, id).Project; got != wantProject {
		t.Errorf("replace(db) without workspace dir dropped Project=%q, want %q", got, wantProject)
	}
}

// cursorSessions only emits speech bubbles from state.vscdb, while
// ParseCursorTranscript emits file touches, edits, and shell commands from the
// JSONL mirror. Attributing the row to state.vscdb must still preserve derived
// work metadata (Touched, TouchHits, RanCommand, Settled) across rebuild,
// replace, and append passes in either root sort order.
func TestCursorDualStorePreservesMirrorWorkMetadata(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI not available")
	}
	for _, order := range []struct {
		name     string
		cliName  string
		userName string
	}{
		{"JSONL before DB", "a-cursor-cli", "z-cursor-user"},
		{"DB before JSONL", "z-cursor-cli", "a-cursor-user"},
	} {
		t.Run(order.name, func(t *testing.T) {
			tmp := t.TempDir()
			setHome(t, tmp)
			t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(tmp, "claude"))
			t.Setenv("DEJA_CODEX_ROOT", filepath.Join(tmp, "codex"))
			t.Setenv("DEJA_OPENCODE_DB", filepath.Join(tmp, "none-opencode.db"))
			t.Setenv("DEJA_GOOSE_DB", filepath.Join(tmp, "none-goose.db"))
			t.Setenv("DEJA_GOOSE_ROOT", filepath.Join(tmp, "goose"))
			t.Setenv("DEJA_NOTES_FILE", filepath.Join(tmp, "notes.jsonl"))
			cliRoot := filepath.Join(tmp, order.cliName)
			userRoot := filepath.Join(tmp, order.userName)
			t.Setenv("DEJA_CURSOR_CLI_ROOT", cliRoot)
			t.Setenv("DEJA_CURSOR_ROOT", userRoot)
			t.Setenv("CURSOR_CONFIG_DIR", cliRoot)

			const id = "5f6e8f77-61e0-4c6e-9cb0-2f89f87c9a11"
			globalDir := filepath.Join(userRoot, "globalStorage")
			if err := os.MkdirAll(globalDir, 0o755); err != nil {
				t.Fatal(err)
			}
			db := filepath.Join(globalDir, "state.vscdb")
			sql := `create table cursorDiskKV (key text primary key, value text);
insert into cursorDiskKV values ('composerData:` + id + `', '{"composerId":"` + id + `","name":"work metadata chat","createdAt":1767268800000,"lastUpdatedAt":1767269100000}');
insert into cursorDiskKV values ('bubbleId:` + id + `:b1', '{"type":1,"text":"fix main.go and run tests","timestamp":1767268800000,"workspaceProjectDir":"/w/app"}');
insert into cursorDiskKV values ('bubbleId:` + id + `:b2', '{"type":2,"text":"Fixed /w/app/main.go and verified go test passes.","timestamp":1767269100000,"workspaceProjectDir":"/w/app"}');`
			if out, err := exec.CommandContext(t.Context(), "sqlite3", db, sql).CombinedOutput(); err != nil {
				t.Fatalf("sqlite3 seed: %v %s", err, out)
			}

			transcriptDir := filepath.Join(cliRoot, "projects", "w-app", "agent-transcripts", id)
			if err := os.MkdirAll(transcriptDir, 0o755); err != nil {
				t.Fatal(err)
			}
			jsonlPath := filepath.Join(transcriptDir, id+".jsonl")
			initialJSONL := `{"role":"user","message":{"content":[{"type":"text","text":"fix main.go and run tests"}]}}` + "\n" +
				`{"role":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"path":"/w/app/main.go"}},{"type":"tool_use","name":"StrReplace","input":{"path":"/w/app/main.go","old_string":"a","new_string":"b"}},{"type":"tool_use","name":"Shell","input":{"command":"go test ./..."}},{"type":"text","text":"Fixed /w/app/main.go and verified go test passes."}]}}` + "\n" +
				`{"type":"turn_ended"}` + "\n"
			if err := os.WriteFile(jsonlPath, []byte(initialJSONL), 0o644); err != nil {
				t.Fatal(err)
			}

			// 1. Cold rebuild.
			dir := filepath.Join(tmp, "index.db")
			if err := Ensure(dir, "", true, nil); err != nil {
				t.Fatal(err)
			}
			meta := cursorManifestMeta(t, dir, id)
			if !strings.HasSuffix(meta.Path, "state.vscdb") {
				t.Fatalf("rebuild Path=%q, want state.vscdb", meta.Path)
			}
			if !slices.Equal(meta.Touched, []string{"/w/app/main.go"}) {
				t.Fatalf("rebuild Touched=%v, want [/w/app/main.go]", meta.Touched)
			}
			if !meta.RanCommand {
				t.Fatalf("rebuild RanCommand=false, want true")
			}
			if meta.Settled == "" {
				t.Fatalf("rebuild Settled is empty, want concluding line")
			}
			initialHits := slices.Clone(meta.TouchHits)

			// 2. Replace pass via state.vscdb update (JSONL unchanged).
			sqlUpd := `update cursorDiskKV set value='{"composerId":"` + id + `","name":"work metadata chat","createdAt":1767268800000,"lastUpdatedAt":1767269400000}' where key='composerData:` + id + `';
insert into cursorDiskKV values ('bubbleId:` + id + `:b3', '{"type":2,"text":"All checks stayed green after cleanup.","timestamp":1767269400000,"workspaceProjectDir":"/w/app"}');`
			if out, err := exec.CommandContext(t.Context(), "sqlite3", db, sqlUpd).CombinedOutput(); err != nil {
				t.Fatalf("sqlite3 update: %v %s", err, out)
			}
			future := time.Now().Add(2 * time.Second)
			if err := os.Chtimes(db, future, future); err != nil {
				t.Fatal(err)
			}
			if err := Ensure(dir, "", false, nil); err != nil {
				t.Fatal(err)
			}
			metaAfterDB := cursorManifestMeta(t, dir, id)
			if !slices.Equal(metaAfterDB.Touched, []string{"/w/app/main.go"}) {
				t.Errorf("replace(db) Touched=%v, want [/w/app/main.go]", metaAfterDB.Touched)
			}
			if !slices.Equal(metaAfterDB.TouchHits, initialHits) {
				t.Errorf("replace(db) TouchHits=%v, want %v (must not double)", metaAfterDB.TouchHits, initialHits)
			}
			if !metaAfterDB.RanCommand || metaAfterDB.Settled == "" {
				t.Errorf("replace(db) lost RanCommand=%v or Settled=%q", metaAfterDB.RanCommand, metaAfterDB.Settled)
			}

			// 3. Append pass via JSONL mirror growth.
			f, err := os.OpenFile(jsonlPath, os.O_APPEND|os.O_WRONLY, 0o644)
			if err != nil {
				t.Fatal(err)
			}
			_, writeErr := f.WriteString(`{"role":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"path":"/w/app/util.go"}},{"type":"tool_use","name":"StrReplace","input":{"path":"/w/app/util.go","old_string":"x","new_string":"y"}},{"type":"tool_use","name":"Shell","input":{"command":"go test ./pkg"}},{"type":"text","text":"Refactored /w/app/util.go and verified go test ./pkg passes."}]}}` + "\n" + `{"type":"turn_ended"}` + "\n")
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
			metaAfterAppend := cursorManifestMeta(t, dir, id)
			if err := Ensure(dir, "", true, nil); err != nil {
				t.Fatal(err)
			}
			metaRebuildAppend := cursorManifestMeta(t, dir, id)
			if !slices.Contains(metaAfterAppend.Touched, "/w/app/util.go") || !slices.Contains(metaAfterAppend.Touched, "/w/app/main.go") {
				t.Errorf("append(jsonl) Touched=%v, want both main.go and util.go", metaAfterAppend.Touched)
			}
			if !slices.Equal(metaAfterAppend.Touched, metaRebuildAppend.Touched) || !slices.Equal(metaAfterAppend.TouchHits, metaRebuildAppend.TouchHits) {
				t.Errorf("append(jsonl) Touched=%v (%v) != rebuild Touched=%v (%v)",
					metaAfterAppend.Touched, metaAfterAppend.TouchHits, metaRebuildAppend.Touched, metaRebuildAppend.TouchHits)
			}
			if !metaAfterAppend.RanCommand || metaAfterAppend.Settled == "" {
				t.Errorf("append(jsonl) lost RanCommand=%v or Settled=%q", metaAfterAppend.RanCommand, metaAfterAppend.Settled)
			}
			if metaAfterAppend.Counted != metaRebuildAppend.Counted || metaAfterAppend.Words != metaRebuildAppend.Words {
				t.Errorf("append(jsonl) (Counted=%d, Words=%d) != rebuild (Counted=%d, Words=%d)",
					metaAfterAppend.Counted, metaAfterAppend.Words, metaRebuildAppend.Counted, metaRebuildAppend.Words)
			}

			// 4. Replace pass via JSONL mirror rewrite (shrunk file).
			rewrittenJSONL := `{"role":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"path":"/w/app/rewritten.go"}},{"type":"tool_use","name":"Shell","input":{"command":"go vet ./..."}},{"type":"text","text":"Rewrote /w/app/rewritten.go and go vet passed."}]}}` + "\n"
			if err := os.WriteFile(jsonlPath, []byte(rewrittenJSONL), 0o644); err != nil {
				t.Fatal(err)
			}
			future2 := future.Add(2 * time.Second)
			if err := os.Chtimes(jsonlPath, future2, future2); err != nil {
				t.Fatal(err)
			}
			if err := Ensure(dir, "", false, nil); err != nil {
				t.Fatal(err)
			}
			metaAfterRewrite := cursorManifestMeta(t, dir, id)
			if err := Ensure(dir, "", true, nil); err != nil {
				t.Fatal(err)
			}
			metaRebuildRewrite := cursorManifestMeta(t, dir, id)
			if !slices.Equal(metaAfterRewrite.Touched, metaRebuildRewrite.Touched) || !slices.Equal(metaAfterRewrite.TouchHits, metaRebuildRewrite.TouchHits) {
				t.Errorf("replace(jsonl) Touched=%v (%v) != rebuild Touched=%v (%v)",
					metaAfterRewrite.Touched, metaAfterRewrite.TouchHits, metaRebuildRewrite.Touched, metaRebuildRewrite.TouchHits)
			}
			if !metaAfterRewrite.RanCommand || metaAfterRewrite.Settled == "" {
				t.Errorf("replace(jsonl) lost RanCommand=%v or Settled=%q", metaAfterRewrite.RanCommand, metaAfterRewrite.Settled)
			}
		})
	}
}

// When the JSONL mirror only carries tool turns (no assistant prose) while
// state.vscdb holds the concluding assistant bubble, Settled must still be
// derived once the mirror marks RanCommand=true across rebuild and append.
func TestCursorDualStoreToolOnlyMirrorFallsBackToOwnerSettled(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI not available")
	}
	tmp, userRoot, cliRoot := isolateCursorDualStoreEnv(t)

	const id = "31bc3a2b-1e0d-4361-a6e0-965c1b704002"
	globalDir := filepath.Join(userRoot, "globalStorage")
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(globalDir, "state.vscdb")
	sql := `create table cursorDiskKV (key text primary key, value text);
insert into cursorDiskKV values ('composerData:` + id + `', '{"composerId":"` + id + `","name":"tool-only mirror chat","createdAt":1767268800000,"lastUpdatedAt":1767269100000}');
insert into cursorDiskKV values ('bubbleId:` + id + `:b1', '{"type":1,"text":"patch main.go and run tests","timestamp":1767268800000,"workspaceProjectDir":"/w/app"}');
insert into cursorDiskKV values ('bubbleId:` + id + `:b2', '{"type":2,"text":"Switched /w/app/main.go to WAL mode and verified go test passes.","timestamp":1767269100000,"workspaceProjectDir":"/w/app"}');`
	if out, err := exec.CommandContext(t.Context(), "sqlite3", db, sql).CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 seed: %v %s", err, out)
	}

	// Pass 1: only state.vscdb exists.
	dir := filepath.Join(tmp, "index.db")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	// Pass 2: tool-only JSONL mirror arrives via incremental append pass.
	transcriptDir := filepath.Join(cliRoot, "projects", "w-app", "agent-transcripts", id)
	if err := os.MkdirAll(transcriptDir, 0o755); err != nil {
		t.Fatal(err)
	}
	jsonlPath := filepath.Join(transcriptDir, id+".jsonl")
	toolOnlyJSONL := `{"role":"assistant","message":{"content":[{"type":"tool_use","name":"Read","input":{"path":"/w/app/main.go"}},{"type":"tool_use","name":"StrReplace","input":{"path":"/w/app/main.go","old_string":"a","new_string":"b"}},{"type":"tool_use","name":"Shell","input":{"command":"go test ./..."}}]}}` + "\n" +
		`{"type":"turn_ended"}` + "\n"
	if err := os.WriteFile(jsonlPath, []byte(toolOnlyJSONL), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	appendMeta := cursorManifestMeta(t, dir, id)
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	rebuildMeta := cursorManifestMeta(t, dir, id)
	for _, tc := range []struct {
		name string
		meta SessionMeta
	}{
		{"append", appendMeta},
		{"rebuild", rebuildMeta},
	} {
		if !slices.Equal(tc.meta.Touched, []string{"/w/app/main.go"}) {
			t.Errorf("%s Touched=%v, want [/w/app/main.go]", tc.name, tc.meta.Touched)
		}
		if !tc.meta.RanCommand {
			t.Errorf("%s RanCommand=false, want true", tc.name)
		}
		if !strings.Contains(tc.meta.Settled, "WAL mode") {
			t.Errorf("%s Settled=%q, want conclusion from state.vscdb", tc.name, tc.meta.Settled)
		}
	}

	// Removing the JSONL mirror on disk leaves it as a kept copy in the index;
	// incremental replace and a subsequent rebuild must agree on its preserved
	// Touched/TouchHits/RanCommand/Settled metadata.
	if err := os.Remove(jsonlPath); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	afterRemove := cursorManifestMeta(t, dir, id)
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	afterRemoveRebuild := cursorManifestMeta(t, dir, id)
	if !slices.Equal(afterRemove.Touched, afterRemoveRebuild.Touched) ||
		!slices.Equal(afterRemove.TouchHits, afterRemoveRebuild.TouchHits) ||
		afterRemove.RanCommand != afterRemoveRebuild.RanCommand ||
		afterRemove.Settled != afterRemoveRebuild.Settled {
		t.Errorf("kept-mirror incremental %+v != rebuild %+v", afterRemove.SessionDerived, afterRemoveRebuild.SessionDerived)
	}
}

func TestMergeCursorMirrorMetadataEdges(t *testing.T) {
	_, _, cliRoot := isolateCursorDualStoreEnv(t)
	dbPath := filepath.FromSlash("/home/u/.config/Cursor/User/globalStorage/state.vscdb")
	transcriptDir := filepath.Join(cliRoot, "projects", "work-app", "agent-transcripts", "edge-session")
	if err := os.MkdirAll(transcriptDir, 0o755); err != nil {
		t.Fatal(err)
	}
	jsonlPath := filepath.Join(transcriptDir, "edge-session.jsonl")
	priorAndTail := `{"role":"user","message":{"content":[{"type":"text","text":"diagnose test failure"}]}}` + "\n" +
		`{"role":"assistant","message":{"content":[{"type":"text","text":"Switched the query to use an indexed lookup and verified all tests pass."}]}}` + "\n" +
		`{"role":"assistant","message":{"content":[{"type":"tool_use","name":"Shell","input":{"command":"go test ./..."}}]}}` + "\n"
	if err := os.WriteFile(jsonlPath, []byte(priorAndTail), 0o644); err != nil {
		t.Fatal(err)
	}

	// mergeCursorMirrorMeta folds Hit and reconciles distinct Settled lines.
	meta := SessionMeta{
		Harness: "cursor",
		Path:    dbPath,
		Project: "-",
		SessionDerived: SessionDerived{
			RanCommand: true,
			Settled:    "Checking the build output now.",
		},
	}
	mirror := SessionMeta{
		Harness: "cursor",
		Path:    jsonlPath,
		Project: "work/app",
		SessionDerived: SessionDerived{
			Touched:    []string{"/w/app/a.go"},
			TouchHits:  []int{2},
			Hit:        []uint64{42},
			RanCommand: true,
			Settled:    "Fixed the race condition in /w/app/a.go and go test -race passes.",
		},
	}
	mergeCursorMirrorMeta(&meta, mirror, nil, false)
	if meta.Project != "work/app" || !slices.Equal(meta.Touched, []string{"/w/app/a.go"}) || !slices.Equal(meta.Hit, []uint64{42}) {
		t.Fatalf("mergeCursorMirrorMeta unexpected state: Project=%q Touched=%v Hit=%v", meta.Project, meta.Touched, meta.Hit)
	}
	if !strings.Contains(meta.Settled, "race condition") {
		t.Errorf("mergeCursorMirrorMeta Settled=%q, want reconciled conclusion", meta.Settled)
	}

	// mergeCursorMirrorTail folds tool-output friction and uses wholeSession
	// when the first Shell command lands in an appended tail of a known mirror.
	tailMeta := SessionMeta{Harness: "cursor", Path: dbPath, Project: "work/app"}
	tail := model.Session{
		Harness: "cursor",
		ID:      "edge-session",
		Path:    jsonlPath,
		Project: "work/app",
		Messages: []model.Message{
			{Role: roleCommand, Text: "go test ./..."},
			{Role: roleToolOutput, Text: "dial tcp 192.0.2.7:5432: connect: connection refused"},
		},
	}
	mergeCursorMirrorTail(&tailMeta, tail, jsonlPath, true, false, nil)
	if !tailMeta.RanCommand {
		t.Errorf("mergeCursorMirrorTail RanCommand=false, want true")
	}
	if len(tailMeta.Hit) == 0 {
		t.Errorf("mergeCursorMirrorTail Hit is empty, want friction hash from tool output")
	}
	if !strings.Contains(tailMeta.Settled, "indexed lookup") {
		t.Errorf("mergeCursorMirrorTail Settled=%q, want conclusion from wholeSession fallback", tailMeta.Settled)
	}

	// cursorOwnerMessages prefers in-memory messages before touching disk.
	wantMsgs := []model.Message{{Role: "assistant", Text: "in-memory conclusion"}}
	gotMsgs := cursorOwnerMessages("", &recordTables{}, "cursor:edge-session", map[string][]model.Message{"cursor:edge-session": wantMsgs})
	if len(gotMsgs) != 1 || gotMsgs[0].Text != "in-memory conclusion" {
		t.Errorf("cursorOwnerMessages in-memory = %+v, want %+v", gotMsgs, wantMsgs)
	}
}

// writeSessionsWithSync (used by early-slice and sync builds) must merge Cursor
// dual-store metadata identically to rebuildRow in both arrival orders.
func TestWriteSessionsWithSyncCursorDualStore(t *testing.T) {
	dbPath := filepath.FromSlash("/home/u/.config/Cursor/User/globalStorage/state.vscdb")
	jsonlPath := filepath.FromSlash("/home/u/.cursor/projects/w-app/agent-transcripts/sync-id/sync-id.jsonl")
	now := time.Now().UTC().Truncate(time.Second)
	dbSession := model.Session{
		Harness: "cursor",
		ID:      "sync-id",
		Project: "-",
		Path:    dbPath,
		Title:   "sync cursor chat",
		Started: now,
		Updated: now,
		Messages: []model.Message{
			{Role: "user", Text: "patch main.go and run tests", Time: now},
			{Role: "assistant", Text: "Patched /w/app/main.go and verified go test passes.", Time: now},
		},
	}
	jsonlSession := model.Session{
		Harness: "cursor",
		ID:      "sync-id",
		Project: "w/app",
		Path:    jsonlPath,
		Started: now,
		Updated: now,
		Messages: []model.Message{
			{Role: roleFiles, Text: "/w/app/main.go", Time: now},
			{Role: roleCommand, Text: "go test ./...", Time: now},
		},
	}
	for _, tc := range []struct {
		name string
		ss   []model.Session
	}{
		{"DB then JSONL", []model.Session{dbSession, jsonlSession}},
		{"JSONL then DB", []model.Session{jsonlSession, dbSession}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			tmpDir := filepath.Join(root, "tmp")
			outDir := filepath.Join(root, "index")
			if err := os.MkdirAll(filepath.Join(tmpDir, "buckets"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := writeSessionsWithSync(tmpDir, outDir, tc.ss, map[string]FileState{}, "", importedState{}); err != nil {
				t.Fatalf("writeSessionsWithSync: %v", err)
			}
			meta := cursorManifestMeta(t, outDir, "sync-id")
			if meta.Path != dbPath {
				t.Errorf("Path=%q, want %q", meta.Path, dbPath)
			}
			if meta.Project != "w/app" {
				t.Errorf("Project=%q, want w/app", meta.Project)
			}
			if !slices.Equal(meta.Touched, []string{"/w/app/main.go"}) || !meta.RanCommand {
				t.Errorf("work metadata dropped: Touched=%v RanCommand=%v", meta.Touched, meta.RanCommand)
			}
			if !strings.Contains(meta.Settled, "Patched /w/app/main.go") {
				t.Errorf("Settled=%q, want owner conclusion fallback", meta.Settled)
			}
		})
	}
}
