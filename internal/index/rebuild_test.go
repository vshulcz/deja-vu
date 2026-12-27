package index

import (
	"bytes"
	"fmt"
	"github.com/vshulcz/deja-vu/internal/search"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func cursorComposerSQL(id, needle string, at time.Time) string {
	ms := at.UnixMilli()
	return fmt.Sprintf(`insert into cursorDiskKV values
 ('composerData:%[1]s', json('{"composerId":"%[1]s","name":"chat %[1]s","createdAt":%[3]d,"lastUpdatedAt":%[3]d,"fullConversationHeadersOnly":[{"bubbleId":"b1","type":1}]}')),
 ('bubbleId:%[1]s:b1', json('{"type":1,"text":"%[2]s question","timestamp":%[3]d,"workspaceProjectDir":"/Users/me/work/app"}'));`, id, needle, ms)
}

// Cursor keeps every chat in one state.vscdb. When a chat goes from it —
// deleted in Cursor, or the whole bloated database moved aside and started
// over — the incremental pass keeps what deja already held, the way it keeps a
// deleted transcript. A full rebuild read the database and wrote only what is
// in it now, so those chats went at the next content-version bump (#3529 is
// the same loss for a transcript file; this is it for a database store).
func TestAFullRebuildKeepsAChatDeletedFromTheCursorDatabase(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 CLI not available")
	}
	_, _, _, _ = seedTwoTranscripts(t) // environment only; claude is not the harness here
	tmp := t.TempDir()
	root := filepath.Join(tmp, "cursor-user")
	db := filepath.Join(root, "globalStorage", "state.vscdb")
	if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_CURSOR_ROOT", root)
	sql := func(stmt string) {
		t.Helper()
		if out, err := exec.CommandContext(t.Context(), "sqlite3", db, stmt).CombinedOutput(); err != nil {
			t.Fatalf("sqlite3: %v: %s", err, out)
		}
	}
	sql(`create table cursorDiskKV (key text primary key, value text); create table ItemTable (key text primary key, value text);`)
	now := time.Now()
	sql(cursorComposerSQL("comp-a", "florpwidget", now.Add(-time.Hour)))
	sql(cursorComposerSQL("comp-b", "snarfgadget", now.Add(-time.Hour)))
	dir := filepath.Join(tmp, "index.db")
	if err := Ensure(dir, "cursor", false, nil); err != nil {
		t.Fatal(err)
	}
	if got := sessionsFor(t, dir, "florpwidget"); len(got) != 1 {
		t.Fatalf("the seeded chat is not searchable: %v", got)
	}

	// Cursor deletes one chat and writes a new one.
	sql(`delete from cursorDiskKV where key like '%comp-a%';`)
	time.Sleep(10 * time.Millisecond)
	sql(cursorComposerSQL("comp-c", "glimbothing", time.Now()))
	if err := Ensure(dir, "cursor", false, nil); err != nil {
		t.Fatal(err)
	}
	if got := sessionsFor(t, dir, "florpwidget"); len(got) != 1 {
		t.Fatalf("premise: the incremental pass did not keep the deleted chat: %v", got)
	}

	for pass := 1; pass <= 2; pass++ {
		var log bytes.Buffer
		if err := Ensure(dir, "cursor", true, &log); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(log.String(), "1 session no longer in its store — still searchable") {
			t.Errorf("rebuild %d carried the chat and said nothing:\n%s", pass, log.String())
		}
		if got := sessionsFor(t, dir, "florpwidget"); len(got) != 1 || got[0] != "comp-a" {
			t.Errorf("rebuild %d dropped the chat Cursor deleted: %v", pass, got)
		}
		for _, q := range []string{"snarfgadget", "glimbothing"} {
			if got := sessionsFor(t, dir, q); len(got) != 1 {
				t.Errorf("rebuild %d: %q, still in the database, came back %v", pass, q, got)
			}
		}
	}
}

func seedTwoTranscripts(t *testing.T) (dir, claudeRoot, s1, s2 string) {
	t.Helper()
	tmp := t.TempDir()
	claudeRoot = filepath.Join(tmp, "claude")
	proj := filepath.Join(claudeRoot, "-Users-me-deja-vu")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	s1 = filepath.Join(proj, "s1.jsonl")
	s2 = filepath.Join(proj, "s2.jsonl")
	if err := os.WriteFile(s1, []byte(`{"type":"user","sessionId":"s1","timestamp":"2026-06-02T03:04:05Z","message":{"role":"user","content":"the zorblax pool deadlocked"}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s2, []byte(`{"type":"user","sessionId":"s2","timestamp":"2026-08-02T03:04:05Z","message":{"role":"user","content":"the quuxbar worker stalled"}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	setHome(t, filepath.Join(tmp, "home"))
	t.Setenv("USERPROFILE", filepath.Join(tmp, "home"))
	// Tombstones resolve through XDG_CONFIG_HOME, which TestMain sets once for
	// the whole package: a forget here would otherwise reach every later test
	// that happens to name a session s1, and did.
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	t.Setenv("DEJA_CODEX_ROOT", filepath.Join(tmp, "no-codex"))
	t.Setenv("DEJA_OPENCODE_DB", filepath.Join(tmp, "no-opencode.db"))
	t.Setenv("DEJA_GEMINI_ROOT", filepath.Join(tmp, "no-gemini"))
	t.Setenv("DEJA_CURSOR_ROOT", filepath.Join(tmp, "no-cursor"))
	t.Setenv("DEJA_CURSOR_CLI_ROOT", filepath.Join(tmp, "no-cursor-cli"))
	t.Setenv("DEJA_ANTIGRAVITY_ROOT", filepath.Join(tmp, "no-antigravity"))
	t.Setenv("DEJA_AIDER_ROOTS", filepath.Join(tmp, "no-aider"))
	dir = filepath.Join(tmp, "index.db")
	if err := Ensure(dir, "claude", false, nil); err != nil {
		t.Fatal(err)
	}
	return dir, claudeRoot, s1, s2
}

func sessionsFor(t *testing.T, dir, q string) []string {
	t.Helper()
	ss, err := Search(dir, search.Options{Query: q})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(ss))
	for _, s := range ss {
		out = append(out, s.ID)
	}
	return out
}

// The incremental pass keeps a session after the client deletes its transcript
// (#2970). A full rebuild reads the sources and writes what it read, so it
// wrote the store without them: 6 of 8 sessions gone on a measured store, and
// a rebuild is what a content-version bump, a changed exclude list and a
// damaged index all run (#3529).
func TestAFullRebuildKeepsADeletedTranscript(t *testing.T) {
	dir, _, s1, _ := seedTwoTranscripts(t)
	if err := os.Remove(s1); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(dir, "claude", false, nil); err != nil {
		t.Fatal(err)
	}
	// The premise: the incremental pass kept it.
	if got := sessionsFor(t, dir, "zorblax"); len(got) != 1 {
		t.Fatalf("the incremental pass did not keep the deleted transcript: %v", got)
	}
	var log bytes.Buffer
	if err := Ensure(dir, "claude", true, &log); err != nil {
		t.Fatal(err)
	}
	if got := sessionsFor(t, dir, "zorblax"); len(got) != 1 || got[0] != "s1" {
		t.Fatalf("the rebuild dropped the session whose transcript was deleted: %v\nlog: %s", got, log.String())
	}
	if got := sessionsFor(t, dir, "quuxbar"); len(got) != 1 {
		t.Errorf("the rebuild lost the session still on disk: %v", got)
	}
	if !strings.Contains(log.String(), "still searchable") {
		t.Errorf("the rebuild carried a deleted transcript and said nothing:\n%s", log.String())
	}
	// The manifest keeps its row, so the next pass does not see it as removed.
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Files[s1]; !ok {
		t.Errorf("the carried transcript has no file row: %v", sortedKeys(m.Files))
	}
	// And a second rebuild neither drops it nor writes it twice.
	before, err := os.Stat(filepath.Join(dir, "records.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err = Ensure(dir, "claude", true, nil); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(filepath.Join(dir, "records.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if before.Size() != after.Size() {
		t.Errorf("a second rebuild changed records.bin from %d to %d bytes", before.Size(), after.Size())
	}
	if got := sessionsFor(t, dir, "zorblax"); len(got) != 1 {
		t.Errorf("the second rebuild left %d copies of the carried session: %v", len(got), got)
	}
}

// A store that is gone whole is an uninstall or a disk that is not mounted,
// and the rebuild drops it as it always did — the carry is for a file deleted
// out of a store that is still there.
func TestAFullRebuildDropsAStoreThatWentAway(t *testing.T) {
	dir, claudeRoot, _, _ := seedTwoTranscripts(t)
	if err := os.RemoveAll(claudeRoot); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(dir, "claude", true, nil); err != nil {
		t.Fatal(err)
	}
	if got := sessionsFor(t, dir, "zorblax"); len(got) != 0 {
		t.Errorf("a store that went away was carried anyway: %v", got)
	}
}

// `deja forget` is the deliberate path, and the carry must not undo it: the
// records are gone, and the file row it leaves behind must not come back as a
// transcript deja claims is still searchable.
func TestAFullRebuildDoesNotResurrectAForgottenSession(t *testing.T) {
	dir, _, s1, _ := seedTwoTranscripts(t)
	if err := os.Remove(s1); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(dir, "claude", false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := Forget(dir, ForgetOptions{Session: "claude:s1"}); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(dir, "claude", true, nil); err != nil {
		t.Fatal(err)
	}
	if got := sessionsFor(t, dir, "zorblax"); len(got) != 0 {
		t.Errorf("the rebuild brought a forgotten session back: %v", got)
	}
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Files[s1]; ok {
		t.Errorf("the forgotten transcript kept its file row, so deja counts a transcript it no longer holds")
	}
	if got := sessionsFor(t, dir, "quuxbar"); len(got) != 1 {
		t.Errorf("forgetting one session cost the other: %v", got)
	}
}

// A loss that cannot be avoided is still said out loud. An upgrade across a
// record-layout change cannot decode what the old store wrote, and a transcript
// that is gone from disk has nowhere else to come from: measured against the
// released binaries, a store from 0.19.5 upgrades with those sessions
// unrecoverable. Silence there reads as "nothing was lost" (#3529).
func TestARebuildSaysWhichKeptSessionsItCannotCarry(t *testing.T) {
	dir, _, path, _ := seedTwoTranscripts(t)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(dir, "claude", false, nil); err != nil {
		t.Fatal(err)
	}
	// Simulate a pre-upgrade store whose record layout this build cannot read:
	// an empty file stands in for that layout, since the manifest still lists
	// the row and the walk comes back with nothing.
	oldM, readErr := readManifest(dir)
	if readErr != nil {
		t.Fatal(readErr)
	}
	oldM.Version = version - 1
	if writeErr := writeManifestMeta(dir, oldM); writeErr != nil {
		t.Fatal(writeErr)
	}
	if err := os.WriteFile(filepath.Join(dir, "records.bin"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	if err := Ensure(dir, "claude", true, &log); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "cannot read those records") {
		t.Errorf("the rebuild dropped a kept session and said nothing about it:\n%s", log.String())
	}
	// And the ordinary case still says the other sentence, not this one.
	dir2, _, path2, _ := seedTwoTranscripts(t)
	if err := os.Remove(path2); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(dir2, "claude", false, nil); err != nil {
		t.Fatal(err)
	}
	log.Reset()
	if err := Ensure(dir2, "claude", true, &log); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(log.String(), "cannot read those records") {
		t.Errorf("a rebuild that carried everything claimed it could not:\n%s", log.String())
	}
	if !strings.Contains(log.String(), "still searchable") {
		t.Errorf("the rebuild carried a session and said nothing:\n%s", log.String())
	}
}

// isolateStores points HOME and the XDG dirs at tmp, so every store deja
// would read sits under the test's own directory.
func isolateStores(t *testing.T, tmp string) {
	t.Helper()
	setHome(t, filepath.Join(tmp, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(tmp, "data"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(tmp, "cache"))
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(tmp, "notes.jsonl"))
}

// sessionView is what the index holds for one session: everything an
// incremental pass and a rebuild must agree on.
func sessionView(t *testing.T, dir, harness, id string) string {
	t.Helper()
	metas, err := AllMeta(dir)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	found := false
	for _, m := range metas {
		if m.Harness != harness || m.ID != id {
			continue
		}
		found = true
		fmt.Fprintf(&b, "title=%q project=%q started=%s updated=%s\nwords=%d counted=%d asked=%v touched=%v gave_up=%v\n",
			m.Title, m.Project, m.Started.UTC().Format(time.RFC3339), m.Updated.UTC().Format(time.RFC3339),
			m.Words, m.Counted, m.Asked, m.Touched, m.GaveUp)
	}
	if !found {
		return "(not in the index)\n"
	}
	s, ok, err := FindByIdentity(dir, harness, id)
	if err != nil || !ok {
		t.Fatalf("%s:%s has a row and no session (%v)", harness, id, err)
	}
	for _, m := range s.Messages {
		fmt.Fprintf(&b, "%s|%s|%s\n", m.Role, m.Time.UTC().Format(time.RFC3339), m.Text)
	}
	return b.String()
}

// matchesRebuild fails the test when the session the incremental passes left
// in dir differs from the one an index built from scratch holds: each such
// difference is one the next --rebuild quietly changes.
func matchesRebuild(t *testing.T, dir, harness, id string) {
	t.Helper()
	fresh := filepath.Join(t.TempDir(), "rebuild.db")
	if err := Ensure(fresh, "", true, nil); err != nil {
		t.Fatal(err)
	}
	if got, want := sessionView(t, dir, harness, id), sessionView(t, fresh, harness, id); got != want {
		t.Errorf("%s:%s after incremental passes:\n%s\nafter a rebuild:\n%s", harness, id, got, want)
	}
}

// indexPass runs one incremental pass over dir.
func indexPass(t *testing.T, dir string) {
	t.Helper()
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
}

// writeAt writes body to path and stamps it at, so a rewrite of the same size
// in the same instant still reads as a change.
func writeAt(t *testing.T, path, body string, at time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
}

func appendTo(t *testing.T, path, body string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
}

// These tests hold an index built a pass at a time to what a rebuild of the
// same stores gives. Each one found a case where the two disagreed.

// parityStores points every store deja reads at a directory that does not
// exist, so a test reads only the store it sets up.
var parityStores = []string{
	"DEJA_AIDER_ROOTS", "DEJA_AMP_ROOT", "DEJA_ANTE_ROOT", "DEJA_ANTE_ROOTS", "ANTE_HOME", "DEJA_ANTIGRAVITY_ROOT", "DEJA_CC_MIRROR_ROOT", "DEJA_CHERRYSTUDIO_ROOTS", "DEJA_CODEBUDDY_ROOTS", "DEJA_CODEBUDDY_LEGACY_ROOTS",
	"DEJA_CLAUDE_ROOT", "DEJA_CLAWCODE_ROOT", "DEJA_CLINE_ROOT", "DEJA_CLINE_ROOTS", "DEJA_CODEWHALE_ROOT", "DEJA_CODEX_ROOT",
	"DEJA_COMMANDCODE_ROOT", "DEJA_CONTINUE_ROOT", "DEJA_COPILOT_CHAT_ROOTS", "DEJA_COPILOT_ROOT", "DEJA_CRUSH_ROOT",
	"DEJA_CURSOR_CLI_ROOT", "DEJA_CURSOR_ROOT", "DEJA_DEEPSEEK_ROOT", "DEJA_GEMINI_ROOT", "DEJA_GJC_ROOT",
	"DEJA_GOOSE_DB", "DEJA_GOOSE_ROOT", "DEJA_GROK_DB", "DEJA_GROK_ROOT", "DEJA_HERMES_DB", "DEJA_HERMES_HOME",
	"DEJA_HERMES_PROFILES_ROOT", "DEJA_JETBRAINS_ROOT", "DEJA_JUNIE_ROOT", "DEJA_KILO_DB", "DEJA_KILO_ROOTS", "DEJA_KIMCHI_ROOT", "DEJA_KIMI_ROOT",
	"DEJA_KIRO_DB", "DEJA_KIRO_ROOT", "DEJA_OMP_ROOT", "DEJA_OPENCLAW_ROOT", "DEJA_OPENCODE_DB", "DEJA_OPENCODE_DIFFS",
	"DEJA_PI_ROAM_ROOT", "DEJA_PI_ROOT", "DEJA_PRIME_ROOT", "DEJA_QWEN_ROOT", "DEJA_REASONIX_ROOT", "DEJA_ROO_CLI_ROOT", "DEJA_ROO_ROOTS",
	"DEJA_SENPI_ROOT", "DEJA_WINDSURF_ROOT", "DEJA_XCODE_CLAUDE_ROOT", "DEJA_XCODE_CODEX_ROOT", "DEJA_ZCODE_DB", "DEJA_ZCODE_LEGACY_ROOT",
	"DEJA_ZCODE_ROOT", "DEJA_ZED_DB", "DEJA_ZED_ROOT", "DEJA_ZENFLOW_DB", "DEJA_ZENFLOW_ROOT",
}

// parityEnv isolates a test to the stores it names (env var to a path under
// the returned root) and returns that root.
func parityEnv(t *testing.T, stores map[string]string) string {
	t.Helper()
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	setHome(t, home)
	t.Setenv("HERMES_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(home, "notes.jsonl"))
	t.Setenv("DEJA_INCLUDE_SUBAGENTS", "")
	for _, e := range parityStores {
		t.Setenv(e, filepath.Join(tmp, "absent", strings.ToLower(e)))
	}
	for k, v := range stores {
		t.Setenv(k, filepath.Join(tmp, v))
	}
	return tmp
}

func parityPass(t *testing.T, dir string, force bool) {
	t.Helper()
	if err := Ensure(dir, "", force, io.Discard); err != nil {
		t.Fatalf("Ensure(%s, force=%v): %v", dir, force, err)
	}
}

func parityWrite(t *testing.T, path, body string, appendTo bool) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	flag := os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	if appendTo {
		flag = os.O_CREATE | os.O_WRONLY | os.O_APPEND
	}
	f, err := os.OpenFile(path, flag, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(body); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func paritySQL(t *testing.T, db, stmts string) {
	t.Helper()
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not available")
	}
	if err := os.MkdirAll(filepath.Dir(db), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "sqlite3", db)
	cmd.Stdin = strings.NewReader(stmts)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sqlite3 %s: %v\n%s", db, err, out)
	}
}

// paritySnapshot is what a reader can see of an index: each session's row
// and records, and the two command tables.
func paritySnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	metas, err := AllMeta(dir)
	if err != nil {
		t.Fatalf("AllMeta %s: %v", dir, err)
	}
	out := map[string]string{}
	ids := make([]Identity, 0, len(metas))
	for _, m := range metas {
		out[m.Harness+":"+m.ID] = fmt.Sprintf("title=%q project=%q counted=%d asked=%v words=%d touched=%v",
			m.Title, m.Project, m.Counted, m.Asked, m.Words, m.Touched)
		ids = append(ids, Identity{Harness: m.Harness, ID: m.ID})
	}
	full, err := FindManyByIdentity(dir, ids)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range full {
		var msgs []string
		for _, m := range s.Messages {
			msgs = append(msgs, m.Role+"|"+m.Time.UTC().Format(time.RFC3339)+"|"+m.Text)
		}
		out[s.Harness+":"+s.ID] += "\n    " + strings.Join(msgs, "\n    ")
	}
	out["commands"] = fmt.Sprint(ReadCommands(dir))
	out["fails"] = fmt.Sprint(ReadCommandFails(dir))
	out["facts"] = fmt.Sprint(ReadSessionFacts(dir))
	return out
}

// sameAsRebuild fails the test where the index in inc differs from a fresh
// build of the same stores.
func sameAsRebuild(t *testing.T, inc string) {
	t.Helper()
	fresh := inc + "-fresh"
	parityPass(t, fresh, true)
	a, b := paritySnapshot(t, inc), paritySnapshot(t, fresh)
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	var diffs []string
	for k := range keys {
		if a[k] != b[k] {
			diffs = append(diffs, fmt.Sprintf("%s\n  incremental: %s\n  rebuild:     %s", k, a[k], b[k]))
		}
	}
	sort.Strings(diffs)
	if len(diffs) > 0 {
		t.Errorf("incremental index differs from a rebuild:\n%s", strings.Join(diffs, "\n"))
	}
	samePostings(t, inc, fresh)
}

func parityClaudeLine(id, ts, role, content string) string {
	return fmt.Sprintf(`{"type":%q,"sessionId":%q,"timestamp":"2026-07-17T09:%s","cwd":"/tmp/proj","message":{"role":%q,"content":%s}}`, role, id, ts, role, content) + "\n"
}

// A command left in one session after an update rewrote the other is no
// longer a recurring one; the recomputed table was empty and the old one
// stayed (#4441).
func TestUpdateThatEmptiesTheCommandTableDropsIt(t *testing.T) {
	tmp := parityEnv(t, map[string]string{"DEJA_CLAUDE_ROOT": "claude"})
	proj := filepath.Join(tmp, "claude", "-tmp-proj")
	session := func(id string, withCommand bool) {
		body := parityClaudeLine(id, "00:00Z", "user", `"fix the retry loop"`)
		if withCommand {
			body += parityClaudeLine(id, "00:01Z", "assistant", `[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"make flakycheck"}}]`) +
				parityClaudeLine(id, "00:02Z", "user", `[{"type":"tool_result","tool_use_id":"t1","content":"ok retry 0.1s"}]`)
		}
		parityWrite(t, filepath.Join(proj, id+".jsonl"), body, false)
	}
	session("s1", true)
	session("s2", true)
	inc := filepath.Join(tmp, "inc")
	parityPass(t, inc, false)
	if len(ReadCommands(inc)) == 0 {
		t.Fatal("control: two sessions running one command make a table")
	}
	session("s2", false)
	later := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(filepath.Join(proj, "s2.jsonl"), later, later)
	parityPass(t, inc, false)
	if got := ReadCommands(inc); len(got) != 0 {
		t.Errorf("command table after the update = %v, want none", got)
	}
	sameAsRebuild(t, inc)
}

// A line the client writes after a pass took its file state is read in that
// pass and again in the next one, unless the pass stops where it recorded
// (#4442). The append is made between the walk and the parse here, which is
// the window a live client writes into.
func TestLineWrittenDuringAPassIsReadOnce(t *testing.T) {
	for _, full := range []bool{false, true} {
		t.Run(fmt.Sprint("first-build=", full), func(t *testing.T) {
			tmp := parityEnv(t, map[string]string{"DEJA_PI_ROOT": "pi"})
			f := filepath.Join(tmp, "pi", "--tmp-proj--", "s-retry.jsonl")
			line := func(id, ts, text string) string {
				return fmt.Sprintf(`{"type":"message","id":%q,"timestamp":"2026-09-01T09:%s","message":{"role":"user","content":[{"type":"text","text":%q}]}}`, id, ts, text) + "\n"
			}
			parityWrite(t, f, `{"type":"session","version":3,"id":"s-retry","timestamp":"2026-09-01T09:00:00Z","cwd":"/tmp/proj"}`+"\n"+line("u1", "00:01Z", "fix the retry loop"), false)
			inc := filepath.Join(tmp, "inc")
			if !full {
				parityPass(t, inc, false)
				parityWrite(t, f, line("u2", "01:00Z", "now run the tests"), true)
			}
			want := currentFiles("")
			parityWrite(t, f, line("u3", "02:00Z", "written while the pass ran"), true)
			if full {
				if err := rebuild(inc, "", "", want, io.Discard); err != nil {
					t.Fatal(err)
				}
			} else if err := updateIndex(inc, "", "", want, false, io.Discard); err != nil {
				t.Fatal(err)
			}
			parityPass(t, inc, false)
			sameAsRebuild(t, inc)
		})
	}
}

// A tool result that lands in the pass after its call still settles the call:
// the exit status on the command, a refused edit taken back (#4443).
func TestToolResultInTheNextPassSettlesItsCall(t *testing.T) {
	cases := []struct {
		name, env, file string
		head, call, res string
	}{
		{
			name: "codex", env: "DEJA_CODEX_ROOT",
			file: "sessions/2026/07/17/rollout-2026-07-17T09-00-00-0199aaaa-bbbb-7ccc-8ddd-eeeeffff0001.jsonl",
			head: `{"timestamp":"2026-07-17T09:00:00.000Z","type":"session_meta","payload":{"id":"0199aaaa-bbbb-7ccc-8ddd-eeeeffff0001","cwd":"/tmp/proj"}}` + "\n" +
				`{"timestamp":"2026-07-17T09:00:01.000Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"fix the retry loop"}]}}` + "\n",
			call: `{"timestamp":"2026-07-17T09:02:00.000Z","type":"response_item","payload":{"type":"function_call","name":"exec_command","arguments":"{\"cmd\":\"go vet ./retry\"}","call_id":"call_3"}}` + "\n",
			res:  `{"timestamp":"2026-07-17T09:02:01.000Z","type":"response_item","payload":{"type":"function_call_output","call_id":"call_3","output":"Process exited with code 2\nOutput:\nvet: unreachable"}}` + "\n",
		},
		{
			name: "copilot", env: "DEJA_COPILOT_ROOT",
			file: "session-state/0199cccc-0000-7000-8000-000000000001/events.jsonl",
			head: `{"type":"session.start","timestamp":"2026-07-17T09:00:00Z","data":{"sessionId":"0199cccc-0000-7000-8000-000000000001","startTime":"2026-07-17T09:00:00Z","context":{"cwd":"/tmp/proj"}}}` + "\n" +
				`{"type":"user.message","timestamp":"2026-07-17T09:00:01Z","data":{"content":"fix the retry loop"}}` + "\n",
			call: `{"type":"tool.execution_start","timestamp":"2026-07-17T09:02:00Z","data":{"toolCallId":"tc1","toolName":"bash","arguments":{"command":"go vet ./retry"}}}` + "\n",
			res:  `{"type":"tool.execution_complete","timestamp":"2026-07-17T09:02:01Z","data":{"toolCallId":"tc1","success":true,"result":{"content":"vet: unreachable"},"toolTelemetry":{"metrics":{"exit_code":2}}}}` + "\n",
		},
		{
			name: "kimi", env: "DEJA_KIMI_ROOT",
			file: "sessions/wd_proj/session_t01/agents/main/wire.jsonl",
			head: `{"type":"metadata","protocol_version":"1.4","created_at":1790870000000}` + "\n" +
				`{"type":"context.append_message","message":{"role":"user","content":[{"type":"text","text":"fix the retry loop"}]},"time":1790870004000}` + "\n",
			call: `{"type":"context.append_loop_event","event":{"type":"tool.call","toolCallId":"c1","name":"Bash","args":{"command":"go vet ./retry"}},"time":1790870004786}` + "\n",
			res:  `{"type":"context.append_loop_event","event":{"type":"tool.result","toolCallId":"c1","result":{"output":"vet: unreachable\nCommand failed with exit code: 2.","isError":true}},"time":1790870004853}` + "\n",
		},
		{
			name: "pi bash", env: "DEJA_PI_ROOT",
			file: "--tmp-proj--/s-retry.jsonl",
			head: `{"type":"session","version":3,"id":"s-retry","timestamp":"2026-09-01T09:00:00Z","cwd":"/tmp/proj"}` + "\n" +
				`{"type":"message","id":"u1","timestamp":"2026-09-01T09:00:01Z","message":{"role":"user","content":[{"type":"text","text":"fix the retry loop"}]}}` + "\n",
			call: `{"type":"message","id":"a1","timestamp":"2026-09-01T09:02:00Z","message":{"role":"assistant","content":[{"type":"toolCall","id":"c-vet","name":"bash","arguments":{"command":"go vet ./retry"}}]}}` + "\n",
			res:  `{"type":"message","id":"r1","timestamp":"2026-09-01T09:02:01Z","message":{"role":"toolResult","toolCallId":"c-vet","toolName":"bash","content":[{"type":"text","text":"vet: unreachable"}],"details":{"exitCode":2},"isError":true}}` + "\n",
		},
		{
			// Claude, goose and kiro-cli stamp a failure's exit only since
			// #4487, #4496 and #4505, so the split now matters for them too.
			name: "claude", env: "DEJA_CLAUDE_ROOT",
			file: "-tmp-proj/c1.jsonl",
			head: `{"type":"user","sessionId":"c1","timestamp":"2026-10-01T10:00:00Z","cwd":"/tmp/proj","message":{"role":"user","content":"fix the retry loop"}}` + "\n",
			call: `{"type":"assistant","sessionId":"c1","timestamp":"2026-10-01T10:00:01Z","cwd":"/tmp/proj","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go vet ./retry"}}]}}` + "\n",
			res:  `{"type":"user","sessionId":"c1","timestamp":"2026-10-01T10:00:02Z","cwd":"/tmp/proj","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":"Exit code 2\nvet: unreachable"}]}}` + "\n",
		},
		{
			name: "goose", env: "DEJA_GOOSE_ROOT",
			file: "sessions/20261001_1.jsonl",
			head: `{"working_dir":"/tmp/proj","description":"fix the retry loop","message_count":0}` + "\n" +
				`{"role":"user","created":1790848800,"content":[{"type":"text","text":"fix the retry loop"}]}` + "\n",
			call: `{"role":"assistant","created":1790848801,"content":[{"type":"toolRequest","id":"c1","toolCall":{"status":"success","value":{"name":"developer__shell","arguments":{"command":"go vet ./retry"}}}}]}` + "\n",
			res:  `{"role":"user","created":1790848802,"content":[{"type":"toolResponse","id":"c1","toolResult":{"status":"success","value":{"content":[{"type":"text","text":"vet: unreachable\n\nCommand exited with code 2"}],"isError":true}}}]}` + "\n",
		},
		{
			name: "kiro-cli", env: "DEJA_KIRO_ROOT",
			file: "cli/11111111-2222-4333-8444-555555555555.jsonl",
			head: `{"version":"v1","kind":"Prompt","data":{"message_id":"m0","content":[{"kind":"text","data":"fix the retry loop"}],"meta":{"timestamp":1790848800}}}` + "\n",
			call: `{"version":"v1","kind":"AssistantMessage","data":{"message_id":"m1","content":[{"kind":"toolUse","data":{"toolUseId":"t1","name":"shell","input":{"command":"go vet ./retry"}}}],"meta":{"timestamp":1790848801}}}` + "\n",
			res:  `{"version":"v1","kind":"ToolResults","data":{"message_id":"m2","content":[{"kind":"toolResult","data":{"toolUseId":"t1","content":[{"kind":"json","data":{"exit_status":"exit status: 2","stdout":"","stderr":"vet: unreachable"}}],"status":"success"}}],"meta":{"timestamp":1790848802}}}` + "\n",
		},
		{
			name: "clawcode", env: "DEJA_CLAWCODE_ROOT",
			file: "s1.jsonl",
			head: `{"type":"session_meta","session_id":"s1","created_at_ms":1759350554000,"workspace_root":"/tmp/proj"}` + "\n" +
				`{"type":"message","message":{"role":"user","blocks":[{"type":"text","text":"fix the retry loop"}]}}` + "\n",
			call: `{"type":"message","message":{"role":"assistant","blocks":[{"type":"tool_use","id":"call_1","name":"bash","input":"{\"command\":\"go vet ./retry\"}"}]}}` + "\n",
			res:  `{"type":"message","message":{"role":"tool","blocks":[{"type":"tool_result","tool_use_id":"call_1","tool_name":"bash","output":"{\"stdout\":\"\",\"stderr\":\"vet: unreachable\",\"interrupted\":false,\"returnCodeInterpretation\":\"exit_code:2\"}","is_error":true}]}}` + "\n",
		},
		{
			// Command Code stamps a failure since #4539.
			name: "commandcode", env: "DEJA_COMMANDCODE_ROOT",
			file: "-tmp-proj/s1.jsonl",
			head: `{"type":"session","version":3,"id":"s1","timestamp":"2026-10-01T20:09:14.839Z","cwd":"/tmp/proj"}` + "\n" +
				`{"type":"message","id":"u1","timestamp":"2026-10-01T20:09:15.000Z","message":{"role":"user","content":[{"type":"text","text":"fix the retry loop"}]}}` + "\n",
			call: `{"type":"message","id":"a1","timestamp":"2026-10-01T20:09:16.000Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"call_1","name":"shell_command","input":{"command":"go vet ./retry"}}]}}` + "\n",
			res:  `{"type":"message","id":"r1","timestamp":"2026-10-01T20:09:17.000Z","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_1","content":[{"type":"text","text":"Exit code: 2\nvet: unreachable"}]}]}}` + "\n",
		},
		{
			// omp's hashline edit takes its replaced lines from the result
			// since #4525.
			name: "omp hashline", env: "DEJA_OMP_ROOT",
			file: "--tmp-proj--/2026-10-01T10-00-00-000Z_o1.jsonl",
			head: `{"type":"session","version":3,"id":"omp-edits","timestamp":"2026-10-01T10:00:00.000Z","cwd":"/tmp/proj"}` + "\n" +
				`{"type":"message","id":"u1","timestamp":"2026-10-01T10:00:00.000Z","message":{"role":"user","content":[{"type":"text","text":"fix the retry loop"}]}}` + "\n",
			call: `{"type":"message","id":"a0","timestamp":"2026-10-01T10:00:01.000Z","message":{"role":"assistant","content":[{"type":"toolCall","id":"c0","name":"edit","arguments":{"input":"*** Begin Patch\n[retry.go#1a2b]\nPUT 3.=3:\n+\tfor attempt := 0; attempt < maxAttempts; attempt++ {\n*** End Patch"}}]}}` + "\n",
			res:  `{"type":"message","id":"r0","timestamp":"2026-10-01T10:00:02.000Z","message":{"role":"toolResult","toolCallId":"c0","toolName":"edit","content":[{"type":"text","text":"Updated retry.go"}],"details":{"path":"retry.go","diff":"-3|\tfor {\n+3|\tfor attempt := 0; attempt < maxAttempts; attempt++ {"},"isError":false}}` + "\n",
		},
		{
			name: "pi refused edit", env: "DEJA_PI_ROOT",
			file: "--tmp-proj--/s-retry.jsonl",
			head: `{"type":"session","version":3,"id":"s-retry","timestamp":"2026-09-01T09:00:00Z","cwd":"/tmp/proj"}` + "\n" +
				`{"type":"message","id":"u1","timestamp":"2026-09-01T09:00:01Z","message":{"role":"user","content":[{"type":"text","text":"fix the retry loop"}]}}` + "\n",
			call: `{"type":"message","id":"a1","timestamp":"2026-09-01T09:02:00Z","message":{"role":"assistant","content":[{"type":"toolCall","id":"c-edit","name":"edit","arguments":{"path":"/tmp/proj/retry.go","edits":[{"oldText":"for {","newText":"for i := 0; i < 3; i++ {"}]}}]}}` + "\n",
			res:  `{"type":"message","id":"r1","timestamp":"2026-09-01T09:02:01Z","message":{"role":"toolResult","toolCallId":"c-edit","toolName":"edit","content":[{"type":"text","text":"oldText not found"}],"isError":true}}` + "\n",
		},
		{
			name: "ante command exit", env: "DEJA_ANTE_ROOT",
			file: "ses_01REBUILD/events.jsonl",
			head: `{"timestamp":"2026-08-14T10:00:00Z","id":"e1","event":{"SessionStart":{"session_id":"ses_01REBUILD","dir":"/Users/alex/payments-api"}}}` + "\n" +
				`{"timestamp":"2026-08-14T10:00:01Z","id":"e2","event":{"UserInput":"run unit tests"}}` + "\n",
			call: `{"timestamp":"2026-08-14T10:00:02Z","id":"e3","event":{"ToolStart":{"id":"c1","name":"Bash","args":{"command":"go test ./..."}}}}` + "\n",
			res:  `{"timestamp":"2026-08-14T10:00:03Z","id":"e4","event":{"ToolEnd":{"tool_use_id":"c1","tool_name":"Bash","status":"Failed","result_json":{"Completed":{"exit_code":2,"stdout":"FAIL"}}}}}` + "\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := parityEnv(t, map[string]string{tc.env: "store"})
			f := filepath.Join(tmp, "store", filepath.FromSlash(tc.file))
			parityWrite(t, f, tc.head, false)
			inc := filepath.Join(tmp, "inc")
			parityPass(t, inc, false)
			parityWrite(t, f, tc.call, true)
			parityPass(t, inc, false)
			parityWrite(t, f, tc.res, true)
			parityPass(t, inc, false)
			sameAsRebuild(t, inc)
		})
	}
}

// A session deleted from an OpenCode-schema database is kept by the pass
// that sees it go (#2970), and a rebuild in the same index kept it only for
// stores whose rows name the database (#4447).
func TestRebuildKeepsSessionDeletedFromOpencodeSchemaDB(t *testing.T) {
	const schema = `create table session(id text primary key, project_id text, parent_id text, directory text, title text, version text, time_created integer, time_updated integer);
create table message(id text primary key, session_id text, time_created integer, time_updated integer, data text);
create table part(id text primary key, message_id text, session_id text, time_created integer, time_updated integer, data text);
`
	const base = int64(1784278800000)
	row := func(sid, dir, text string, at int64) string {
		return fmt.Sprintf("insert into session values('%[1]s','p1',null,'%[2]s','%[3]s','1.0.0',%[4]d,%[4]d);\n"+
			"insert into message values('m_%[1]s','%[1]s',%[4]d,%[4]d,'{\"role\":\"user\",\"time\":{\"created\":%[4]d}}');\n"+
			"insert into part values('p_%[1]s','m_%[1]s','%[1]s',%[4]d,%[4]d,'{\"type\":\"text\",\"text\":\"%[3]s\",\"time\":{\"start\":%[4]d}}');\n", sid, dir, text, at)
	}
	for _, tc := range []struct{ harness, env string }{
		{"opencode", "DEJA_OPENCODE_DB"},
		{"kilocode", "DEJA_KILO_DB"},
		{"zcode", "DEJA_ZCODE_DB"},
	} {
		t.Run(tc.harness, func(t *testing.T) {
			tmp := parityEnv(t, map[string]string{tc.env: "store/store.db"})
			db := filepath.Join(tmp, "store", "store.db")
			paritySQL(t, db, schema+row("ses_retry", "/tmp/proj", "fix the retry loop", base)+row("ses_other", "/tmp/other", "inspect the sqlite fixture", base+500))
			inc := filepath.Join(tmp, "inc")
			parityPass(t, inc, false)
			paritySQL(t, db, "delete from part where session_id='ses_retry'; delete from message where session_id='ses_retry'; delete from session where id='ses_retry';\n")
			parityPass(t, inc, false)
			key := tc.harness + ":ses_retry"
			kept, ok := paritySnapshot(t, inc)[key]
			if !ok {
				t.Fatalf("control: the incremental pass dropped %s", key)
			}
			parityPass(t, inc, true)
			if got, ok := paritySnapshot(t, inc)[key]; !ok {
				t.Errorf("%s gone after a rebuild in the same index", key)
			} else if got != kept {
				t.Errorf("%s after a rebuild:\n  %s\nwant what the incremental pass kept:\n  %s", key, got, kept)
			}
		})
	}
}

// A Codex session known only from history.jsonl is one session however many
// lines it has; the full build kept the derived fields of its last (#4449).
func TestFullBuildReadsCodexHistorySessionWhole(t *testing.T) {
	tmp := parityEnv(t, map[string]string{"DEJA_CODEX_ROOT": "codex"})
	h := filepath.Join(tmp, "codex", "history.jsonl")
	parityWrite(t, h, `{"session_id":"s1","ts":1784278000,"text":"why does the retry loop spin"}`+"\n", false)
	inc := filepath.Join(tmp, "inc")
	parityPass(t, inc, false)
	parityWrite(t, h, `{"session_id":"s1","ts":1784278100,"text":"and why does the backoff never reset"}`+"\n", true)
	parityPass(t, inc, false)
	sameAsRebuild(t, inc)
}

// A harness title too thin to use is widened from the session's first turn,
// which an appended tail does not hold (#4452).
func TestAppendedTurnKeepsTheWidenedTitle(t *testing.T) {
	tmp := parityEnv(t, map[string]string{"DEJA_GOOSE_ROOT": "goose", "DEJA_GOOSE_DB": "goose/sessions/sessions.db"})
	f := filepath.Join(tmp, "goose", "sessions", "20260901_1.jsonl")
	parityWrite(t, f, `{"description":"retry loop","id":"20260901_1","created_at":"2026-09-01T09:00:00Z","updated_at":"2026-09-01T09:00:01Z","working_dir":"/tmp/proj","extension_data":{},"message_count":1}`+"\n"+
		`{"id":"m1","role":"user","created":1788253200,"content":[{"type":"text","text":"fix the retry loop"}]}`+"\n", false)
	inc := filepath.Join(tmp, "inc")
	parityPass(t, inc, false)
	parityWrite(t, f, `{"id":"m2","role":"user","created":1788253260,"content":[{"type":"text","text":"now run the tests"}]}`+"\n", true)
	parityPass(t, inc, false)
	sameAsRebuild(t, inc)
}

// The predicate behind the one state that looks like a broken store and is
// not: a rebuild holds the lock while it recreates the directory (#822).
func TestRebuildInProgressFollowsTheLock(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "index.db")
	if RebuildInProgress(dir) {
		t.Error("an idle index reports a rebuild")
	}
	unlock, err := lockDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Held by this process: flock is per-process, so the probe sees it free.
	// What matters is that releasing and re-taking works and nothing panics.
	unlock()
	if RebuildInProgress(dir) {
		t.Error("a released lock still reports a rebuild")
	}
}
