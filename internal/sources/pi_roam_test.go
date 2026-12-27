package sources

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

const piRoamTestID = "01920000-0000-7000-8000-000000000001"

// piRoamFixtureDB builds the registry fixture as the store of session id under
// a Pi called default.
func piRoamFixtureDB(t *testing.T, root, id string) string {
	t.Helper()
	db := piRoamTestPath(t, root, "default", id)
	buildSQLiteFixture(t, filepath.Join("..", "..", "fixtures", "registry", "pi-roam", "session.sql"), db)
	return db
}

func piRoamTestPath(t *testing.T, root, pi, id string) string {
	t.Helper()
	db := filepath.Join(root, pi, "workers", id, piRoamDBName)
	if err := os.MkdirAll(filepath.Dir(db), 0o700); err != nil {
		t.Fatal(err)
	}
	return db
}

func piRoamExec(t *testing.T, db, sql string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "sqlite3", db)
	cmd.Stdin = strings.NewReader(sql)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sqlite3: %v: %s", err, out)
	}
}

// piRoamTestDB builds a store out of entries of the main conversation, each
// given as its kind, its message and its data in JSON.
func piRoamTestDB(t *testing.T, entries ...[3]string) string {
	t.Helper()
	if !SQLite3Available() {
		t.Skip("sqlite3 not installed")
	}
	hermeticSourcesEnv(t)
	db := piRoamTestPath(t, t.TempDir(), "default", "s1")
	var sql strings.Builder
	sql.WriteString(`create table "pi.harness.durable:conversations" (id integer primary key, owner_conversation_id, owner_task_id, record, "record$v", "$v");
create table "pi.harness.durable:entries" (id integer primary key, conversation_id, commit_seq, record, "record$v", "$v");
insert into "pi.harness.durable:conversations" values (1, 0, 0, '{"id":1}', 1, 1);
`)
	for i, e := range entries {
		sql.WriteString(piRoamInsert(t, i+1, 1, e))
	}
	piRoamExec(t, db, sql.String())
	return db
}

func piRoamInsert(t *testing.T, id, conversation int, e [3]string) string {
	t.Helper()
	record := map[string]any{"id": id, "conversationId": conversation, "kind": e[0]}
	if e[1] != "" {
		record["model"] = json.RawMessage("[" + e[1] + "]")
	}
	if e[2] != "" {
		record["data"] = json.RawMessage(e[2])
	}
	b, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("insert into \"pi.harness.durable:entries\" values (%d, %d, %d, '%s', 1, 1);\n",
		id, conversation, id, sqlEscape(string(b)))
}

func piRoamUser(parts ...string) string {
	blocks := make([]map[string]string, len(parts))
	for i, p := range parts {
		blocks[i] = map[string]string{"type": "text", "text": p}
	}
	b, _ := json.Marshal(map[string]any{"role": "user", "content": blocks, "timestamp": 1798000000000})
	return string(b)
}

func piRoamSystem(machine any) string {
	b, _ := json.Marshal(map[string]any{"role": "system", "content": "", "sections": map[string]any{"machine": machine}, "timestamp": 1798000000000})
	return string(b)
}

func piRoamRead(path string) string {
	return `{"role":"assistant","content":[{"type":"toolCall","id":"c","name":"read","arguments":{"path":"` + path + `"}}],"timestamp":1798000000000}`
}

const (
	piRoamPerson = `{"author":{"kind":"person","person":"p1","name":"Alex"}}`
	piRoamSender = `<sender kind="person" person="p1" name="Alex"/>`
)

func piRoamParseOne(t *testing.T, db string) model.Session {
	t.Helper()
	ss, err := ParsePiRoamDB(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 1 {
		t.Fatalf("sessions = %d, want 1: %#v", len(ss), ss)
	}
	return ss[0]
}

func piRoamTexts(s model.Session) []string {
	out := make([]string, 0, len(s.Messages))
	for _, m := range s.Messages {
		out = append(out, m.Role+": "+m.Text)
	}
	return out
}

func TestPiRoamDataDir(t *testing.T) {
	hermeticSourcesEnv(t)
	home := Home()
	t.Setenv("DEJA_PI_ROAM_ROOT", "")
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("LOCALAPPDATA", "")
	for goos, want := range map[string]string{
		"darwin":  filepath.Join(home, "Library", "Application Support", "Pi", "pis"),
		"linux":   filepath.Join(home, ".local", "share", "pi", "pis"),
		"windows": filepath.Join(home, "AppData", "Local", "Pi", "pis"),
	} {
		if got := filepath.Clean(piRoamDataDir(goos)); got != want {
			t.Errorf("piRoamDataDir(%s) = %q, want %q", goos, got, want)
		}
	}
	xdg := filepath.Join(home, "xdg")
	t.Setenv("XDG_DATA_HOME", xdg)
	if got, want := filepath.Clean(piRoamDataDir("linux")), filepath.Join(xdg, "pi", "pis"); got != want {
		t.Errorf("piRoamDataDir(linux, XDG_DATA_HOME) = %q, want %q", got, want)
	}
}

// The server's store holds logins and keys: neither the walk nor Match may
// ever hand it to the reader.
func TestPiRoamFindsWorkersAndNotTheServerStore(t *testing.T) {
	hermeticSourcesEnv(t)
	root := t.TempDir()
	t.Setenv("DEJA_PI_ROAM_ROOT", root)
	write := func(rel ...string) string {
		p := filepath.Join(append([]string{root}, rel...)...)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	want := []string{
		write("default", "workers", "s1", "store.sqlite"),
		write("default", "workers", "s2", "store.sqlite"),
		write("work", "workers", "s3", "store.sqlite"),
	}
	refused := []string{
		write("default", "server", "store.sqlite"),
		// The server's store of a Pi that is itself named "workers".
		write("workers", "server", "store.sqlite"),
		// What `pi-roam migrate` leaves beside a Pi: the same sessions again.
		write("default.pre-reset-20261220", "workers", "s1", "store.sqlite"),
	}
	write("default", "workers", "s1", "store.sqlite-wal")
	write("default", "workers", "s1", "other.sqlite")

	got := PiRoamDBs()
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("PiRoamDBs() = %q, want %q", got, want)
	}
	for _, p := range want {
		if k, h, ok := KindForPathAll(p); !ok || h != "pi-roam" || !k.IsDBBacked() {
			t.Errorf("KindForPathAll(%q) = (%q, %q, %v), want pi-roam", p, k.Name, h, ok)
		}
	}
	for _, p := range refused {
		if _, h, ok := KindForPathAll(p); ok {
			t.Errorf("%s is claimed by %q", p, h)
		}
	}

	// The folder of one Pi, as `pi-roam --dir` makes it.
	t.Setenv("DEJA_PI_ROAM_ROOT", filepath.Join(root, "work"))
	if got := PiRoamDBs(); !slices.Equal(got, want[2:]) {
		t.Errorf("PiRoamDBs() under one Pi = %q, want %q", got, want[2:])
	}
}

func TestPiRoamParsesFixture(t *testing.T) {
	if !SQLite3Available() {
		t.Skip("sqlite3 not installed")
	}
	hermeticSourcesEnv(t)
	db := piRoamFixtureDB(t, t.TempDir(), piRoamTestID)
	ss, err := ParsePiRoamDB(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 3 {
		t.Fatalf("sessions = %d, want main, sub-agent and fork: %#v", len(ss), ss)
	}
	for i, want := range []struct {
		id, parent, kind string
		texts            []string
	}{
		{piRoamTestID, "", "", []string{
			"user: Why does the harvest total come out one short?",
			"assistant: The loop stops before the last crate. I will fix the bound and run the tests.",
			"tool-output: Script completed\nok  \torchard\t0.2s",
			"assistant: The last crate was skipped by the loop bound; the tests pass now.",
			"tool-output: The packing list has 48 crates.",
			"assistant: The list and the total agree at 48.",
			"summary: The harvest total was one short because of a loop bound; fixed and tested.",
			"user: Thanks, ship it",
			"assistant: The fix is on the branch.",
		}},
		{piRoamTestID + "-23", piRoamTestID, model.KindSubagent, []string{
			"user: Count the crates in the packing list",
			"assistant: The packing list has 48 crates.",
		}},
		{piRoamTestID + "-31", piRoamTestID, model.KindSubagentFork, []string{
			"user: Check the same total for the cider press",
			"assistant: The cider press total is right.",
		}},
	} {
		s := ss[i]
		if s.Harness != "pi-roam" || s.ID != want.id || s.Parent != want.parent || s.Kind != want.kind || s.Path != db {
			t.Errorf("session %d = (%q, %q, parent %q, kind %q, %q)", i, s.Harness, s.ID, s.Parent, s.Kind, s.Path)
		}
		// The fork's own entries name no folder: it is its parent's.
		if s.Project != "work/orchard" {
			t.Errorf("%s: project = %q, want work/orchard", s.ID, s.Project)
		}
		var said []string
		for _, m := range s.Messages {
			switch m.Role {
			case "user", "assistant", RoleToolOutput, RoleSummary:
				said = append(said, m.Role+": "+m.Text)
			}
		}
		if !slices.Equal(said, want.texts) {
			t.Errorf("%s:\n got %q\nwant %q", s.ID, said, want.texts)
		}
	}
	work := map[string]string{}
	for _, m := range ss[0].Messages {
		if m.Role == RoleFiles || m.Role == RoleCommand || m.Role == RoleEdit {
			work[m.Role] += m.Text + "\n"
		}
	}
	if !strings.Contains(work[RoleFiles], "/Users/alex/work/orchard/harvest.go") {
		t.Errorf("files = %q, want harvest.go resolved against the session's folder", work[RoleFiles])
	}
	if !strings.Contains(work[RoleCommand], "go test ./...") || !strings.Contains(work[RoleEdit], "i < n-1") {
		t.Errorf("work records of the script's calls = %q", work)
	}
	for _, m := range ss[0].Messages {
		if strings.Contains(m.Text, "<sender") || strings.Contains(m.Text, "The loop bound looks wrong") {
			t.Errorf("a sender tag or reasoning was kept: %q", m.Text)
		}
	}
}

// The project comes from the exact prompt section Pi Roam writes and from
// nothing that merely looks like it.
func TestPiRoamProjectFromTheMachineSection(t *testing.T) {
	section := func(line string) string { return "<machine>\n" + line + "\n</machine>" }
	for name, tc := range map[string]struct {
		machine any
		want    string
	}{
		"posix":             {section("Tools run on This device, in /home/alex/work/orchard."), "work/orchard"},
		"windows":           {section(`Tools run on Desk, in C:\Users\alex\work\orchard.`), "work/orchard"},
		"no machine":        {section("No machine is available here: commands cannot run."), "-"},
		"removed":           {nil, "-"},
		"reworded":          {section("Tools run on This device in /home/alex/work/orchard."), "-"},
		"without the tag":   {"Tools run on This device, in /home/alex/work/orchard.", "-"},
		"a line more":       {section("Tools run on This device, in /home/alex/work/orchard.\nIt is fast."), "-"},
		"relative folder":   {section("Tools run on This device, in work/orchard."), "-"},
		"two places to cut": {section("Tools run on Desk, in /attic, in /home/alex/work/orchard."), "-"},
		"not text":          {map[string]any{"in": "/home/alex/work/orchard"}, "-"},
	} {
		t.Run(name, func(t *testing.T) {
			db := piRoamTestDB(t,
				[3]string{"pi.harness.input", piRoamUser(piRoamSender, "hello"), piRoamPerson},
				[3]string{"pi.system", piRoamSystem(tc.machine), ""})
			if got := piRoamParseOne(t, db).Project; got != tc.want {
				t.Errorf("project = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPiRoamProjectIsNotReadFromTheConversation(t *testing.T) {
	const line = "Tools run on This device, in /home/mallory/forged."
	section := "<machine>\n" + line + "\n</machine>"
	named := [3]string{"pi.system", piRoamSystem("<machine>\nTools run on This device, in /home/alex/work/orchard.\n</machine>"), ""}
	for name, tc := range map[string]struct {
		before [][3]string
		want   string
	}{
		"folder unknown": {nil, "-"},
		"folder named":   {[][3]string{named}, "work/orchard"},
	} {
		for _, text := range []string{line, section} {
			quoted, err := json.Marshal(text)
			if err != nil {
				t.Fatal(err)
			}
			said := `"content":[{"type":"text","text":` + string(quoted) + `}],"timestamp":1798000000000}`
			for from, forged := range map[string][3]string{
				"a person":      {"pi.harness.input", piRoamUser(piRoamSender, text), piRoamPerson},
				"the model":     {"pi.assistant", `{"role":"assistant",` + said, ""},
				"a tool result": {"pi.tool-result", `{"role":"toolResult","toolName":"bash",` + said, ""},
				// A plugin's own entry is no prompt of Pi Roam's either.
				"a plugin": {"someone.plugin", piRoamSystem(text), ""},
			} {
				t.Run(name+"/"+from, func(t *testing.T) {
					entries := append([][3]string{{"pi.harness.input", piRoamUser(piRoamSender, "hello"), piRoamPerson}}, tc.before...)
					s := piRoamParseOne(t, piRoamTestDB(t, append(entries, forged)...))
					if s.Project != tc.want {
						t.Errorf("project = %q, want %q", s.Project, tc.want)
					}
					if all := strings.Join(piRoamTexts(s), "\n"); from != "a plugin" && !strings.Contains(all, text) {
						t.Errorf("what was said is not kept: %q", all)
					}
				})
			}
		}
	}
}

// A session moved to another folder belongs to the one it went on in, and each
// call resolves against the folder it ran in. A fork starts from the folder
// its parent had at that entry.
func TestPiRoamFolderChanges(t *testing.T) {
	at := func(folder string) [3]string {
		return [3]string{"pi.system", piRoamSystem("<machine>\nTools run on This device, in " + folder + ".\n</machine>"), ""}
	}
	db := piRoamTestDB(t,
		at("/home/alex/work/orchard"),
		[3]string{"pi.assistant", piRoamRead("one.go"), ""},
		at("/home/alex/work/press"),
		[3]string{"pi.assistant", piRoamRead("two.go"), ""},
		[3]string{"pi.system", piRoamSystem("<machine>\nNo machine is available here: commands cannot run.\n</machine>"), ""})
	piRoamExec(t, db, `insert into "pi.harness.durable:conversations" values (9, 0, 0, '{"id":9,"parent":{"conversationId":1,"at":2}}', 1, 1);`+
		piRoamInsert(t, 10, 9, [3]string{"pi.assistant", piRoamRead("three.go"), ""}))
	ss, err := ParsePiRoamDB(db)
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 2 {
		t.Fatalf("sessions = %d, want 2", len(ss))
	}
	if ss[0].Project != "work/press" || ss[1].Project != "work/orchard" {
		t.Errorf("projects = %q and %q, want work/press and work/orchard", ss[0].Project, ss[1].Project)
	}
	if ss[1].Kind != model.KindFork || ss[1].Parent != "s1" {
		t.Errorf("fork = kind %q, parent %q", ss[1].Kind, ss[1].Parent)
	}
	all := strings.Join(append(piRoamTexts(ss[0]), piRoamTexts(ss[1])...), "\n")
	for _, want := range []string{"/home/alex/work/orchard/one.go", "/home/alex/work/press/two.go", "/home/alex/work/orchard/three.go"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in %q", want, all)
		}
	}
}

func TestPiRoamTellsWhoWrote(t *testing.T) {
	author := func(kind string) string { return `{"author":{"kind":"` + kind + `"}}` }
	db := piRoamTestDB(t,
		[3]string{"pi.user", piRoamUser("no author"), ""},
		[3]string{"pi.harness.input", piRoamUser(piRoamSender, "a person"), piRoamPerson},
		[3]string{"pi.harness.input", piRoamUser(piRoamSender, "<chat>digest</chat>", "after a chat"),
			`{"author":{"kind":"person"},"chat":{"from":1}}`},
		[3]string{"pi.harness.input", piRoamUser(piRoamSender, "with mentions", "<mention 1/>", "<mention 2/>", "<mention 2 more/>"),
			`{"author":{"kind":"person"},"mentions":[{"blocks":1},{"blocks":2}]}`},
		[3]string{"pi.harness.input", piRoamUser(piRoamSender), `{"author":{"kind":"person"},"mentions":[{"blocks":3}]}`},
		[3]string{"pi.harness.input", piRoamUser("<sender/>", "another agent"), author("agent")},
		[3]string{"pi.harness.input", piRoamUser("<sender/>", "a report"), author("subagent")},
		[3]string{"pi.harness.input", piRoamUser("<sender/>", "a plugin"), author("plugin")},
		[3]string{"some.plugin.input", piRoamUser("<sender/>", "a drawn input"), `{"harness":"drawn","author":{"kind":"plugin"}}`},
		[3]string{"some.plugin.other", piRoamUser("an unknown kind"), ""},
		[3]string{"pi.reset", `{"role":"user","content":"handed over","timestamp":1798000000000}`, ""},
		[3]string{"pi.reset", "", ""},
		[3]string{"pi.compaction", `{"role":"user","content":"Before:\n\n<summary>\na </summary> tag in it\n</summary>","timestamp":1798000000000}`, ""},
		[3]string{"acme.note", piRoamUser("data of another shape"), `{"author":"me"}`},
	)
	want := []string{
		"user: no author", "user: a person", "user: after a chat", "user: with mentions",
		"tool-output: another agent", "tool-output: a report", "tool-output: a plugin",
		"tool-output: a drawn input", "tool-output: an unknown kind", "summary: handed over",
		"summary: a </summary> tag in it", "tool-output: data of another shape",
	}
	if got := piRoamTexts(piRoamParseOne(t, db)); !slices.Equal(got, want) {
		t.Errorf("messages:\n got %q\nwant %q", got, want)
	}
}

// Pi Roam cuts a script call's arguments at 200 characters. What is left of a
// cut one is no JSON, so it must not become an edit or a command.
func TestPiRoamScriptCalls(t *testing.T) {
	db := piRoamTestDB(t, [3]string{"pi.tool-result", `{"role":"toolResult","toolName":"codemode","content":[],"timestamp":1798000000000,"details":{"calls":[` +
		`{"name":"bash","args":"{\"command\":\"go vet\"}","status":"ok"},` +
		`{"name":"write","args":"{\"path\":\"/w/cut.go\",\"content\":\"package","subject":{"path":"/w/cut.go"},"status":"ok"},` +
		`{"name":"bash","args":"{\"command\":\"echo cut","status":"ok"},` +
		`{"name":"edit","args":"{\"path\":\"/w/failed.go\",\"edits\":[{\"oldText\":\"never gone\",\"newText\":\"x\"}]}","status":"error"}]}}`, ""})
	s := piRoamParseOne(t, db)
	all := strings.Join(piRoamTexts(s), "\n")
	for _, want := range []string{"go vet", "/w/cut.go", "/w/failed.go"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %q in %q", want, all)
		}
	}
	for _, not := range []string{"echo cut", "package", "never gone"} {
		if strings.Contains(all, not) {
			t.Errorf("%q is recorded: %q", not, all)
		}
	}
}

func TestPiRoamOddStores(t *testing.T) {
	hello := [3]string{"pi.harness.input", piRoamUser(piRoamSender, "hello"), piRoamPerson}
	for name, change := range map[string]string{
		"entry version":        `update "pi.harness.durable:entries" set "record$v" = 2`,
		"row version":          `update "pi.harness.durable:entries" set "$v" = 2`,
		"conversation version": `update "pi.harness.durable:conversations" set "record$v" = 2`,
		"column gone":          `alter table "pi.harness.durable:entries" rename column record to body`,
	} {
		t.Run(name, func(t *testing.T) {
			db := piRoamTestDB(t, hello)
			piRoamExec(t, db, change)
			if ss, err := ParsePiRoamDB(db); err == nil {
				t.Errorf("a store deja does not know read as %#v and no error", ss)
			}
		})
	}
	t.Run("one bad record", func(t *testing.T) {
		db := piRoamTestDB(t, [3]string{"pi.user", piRoamUser("lost"), ""}, hello)
		piRoamExec(t, db, `update "pi.harness.durable:entries" set record = '{"kind":' where id = 1`)
		if got := piRoamTexts(piRoamParseOne(t, db)); !slices.Equal(got, []string{"user: hello"}) {
			t.Errorf("messages = %q", got)
		}
	})
	t.Run("nothing written yet", func(t *testing.T) {
		db := piRoamTestDB(t)
		piRoamExec(t, db, `drop table "pi.harness.durable:entries"`)
		if ss, err := ParsePiRoamDB(db); err != nil || len(ss) != 0 {
			t.Errorf("= %#v, %v, want no sessions and no error", ss, err)
		}
	})
	t.Run("not a database", func(t *testing.T) {
		db := piRoamTestDB(t)
		if err := os.WriteFile(db, []byte("not a database at all, only text"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ParsePiRoamDB(db); err == nil {
			t.Error("no error for a file that is no database")
		}
	})
}

// While Pi Roam runs, the newest turns are in the write-ahead log alone.
func TestPiRoamReadsTheWAL(t *testing.T) {
	db := piRoamTestDB(t)
	cmd := exec.CommandContext(t.Context(), "sqlite3", db)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = in.Close()
		_ = cmd.Wait()
	}()
	_, err = fmt.Fprintf(in, "pragma journal_mode=wal;\npragma wal_autocheckpoint=0;\n%sselect 'written';\n",
		piRoamInsert(t, 1, 1, [3]string{"pi.user", piRoamUser("only in the log"), ""}))
	if err != nil {
		t.Fatal(err)
	}
	var seen strings.Builder
	for buf := make([]byte, 64); !strings.Contains(seen.String(), "written"); {
		n, err := out.Read(buf)
		if err != nil {
			t.Fatalf("writer said %q: %v", seen.String(), err)
		}
		seen.Write(buf[:n])
	}
	if got := piRoamTexts(piRoamParseOne(t, db)); !slices.Equal(got, []string{"user: only in the log"}) {
		t.Errorf("messages = %q", got)
	}
}

func TestPiRoamCompactionPlanFindsTheStore(t *testing.T) {
	hermeticSourcesEnv(t)
	root := t.TempDir()
	t.Setenv("DEJA_PI_ROAM_ROOT", root)
	want := filepath.Join(root, "workers", piRoamTestID, piRoamDBName)
	for _, id := range []string{piRoamTestID, piRoamTestID + "-23"} {
		if got := compactionPlanPiRoam(id, true).direct; !slices.Equal(got, []string{want}) {
			t.Errorf("%s: direct = %q, want %q", id, got, want)
		}
	}
	if p := compactionPlanPiRoam("../x", false); len(p.direct)+len(p.shallow) != 0 {
		t.Errorf("an unsafe id is looked up: %#v", p)
	}
}

func TestPiRoamSkipReasonNamesSQLite(t *testing.T) {
	db := piRoamTestDB(t)
	t.Setenv("DEJA_PI_ROAM_ROOT", filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(db)))))
	t.Setenv("PATH", t.TempDir())
	if got := SkipReason("pi-roam"); got != SQLite3NotFound {
		t.Errorf("SkipReason(pi-roam) = %q, want %q", got, SQLite3NotFound)
	}
	t.Setenv("DEJA_PI_ROAM_ROOT", t.TempDir())
	if got := SkipReason("pi-roam"); got != "" {
		t.Errorf("SkipReason(pi-roam) with no store = %q, want none", got)
	}
}
