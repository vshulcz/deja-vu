package sources

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const antigravitySummariesSchema = `create table conversation_summaries(conversation_id text primary key, title text, parent_conversation_id text, workspace_uris text, last_modified_time text);
`

// writeAntigravityConversation puts one conversation under root and returns
// its transcript.
func writeAntigravityConversation(t *testing.T, root, id string) string {
	t.Helper()
	p := filepath.Join(root, "brain", id, ".system_generated", "logs", "transcript.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-18T10:00:00Z","content":"<USER_REQUEST>\n@[/work/app/desktop/start-server.ps1] why does it exit early\n</USER_REQUEST>"}` + "\n"
	if err := os.WriteFile(p, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func antigravitySummariesDB(t *testing.T, root, sql string) string {
	t.Helper()
	if !SQLite3Available() {
		t.Skip("sqlite3 CLI not available")
	}
	db := filepath.Join(root, "conversation_summaries.db")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(t.Context(), "sqlite3", db, sql).CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v: %s", err, out)
	}
	return db
}

// holdAntigravitySummaries runs sql in a sqlite3 that stays connected until
// the test ends, the way Antigravity holds the database while it is open.
func holdAntigravitySummaries(t *testing.T, db, sql string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "sqlite3", db)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	})
	if _, err := stdin.Write([]byte(sql + "\nselect 'held';\n")); err != nil {
		t.Fatal(err)
	}
	for sc := bufio.NewScanner(stdout); sc.Scan(); {
		if strings.TrimSpace(sc.Text()) == "held" {
			return
		}
	}
	t.Fatal("sqlite3 ended before it held the database")
}

func antigravityParsedTitle(t *testing.T, transcript string) string {
	t.Helper()
	ss, err := ParseAntigravityFile(transcript)
	if err != nil || len(ss) != 1 || len(ss[0].Messages) == 0 {
		t.Fatalf("ParseAntigravityFile = %v, %#v", err, ss)
	}
	return ss[0].Title
}

// Antigravity names a conversation in conversation_summaries.db. A prompt that
// opens with an @[file] mention spends the whole derived title on the path, so
// the list showed no words of the conversation (#6800).
func TestAntigravityTitleComesFromConversationSummaries(t *testing.T) {
	cases := []struct {
		name, sql, want string
	}{
		{"named", antigravitySummariesSchema + `insert into conversation_summaries(conversation_id,title) values('conv-1',' Launcher script repair ');`, "Launcher script repair"},
		{"non-ASCII", antigravitySummariesSchema + `insert into conversation_summaries(conversation_id,title) values('conv-1','脚本问题修复');`, "脚本问题修复"},
		{"empty title", antigravitySummariesSchema + `insert into conversation_summaries(conversation_id,title) values('conv-1','');`, ""},
		{"null title", antigravitySummariesSchema + `insert into conversation_summaries(conversation_id,title) values('conv-1',null);`, ""},
		{"another conversation", antigravitySummariesSchema + `insert into conversation_summaries(conversation_id,title) values('conv-10','Not this one');`, ""},
		{"no such table", `create table other(x);`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("DEJA_ANTIGRAVITY_ROOT", root)
			antigravitySummariesDB(t, root, c.sql)
			if got := antigravityParsedTitle(t, writeAntigravityConversation(t, root, "conv-1")); got != c.want {
				t.Errorf("title = %q, want %q", got, c.want)
			}
		})
	}
}

func TestAntigravityTitleSurvivesAMissingOrBrokenDatabase(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEJA_ANTIGRAVITY_ROOT", root)
	transcript := writeAntigravityConversation(t, root, "conv-1")
	if got := antigravityParsedTitle(t, transcript); got != "" {
		t.Errorf("title with no database = %q", got)
	}
	if err := os.WriteFile(filepath.Join(root, "conversation_summaries.db"), []byte("not a database"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := antigravityParsedTitle(t, transcript); got != "" {
		t.Errorf("title from a file that is not a database = %q", got)
	}
}

// The IDE and the `agy` CLI each keep a root of their own.
func TestAntigravityTitleIsReadFromEveryRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("DEJA_ANTIGRAVITY_ROOT", "")
	for id, dir := range map[string]string{"ide-1": "antigravity", "cli-1": "antigravity-cli"} {
		root := filepath.Join(home, ".gemini", dir)
		antigravitySummariesDB(t, root, antigravitySummariesSchema+`insert into conversation_summaries(conversation_id,title) values('`+id+`','Named in `+dir+`');`)
		if got, want := antigravityParsedTitle(t, writeAntigravityConversation(t, root, id)), "Named in "+dir; got != want {
			t.Errorf("%s: title = %q, want %q", id, got, want)
		}
	}
}

// While Antigravity runs, the newest names are in the -wal file and not yet in
// the database. A rename has to reach a process that already read the old one.
func TestAntigravityTitleReadsALiveWAL(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEJA_ANTIGRAVITY_ROOT", root)
	db := antigravitySummariesDB(t, root, "pragma journal_mode=wal;"+antigravitySummariesSchema+`insert into conversation_summaries(conversation_id,title) values('conv-1','Old name');`)
	transcript := writeAntigravityConversation(t, root, "conv-1")
	if got := antigravityParsedTitle(t, transcript); got != "Old name" {
		t.Fatalf("title at rest = %q, want %q", got, "Old name")
	}
	holdAntigravitySummaries(t, db, `pragma wal_autocheckpoint=0; update conversation_summaries set title='Only in the WAL';`)
	for _, suffix := range []string{"-wal", "-shm"} {
		if fi, err := os.Stat(db + suffix); err != nil || fi.Size() == 0 {
			t.Fatalf("the fixture has no live %s file: %v", suffix, err)
		}
	}
	if got := antigravityParsedTitle(t, transcript); got != "Only in the WAL" {
		t.Errorf("title = %q, want the one in the -wal file", got)
	}
}

// A name is not worth holding up a pass for: a locked database leaves the
// session to be named after its first prompt.
func TestAntigravityTitleSkipsALockedDatabase(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEJA_ANTIGRAVITY_ROOT", root)
	db := antigravitySummariesDB(t, root, antigravitySummariesSchema+`insert into conversation_summaries(conversation_id,title) values('conv-1','Behind a lock');`)
	holdAntigravitySummaries(t, db, `begin exclusive;`)
	start := time.Now()
	if got := antigravityParsedTitle(t, writeAntigravityConversation(t, root, "conv-1")); got != "" {
		t.Errorf("title from a locked database = %q", got)
	}
	if took := time.Since(start); took > 4*time.Second {
		t.Errorf("a locked database held the read for %v", took)
	}
}

func TestAntigravitySummariesDatabaseIsASidecar(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"conversation_summaries.db", "conversation_summaries.db-wal", "conversation_summaries.db-shm"} {
		if !IsAntigravitySidecar(root, filepath.Join(root, name)) {
			t.Errorf("%s is reported as an unread transcript", name)
		}
	}
	others := []string{"restored.db", "conversation_summaries.jsonl"}
	if i := slices.IndexFunc(others, func(name string) bool { return IsAntigravitySidecar(root, filepath.Join(root, name)) }); i >= 0 {
		t.Errorf("%s is claimed as a sidecar", others[i])
	}
}
