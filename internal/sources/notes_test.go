package sources

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// notes.jsonl is documented as a hand-editable file. An editor that drops the
// final newline leaves the last record without one; the next `deja note` then
// appended its JSON glued onto that line, and the reader — which decodes only
// the first value per line — silently dropped the new note. The append must
// start a fresh line first.
func TestAppendNoteStartsAFreshLineWhenFileLacksTrailingNewline(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.jsonl")
	t.Setenv("DEJA_NOTES_FILE", path)

	// A pre-existing record with NO trailing newline, as a hand-edit can leave.
	first := `{"ts":"2026-01-01T00:00:00Z","project":"proj","text":"first note"}`
	if err := os.WriteFile(path, []byte(first), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := AppendNote("proj", "second note", time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}

	got, err := ParseNotesFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, s := range got {
		for _, m := range s.Messages {
			texts = append(texts, m.Text)
		}
	}
	joined := ""
	var joinedSb40 strings.Builder
	for _, x := range texts {
		joinedSb40.WriteString(x + "|")
	}
	joined += joinedSb40.String()
	if !contains(texts, "first note") {
		t.Errorf("first note lost: %q", joined)
	}
	if !contains(texts, "second note") {
		t.Errorf("second note lost — glued onto the previous line: %q", joined)
	}
}

// Both shapes were written by deja itself in earlier versions, and both
// vanished at index time with nothing reported — the user's own decisions are
// the one class of content deja cannot re-derive (#771).
func TestParseNotesKeepsOlderShapes(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.jsonl")
	lines := []string{
		`{"ts":"2026-07-20T10:00:00Z","project":"proj/p","text":"an old plain note"}`,
		`{"ts":"2026-07-22T10:00:00Z","text":"a note with no project at all"}`,
		// Still rejected: an empty body or unparseable timestamp is not a note.
		`{"ts":"2026-07-24T10:00:00Z","project":"p","text":"   "}`,
		`{"ts":"not a date","project":"p","text":"unparseable stamp"}`,
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ss, err := ParseNotesFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, s := range ss {
		for _, m := range s.Messages {
			texts = append(texts, m.Text)
		}
	}
	joined := strings.Join(texts, "\n")
	for _, want := range []string{"an old plain note", "a note with no project at all"} {
		if !strings.Contains(joined, want) {
			t.Errorf("dropped %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "unparseable stamp") {
		t.Errorf("kept %q, which has an unparseable timestamp", "unparseable stamp")
	}
	malformed, _ := DiagSnapshot()
	if malformed[path] == 0 {
		t.Errorf("malformed note lines were dropped without being counted")
	}
	// A note with no project is filed under one rather than losing its home.
	var found bool
	for _, s := range ss {
		if s.Project == "notes" {
			found = true
		}
	}
	if !found {
		t.Errorf("the project-less note has no project: %#v", ss)
	}
}

func TestNormalizeTagsDropsNoise(t *testing.T) {
	got := NormalizeTags([]string{" Retry ", "retry", "", "  ", "#BACKOFF"})
	if len(got) != 2 {
		t.Fatalf("tags = %v, want duplicates and blanks dropped", got)
	}
	if got[0] != "retry" || got[1] != "backoff" {
		t.Fatalf("tags = %v, want lowercased with the hash stripped", got)
	}
	// The cap exists so one note cannot flood tag matching.
	many := make([]string, 0, 12)
	for i := range 12 {
		many = append(many, string(rune('a'+i)))
	}
	if n := len(NormalizeTags(many)); n > 8 {
		t.Fatalf("kept %d tags, past the cap", n)
	}
	if NormalizeTags(nil) != nil {
		t.Fatal("nil tags produced a slice")
	}
}

func TestNotesFileFollowsItsOverride(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	// Windows resolves this under APPDATA rather than the home directory, so
	// leaving it alone points the test at the real machine.
	t.Setenv("APPDATA", filepath.Join(dir, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(dir, "AppData", "Local"))
	t.Setenv("DEJA_NOTES_FILE", "")
	t.Setenv("XDG_DATA_HOME", "")
	if got := NotesFile(); !strings.HasPrefix(got, dir) {
		t.Fatalf("NotesFile() = %q, outside the home directory", got)
	}
	custom := filepath.Join(dir, "elsewhere", "notes.jsonl")
	t.Setenv("DEJA_NOTES_FILE", custom)
	if got := NotesFile(); got != custom {
		t.Fatalf("DEJA_NOTES_FILE ignored: %q", got)
	}
}

// ARCHITECTURE.md is where a reader goes to learn which day a `remember` lands
// on. It said UTC calendar day, which stopped being true in #911 — east of UTC
// the bucket carries the reader's day. The doc kept promising the old zone, so
// this derives the zone from the grouping itself and holds the sentence to it.
func TestArchitectureNamesTheZoneNotesAreGroupedIn(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.jsonl")
	line := `{"ts":"2026-07-20T23:45:00Z","project":"tz","text":"the anemometer drifted"}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_NOTES_FILE", path)

	zone, err := time.LoadLocation("Pacific/Kiritimati") // UTC+14
	if err != nil {
		t.Skipf("zone unavailable: %v", err)
	}
	setLocalZone(t, zone)

	ss := LoadNotes()
	if len(ss) != 1 {
		t.Fatalf("got %d note sessions, want the 1 this case measures", len(ss))
	}
	groupedInUTC := strings.Contains(ss[0].ID, "2026-07-20")

	doc, err := os.ReadFile(filepath.Join("..", "..", "docs", "ARCHITECTURE.md"))
	if err != nil {
		t.Fatal(err)
	}
	sentence := regexp.MustCompile(`(?s)Notes are grouped into[^.]*\.`)
	m := sentence.Find([]byte(strings.Join(strings.Fields(string(doc)), " ")))
	if m == nil {
		t.Fatal("ARCHITECTURE.md no longer says how notes are grouped; a reader has nowhere else to learn the day")
	}
	claimsUTC := strings.Contains(string(m), "UTC")
	if claimsUTC != groupedInUTC {
		t.Errorf("bucket id %q was minted in %s, but ARCHITECTURE.md says: %s",
			ss[0].ID, map[bool]string{true: "UTC", false: "the reader's zone"}[groupedInUTC], m)
	}
}

// A promoted note's display line has to carry the decision, not the question
// The same conclusion saved twice — a long session, or two agents on one
// machine — used to land twice and cost the agent a line of every later recall
// for one fact (#1736).
func TestRememberingTheSameNoteTwiceIsANoOp(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	when := time.Date(2026, 8, 24, 10, 0, 0, 0, time.UTC)

	if err := AppendNote("api", "pgbouncer needs prepared statements off", when); err != nil {
		t.Fatal(err)
	}
	err := AppendNote("api", "pgbouncer needs prepared statements off", when.Add(time.Minute))
	if !errors.Is(err, ErrNoteExists) {
		t.Errorf("a duplicate was accepted: %v", err)
	}
	// Same text, different project, is a different note.
	if err = AppendNote("web", "pgbouncer needs prepared statements off", when); err != nil {
		t.Errorf("another project was refused: %v", err)
	}
	// A near-duplicate is not a duplicate.
	if err = AppendNote("api", "pgbouncer needs prepared statements off for now", when); err != nil {
		t.Errorf("a longer note was refused: %v", err)
	}
	b, err := os.ReadFile(NotesFile())
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(strings.TrimSpace(string(b)), "\n") + 1; n != 3 {
		t.Errorf("notes file holds %d rows, want 3:\n%s", n, b)
	}
}

// A note is the one class of content deja cannot re-derive from anything else,
// and the notes file is the one store a person can write by hand. A line the
// parser refuses has to be counted, or it is gone with nothing to find it by:
// not in the index, not in the run's narration, not in doctor (#2005). The
// promoted branch has counted its own refusals since #814.
func TestANoteThatCannotBeReadIsCounted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.jsonl")
	body := strings.Join([]string{
		`{"ts":"2026-01-02T03:04:05Z","project":"app","text":"pgbouncer pool size is 40"}`,
		// A date without a time, which is what a person writes by hand.
		`{"ts":"2026-01-03","project":"app","text":"the retry budget is 3"}`,
		// No timestamp at all.
		`{"project":"app","text":"the pool lives in pool.go"}`,
		// Nothing to keep, but still a line someone wrote.
		`{"ts":"2026-01-04T03:04:05Z","project":"app","text":"   "}`,
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	DiagSnapshot() // drop whatever another case left behind
	ss, err := ParseNotesFileFromOffset(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	// The premise: the good note is kept and the other three are not, or the
	// count below is about something else.
	msgs := 0
	for _, s := range ss {
		msgs += len(s.Messages)
	}
	if msgs != 1 {
		t.Fatalf("four notes in, %d messages out: the fixture is not the one this is about", msgs)
	}

	malformed, _ := DiagSnapshot()
	if got := malformed[path]; got != 3 {
		t.Errorf("three notes were dropped and %d were counted, so a hand-written note can vanish with no trace", got)
	}
}

// A session id is what every other surface keys on, so it must not carry a
// path that climbs out of the tree.
func TestANotesProjectCannotClimbOutOfTheTree(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.jsonl")
	at := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	body := `{"ts":"` + at + `","project":"../../etc","text":"a note filed against a path"}` + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	ss, err := ParseNotesFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(ss) != 1 {
		t.Fatalf("got %d sessions, want the note", len(ss))
	}
	if strings.Contains(ss[0].ID, "..") || strings.Contains(ss[0].ID, "/") {
		t.Errorf("session id carries a path: %q", ss[0].ID)
	}
}

// A note's bucket is labelled by the day its id names (#883) while sessions are
// dated in the reader's zone (#849). Minting the bucket in UTC put the two
// calendars in one list: east of UTC a note written a quarter of an hour after
// a session was dated the day before it (#911).
func TestNoteBucketFollowsTheReadersDay(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.jsonl")
	line := `{"ts":"2026-07-20T23:45:00Z","project":"tz","text":"the anemometer drifted"}` + "\n"
	if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_NOTES_FILE", path)

	zone, err := time.LoadLocation("Pacific/Kiritimati") // UTC+14
	if err != nil {
		t.Skipf("zone unavailable: %v", err)
	}
	setLocalZone(t, zone)

	ss := LoadNotes()
	if len(ss) != 1 {
		t.Fatalf("got %d note sessions, want 1", len(ss))
	}
	// 23:45 UTC is 13:45 the next day in Kiritimati: that is the day the
	// reader's other lines carry, so it is the day the bucket carries.
	if want := "deja-2026-07-21-tz"; ss[0].ID != want {
		t.Errorf("bucket id = %q, want %q", ss[0].ID, want)
	}
}

// A relative XDG_DATA_HOME is ignored, the way a relative XDG_CONFIG_HOME
// already is: followed, it puts the notes file in whatever directory the
// command happened to run in (#2790).
func TestNotesIgnoreARelativeDataHome(t *testing.T) {
	t.Setenv("DEJA_NOTES_FILE", "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	t.Setenv("XDG_DATA_HOME", "share")
	if p := NotesFile(); !filepath.IsAbs(p) {
		t.Errorf("NotesFile() = %q for a relative XDG_DATA_HOME, want a path under the home", p)
	}
	abs := filepath.Join(home, "elsewhere")
	t.Setenv("XDG_DATA_HOME", abs)
	if p := NotesFile(); p != filepath.Join(abs, "deja", "notes.jsonl") {
		t.Errorf("NotesFile() = %q, want it under the absolute XDG_DATA_HOME", p)
	}
}

func TestNotesPathAndAppendParse(t *testing.T) {
	home := t.TempDir()
	xdg := filepath.Join(home, "xdg")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("DEJA_NOTES_FILE", "")
	t.Setenv("XDG_DATA_HOME", xdg)
	if got, want := NotesFile(), filepath.Join(xdg, "deja", "notes.jsonl"); got != want {
		t.Fatalf("NotesFile=%q want %q", got, want)
	}
	path := filepath.Join(t.TempDir(), "private", "notes.jsonl")
	t.Setenv("DEJA_NOTES_FILE", path)
	// decision two is the same instant, so the two share a local day in every
	// zone. An hour apart they straddled midnight at UTC-3 (#5044).
	when := time.Date(2026, 1, 2, 3, 4, 5, 0, time.FixedZone("x", 3600))
	if err := AppendNote("app", "decision one", when); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, appendMustRead(t, path, `{"ts":"2026-01-02T02:04:05Z","project":"app","text":"decision two"}`+"\n"+`{"ts":"bad","project":"app","text":"ignored"}`+"\n"+`{"ts":"2026-01-03T00:00:00Z","project":"other","text":"other"}`+"\n"+`{"ts":"2026-01-03T00:00:00Z","project":"app","text":"torn`), 0o600); err != nil {
		t.Fatal(err)
	}
	ss, err := ParseNotesFile(path)
	if err != nil || len(ss) != 2 {
		t.Fatalf("notes=%#v err=%v", ss, err)
	}
	if ss[0].Project != "app" || len(ss[0].Messages) != 2 || ss[1].Project != "other" {
		t.Fatalf("grouped notes=%#v", ss)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	offset := bytes.IndexByte(data, '\n') + 1
	if got, err := ParseNotesFileFromOffset(path, int64(offset)); err != nil || len(got) != 2 {
		t.Fatalf("offset notes=%#v err=%v", got, err)
	}
	if err := AppendNote("", "x", when); err == nil {
		t.Fatal("empty project accepted")
	}
	if err := AppendNote("app", "", when); err == nil {
		t.Fatal("empty text accepted")
	}
	if err := AppendNote("app", "  preserved  ", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		for _, p := range []string{filepath.Dir(path), path} {
			info, statErr := os.Stat(p)
			if statErr != nil {
				t.Fatal(statErr)
			}
			if info.Mode().Perm() != map[bool]os.FileMode{true: 0o600, false: 0o700}[p == path] {
				t.Fatalf("%s mode=%o", p, info.Mode().Perm())
			}
		}
	}
}

func TestNotesSymlinkAndMissingFile(t *testing.T) {
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(t.TempDir(), "missing", "notes.jsonl"))
	if got := LoadNotes(); got != nil {
		t.Fatalf("missing notes=%#v", got)
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("symlinks unavailable")
	}
	t.Setenv("DEJA_NOTES_FILE", link)
	if err := AppendNote("p", "x", time.Now()); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("symlink append err=%v", err)
	}
}

func appendMustRead(t *testing.T, path, suffix string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return append(b, suffix...)
}

// Notes are read straight rather than through parseFiles, so the error was
// dropped on the floor: a notes file the process cannot read looked exactly
// like one with nothing in it, and the user's own decisions left the index
// without a word (#901).
func TestLoadNotesRecordsAFileItCannotRead(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("file permissions do not deny reads here")
	}
	dir := t.TempDir()
	notes := filepath.Join(dir, "notes.jsonl")
	if err := os.WriteFile(notes, []byte(`{"ts":"2026-08-01T10:00:00Z","project":"p","text":"a decision"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_NOTES_FILE", notes)

	DiagSnapshot() // clear anything a neighbour left behind
	if ss := LoadNotes(); len(ss) != 1 {
		t.Fatalf("readable notes loaded %d sessions, want 1", len(ss))
	}
	if _, failed := DiagSnapshot(); len(failed) != 0 {
		t.Errorf("a readable file was reported as failed: %v", failed)
	}

	// A machine that never wrote a note is not a machine with a problem: this
	// warned about the user's notes on every store that has none (#908).
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(dir, "never-written.jsonl"))
	if ss := LoadNotes(); len(ss) != 0 {
		t.Fatalf("a missing file yielded %d sessions", len(ss))
	}
	if _, failed := DiagSnapshot(); len(failed) != 0 {
		t.Errorf("a notes file that was never written was reported: %v", failed)
	}
	t.Setenv("DEJA_NOTES_FILE", notes)

	if err := os.Chmod(notes, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(notes, 0o600) })
	if ss := LoadNotes(); len(ss) != 0 {
		t.Fatalf("an unreadable file yielded %d sessions", len(ss))
	}
	_, failed := DiagSnapshot()
	if len(failed) != 1 || failed[notes] == "" {
		t.Errorf("the unreadable notes file was not reported: %v", failed)
	}
}

func TestInTempDirCachesEvalTempDirAcrossTMPDIRChanges(t *testing.T) {
	base := t.TempDir()
	realTmp := filepath.Join(base, "real-tmp")
	if err := os.MkdirAll(filepath.Join(realTmp, "work"), 0o755); err != nil {
		t.Fatal(err)
	}
	linkTmp := filepath.Join(base, "link-tmp")
	if err := os.Symlink(realTmp, linkTmp); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	otherTmp := filepath.Join(base, "other-tmp")
	if err := os.MkdirAll(filepath.Join(otherTmp, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "outside", "file.go")
	if err := os.MkdirAll(filepath.Dir(outside), 0o755); err != nil {
		t.Fatal(err)
	}
	setTempDir := func(dir string) {
		for _, k := range []string{"TMPDIR", "TMP", "TEMP"} {
			t.Setenv(k, dir)
		}
	}

	setTempDir(linkTmp)
	rawUnderTmp := filepath.Join(linkTmp, "work", "a.go")
	resolvedUnderTmp := filepath.Join(evalTempDirForTest(t, linkTmp), "work", "a.go")
	realExisting := filepath.Join(realTmp, "work", "existing.go")
	if err := os.WriteFile(realExisting, []byte("package work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !inTempDir(rawUnderTmp) {
		t.Fatalf("inTempDir(%q) = false under symlink TMPDIR %q", rawUnderTmp, linkTmp)
	}
	if !inTempDir(resolvedUnderTmp) {
		t.Fatalf("inTempDir(%q) = false for symlink target of TMPDIR %q", resolvedUnderTmp, linkTmp)
	}
	if !inTempDir(realExisting) {
		t.Fatalf("inTempDir(%q) = false for existing file in symlink target of TMPDIR %q", realExisting, linkTmp)
	}
	if inTempDir(outside) {
		t.Fatalf("inTempDir(%q) = true outside TMPDIR %q", outside, linkTmp)
	}

	setTempDir(otherTmp)
	if inTempDir(rawUnderTmp) || inTempDir(resolvedUnderTmp) || inTempDir(realExisting) {
		t.Fatalf("inTempDir still treated old TMPDIR %q as temp after change to %q", linkTmp, otherTmp)
	}
	if !inTempDir(filepath.Join(otherTmp, "sub", "b.go")) {
		t.Fatalf("inTempDir = false after switching TMPDIR to %q", otherTmp)
	}
}

func evalTempDirForTest(t *testing.T, dir string) string {
	t.Helper()
	got, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return got
}
