package index

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
)

// A Claude Code fork opens with its source's turns rewritten under its own
// id. Forgetting the source leaves that copy searchable under the fork, so
// forget names the fork rather than saying nothing.
func TestForgetNamesTheForkThatHoldsACopy(t *testing.T) {
	h := newTwoWayEnv(t)
	opening := hPrompt("app", "s1", 2, 0, "rotate the staging signing key") +
		hSay("app", "s1", 2, 1, "Rotated it and updated the verifier.")
	h.put("app", "s1", opening)
	// The same lines with the fork's id, then a turn of its own.
	fork := hPrompt("app", "s9", 2, 0, "rotate the staging signing key") +
		hSay("app", "s9", 2, 1, "Rotated it and updated the verifier.") +
		hPrompt("app", "s9", 2, 5, "now the production one")
	h.put("app", "s9", fork)
	h.put("svc", "s5", hPrompt("svc", "s5", 3, 0, "unrelated cache work"))
	dir := filepath.Join(h.tmp, "a.db")
	if err := Ensure(dir, "claude", false, nil); err != nil {
		t.Fatal(err)
	}
	res, err := Forget(dir, ForgetOptions{Session: "s1", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"claude:s9"}; !reflect.DeepEqual(res.Copies, want) {
		t.Fatalf("copies = %v, want %v", res.Copies, want)
	}
	// And the other way: forgetting the fork names the source it copied.
	res, err = Forget(dir, ForgetOptions{Session: "s9", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"claude:s1"}; !reflect.DeepEqual(res.Copies, want) {
		t.Fatalf("copies of the fork = %v, want %v", res.Copies, want)
	}
}

// A Copilot CLI sub-agent's records sit in its parent's events.jsonl and are
// read as a session of their own. Forgetting the parent left them searchable
// (#5216).
func TestForgetCopilotParentTakesItsInlineSubagent(t *testing.T) {
	h := newTwoWayEnv(t)
	root := filepath.Join(h.tmp, "copilot")
	t.Setenv("DEJA_COPILOT_ROOT", root)
	const parent, child, other = "f67048ad-042c-42f4-ac33-5db51c4d48b0", "717532a2-bf69-4164-be09-03daacd1762f", "aaaa1111-0000-4000-8000-000000000000"
	write := func(id string, lines ...string) {
		dir := filepath.Join(root, id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	start := func(id string) string {
		return `{"type":"session.start","data":{"sessionId":"` + id + `","startTime":"2026-10-18T05:31:46.707Z","context":{"cwd":"/Users/x/work/app"}},"timestamp":"2026-10-18T05:31:46.707Z"}`
	}
	write(parent, start(parent),
		`{"type":"user.message","data":{"content":"write the notes with a helper"},"timestamp":"2026-10-18T05:31:47.305Z"}`,
		`{"type":"subagent.started","agentId":"`+child+`","data":{"agentName":"general-purpose"},"timestamp":"2026-10-18T05:31:47.356Z"}`,
		`{"type":"user.message","agentId":"`+child+`","data":{"content":"draft the zanzibarquill notes"},"timestamp":"2026-10-18T05:31:47.399Z"}`,
		`{"type":"assistant.message","agentId":"`+child+`","data":{"content":"drafted the zanzibarquill notes"},"timestamp":"2026-10-18T05:31:49.063Z"}`,
	)
	write(other, start(other), `{"type":"user.message","data":{"content":"unrelated cache work"},"timestamp":"2026-10-18T06:00:00.000Z"}`)
	dir := filepath.Join(h.tmp, "a.db")
	if err := Ensure(dir, "copilot", false, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := FindByID(dir, child); !ok {
		t.Fatalf("the sub-agent is not indexed as its own session")
	}
	res, err := Forget(dir, ForgetOptions{Session: parent})
	if err != nil {
		t.Fatal(err)
	}
	if res.Sessions != 2 {
		t.Errorf("forgot %d sessions (%v), want the parent and its sub-agent", res.Sessions, res.Keys)
	}
	if res.Attached != 1 {
		t.Errorf("attached = %d, want the one sub-agent run, which the selector did not name", res.Attached)
	}
	if _, ok, _ := FindByID(dir, child); ok {
		t.Errorf("the sub-agent's run is still indexed after its parent was forgotten")
	}
	if _, ok, _ := FindByID(dir, other); !ok {
		t.Errorf("an unrelated session went too")
	}
	if res.Tombstones != 1 {
		t.Errorf("tombstones = %d, want only the parent's, which covers its runs", res.Tombstones)
	}

	// A run the forgotten session starts later stays out with it.
	const later = "abcdef01-0000-4000-8000-000000000000"
	write(parent, start(parent),
		`{"type":"user.message","data":{"content":"write the notes with a helper"},"timestamp":"2026-10-18T05:31:47.305Z"}`,
		`{"type":"subagent.started","agentId":"`+child+`","data":{"agentName":"general-purpose"},"timestamp":"2026-10-18T05:31:47.356Z"}`,
		`{"type":"user.message","agentId":"`+child+`","data":{"content":"draft the zanzibarquill notes"},"timestamp":"2026-10-18T05:31:47.399Z"}`,
		`{"type":"assistant.message","agentId":"`+child+`","data":{"content":"drafted the zanzibarquill notes"},"timestamp":"2026-10-18T05:31:49.063Z"}`,
		`{"type":"subagent.started","agentId":"`+later+`","data":{"agentName":"explore"},"timestamp":"2026-10-18T07:00:00.000Z"}`,
		`{"type":"user.message","agentId":"`+later+`","data":{"content":"zebrafinch lookup"},"timestamp":"2026-10-18T07:00:01.000Z"}`,
	)
	if err := Ensure(dir, "copilot", false, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := FindByID(dir, later); ok {
		t.Errorf("a run the forgotten session started later was indexed")
	}

	// Unforgetting the parent brings its runs back.
	if _, err := Unforget(dir, "copilot:"+parent, nil); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{parent, child, later} {
		if _, ok, _ := FindByID(dir, id); !ok {
			t.Errorf("%s is still gone after its parent was unforgotten", id)
		}
	}
}

// Matched by --project along with its parent, the run still takes no
// tombstone of its own, so unforgetting the parent brings it back.
func TestForgetCopilotByProjectLeavesTheRunToItsParent(t *testing.T) {
	h := newTwoWayEnv(t)
	root := filepath.Join(h.tmp, "copilot")
	t.Setenv("DEJA_COPILOT_ROOT", root)
	const parent, child = "f67048ad-042c-42f4-ac33-5db51c4d48b0", "717532a2-bf69-4164-be09-03daacd1762f"
	dir0 := filepath.Join(root, parent)
	if err := os.MkdirAll(dir0, 0o755); err != nil {
		t.Fatal(err)
	}
	body := strings.Join([]string{
		`{"type":"session.start","data":{"sessionId":"` + parent + `","startTime":"2026-10-18T05:31:46.707Z","context":{"cwd":"/Users/x/work/app"}},"timestamp":"2026-10-18T05:31:46.707Z"}`,
		`{"type":"user.message","data":{"content":"write the notes with a helper"},"timestamp":"2026-10-18T05:31:47.305Z"}`,
		`{"type":"user.message","agentId":"` + child + `","data":{"content":"draft the notes"},"timestamp":"2026-10-18T05:31:47.399Z"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir0, "events.jsonl"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(h.tmp, "a.db")
	if err := Ensure(dir, "copilot", false, nil); err != nil {
		t.Fatal(err)
	}
	res, err := Forget(dir, ForgetOptions{Project: "work/app"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Sessions != 2 || res.Tombstones != 1 || res.Attached != 1 {
		t.Errorf("sessions/tombstones/attached = %d/%d/%d, want 2/1/1", res.Sessions, res.Tombstones, res.Attached)
	}
	if _, err := Unforget(dir, "copilot:"+parent, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := FindByID(dir, child); !ok {
		t.Errorf("the run stayed forgotten after its parent came back")
	}
}

// A session with a copy in another project that was deleted, and so kept,
// then forgotten: the pass kept the deleted copy's file marked kept, a
// rebuild of the same index did not (#5521).
func TestForgetDropsTheKeptFileOfADeletedCopy(t *testing.T) {
	h := newTwoWayEnv(t)
	a := filepath.Join(h.tmp, "a.db")
	// Tombstones live under XDG_CONFIG_HOME, which the suite shares: an
	// earlier test that forgot an s3 would leave this one nothing to forget.
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(h.tmp, "config"))
	pass := func() {
		t.Helper()
		if err := Ensure(a, "", false, nil); err != nil {
			t.Fatal(err)
		}
	}
	h.put("app", "s1", hPrompt("app", "s1", 2, 0, "why does the pool fail"))
	h.put("app", "s3", hPrompt("app", "s3", 3, 0, "why does the queue fail"))
	pass()
	h.put("fork", "s3", hPrompt("fork", "s3", 3, 0, "copy: why does the queue fail")+
		hBash("fork", "s3", 3, 1, "c1", "make migrate", "ok", false))
	pass()
	if err := os.Remove(h.path("fork", "s3")); err != nil {
		t.Fatal(err)
	}
	pass()
	if _, err := Forget(a, ForgetOptions{Session: "s3"}); err != nil {
		t.Fatal(err)
	}
	pass()
	b := filepath.Join(h.tmp, "b.db")
	copyDir(t, a, b)
	if err := Ensure(b, "", true, nil); err != nil {
		t.Fatal(err)
	}
	diffSnaps(t, "forget after a deleted copy", takeSnap(t, a), takeSnap(t, b))
}

// Every command reads the elided id a result line prints (#853) — forget was
// the last one that did not, answering "nothing was changed" about a session
// that is there (#855). Of all the commands to silently match nothing, this is
// the worst one.
func TestForgetAndUnforgetTakeAnElidedId(t *testing.T) {
	root, dir := allHarnessEnv(t)
	long := "a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0"
	write(t, filepath.Join(root, "claude", "-tmp-p", "s.jsonl"),
		claudeLine(long, "2026-01-02T03:04:05Z", "manneedle here"))
	if err := EnsureForSearch(dir, search.Options{Query: "manneedle", All: true}, false, nil); err != nil {
		t.Fatal(err)
	}

	// Exactly what short() prints for a 40-character id.
	elided := "a1b2c3d4e…d6e7f8a9b0"
	dry, err := Forget(dir, ForgetOptions{Session: elided, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if dry.Sessions != 1 {
		t.Errorf("dry run matched %d sessions with the id from the screen, want 1", dry.Sessions)
	}

	// An elision that belongs to no session still matches nothing.
	if miss, forgetErr := Forget(dir, ForgetOptions{Session: "zzzz…zzzz", DryRun: true}); forgetErr != nil {
		t.Fatal(forgetErr)
	} else if miss.Sessions != 0 {
		t.Errorf("an elision matching nothing dropped %d sessions", miss.Sessions)
	}

	// And the round trip: forget by the printed id, restore by the same string.
	if got, forgetErr := Forget(dir, ForgetOptions{Session: elided}); forgetErr != nil {
		t.Fatal(forgetErr)
	} else if got.Sessions != 1 {
		t.Fatalf("forget matched %d sessions", got.Sessions)
	}
	lifted, err := Unforget(dir, elided, nil)
	if err != nil {
		t.Fatal(err)
	}
	if lifted != 1 {
		t.Errorf("unforget lifted %d tombstones with the id from the screen, want 1", lifted)
	}
	// Other tests in this package share the tombstone file; what matters is
	// that this session is not among what is left.
	for _, key := range Tombstones() {
		if key == "claude:"+long {
			t.Errorf("the restored session is still tombstoned: %v", Tombstones())
		}
	}
}

// A note has no id that survives the crossing: buckets are the reader's local
// day (#911), so the peer sends the same line under an id this machine has
// never seen and the tombstone missed it — deja announced back the line that
// was just deleted (#985).
func TestAForgottenNoteStaysGoneWhenAPeerSendsTheirOwnBucket(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	notes := filepath.Join(tmp, "notes.jsonl")
	t.Setenv("DEJA_NOTES_FILE", notes)
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(tmp, "claude"))
	when := time.Date(2026, 8, 4, 10, 32, 12, 0, time.UTC)
	body := `{"ts":"` + when.Format(time.RFC3339Nano) + `","project":"x29","text":"the ticker window stays at 30s"}` + "\n"
	if err := os.WriteFile(notes, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(tmp, "index.db")
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	local := ""
	metas, err := AllMeta(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range metas {
		if strings.HasPrefix(m.ID, "deja-20") {
			local = m.ID
		}
	}
	if local == "" {
		t.Fatal("the note did not land in a day bucket")
	}
	if _, err = Forget(dir, ForgetOptions{Session: "deja:" + local}); err != nil {
		t.Fatal(err)
	}

	// The peer's copy: same text, same instant, their rendering of the day,
	// which is the other side of midnight from ours. A fixed 08-03 was this
	// machine's own bucket west of UTC-10, and the test then sent no peer id.
	peer := "deja-2026-08-03-x29"
	if local == peer {
		peer = "deja-2026-08-04-x29"
	}
	exp := filepath.Join(tmp, "transfer")
	if err = os.MkdirAll(exp, 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(SyncRecord{Harness: "deja", SessionID: peer,
		Project: "x29", Role: "user", Text: "the ticker window stays at 30s", Time: when})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(exp, "deja-sync.jsonl"), append(b, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	n, err := Import(dir, exp)
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("the forgotten note came back under the peer's bucket: %d records", n)
	}
	if ImportSkippedForgotten() != 1 {
		t.Errorf("the drop was not reported as a forgotten one: %d", ImportSkippedForgotten())
	}

	// The list someone reads names the note once, not once per record.
	for _, k := range Tombstones() {
		if strings.Contains(k, "\x00") {
			t.Errorf("a content key reached the list people read: %q", k)
		}
	}
	if got := TombstoneMatches("deja:" + local); got != 1 {
		t.Errorf("one forgotten note counted as %d sessions", got)
	}

	// Bringing it back has to bring back what the peer still sends, or the
	// next import would drop it in silence.
	if lifted, err := Unforget(dir, "deja:"+local, nil); err != nil || lifted != 1 {
		t.Fatalf("unforget lifted %d: %v", lifted, err)
	}
	if n, err := Import(dir, exp); err != nil || n != 1 {
		t.Errorf("after unforget the peer's copy still could not land: %d records, %v", n, err)
	}
}

// Forget counts the user's own writing apart from transcripts, and the two
// shapes deja files under its own harness are not the same thing: a day bucket
// comes from `remember`, a deja-note- session from `promote`. Calling a day of
// notes a promoted note names something the reader may never have done (#957).
func TestForgetCountsPromotedNotesApartFromDayBuckets(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, filepath.Join(tmp, "home"))
	t.Setenv("USERPROFILE", filepath.Join(tmp, "home"))
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(tmp, "claude"))
	t.Setenv("DEJA_CODEX_ROOT", filepath.Join(tmp, "codex"))
	t.Setenv("DEJA_OPENCODE_DB", filepath.Join(tmp, "opencode.db"))
	notes := filepath.Join(tmp, "notes.jsonl")
	t.Setenv("DEJA_NOTES_FILE", notes)

	store := filepath.Join(tmp, "claude", "proj-p")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	rec := `{"type":"user","sessionId":"s1","timestamp":"2026-07-11T10:00:00Z","cwd":"/p","message":{"role":"user","content":"a session about the ticker"}}` + "\n"
	if err := os.WriteFile(filepath.Join(store, "s1.jsonl"), []byte(rec), 0o644); err != nil {
		t.Fatal(err)
	}
	body := `{"ts":"2026-07-12T09:00:00Z","project":"p","text":"a note of my own"}` + "\n" +
		`{"ts":"2026-07-12T10:00:00Z","project":"p","text":"the decision that held","kind":"promoted","session":"claude:s1","state":"accepted","title":"decision"}` + "\n"
	if err := os.WriteFile(notes, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(tmp, "index.db")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	got, err := Forget(dir, ForgetOptions{Project: "p", DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.Notes != 2 {
		t.Fatalf("counted %d of the user's own sessions, want 2 (a day bucket and a promoted note)", got.Notes)
	}
	if got.Promoted != 1 {
		t.Errorf("counted %d promoted notes, want 1 — the day bucket is not one", got.Promoted)
	}
}

// The undo has to be able to refuse the way forget does, so the count and the
// action share one selector (#961).
func TestTombstoneMatchesCountsWhatUnforgetWouldLift(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, filepath.Join(tmp, "home"))
	t.Setenv("USERPROFILE", filepath.Join(tmp, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(tmp, "claude"))
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(tmp, "notes.jsonl"))

	store := filepath.Join(tmp, "claude", "proj-p")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"ab-one", "ab-two", "zz-other"} {
		rec := `{"type":"user","sessionId":"` + id + `","timestamp":"2026-07-1` + string(rune('1'+i)) + `T10:00:00Z","cwd":"/p","message":{"role":"user","content":"session ` + id + `"}}` + "\n"
		if err := os.WriteFile(filepath.Join(store, id+".jsonl"), []byte(rec), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(tmp, "index.db")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := Forget(dir, ForgetOptions{Session: "ab"}); err != nil {
		t.Fatal(err)
	}

	if n := TombstoneMatches("ab"); n != 2 {
		t.Errorf("TombstoneMatches(\"ab\") = %d, want 2", n)
	}
	if n := TombstoneMatches("claude:"); n != 2 {
		t.Errorf("a harness-scoped prefix counted %d, want 2", n)
	}
	if n := TombstoneMatches("claude:ab-one"); n != 1 {
		t.Errorf("one exact key counted %d, want 1", n)
	}
	if n := TombstoneMatches("nothing-like-this"); n != 0 {
		t.Errorf("a selector matching nothing counted %d", n)
	}
	// And what it counted is what Unforget lifts.
	lifted, err := Unforget(dir, "ab", nil)
	if err != nil {
		t.Fatal(err)
	}
	if lifted != 2 {
		t.Errorf("Unforget lifted %d where the count said 2", lifted)
	}
}

// Forgetting removes the local copy and keeps the session out of later pushes,
// but a machine that already has it keeps it. Saying nothing read as "it is
// gone everywhere" to someone forgetting a customer name (#788).
func TestForgetReportsWhereItWasAlreadyPushed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "store.jsonl")
	started := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	m := Manifest{Sessions: map[string]SessionMeta{
		"claude:s1": {ID: "s1", Harness: "claude", Path: path, Started: started, Updated: started},
	}}
	matched := map[string]bool{"claude:s1": true}

	// Nothing pushed anywhere.
	if peers, exported := pushedTo(m, matched); len(peers) != 0 || exported {
		t.Errorf("with no watermarks: peers=%v exported=%v", peers, exported)
	}

	// A directory export carries no peer name.
	m.ExportWatermarks = map[string]int64{path: started.UnixNano()}
	if peers, exported := pushedTo(m, matched); len(peers) != 0 || !exported {
		t.Errorf("after a directory export: peers=%v exported=%v", peers, exported)
	}

	// Named peers are named, and a watermark older than the session is not a
	// push of it.
	m.ExportWatermarks = map[string]int64{
		"mini\x00" + path:  started.UnixNano(),
		"work\x00" + path:  started.Add(time.Hour).UnixNano(),
		"older\x00" + path: started.Add(-time.Hour).UnixNano(),
	}
	peers, exported := pushedTo(m, matched)
	if exported {
		t.Error("named peers were reported as an unnamed export")
	}
	if len(peers) != 2 || peers[0] != "mini" || peers[1] != "work" {
		t.Errorf("peers = %v, want [mini work]", peers)
	}
}

func TestForgetMultipleSessionsAndDeferRebuild(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	claudeRoot := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	proj := filepath.Join(claudeRoot, "-proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(id, needle string, ts string) {
		rec := fmt.Sprintf(`{"type":"user","message":{"role":"user","content":%q},"timestamp":%q,"sessionId":%q,"cwd":"/proj"}`+"\n",
			needle, ts, id)
		if err := os.WriteFile(filepath.Join(proj, id+".jsonl"), []byte(rec), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("s1", "deferredneedleone", "2026-07-11T10:00:00Z")
	write("s2", "deferredneedletwo", "2026-07-11T11:00:00Z")
	write("s3", "deferredneedlethree", "2026-07-11T12:00:00Z")

	dir := filepath.Join(tmp, "index.db")
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}

	res, err := Forget(dir, ForgetOptions{
		Sessions:     []string{"s1", "s2"},
		DeferRebuild: true,
	})
	if err != nil {
		t.Fatalf("Forget(DeferRebuild): %v", err)
	}
	if !res.Deferred || res.Tombstones != 2 || res.Sessions != 2 {
		t.Fatalf("unexpected ForgetResult: %+v", res)
	}
	if !Tombstoned("claude:s1") || !Tombstoned("claude:s2") || Tombstoned("claude:s3") {
		t.Fatalf("tombstones = %v", Tombstones())
	}

	// Even before rebuild, search, RecentMatchingCounted, and FindByPrefix exclude s1 and s2.
	for _, needle := range []string{"deferredneedleone", "deferredneedletwo"} {
		ss, serr := Search(dir, search.Options{Query: needle, All: true})
		if serr != nil {
			t.Fatalf("Search(%q): %v", needle, serr)
		}
		if len(ss) != 0 {
			t.Errorf("Search(%q) returned tombstoned session before rebuild: %+v", needle, ss)
		}
	}
	if ss, serr := Search(dir, search.Options{Query: "deferredneedlethree", All: true}); serr != nil || len(ss) != 1 || ss[0].ID != "s3" {
		t.Errorf("Search(s3) = (%+v, %v), want s3", ss, serr)
	}
	recent, total, rerr := RecentMatchingCounted(dir, 10, search.Options{})
	if rerr != nil || total != 1 || len(recent) != 1 || recent[0].ID != "s3" {
		t.Errorf("RecentMatchingCounted = (%+v, %d, %v), want only s3", recent, total, rerr)
	}
	if _, ok, _ := FindByPrefix(dir, "s1"); ok {
		t.Error("FindByPrefix(s1) returned tombstoned session")
	}
	if _, ok, _ := FindByIdentity(dir, "claude", "s2"); ok {
		t.Error("FindByIdentity(s2) returned tombstoned session")
	}

	// Next rebuild drops the tombstoned sessions from the index on disk.
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("Ensure rebuild: %v", err)
	}
	indexed := IndexedSessionKeys(dir)
	if indexed["claude:s1"] || indexed["claude:s2"] || !indexed["claude:s3"] {
		t.Errorf("IndexedSessionKeys after rebuild = %v, want only claude:s3", indexed)
	}
}

func TestReadManifestCachedAllowlist(t *testing.T) {
	allowedCached := map[string]bool{
		"AnswersWhileRebuilding": true,
		"BuiltSearchOnly":        true,
		"DamageReason":           true,
		"EnsureUnlessBusy":       true,
		"ExclusionsChanged":      true,
		"FormatDirection":        true,
		"HarnessUnreadCountsFor": true,
		"HookDamaged":            true,
		"IndexedSessionKeys":     true,
		"IngestHealth":           true,
		"IsCurrentVersion":       true,
		"ManifestBuiltAt":        true,
		"ManifestSourcesReadAt":  true,
		"ProjectAliasesChanged":  true,
		"ReadStateOf":            true,
		"ReadableSnapshot":       true,
		"Redactions":             true,
		"TouchedAfter":           true,
		"deadRecordsOf":          true,
		"ensureHeldFrom":         true,
		"ensureLocked":           true,
		"filterTombstonedFixes":  true,
		"loadRecordTables":       true,
		"manualCheck":            true,
		"priorToolFingerprint":   true,
		"readVisibleManifest":    true,
		"searchOnlyFor":          true,
		"servable":               true,
		"staleLocked":            true,
		"walkRecordsStable":      true,
	}

	fset := token.NewFileSet()
	goFiles, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("Glob: %v", err)
	}
	for _, filePath := range goFiles {
		if strings.HasSuffix(filePath, "_test.go") {
			continue
		}
		file, perr := parser.ParseFile(fset, filePath, nil, 0)
		if perr != nil {
			t.Fatalf("ParseFile(%s): %v", filePath, perr)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				id, ok := call.Fun.(*ast.Ident)
				if !ok {
					return true
				}
				if id.Name == "readManifestCached" && !allowedCached[fn.Name.Name] {
					pos := fset.Position(call.Pos())
					t.Errorf("%s:%d (%s): unexpected call to readManifestCached; use readVisibleManifest for visible sessions",
						filepath.Base(filePath), pos.Line, fn.Name.Name)
				}
				if id.Name == "withoutTombstonedSessions" && fn.Name.Name != "readVisibleManifest" {
					pos := fset.Position(call.Pos())
					t.Errorf("%s:%d (%s): unexpected call to withoutTombstonedSessions outside readVisibleManifest",
						filepath.Base(filePath), pos.Line, fn.Name.Name)
				}
				return true
			})
		}
	}
}

func TestForgetDeferRebuildHidesEverywhereAndRebuilds(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, filepath.Join(tmp, "home"))
	t.Setenv("USERPROFILE", filepath.Join(tmp, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	claudeRoot := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	t.Setenv("DEJA_CODEX_ROOT", filepath.Join(tmp, "codex"))
	t.Setenv("DEJA_OPENCODE_DB", filepath.Join(tmp, "opencode.db"))
	proj := filepath.Join(claudeRoot, "-proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}

	recentTS := time.Now().UTC().Add(-1 * time.Hour).Format(time.RFC3339)
	s1Lines := strings.Join([]string{
		fmt.Sprintf(`{"type":"user","message":{"role":"user","content":"Investigate the s1 build failure and keep this decision"},"timestamp":%q,"sessionId":"s1","cwd":"/proj"}`, recentTS),
		fmt.Sprintf(`{"type":"assistant","message":{"role":"assistant","content":"We decided to switch the local verification cache over to s1token for faster runs."},"timestamp":%q,"sessionId":"s1","cwd":"/proj"}`, recentTS),
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(proj, "s1.jsonl"), []byte(s1Lines), 0o644); err != nil {
		t.Fatal(err)
	}
	s2Lines := fmt.Sprintf(`{"type":"user","message":{"role":"user","content":"Keep session s2 active in the corpus for regression comparison."},"timestamp":%q,"sessionId":"s2","cwd":"/proj"}`+"\n", recentTS)
	if err := os.WriteFile(filepath.Join(proj, "s2.jsonl"), []byte(s2Lines), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(tmp, "index.db")
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	writeFixTables(dir, []FixPair{
		{Sig: 991122, Error: "make check-s1 failed", Command: "make check-s1-fixed", Key: "claude:s1", When: time.Now(), Project: "/proj", Repaired: true},
	})
	if !HasRecordOfRole(dir, "assistant") {
		t.Fatal("HasRecordOfRole(assistant) = false before Forget; want true from s1")
	}
	if fixes := ReadFixes(dir); len(fixes) != 1 {
		t.Fatalf("ReadFixes before Forget = %d, want 1", len(fixes))
	}

	// Verify imported session matching by OrigID.
	if !isTombstonedMeta(SessionMeta{Harness: "claude", ID: "imported-s1", OrigID: "s1"}, map[string]bool{"claude:s1": true}) {
		t.Error("isTombstonedMeta did not match imported session via Harness+OrigID")
	}

	res, err := Forget(dir, ForgetOptions{
		Session:      "s1",
		DeferRebuild: true,
	})
	if err != nil {
		t.Fatalf("Forget(DeferRebuild): %v", err)
	}
	if !res.Deferred || res.Tombstones != 1 || res.Sessions != 1 {
		t.Fatalf("ForgetResult = %+v", res)
	}

	// Records remain on disk until rebuild, but every public reader hides s1.
	if !IndexedSessionKeys(dir)["claude:s1"] {
		t.Fatal("IndexedSessionKeys lost claude:s1 before rebuild")
	}
	if _, ok, _ := FindByIDPreferProject(dir, "s1", "/proj"); ok {
		t.Error("FindByIDPreferProject returned tombstoned session before rebuild")
	}
	metas, merr := AllMeta(dir)
	if merr != nil || len(metas) != 1 || metas[0].Key() != "claude:s2" {
		t.Errorf("AllMeta = (%+v, %v), want only claude:s2", metas, merr)
	}
	if _, ok := MetaForKey(dir, "claude:s1"); ok {
		t.Error("MetaForKey returned tombstoned claude:s1")
	}
	if cnt, cerr := SessionCount(dir); cerr != nil || cnt != 1 {
		t.Errorf("SessionCount = (%d, %v), want (1, nil)", cnt, cerr)
	}
	recap, rerr := ScanRecap(dir, 24*time.Hour, 3)
	if rerr != nil {
		t.Fatalf("ScanRecap: %v", rerr)
	}
	for _, rs := range recap.Sessions {
		if rs.ID == "s1" {
			t.Errorf("ScanRecap returned tombstoned session s1: %+v", rs)
		}
	}
	ov, oerr := OverviewServable(dir)
	if oerr != nil || ov.Sessions != 1 {
		t.Errorf("OverviewServable = (%+v, %v), want 1 visible session", ov, oerr)
	}
	if HasRecordOfRole(dir, "assistant") {
		t.Error("HasRecordOfRole(assistant) leaked tombstoned s1 assistant record")
	}
	if fixes := ReadFixes(dir); len(fixes) != 0 {
		t.Errorf("ReadFixes returned tombstoned fix pairs: %+v", fixes)
	}
	exportDir := filepath.Join(tmp, "export")
	exported, xerr := Export(dir, exportDir)
	if xerr != nil {
		t.Fatalf("Export: %v", xerr)
	}
	if exported != 1 {
		t.Errorf("Export wrote %d records, want 1 (s2 only)", exported)
	}
	recs, rErr := ReadRecords(dir)
	if rErr != nil {
		t.Fatalf("ReadRecords: %v", rErr)
	}
	for _, rec := range recs {
		if rec.Record.Key == "claude:s1" {
			t.Errorf("ReadRecords leaked tombstoned s1 record: %+v", rec.Record)
		}
	}
	if len(recs) != 1 || recs[0].Record.Key != "claude:s2" {
		t.Errorf("ReadRecords = %+v, want only claude:s2", recs)
	}

	// Index must report stale while deferred tombstones remain in manifest.
	if fresh, _, _ := CheckUpToDate(dir, ""); fresh {
		t.Error("CheckUpToDate reported fresh while deferred tombstones exist in manifest")
	}
	if stale, serr := EnsureForSearchStale(dir, query.Options{}, nil); serr != nil || !stale {
		t.Errorf("EnsureForSearchStale = (%v, %v), want (true, nil)", stale, serr)
	}

	// Non-forced Ensure must detect deferred tombstones and trigger rebuild automatically.
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatalf("Ensure after deferred Forget: %v", err)
	}
	indexed := IndexedSessionKeys(dir)
	if indexed["claude:s1"] || !indexed["claude:s2"] {
		t.Errorf("IndexedSessionKeys after Ensure = %v, want only claude:s2", indexed)
	}
	if fresh, _, _ := CheckUpToDate(dir, ""); !fresh {
		t.Error("CheckUpToDate reported stale after rebuild cleared deferred tombstones")
	}
}

func TestForgetMatchedBySelectorExcludesAttachedSubagents(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, filepath.Join(tmp, "home"))
	t.Setenv("USERPROFILE", filepath.Join(tmp, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(tmp, "claude"))
	t.Setenv("DEJA_CODEX_ROOT", filepath.Join(tmp, "codex"))
	t.Setenv("DEJA_OPENCODE_DB", filepath.Join(tmp, "opencode.db"))
	copilotRoot := filepath.Join(tmp, "copilot")
	t.Setenv("DEJA_COPILOT_ROOT", copilotRoot)

	parentID := "f67048ad-042c-42f4-ac33-5db51c4d48b0"
	childID := "717532a2-bf69-4164-be09-03daacd1762f"
	sdir := filepath.Join(copilotRoot, parentID)
	if err := os.MkdirAll(sdir, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := []string{
		`{"type":"session.start","data":{"sessionId":"` + parentID + `","copilotVersion":"1.0.98","startTime":"2026-10-18T05:31:46.707Z","context":{"cwd":"/app"}},"timestamp":"2026-10-18T05:31:46.707Z","parentId":null}`,
		`{"type":"user.message","data":{"content":"run subagent task"},"timestamp":"2026-10-18T05:31:47.305Z"}`,
		`{"type":"tool.execution_start","data":{"toolCallId":"call_task","toolName":"task","arguments":{"description":"task","prompt":"helper work","agent_type":"general-purpose","name":"helper"}},"timestamp":"2026-10-18T05:31:47.355Z"}`,
		`{"type":"subagent.started","agentId":"` + childID + `","data":{"toolCallId":"call_task","agentName":"general-purpose","agentDisplayName":"helper","agentType":"general-purpose","resumable":false},"timestamp":"2026-10-18T05:31:47.356Z"}`,
		`{"type":"user.message","agentId":"` + childID + `","data":{"content":"helper work"},"timestamp":"2026-10-18T05:31:47.399Z"}`,
		`{"type":"assistant.message","agentId":"` + childID + `","data":{"content":"helper done","parentToolCallId":"call_task"},"timestamp":"2026-10-18T05:31:49.063Z"}`,
		`{"type":"subagent.completed","agentId":"` + childID + `","data":{"toolCallId":"call_task","agentName":"general-purpose"},"timestamp":"2026-10-18T05:31:49.064Z"}`,
		`{"type":"assistant.message","data":{"content":"finished helper work"},"timestamp":"2026-10-18T05:31:51.660Z"}`,
	}
	if err := os.WriteFile(filepath.Join(sdir, "events.jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(tmp, "index.db")
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	res, err := Forget(dir, ForgetOptions{
		Sessions: []string{parentID},
		DryRun:   true,
	})
	if err != nil {
		t.Fatalf("Forget(DryRun): %v", err)
	}
	if res.Attached != 1 {
		t.Fatalf("res.Attached = %d, want 1", res.Attached)
	}
	got := res.MatchedBySelector[parentID]
	if len(got) != 1 || got[0] != "copilot:"+parentID {
		t.Fatalf("MatchedBySelector[%q] = %v, want [copilot:%s]", parentID, got, parentID)
	}
}

func TestForgetDeferRebuildAllSessionsHidesReadRecords(t *testing.T) {
	tmp := t.TempDir()
	setHome(t, filepath.Join(tmp, "home"))
	t.Setenv("USERPROFILE", filepath.Join(tmp, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	claudeRoot := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	t.Setenv("DEJA_CODEX_ROOT", filepath.Join(tmp, "codex"))
	t.Setenv("DEJA_OPENCODE_DB", filepath.Join(tmp, "opencode.db"))
	proj := filepath.Join(claudeRoot, "-proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}

	recentTS := time.Now().UTC().Add(-1 * time.Hour).Format(time.RFC3339)
	s1Lines := fmt.Sprintf(`{"type":"user","message":{"role":"user","content":"Only session s1 in store"},"timestamp":%q,"sessionId":"s1","cwd":"/proj"}`+"\n", recentTS)
	if err := os.WriteFile(filepath.Join(proj, "s1.jsonl"), []byte(s1Lines), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(tmp, "index.db")
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	res, err := Forget(dir, ForgetOptions{Sessions: []string{"s1"}, DeferRebuild: true})
	if err != nil {
		t.Fatalf("Forget(DeferRebuild): %v", err)
	}
	if !res.Deferred || res.Sessions != 1 {
		t.Fatalf("Forget result = %+v, want Deferred=true Sessions=1", res)
	}
	recs, err := ReadRecords(dir)
	if err != nil {
		t.Fatalf("ReadRecords: %v", err)
	}
	if len(recs) != 0 {
		t.Fatalf("ReadRecords = %+v, want 0 records when only session is tombstoned", recs)
	}
}

func TestRebuildDropsImportedSessionWhoseOrigIDIsTombstoned(t *testing.T) {
	peer := newTwoWayEnv(t)
	t.Setenv("DEJA_MACHINE", "peerbox")
	peer.put("proj", "s1", hPrompt("proj", "s1", 1, 0, "peer retry budget note")+hSay("proj", "s1", 1, 1, "peer retry answer"))
	peerDir := filepath.Join(peer.tmp, "peer-index.db")
	if err := Ensure(peerDir, "", false, nil); err != nil {
		t.Fatalf("peer Ensure: %v", err)
	}
	batchDir := filepath.Join(peer.tmp, "batch")
	exported, err := Export(peerDir, batchDir)
	if err != nil || exported == 0 {
		t.Fatalf("peer Export = (%d, %v), want >0", exported, err)
	}

	local := newTwoWayEnv(t)
	t.Setenv("DEJA_MACHINE", "localbox")
	local.put("proj", "s1", hPrompt("proj", "s1", 2, 0, "local retry budget note")+hSay("proj", "s1", 2, 1, "local retry answer"))
	dir := filepath.Join(local.tmp, "local-index.db")
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatalf("local Ensure: %v", err)
	}
	imported, err := Import(dir, batchDir)
	if err != nil || imported == 0 {
		t.Fatalf("local Import = (%d, %v), want >0", imported, err)
	}

	importedKey := model.SessionKey("claude", ImportedSessionID("claude", "s1"))
	before, err := readManifest(dir)
	if err != nil {
		t.Fatalf("readManifest before Forget: %v", err)
	}
	if _, ok := before.Sessions[importedKey]; !ok {
		t.Fatalf("manifest missing imported session %s before Forget: %v", importedKey, before.Sessions)
	}

	if _, err := Forget(dir, ForgetOptions{Session: "s1"}); err != nil {
		t.Fatalf("Forget: %v", err)
	}

	checkClean := func(phase string) {
		t.Helper()
		m, err := readManifest(dir)
		if err != nil {
			t.Fatalf("%s: readManifest: %v", phase, err)
		}
		if _, ok := m.Sessions["claude:s1"]; ok {
			t.Errorf("%s: manifest kept tombstoned claude:s1", phase)
		}
		if _, ok := m.Sessions[importedKey]; ok {
			t.Errorf("%s: manifest kept imported copy %s whose OrigID is tombstoned", phase, importedKey)
		}
		recs, err := ReadRecords(dir)
		if err != nil {
			t.Fatalf("%s: ReadRecords: %v", phase, err)
		}
		for _, rec := range recs {
			if rec.Record.Key == "claude:s1" || rec.Record.Key == importedKey {
				t.Errorf("%s: ReadRecords kept tombstoned record %s", phase, rec.Record.Key)
			}
		}
	}

	checkClean("after Forget")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("Ensure rebuild: %v", err)
	}
	checkClean("after rebuild")
}
