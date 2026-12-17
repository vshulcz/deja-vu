package sources

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// codeWhaleCompactionStand is a sessions root with one session worked in
// work, its history saved before a compaction and the summary beside it.
// prefix goes in front of both JSON files; workspace is what the session
// file names, work by default.
type codeWhaleCompactionStand struct {
	root, work, arts string
	write            func(p, body string)
}

func newCodeWhaleCompactionStand(t *testing.T) *codeWhaleCompactionStand {
	t.Helper()
	root := filepath.Join(t.TempDir(), "sessions")
	t.Setenv("DEJA_CODEWHALE_ROOT", root)
	t.Setenv("CODEWHALE_HOME", filepath.Join(root, "..", "home"))
	st := &codeWhaleCompactionStand{root: root, work: t.TempDir(), arts: filepath.Join(root, "s1", "artifacts")}
	st.write = func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return st
}

func (st *codeWhaleCompactionStand) session(prefix, id, workspace string) {
	st.write(filepath.Join(st.root, "s1.json"), prefix+`{"metadata":{"id":"`+id+`","title":"tokenizer","workspace":`+quoteJSON(workspace)+`,"created_at":"2026-10-07T10:00:00Z"},"messages":[]}`)
}

func (st *codeWhaleCompactionStand) compaction(prefix, checkpoint, text string) {
	st.write(filepath.Join(st.arts, "context-transfer-"+checkpoint+".json"), prefix+`[{"role":"user","content":[{"type":"text","text":"`+text+`"}]},{"role":"assistant","content":[{"type":"text","text":"looking"}]}]`)
	st.write(filepath.Join(st.arts, "context-transfer-"+checkpoint+".md"), "summary of "+text)
}

// A session file and a saved history CodeWhale wrote with a UTF-8 BOM are
// read like any other: the metadata is kept and the history decodes.
func TestCodeWhaleCompactionReadsBOMPrefixedFiles(t *testing.T) {
	st := newCodeWhaleCompactionStand(t)
	st.session(string(utf8BOM), "s1", st.work)
	st.compaction(string(utf8BOM), "a", "fix the tokenizer test")
	since := time.Now().Add(-time.Minute)
	got, found, err := ReadCodeWhaleCompactionIfNew(st.work, since, nil)
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if got.Session.ID != "s1" || got.Session.Title != "tokenizer" || got.Workspace != st.work {
		t.Errorf("metadata dropped: id=%q title=%q workspace=%q", got.Session.ID, got.Session.Title, got.Workspace)
	}
	if len(got.Session.Messages) == 0 || got.Session.Messages[0].Text != "fix the tokenizer test" {
		t.Errorf("history %+v", got.Session.Messages)
	}
}

// A whitespace-only metadata id is no id: the directory name stands in, as
// it does when the id is missing.
func TestCodeWhaleCompactionFallsBackFromABlankID(t *testing.T) {
	st := newCodeWhaleCompactionStand(t)
	st.session("", "  ", st.work)
	st.compaction("", "a", "fix the tokenizer test")
	got, found, err := ReadCodeWhaleCompactionIfNew(st.work, time.Now().Add(-time.Minute), nil)
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if got.Session.ID != "s1" || got.NativeSessionID != "s1" {
		t.Errorf("id %q native %q, want the directory name", got.Session.ID, got.NativeSessionID)
	}
}

// Two spellings of one directory compare equal: a file:// URI and a ~/ path
// name the same key as the plain path.
func TestCodeWhaleCompactionSameDirKeyReadsURIsAndTilde(t *testing.T) {
	dir := t.TempDir()
	want := sameDirKey(dir)
	if want == "" {
		t.Fatal("empty key for a real directory")
	}
	uri := "file://" + filepath.ToSlash(dir)
	if !strings.HasPrefix(filepath.ToSlash(dir), "/") {
		uri = "file:///" + filepath.ToSlash(dir)
	}
	if got := sameDirKey(uri); got != want {
		t.Errorf("file URI: %q, want %q", got, want)
	}
	if got := sameDirKey(strings.ToUpper(uri[:5]) + uri[5:]); got != want {
		t.Errorf("FILE: URI: %q, want %q", got, want)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	proj := filepath.Join(home, "proj")
	if err := os.Mkdir(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := sameDirKey("~/proj"); got != sameDirKey(proj) {
		t.Errorf("~/proj: %q, want %q", got, sameDirKey(proj))
	}
	if got := sameDirKey(" ~/proj "); got != sameDirKey(proj) {
		t.Errorf("padded ~/proj: %q, want %q", got, sameDirKey(proj))
	}
	if got := sameDirKey("   "); got != "" {
		t.Errorf("blank: %q", got)
	}
}

// A session whose metadata names the workspace as a file:// URI is the
// session of that workspace, asked for by its plain path.
func TestCodeWhaleCompactionMatchesAFileURIWorkspace(t *testing.T) {
	st := newCodeWhaleCompactionStand(t)
	uri := "file://" + filepath.ToSlash(st.work)
	if !strings.HasPrefix(filepath.ToSlash(st.work), "/") {
		uri = "file:///" + filepath.ToSlash(st.work)
	}
	st.session("", "s1", uri)
	st.compaction("", "a", "fix the tokenizer test")
	got, found, err := ReadCodeWhaleCompactionIfNew(st.work, time.Now().Add(-time.Minute), nil)
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if got.Session.ID != "s1" {
		t.Errorf("captured %q", got.Session.ID)
	}
}

// Of the summaries written after since, the newest is the one captured; one
// from before since is not.
func TestCodeWhaleCompactionPicksTheNewestSummaryAfterSince(t *testing.T) {
	st := newCodeWhaleCompactionStand(t)
	st.session("", "s1", st.work)
	st.compaction("", "old", "the old round")
	st.compaction("", "new", "the new round")
	now := time.Now()
	stamp := func(checkpoint string, at time.Time) {
		t.Helper()
		md := filepath.Join(st.arts, "context-transfer-"+checkpoint+".md")
		if err := os.Chtimes(md, at, at); err != nil {
			t.Fatal(err)
		}
	}
	stamp("old", now.Add(-10*time.Minute))
	stamp("new", now.Add(-2*time.Minute))
	got, found, err := ReadCodeWhaleCompactionIfNew(st.work, now.Add(-time.Hour), nil)
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	if !strings.HasSuffix(got.Path, "context-transfer-new.json") || got.Session.Messages[0].Text != "the new round" {
		t.Errorf("captured %s %+v", got.Path, got.Session.Messages)
	}
	if _, found, _ := ReadCodeWhaleCompactionIfNew(st.work, now.Add(-time.Minute), nil); found {
		t.Error("a summary from before since was taken")
	}
}

// A compaction whose fingerprint seen already knows is skipped before the
// history is read: a history that would not decode is never an error.
func TestCodeWhaleCompactionSkipsASeenFingerprint(t *testing.T) {
	st := newCodeWhaleCompactionStand(t)
	st.session("", "s1", st.work)
	st.compaction("", "a", "fix the tokenizer test")
	since := time.Now().Add(-time.Minute)
	first, found, err := ReadCodeWhaleCompactionIfNew(st.work, since, func(string) bool { return false })
	if err != nil || !found {
		t.Fatalf("found=%v err=%v", found, err)
	}
	st.write(filepath.Join(st.arts, "context-transfer-a.json"), "not json")
	var asked []string
	_, found, err = ReadCodeWhaleCompactionIfNew(st.work, since, func(fp string) bool {
		asked = append(asked, fp)
		return true
	})
	if err != nil || found {
		t.Fatalf("seen compaction: found=%v err=%v", found, err)
	}
	if len(asked) != 1 || asked[0] != first.Fingerprint {
		t.Errorf("seen asked %q, want the captured fingerprint %q", asked, first.Fingerprint)
	}
	if _, _, err := ReadCodeWhaleCompactionIfNew(st.work, since, func(string) bool { return false }); err == nil {
		t.Error("an unreadable history passed when not seen")
	}
}
