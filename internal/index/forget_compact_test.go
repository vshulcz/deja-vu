package index

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/evidence"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/search"
)

// writeClaudeTwo seeds two Claude transcripts with distinct needles.
func writeClaudeTwo(t *testing.T, tmp string) (dir, s2 string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	proj := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-proj")
	s1 := filepath.Join(proj, "s1.jsonl")
	s2 = filepath.Join(proj, "s2.jsonl")
	write(t, s1, claudeLine("s1", "2026-07-11T10:00:00Z", "deadneedle one")+
		claudeLine("s1", "2026-07-11T10:00:01Z", "deadneedle two"))
	write(t, s2, claudeLine("s2", "2026-07-11T11:00:00Z", "keepneedle stays"))
	dir = filepath.Join(tmp, "index")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	return dir, s2
}

// A default `deja forget` compacts the existing index instead of re-reading
// the stores: the forgotten session's records, postings and manifest row are
// gone physically, the other session keeps what the index held, and a
// transcript the index has never read is not picked up by the forget (#6955).
func TestForgetCompactsFromIndexWithoutReadingTranscripts(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	dir, s2 := writeClaudeTwo(t, tmp)

	// Changes on disk after the last build: s2 is rewritten and a new
	// transcript appears. A full rebuild would read both; compaction must not.
	write(t, s2, claudeLine("s2", "2026-07-11T12:00:00Z", "rawreparsedneedle changed"))
	write(t, filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-proj", "s3.jsonl"),
		claudeLine("s3", "2026-07-11T13:00:00Z", "unindexedneedle new"))

	res, err := Forget(dir, ForgetOptions{Session: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Sessions != 1 || res.Tombstones != 1 || res.Messages != 2 || res.Deferred {
		t.Fatalf("Forget = %+v, want one session, one tombstone, two messages, not deferred", res)
	}

	// The forgotten session is gone from the index; the surviving session
	// still answers with the text the index held (not the rewritten file),
	// and the transcript the index never saw did not enter through forget.
	keys := IndexedSessionKeys(dir)
	if keys["claude:s1"] || !keys["claude:s2"] || keys["claude:s3"] {
		t.Errorf("IndexedSessionKeys = %v, want only claude:s2", keys)
	}
	for _, q := range []string{"deadneedle", "rawreparsedneedle", "unindexedneedle"} {
		if ss, serr := Search(dir, search.Options{Query: q, All: true}); serr != nil || len(ss) != 0 {
			t.Errorf("Search(%q) = (%+v, %v), want no results", q, ss, serr)
		}
	}
	if ss, serr := Search(dir, search.Options{Query: "keepneedle", All: true}); serr != nil || len(ss) != 1 || ss[0].ID != "s2" {
		t.Errorf("Search(keepneedle) = (%+v, %v), want s2", ss, serr)
	}

	// Physical erasure: the dead record's text is not left in the log or
	// the postings, and it is not in the session catalog either.
	raw, err := os.ReadFile(filepath.Join(dir, "records.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(raw, []byte("deadneedle")) {
		t.Error("records.bin still holds the forgotten session's text")
	}
	if !bytes.Contains(raw, []byte("keepneedle")) {
		t.Error("records.bin lost the surviving session's text")
	}
	if p, ok := bucketPath(dir, "deadneedle"); ok {
		if data, rerr := readBucket(p); rerr == nil && len(data["deadneedle"]) > 0 {
			t.Errorf("postings still hold deadneedle: %v", data["deadneedle"])
		}
	}
	recs, err := ReadRecords(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if r.Record.Key == "claude:s1" {
			t.Errorf("ReadRecords returned a forgotten record: %+v", r.Record)
		}
	}
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Sessions["claude:s1"]; ok {
		t.Error("the manifest still lists the forgotten session")
	}
	if _, ok := m.Sessions["claude:s2"]; !ok {
		t.Error("the manifest lost the surviving session")
	}
	if len(m.DeadRecords) != 0 || m.DeadBytes != 0 {
		t.Errorf("compaction left dead records behind: dead=%d bytes=%d", len(m.DeadRecords), m.DeadBytes)
	}
	if _, ok := m.Files[s2]; !ok {
		t.Error("the manifest lost the surviving transcript's file state")
	}

	// The next incremental pass still picks up what changed on disk.
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	if ss, serr := Search(dir, search.Options{Query: "rawreparsedneedle", All: true}); serr != nil || len(ss) != 1 {
		t.Errorf("after index, Search(rawreparsedneedle) = (%+v, %v), want the rewritten s2", ss, serr)
	}
	if ss, serr := Search(dir, search.Options{Query: "unindexedneedle", All: true}); serr != nil || len(ss) != 1 {
		t.Errorf("after index, Search(unindexedneedle) = (%+v, %v), want s3", ss, serr)
	}
}

// Tombstones written by an earlier deferred forget are physically compacted
// when a later default forget runs, and forgetting the last session leaves a
// valid empty index (#6955).
func TestForgetCompactionDropsPendingDeferredTombstones(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	dir, _ := writeClaudeTwo(t, tmp)

	deferred, err := Forget(dir, ForgetOptions{Session: "s1", DeferRebuild: true})
	if err != nil || !deferred.Deferred {
		t.Fatalf("Forget(defer) = (%+v, %v), want deferred", deferred, err)
	}
	if !IndexedSessionKeys(dir)["claude:s1"] {
		t.Fatal("premise: deferred forget left s1's index row in place")
	}

	res, err := Forget(dir, ForgetOptions{Session: "s2"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Sessions != 1 || res.Tombstones != 1 || res.Deferred {
		t.Fatalf("Forget = %+v", res)
	}
	if keys := IndexedSessionKeys(dir); len(keys) != 0 {
		t.Errorf("IndexedSessionKeys = %v, want an empty index", keys)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "records.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 0 {
		t.Errorf("records.bin still holds %d bytes after forgetting every session", len(raw))
	}
	recs, err := ReadRecords(dir)
	if err != nil || len(recs) != 0 {
		t.Errorf("ReadRecords = (%d records, %v), want none", len(recs), err)
	}
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Sessions) != 0 {
		t.Errorf("manifest sessions = %v, want none", m.Sessions)
	}
	if fresh, _, _ := CheckUpToDate(dir, ""); !fresh {
		t.Error("the compacted empty index still reports stale")
	}
}

// Sidecars keyed by session lose the forgotten session's entries and keep
// the surviving session's on the compaction path.
func TestForgetCompactionPrunesSidecars(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	dir, _ := writeClaudeTwo(t, tmp)
	now := time.Now()
	writeFixTables(dir, []FixPair{
		{Sig: 991101, Error: "gone fix error", Command: "gone fix command", Key: "claude:s1", When: now, Project: "/proj", Repaired: true},
		{Sig: 991102, Error: "kept fix error", Command: "kept fix command", Key: "claude:s2", When: now, Project: "/proj", Repaired: true},
	})

	if _, err := Forget(dir, ForgetOptions{Session: "s1"}); err != nil {
		t.Fatal(err)
	}
	fixes := ReadFixes(dir)
	if len(fixes) != 1 || fixes[0].Key != "claude:s2" {
		t.Errorf("ReadFixes = %+v, want only the surviving session's pair", fixes)
	}
	if raw, ok := readFixRaw(dir); !ok || len(raw) != 1 || raw[0].Key != "claude:s2" {
		t.Errorf("fixraw = (%+v, %v), want only the surviving session's pair", raw, ok)
	}
}

// A forgotten session's receipt goes with its records while the surviving
// session keeps its own, and the compaction is recorded as a completed pass.
func TestForgetCompactionDropsReceiptsAndRecordsThePass(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	proj := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	receiptTurns(t, filepath.Join(proj, "dead.jsonl"), "dead", 0, "TestForgetDead")
	receiptTurns(t, filepath.Join(proj, "kept.jsonl"), "kept", 0, "TestForgetKept")
	dir := filepath.Join(tmp, "index")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	deadAnswer := "TestForgetDead failed at slug_test.go:41 because the separator is a hyphen, want a_b"
	keptAnswer := "TestForgetKept failed at slug_test.go:41 because the separator is a hyphen, want a_b"
	if r := evidence.Open(dir); r == nil || len(r.Lookup("claude", "dead", deadAnswer)) == 0 {
		t.Fatal("premise: no receipt for the session to forget")
	}
	if st, ok := readCommandsStateFile(dir); !ok || st.Sessions["claude:dead"] == nil {
		t.Fatal("premise: command state holds no entry for the session to forget")
	}
	if st := readCommandFailState(dir); st == nil || st.Acc.Sessions["claude:dead"] == nil {
		t.Fatal("premise: command failure state holds no entry for the session to forget")
	}
	before := len(ReadIndexRuns(dir))
	if _, err := Forget(dir, ForgetOptions{Session: "dead"}); err != nil {
		t.Fatal(err)
	}
	r := evidence.Open(dir)
	if got := r.Lookup("claude", "dead", deadAnswer); len(got) != 0 {
		t.Errorf("forgotten session kept its receipt after compaction: %q", got)
	}
	if got := r.Lookup("claude", "kept", keptAnswer); len(got) == 0 {
		t.Error("compaction dropped the surviving session's receipt")
	}
	// The omitted keys are announced to the state sidecars so their parts
	// for the forgotten session are dropped, not carried.
	if st, ok := readCommandsStateFile(dir); !ok {
		t.Error("commands state unreadable after compaction")
	} else {
		if _, found := st.Sessions["claude:dead"]; found {
			t.Error("command state still holds the forgotten session")
		}
		if _, found := st.Sessions["claude:kept"]; !found {
			t.Error("command state lost the surviving session")
		}
	}
	if st := readCommandFailState(dir); st == nil {
		t.Error("command failure state unreadable after compaction")
	} else {
		if _, found := st.Acc.Sessions["claude:dead"]; found {
			t.Error("command failure state still holds the forgotten session")
		}
		if _, found := st.Acc.Sessions["claude:kept"]; !found {
			t.Error("command failure state lost the surviving session")
		}
	}
	runs := ReadIndexRuns(dir)
	if len(runs) != before+1 || runs[len(runs)-1].Mode != "compact" {
		t.Errorf("index runs after forget = %+v, want one new compact pass", runs[before:])
	}
}

// A session set aside in Empty (no indexable records) is still forgotten and
// removed from Empty by the compaction pass without touching the listed row.
func TestForgetCompactionRemovesSetAsideRow(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	root := os.Getenv("DEJA_CLAUDE_ROOT")
	recallOnly := `{"type":"user","sessionId":"abc","uuid":"u1","timestamp":"2026-10-15T01:00:01.000Z",` +
		`"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1",` +
		`"content":[{"type":"text","text":"<deja-recall>\nRecalled history\n</deja-recall>"}]}]}}` + "\n"
	write(t, filepath.Join(root, "p", "abc.jsonl"), recallOnly)
	write(t, filepath.Join(root, "p", "listed.jsonl"), claudeLine("listed", "2026-10-15T01:00:00Z", "listedneedle stays"))
	dir := filepath.Join(tmp, "index")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	if m, merr := readManifest(dir); merr != nil || len(m.Empty) != 1 {
		t.Fatalf("premise: want one row set aside, got %v (%v)", m.Empty, merr)
	}
	res, err := Forget(dir, ForgetOptions{Session: "abc"})
	if err != nil || res.Sessions != 1 || res.Tombstones != 1 {
		t.Fatalf("Forget = (%+v, %v), want the set-aside row", res, err)
	}
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Empty["claude:abc"]; ok {
		t.Error("the forgotten set-aside row is still in Empty")
	}
	if _, ok := m.Sessions["claude:listed"]; !ok {
		t.Error("the listed session was lost")
	}
	if ss, serr := Search(dir, search.Options{Query: "listedneedle", All: true}); serr != nil || len(ss) != 1 {
		t.Errorf("Search(listedneedle) = (%+v, %v), want listed", ss, serr)
	}
}

// A compaction packet whose session has no manifest row still forgets on an
// indexed store: the packet is removed, no record is touched, and the rest of
// the index is left serving.
func TestForgetCompactionOnlyPacketOnIndexedStore(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	dir, _ := writeClaudeTwo(t, tmp)
	workspace := t.TempDir()
	state := compactionState("native-only", workspace, time.Unix(20, 0))
	if _, err := PutCompaction(dir, state); err != nil {
		t.Fatal(err)
	}
	res, err := Forget(dir, ForgetOptions{Session: "native-only"})
	if err != nil || res.Sessions != 1 || res.Tombstones != 1 {
		t.Fatalf("Forget = (%+v, %v), want the compaction-only session", res, err)
	}
	if _, found, cerr := Compaction(dir, state.SessionID, workspace); cerr != nil || found {
		t.Fatalf("forgotten compaction found=%t err=%v", found, cerr)
	}
	if keys := IndexedSessionKeys(dir); !keys["claude:s1"] || !keys["claude:s2"] {
		t.Errorf("IndexedSessionKeys = %v, want both indexed sessions untouched", keys)
	}
	if ss, serr := Search(dir, search.Options{Query: "keepneedle", All: true}); serr != nil || len(ss) != 1 {
		t.Errorf("Search(keepneedle) = (%+v, %v), want s2", ss, serr)
	}
	if fresh, _, _ := CheckUpToDate(dir, ""); !fresh {
		t.Error("the index is stale after a compaction-only forget")
	}
}

// The compaction pass settles tombstones on compaction packets even when no
// session record matched, and asks the caller to rebuild when the manifest is
// unreadable.
func TestCompactForgottenFiltersCompactionPackets(t *testing.T) {
	if ok, err := compactForgotten(filepath.Join(t.TempDir(), "missing"), map[string]bool{"claude:x": true}); err != nil || ok {
		t.Fatalf("missing manifest: compactForgotten = (%v, %v), want fallback", ok, err)
	}
	tmp := hermeticIndexEnv(t)
	dir, _ := writeClaudeTwo(t, tmp)
	workspace := t.TempDir()
	live := compactionState("kept-native", workspace, time.Unix(20, 0))
	dead := compactionState("dead-native", workspace, time.Unix(21, 0))
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.Compactions = map[string]CompactionState{
		compactionKey(live.SessionID, live.Workspace): live,
		compactionKey(dead.SessionID, dead.Workspace): dead,
	}
	if err = writeManifestOnly(dir, m); err != nil {
		t.Fatal(err)
	}
	ok, err := compactForgotten(dir, map[string]bool{"codex:dead-native": true})
	if err != nil || !ok {
		t.Fatalf("compactForgotten = (%v, %v), want applied", ok, err)
	}
	after, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, found := after.Compactions[compactionKey(dead.SessionID, dead.Workspace)]; found {
		t.Error("the tombstoned compaction packet survived")
	}
	if _, found := after.Compactions[compactionKey(live.SessionID, live.Workspace)]; !found {
		t.Error("the live compaction packet was dropped")
	}
	if len(after.Sessions) != 2 {
		t.Errorf("sessions = %d, want the 2 indexed sessions untouched", len(after.Sessions))
	}
}

// indexFilesContaining walks the index directory and its compaction sidecar
// and returns every file whose bytes contain needle.
func indexFilesContaining(t *testing.T, dir, needle string) []string {
	t.Helper()
	var hits []string
	check := func(path string) {
		b, err := os.ReadFile(path)
		if err != nil {
			return
		}
		if bytes.Contains(b, []byte(needle)) {
			hits = append(hits, path)
		}
	}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		check(path)
		return nil
	})
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("walk %s: %v", dir, err)
	}
	check(dir + ".compactions.gob")
	return hits
}

// containsFileBase reports whether any of paths has the given base name.
func containsFileBase(paths []string, base string) bool {
	for _, p := range paths {
		if filepath.Base(p) == base {
			return true
		}
	}
	return false
}

// containsPath reports whether paths lists target.
func containsPath(paths []string, target string) bool {
	return slices.Contains(paths, target)
}

// A default forget leaves no byte of the forgotten session's content in any
// file of the index directory: records, sessions catalog, buckets,
// recooffsets, manifest, receipts, compaction packets and the derived
// sidecars the build writes from session text.
func TestForgetLeavesNoContentResidue(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	proj := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	const needle = "qzxresidue9"
	const oldNeedle = "qzxresidue9old"
	testName := "Test_" + needle
	deadPath := filepath.Join(proj, "residue1.jsonl")
	// A first version of the transcript, rewritten before forget, leaves a
	// receipt naming oldNeedle in the receipts file until forget rebuilds it.
	write(t, deadPath, hPrompt("app", "residue1", 1, 0, "why does "+oldNeedle+" TestResidueOld fail in slug_test.go")+
		hBash("app", "residue1", 1, 1, "residue1old", "go test -run TestResidueOld ./slug",
			"--- FAIL: TestResidueOld (0.00s)\n    slug_test.go:41: "+oldNeedle+" got \"a-b\" want a_b\nFAIL", true)+
		hSay("app", "residue1", 1, 2, "TestResidueOld failed at slug_test.go:41 because "+oldNeedle+" got a-b, want a_b"))
	write(t, filepath.Join(proj, "residue2.jsonl"), claudeLine("residue2", "2026-06-02T10:00:00Z", "kepttopic stays"))
	dir := filepath.Join(tmp, "index")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	// The rewritten session names the needle in its prompt, failing command,
	// failing output and path, edit path, passing remedy and answer, so
	// every keyed sidecar the build mines from session text holds it. A
	// second forgotten session runs the same failing command, which puts it
	// in the recurring-command table too.
	write(t, deadPath, hPrompt("app", "residue1", 2, 0, "why does "+needle+" "+testName+" fail in "+needle+"_test.go")+
		hSay("app", "residue1", 2, 1, "We settled on `"+needle+"` because it catches the regression.")+
		hBash("app", "residue1", 2, 2, "residue1a", "go test -run "+testName+" ./slug",
			"--- FAIL: "+testName+" (0.00s)\n    "+needle+"_test.go:41: "+needle+" got \"a-b\" want a_b\nFAIL", true)+
		hEdit("app", "residue1", 2, 3, "residue1e", needle+"_test.go", needle+"Old()", needle+"New()")+
		hBash("app", "residue1", 2, 4, "residue1b", "go test -run "+testName+" -count=1 ./slug", "", false)+
		hSay("app", "residue1", 2, 5, testName+" failed at "+needle+"_test.go:41 because "+needle+" got a-b, want a_b"))
	write(t, filepath.Join(proj, "residue1b.jsonl"), hPrompt("app", "residue1b", 3, 0, "check "+needle+" regression")+
		hBash("app", "residue1b", 3, 1, "residue1b1", "go test -run "+testName+" ./slug",
			"--- FAIL: "+testName+" (0.00s)\n    "+needle+"_test.go:41: "+needle+" got \"a-b\" want a_b\nFAIL", true)+
		hSay("app", "residue1b", 3, 2, testName+" failed at "+needle+"_test.go:41 because "+needle+" got a-b, want a_b"))
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	if hits := indexFilesContaining(t, dir, oldNeedle); !containsFileBase(hits, "receipts.bin") {
		t.Fatalf("premise: the earlier transcript version left no receipt in receipts.bin: %v", hits)
	}

	// A compaction packet for the same session carries its text in the
	// manifest, and a second workspace writes the busy-rebuild sidecar file
	// beside the index, so both compaction stores hold the needle.
	workspace := t.TempDir()
	packet := compactionState("residue1", workspace, time.Now())
	packet.Harness = "claude"
	packet.Project = "app"
	packet.TranscriptPath = deadPath
	packet.Data = model.CompactionContext{Conclusions: []model.ContextFact{{Text: "compaction " + needle + " note"}}}
	if _, err := PutCompaction(dir, packet); err != nil {
		t.Fatal(err)
	}
	sidecarPacket := compactionState("residue1", t.TempDir(), time.Now().Add(time.Minute))
	sidecarPacket.Harness = "claude"
	sidecarPacket.Project = "app"
	sidecarPacket.TranscriptPath = deadPath
	sidecarPacket.Data = model.CompactionContext{Conclusions: []model.ContextFact{{Text: "sidecar " + needle + " note"}}}
	if _, err := putCompactionSidecar(dir, sidecarPacket); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(compactionSidecarPath(dir)); err != nil {
		t.Fatalf("premise: compaction sidecar was not written: %v", err)
	}

	// Premise: the needle really is in the index's records, receipts, catalog
	// and keyed sidecars, in the manifest and in the compaction sidecar.
	before := indexFilesContaining(t, dir, needle)
	if !containsPath(before, compactionSidecarPath(dir)) {
		t.Fatalf("premise: compaction sidecar %s does not hold the needle; hits=%v", compactionSidecarPath(dir), before)
	}
	required := []string{
		"records.bin", "receipts.bin", "manifest.gob", "sessions.bin",
		"commands.gob", "commands-state.bin", "commandfails.gob",
		"commandfails-state.gob", "experience.gob", "fixes.gob",
		"fixraw.gob", "sessionfacts.gob",
	}
	var missing []string
	for _, name := range required {
		if !containsFileBase(before, name) {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("premise: needle absent before forget from %v; hits=%v", missing, before)
	}

	res, err := Forget(dir, ForgetOptions{Sessions: []string{"residue1", "residue1b"}})
	if err != nil || res.Sessions != 2 || res.Tombstones != 2 || res.Deferred {
		t.Fatalf("Forget = (%+v, %v), want the two sessions, not deferred", res, err)
	}
	if hits := indexFilesContaining(t, dir, needle); len(hits) > 0 {
		t.Errorf("forgotten content survives forget in %v", hits)
	}
	if hits := indexFilesContaining(t, dir, oldNeedle); len(hits) > 0 {
		t.Errorf("earlier version's content survives forget in %v", hits)
	}
	if _, err = os.Stat(compactionSidecarPath(dir)); !os.IsNotExist(err) {
		t.Errorf("compaction sidecar remains after forget: %v", err)
	}
	for _, name := range required {
		if b, rerr := os.ReadFile(filepath.Join(dir, name)); rerr == nil && bytes.Contains(b, []byte(needle)) {
			t.Errorf("%s still holds the needle after forget", name)
		}
	}

	// The tombstone mirror is written into the swapped index and names the
	// forgotten session; the staging directory is gone.
	if !readTombstoneFile(tombstoneMirrorPath(dir))["claude:residue1"] {
		t.Error("the tombstone mirror does not name the forgotten session")
	}
	if _, err = os.Stat(dir + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("staging directory left behind: %v", err)
	}
	if _, err = os.Stat(filepath.Join(dir, recordOffsetsFile)); err != nil {
		t.Errorf("%s missing after compaction: %v", recordOffsetsFile, err)
	}
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Sessions["claude:residue1"]; ok {
		t.Error("the forgotten session is still in the manifest")
	}
	if len(m.Compactions) != 0 {
		t.Errorf("forgotten compaction packet still in manifest: %v", m.Compactions)
	}
	if len(m.DeadRecords) != 0 || m.DeadBytes != 0 {
		t.Errorf("compaction left dead records: %d offsets, %d bytes", len(m.DeadRecords), m.DeadBytes)
	}

	if ss, serr := Search(dir, search.Options{Query: needle, All: true}); serr != nil || len(ss) != 0 {
		t.Errorf("Search(%q) = (%+v, %v), want no results", needle, ss, serr)
	}
	if ss, serr := Search(dir, search.Options{Query: "kepttopic", All: true}); serr != nil || len(ss) != 1 {
		t.Errorf("Search(kepttopic) = (%+v, %v), want residue2", ss, serr)
	}
}

// A damaged record log cannot be compacted from; forget falls back to the
// full rebuild and still leaves the index usable without the named session.
func TestForgetCompactionFallsBackOnDamagedRecords(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	dir, _ := writeClaudeTwo(t, tmp)
	if err := os.Truncate(filepath.Join(dir, "records.bin"), 8); err != nil {
		t.Fatal(err)
	}
	res, err := Forget(dir, ForgetOptions{Session: "s1"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Sessions != 1 {
		t.Fatalf("Forget = %+v", res)
	}
	keys := IndexedSessionKeys(dir)
	if keys["claude:s1"] || !keys["claude:s2"] {
		t.Errorf("IndexedSessionKeys = %v, want only claude:s2", keys)
	}
	if ss, serr := Search(dir, search.Options{Query: "keepneedle", All: true}); serr != nil || len(ss) != 1 {
		t.Errorf("Search(keepneedle) = (%+v, %v), want s2", ss, serr)
	}
	if raw, rerr := os.ReadFile(filepath.Join(dir, "records.bin")); rerr != nil || strings.Contains(string(raw), "deadneedle") {
		t.Errorf("records.bin after fallback rebuild: err=%v holds dead text=%v", rerr, strings.Contains(string(raw), "deadneedle"))
	}
}

// receiptAnswer is the assistant line receiptTurns writes for test.
func receiptAnswer(test string) string {
	return test + " failed at slug_test.go:41 because the separator is a hyphen, want a_b"
}

// recallOnlyLine is a Claude transcript whose only turn is a deja recall
// result: the parser strips it to nothing and the row is set aside in Empty.
func recallOnlyLine(sid string) string {
	return `{"type":"user","sessionId":"` + sid + `","uuid":"u-` + sid + `","timestamp":"2026-10-15T01:00:01.000Z",` +
		`"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1",` +
		`"content":[{"type":"text","text":"<deja-recall>\nRecalled history\n</deja-recall>"}]}]}}` + "\n"
}

// patchRecordFlag rewrites the encoding-flag byte of one session's record in
// records.bin, leaving its length and manifest stamp untouched, to plant a
// corrupt record the decoder rejects.
func patchRecordFlag(t *testing.T, dir, key string, flag byte) {
	t.Helper()
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	tbl := tablesFromManifest(m)
	path := filepath.Join(dir, "records.bin")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for off := 0; off+4 <= len(raw); {
		n := int(binary.LittleEndian.Uint32(raw[off:]))
		if n < 0 || off+4+n > len(raw) {
			t.Fatalf("records.bin frame at %d has length %d, file %d", off, n, len(raw))
		}
		payload := raw[off+4 : off+4+n]
		p := 0
		kid, k := binary.Uvarint(payload[p:])
		if k <= 0 {
			t.Fatalf("records.bin key id at %d malformed", off)
		}
		p += k
		for range 2 {
			_, k = binary.Uvarint(payload[p:])
			if k <= 0 {
				t.Fatalf("records.bin record ids at %d malformed", off)
			}
			p += k
		}
		if p >= len(payload) {
			t.Fatalf("records.bin record at %d has no encoding flag", off)
		}
		if tbl.lookup(kid) == key {
			raw[off+4+p] = flag
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatal(err)
			}
			return
		}
		off += 4 + n
	}
	t.Fatalf("no record for %s in %s", key, path)
}

// A forgotten session whose transcript was rewritten before the forget leaves
// an earlier version's receipt in receipts.bin; the default forget rebuilds the
// receipts from the surviving records and drops it, as a full rebuild would.
func TestForgetCompactionDropsReceiptsOfEarlierTranscriptVersions(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	proj := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	deadPath := filepath.Join(proj, "dead.jsonl")
	receiptTurns(t, deadPath, "dead", 0, "TestProbeOld")
	receiptTurns(t, filepath.Join(proj, "kept.jsonl"), "kept", 0, "TestProbeKept")
	dir := filepath.Join(tmp, "index")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	oldAnswer, newAnswer, keptAnswer := receiptAnswer("TestProbeOld"), receiptAnswer("TestProbeNew"), receiptAnswer("TestProbeKept")
	if got := evidence.Open(dir).Lookup("claude", "dead", oldAnswer); len(got) == 0 {
		t.Fatal("premise: no receipt for the old transcript")
	}
	// Rewrite the transcript under the same id and path: the incremental pass
	// adds the new receipt and leaves the old one in the file.
	write(t, deadPath, "")
	receiptTurns(t, deadPath, "dead", 20, "TestProbeNew")
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	r := evidence.Open(dir)
	if got := r.Lookup("claude", "dead", oldAnswer); len(got) == 0 {
		t.Fatal("premise: the rewrite dropped the old receipt before forget")
	}
	if got := r.Lookup("claude", "dead", newAnswer); len(got) == 0 {
		t.Fatal("premise: the rewrite added no receipt for the new transcript")
	}
	res, err := Forget(dir, ForgetOptions{Session: "dead"})
	if err != nil || res.Sessions != 1 || res.Tombstones != 1 || res.Deferred || res.Messages != 4 {
		t.Fatalf("Forget = (%+v, %v), want one session, one tombstone, four messages, compacted", res, err)
	}
	r = evidence.Open(dir)
	if got := r.Lookup("claude", "dead", oldAnswer); len(got) != 0 {
		t.Errorf("forgotten session kept the earlier version's receipt: %q", got)
	}
	if got := r.Lookup("claude", "dead", newAnswer); len(got) != 0 {
		t.Errorf("forgotten session kept its receipt: %q", got)
	}
	if got := r.Lookup("claude", "kept", keptAnswer); len(got) == 0 {
		t.Error("compaction dropped the surviving session's receipt")
	}
	if hits := indexFilesContaining(t, dir, "TestProbeOld"); len(hits) > 0 {
		t.Errorf("the earlier transcript version survives forget in %v", hits)
	}
}

// A session rewritten into a set-aside row leaves its earlier receipt in
// receipts.bin even though its records are gone; forgetting the set-aside row
// must still erase the receipt bytes.
func TestForgetCompactionDropsReceiptOfSetAsideRow(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	proj := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	deadPath := filepath.Join(proj, "dead.jsonl")
	receiptTurns(t, deadPath, "dead", 0, "TestEmptyOld")
	receiptTurns(t, filepath.Join(proj, "kept.jsonl"), "kept", 0, "TestEmptyKept")
	dir := filepath.Join(tmp, "index")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	oldAnswer := receiptAnswer("TestEmptyOld")
	if got := evidence.Open(dir).Lookup("claude", "dead", oldAnswer); len(got) == 0 {
		t.Fatal("premise: no receipt for the session before the rewrite")
	}
	write(t, deadPath, recallOnlyLine("dead"))
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Empty["claude:dead"]; !ok {
		t.Fatalf("premise: rewritten session not set aside: sessions=%v empty=%v", m.Sessions, m.Empty)
	}
	if got := evidence.Open(dir).Lookup("claude", "dead", oldAnswer); len(got) == 0 {
		t.Fatal("premise: the rewrite dropped the old receipt before forget")
	}
	res, err := Forget(dir, ForgetOptions{Session: "dead"})
	if err != nil || res.Sessions != 1 || res.Tombstones != 1 || res.Messages != 0 || res.Deferred {
		t.Fatalf("Forget = (%+v, %v), want the set-aside row, no messages, compacted", res, err)
	}
	m, err = readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Empty["claude:dead"]; ok {
		t.Error("the forgotten set-aside row is still in Empty")
	}
	if got := evidence.Open(dir).Lookup("claude", "dead", oldAnswer); len(got) != 0 {
		t.Errorf("forgotten set-aside row kept its receipt: %q", got)
	}
	if hits := indexFilesContaining(t, dir, "TestEmptyOld"); len(hits) > 0 {
		t.Errorf("the set-aside row's earlier receipt survives forget in %v", hits)
	}
}

// A surviving record with an encoding flag no decoder knows makes the
// compaction fall back to the full rebuild, which heals the index instead of
// carrying the corrupt payload into the new log.
func TestForgetCompactionFallsBackOnUnknownRecordEncoding(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	dir, _ := writeClaudeTwo(t, tmp)
	patchRecordFlag(t, dir, "claude:s2", 0x7f)
	res, err := Forget(dir, ForgetOptions{Session: "s1"})
	if err != nil {
		t.Fatalf("Forget on unknown record encoding = %v, want fallback rebuild", err)
	}
	if res.Sessions != 1 || res.Tombstones != 1 {
		t.Fatalf("Forget = %+v, want one session and tombstone", res)
	}
	keys := IndexedSessionKeys(dir)
	if keys["claude:s1"] || !keys["claude:s2"] {
		t.Errorf("IndexedSessionKeys = %v, want only claude:s2", keys)
	}
	recs, rerr := ReadRecords(dir)
	if rerr != nil || len(recs) != 1 {
		t.Fatalf("ReadRecords after fallback = (%d records, %v), want 1 healed record", len(recs), rerr)
	}
	if ss, serr := Search(dir, search.Options{Query: "keepneedle", All: true}); serr != nil || len(ss) != 1 || ss[0].ID != "s2" {
		t.Errorf("Search(keepneedle) = (%+v, %v), want s2", ss, serr)
	}
	if raw, rerr := os.ReadFile(filepath.Join(dir, "records.bin")); rerr != nil || bytes.Contains(raw, []byte("deadneedle")) {
		t.Errorf("records.bin after fallback: err=%v holds dead text=%v", rerr, bytes.Contains(raw, []byte("deadneedle")))
	}
	if runs := ReadIndexRuns(dir); len(runs) == 0 || runs[len(runs)-1].Mode == "compact" {
		t.Errorf("index runs after corrupt-log forget = %+v, want a rebuild not compaction", runs)
	}
}

// A record flagged as deflated whose payload is not a deflate stream is
// corruption too: compaction must not carry it through and leave the index
// unreadable.
func TestForgetCompactionFallsBackOnFalseDeflateFlag(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	dir, _ := writeClaudeTwo(t, tmp)
	patchRecordFlag(t, dir, "claude:s2", recordDeflated)
	res, err := Forget(dir, ForgetOptions{Session: "s1"})
	if err != nil {
		t.Fatalf("Forget on false deflate flag = %v, want fallback rebuild", err)
	}
	if res.Sessions != 1 || res.Tombstones != 1 {
		t.Fatalf("Forget = %+v, want one session and tombstone", res)
	}
	keys := IndexedSessionKeys(dir)
	if keys["claude:s1"] || !keys["claude:s2"] {
		t.Errorf("IndexedSessionKeys = %v, want only claude:s2", keys)
	}
	recs, rerr := ReadRecords(dir)
	if rerr != nil || len(recs) != 1 {
		t.Fatalf("ReadRecords after fallback = (%d records, %v), want 1 healed record", len(recs), rerr)
	}
	if ss, serr := Search(dir, search.Options{Query: "keepneedle", All: true}); serr != nil || len(ss) != 1 || ss[0].ID != "s2" {
		t.Errorf("Search(keepneedle) = (%+v, %v), want s2", ss, serr)
	}
	if runs := ReadIndexRuns(dir); len(runs) == 0 || runs[len(runs)-1].Mode == "compact" {
		t.Errorf("index runs after corrupt-log forget = %+v, want a rebuild not compaction", runs)
	}
}

// Receipts written by a compaction forget match what the full rebuild writes
// for the same surviving sessions: stale receipts of rewritten and set-aside
// rows are gone, forgotten receipts are gone, and shared copies, tool outputs
// and ordinary sessions keep the receipts a rebuild derives from the raw
// transcripts.
func TestForgetCompactionReceiptsMatchFullRebuild(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	root := os.Getenv("DEJA_CLAUDE_ROOT")
	proj := filepath.Join(root, "-proj")
	projA := filepath.Join(root, "-projA")
	projB := filepath.Join(root, "-projB")
	for _, d := range []string{proj, projA, projB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	deadAnswer := receiptAnswer("TestParityDead")
	keptAnswer := receiptAnswer("TestParityKept")
	oldAnswer := receiptAnswer("TestParityOld")
	newAnswer := receiptAnswer("TestParityNew")
	emptyOldAnswer := receiptAnswer("TestParityEmptyOld")
	sharedAAnswer := receiptAnswer("TestParitySharedA")
	sharedBAnswer := receiptAnswer("TestParitySharedB")

	receiptTurns(t, filepath.Join(proj, "dead.jsonl"), "dead", 0, "TestParityDead")
	receiptTurns(t, filepath.Join(proj, "kept.jsonl"), "kept", 0, "TestParityKept")
	receiptTurns(t, filepath.Join(proj, "rewrite.jsonl"), "rewrite", 0, "TestParityOld")
	receiptTurns(t, filepath.Join(proj, "empty.jsonl"), "empty", 0, "TestParityEmptyOld")
	receiptTurns(t, filepath.Join(projA, "shared.jsonl"), "shared", 0, "TestParitySharedA")
	receiptTurns(t, filepath.Join(projB, "shared.jsonl"), "shared", 30, "TestParitySharedB")
	dir1 := filepath.Join(tmp, "compact-index")
	dir2 := filepath.Join(tmp, "rebuild-index")
	for _, dir := range []string{dir1, dir2} {
		if err := Ensure(dir, "", true, nil); err != nil {
			t.Fatal(err)
		}
	}
	// Rewrite one surviving transcript and set another aside: both leave stale
	// receipts in the index the incremental pass carries forward.
	write(t, filepath.Join(proj, "rewrite.jsonl"), "")
	receiptTurns(t, filepath.Join(proj, "rewrite.jsonl"), "rewrite", 20, "TestParityNew")
	write(t, filepath.Join(proj, "empty.jsonl"), recallOnlyLine("empty"))
	for _, dir := range []string{dir1, dir2} {
		if err := Ensure(dir, "", false, nil); err != nil {
			t.Fatal(err)
		}
	}
	m, err := readManifest(dir1)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Empty["claude:empty"]; !ok {
		t.Fatalf("premise: rewritten session not set aside: empty=%v", m.Empty)
	}
	if !m.Sessions["claude:shared"].Shared {
		t.Fatalf("premise: colliding copies did not share a row: %+v", m.Sessions["claude:shared"])
	}
	rd := evidence.Open(dir1)
	for _, c := range []struct{ id, answer string }{
		{"dead", deadAnswer}, {"kept", keptAnswer}, {"rewrite", oldAnswer}, {"rewrite", newAnswer},
		{"empty", emptyOldAnswer}, {"shared", sharedAAnswer}, {"shared", sharedBAnswer},
	} {
		if got := rd.Lookup("claude", c.id, c.answer); len(got) == 0 {
			t.Fatalf("premise: receipt %s/%q is missing before forget", c.id, c.answer)
		}
	}

	res, err := Forget(dir1, ForgetOptions{Session: "dead"})
	if err != nil || res.Deferred {
		t.Fatalf("compact Forget = (%+v, %v)", res, err)
	}
	if runs := ReadIndexRuns(dir1); len(runs) == 0 || runs[len(runs)-1].Mode != "compact" {
		t.Fatalf("index runs after compact forget = %+v, want a compact pass", runs)
	}
	// Force the second index through the fallback rebuild on the same store.
	if err := os.Truncate(filepath.Join(dir2, "records.bin"), 8); err != nil {
		t.Fatal(err)
	}
	if _, err := Forget(dir2, ForgetOptions{Session: "dead"}); err != nil {
		t.Fatalf("fallback Forget = %v", err)
	}
	if runs := ReadIndexRuns(dir2); len(runs) == 0 || runs[len(runs)-1].Mode == "compact" {
		t.Fatalf("index runs after forced fallback = %+v, want a rebuild", runs)
	}

	for _, dir := range []string{dir1, dir2} {
		r := evidence.Open(dir)
		if got := r.Lookup("claude", "dead", deadAnswer); len(got) != 0 {
			t.Errorf("%s: forgotten receipt survived: %q", filepath.Base(dir), got)
		}
		if got := r.Lookup("claude", "rewrite", oldAnswer); len(got) != 0 {
			t.Errorf("%s: stale rewritten receipt survived: %q", filepath.Base(dir), got)
		}
		if got := r.Lookup("claude", "empty", emptyOldAnswer); len(got) != 0 {
			t.Errorf("%s: set-aside row kept its receipt: %q", filepath.Base(dir), got)
		}
		if got := r.Lookup("claude", "rewrite", newAnswer); len(got) == 0 {
			t.Errorf("%s: rewritten session lost its current receipt", filepath.Base(dir))
		}
		if got := r.Lookup("claude", "kept", keptAnswer); len(got) == 0 || !strings.Contains(got[0], "TestParityKept") {
			t.Errorf("%s: kept session receipt = %q, want the failing run", filepath.Base(dir), got)
		}
		if got := r.Lookup("claude", "shared", sharedAAnswer); len(got) == 0 {
			t.Errorf("%s: shared copy A lost its receipt", filepath.Base(dir))
		}
		if got := r.Lookup("claude", "shared", sharedBAnswer); len(got) == 0 {
			t.Errorf("%s: shared copy B lost its receipt", filepath.Base(dir))
		}
	}
	raw1, err1 := os.ReadFile(filepath.Join(dir1, "receipts.bin"))
	raw2, err2 := os.ReadFile(filepath.Join(dir2, "receipts.bin"))
	if err1 != nil || err2 != nil {
		t.Fatalf("read receipts: compact=%v rebuild=%v", err1, err2)
	}
	if !bytes.Equal(raw1, raw2) {
		t.Errorf("compact receipts.bin (%d bytes) differ from full rebuild (%d bytes)", len(raw1), len(raw2))
	}
}

// Two transcripts sharing a session id are two sessions in a full build; the
// receipt of each copy's answer must rest on that copy's own command, even
// when the copies share the user prompt and its timestamp and the record log
// stored that prompt once.
func TestForgetCompactionReceiptsKeepSharedCopiesApart(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	root := os.Getenv("DEJA_CLAUDE_ROOT")
	proj := filepath.Join(root, "-proj")
	projA := filepath.Join(root, "-projA")
	projB := filepath.Join(root, "-projB")
	for _, d := range []string{proj, projA, projB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(proj, "dead.jsonl"), claudeLine("dead", "2026-07-11T10:00:00Z", "deadneedle one"))
	const sharedPrompt = "why does sharedslug fail in slug_test.go"
	firstAnswer := "FirstAnswer sharedslug failed at slug_test.go:41 got a-b want a_b"
	secondAnswer := "SecondAnswer sharedslug failed at slug_test.go:41 got a-b want a_b"
	write(t, filepath.Join(projA, "shared.jsonl"),
		hPrompt("app", "shared", 2, 0, sharedPrompt)+
			hBash("app", "shared", 2, 1, "sharedA", "go test -run alpha ./slug",
				"--- FAIL: TestAlpha (0.00s)\n    slug_test.go:41: sharedslug got \"a-b\" want a_b\nFAIL", true)+
			hSay("app", "shared", 2, 2, firstAnswer))
	write(t, filepath.Join(projB, "shared.jsonl"),
		hPrompt("app", "shared", 2, 0, sharedPrompt)+
			hBash("app", "shared", 2, 1, "sharedB", "go test -run beta ./slug",
				"--- FAIL: TestBeta (0.00s)\n    slug_test.go:41: sharedslug got \"a-b\" want a_b\nFAIL", true)+
			hSay("app", "shared", 2, 2, secondAnswer))
	dir1 := filepath.Join(tmp, "compact-index")
	dir2 := filepath.Join(tmp, "rebuild-index")
	for _, dir := range []string{dir1, dir2} {
		if err := Ensure(dir, "", true, nil); err != nil {
			t.Fatal(err)
		}
	}
	m, err := readManifest(dir1)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Sessions["claude:shared"].Shared {
		t.Fatalf("premise: colliding copies did not share a row: %+v", m.Sessions["claude:shared"])
	}
	recs, err := ReadRecords(dir1)
	if err != nil {
		t.Fatal(err)
	}
	userPromptRecords := 0
	for _, r := range recs {
		if r.Record.Key == "claude:shared" && r.Record.Role == "user" && r.Record.Text == sharedPrompt {
			userPromptRecords++
		}
	}
	if userPromptRecords != 1 {
		t.Fatalf("premise: shared prompt stored %d times in the record log, want 1", userPromptRecords)
	}
	rd := evidence.Open(dir1)
	for _, c := range []struct{ answer, cmd string }{
		{firstAnswer, "go test -run alpha ./slug"},
		{secondAnswer, "go test -run beta ./slug"},
	} {
		got := strings.Join(rd.Lookup("claude", "shared", c.answer), "\n")
		if !strings.Contains(got, c.cmd) {
			t.Fatalf("premise: initial receipt for %q = %q, want %q", c.answer, got, c.cmd)
		}
	}

	res, err := Forget(dir1, ForgetOptions{Session: "dead"})
	if err != nil || res.Deferred {
		t.Fatalf("compact Forget = (%+v, %v)", res, err)
	}
	if runs := ReadIndexRuns(dir1); len(runs) == 0 || runs[len(runs)-1].Mode != "compact" {
		t.Fatalf("index runs after compact forget = %+v, want a compact pass", runs)
	}
	// Force the second index through the fallback rebuild on the same store.
	if err := os.Truncate(filepath.Join(dir2, "records.bin"), 8); err != nil {
		t.Fatal(err)
	}
	if _, err := Forget(dir2, ForgetOptions{Session: "dead"}); err != nil {
		t.Fatalf("fallback Forget = %v", err)
	}
	if runs := ReadIndexRuns(dir2); len(runs) == 0 || runs[len(runs)-1].Mode == "compact" {
		t.Fatalf("index runs after forced fallback = %+v, want a rebuild", runs)
	}

	for _, dir := range []string{dir1, dir2} {
		r := evidence.Open(dir)
		gotA := strings.Join(r.Lookup("claude", "shared", firstAnswer), "\n")
		gotB := strings.Join(r.Lookup("claude", "shared", secondAnswer), "\n")
		if !strings.Contains(gotA, "go test -run alpha ./slug") || strings.Contains(gotA, "go test -run beta") {
			t.Errorf("%s: copy A receipt = %q, want the alpha run", filepath.Base(dir), gotA)
		}
		if !strings.Contains(gotB, "go test -run beta ./slug") || strings.Contains(gotB, "go test -run alpha") {
			t.Errorf("%s: copy B receipt = %q, want the beta run", filepath.Base(dir), gotB)
		}
	}
	raw1, err1 := os.ReadFile(filepath.Join(dir1, "receipts.bin"))
	raw2, err2 := os.ReadFile(filepath.Join(dir2, "receipts.bin"))
	if err1 != nil || err2 != nil {
		t.Fatalf("read receipts: compact=%v rebuild=%v", err1, err2)
	}
	if !bytes.Equal(raw1, raw2) {
		t.Errorf("compact receipts.bin (%d bytes) differ from full rebuild (%d bytes)", len(raw1), len(raw2))
	}
}

// Two answers whose openings normalise to the same receipt key collide in
// receipts.bin. The compact path must pick the same copy's receipt as a full
// rebuild — deterministically, not by whichever worker finished last — and
// Lookup of either opening resolves that one key.
func TestForgetCompactionReceiptsCollidingKeysAreDeterministic(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	root := os.Getenv("DEJA_CLAUDE_ROOT")
	proj := filepath.Join(root, "-proj")
	projA := filepath.Join(root, "-projA")
	projB := filepath.Join(root, "-projB")
	for _, d := range []string{proj, projA, projB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(t, filepath.Join(proj, "dead.jsonl"), claudeLine("dead", "2026-07-11T10:00:00Z", "deadneedle one"))
	const sharedPrompt = "why does sharedslug fail in slug_test.go"
	const opening = "SharedCollision sharedslug failed at slug_test.go:41"
	const failureA = "--- FAIL: TestSharedCollision (0.00s)\n    slug_test.go:41: sharedslug got \"a-b\" want a_b\nFAIL (alpha)"
	const failureB = "--- FAIL: TestSharedCollision (0.00s)\n    slug_test.go:41: sharedslug got \"a-b\" want a_b\nFAIL (beta)"
	answerA := opening + " with detail one"
	answerB := opening + " with detail two"
	if evidence.Key("claude", "collide", answerA) != evidence.Key("claude", "collide", answerB) {
		t.Fatal("premise: the two answers do not collide on their receipt key")
	}
	write(t, filepath.Join(projA, "collide.jsonl"),
		hPrompt("app", "collide", 2, 0, sharedPrompt)+
			hBash("app", "collide", 2, 1, "collideA", "go test -run alpha ./slug", failureA, true)+
			hSay("app", "collide", 2, 2, answerA))
	write(t, filepath.Join(projB, "collide.jsonl"),
		hPrompt("app", "collide", 2, 0, sharedPrompt)+
			hBash("app", "collide", 2, 1, "collideB", "go test -run beta ./slug", failureB, true)+
			hSay("app", "collide", 2, 2, answerB))
	dir1 := filepath.Join(tmp, "compact-index")
	dir2 := filepath.Join(tmp, "rebuild-index")
	for _, dir := range []string{dir1, dir2} {
		if err := Ensure(dir, "", true, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Forget(dir1, ForgetOptions{Session: "dead"}); err != nil {
		t.Fatalf("compact Forget = %v", err)
	}
	if runs := ReadIndexRuns(dir1); len(runs) == 0 || runs[len(runs)-1].Mode != "compact" {
		t.Fatalf("index runs after compact forget = %+v, want a compact pass", runs)
	}
	if err := os.Truncate(filepath.Join(dir2, "records.bin"), 8); err != nil {
		t.Fatal(err)
	}
	if _, err := Forget(dir2, ForgetOptions{Session: "dead"}); err != nil {
		t.Fatalf("fallback Forget = %v", err)
	}
	if runs := ReadIndexRuns(dir2); len(runs) == 0 || runs[len(runs)-1].Mode == "compact" {
		t.Fatalf("index runs after forced fallback = %+v, want a rebuild", runs)
	}
	for _, dir := range []string{dir1, dir2} {
		r := evidence.Open(dir)
		gotA := strings.Join(r.Lookup("claude", "collide", answerA), "\n")
		gotB := strings.Join(r.Lookup("claude", "collide", answerB), "\n")
		if len(gotA) == 0 || gotA != gotB {
			t.Errorf("%s: colliding lookups = (%q, %q), want the same non-empty receipt", filepath.Base(dir), gotA, gotB)
		}
		// The copies are yielded in sorted source path order, so copy B's
		// receipt is the one the key holds, on both paths.
		if !strings.Contains(gotA, "go test -run beta ./slug") || strings.Contains(gotA, "go test -run alpha") {
			t.Errorf("%s: colliding receipt = %q, want the last copy's beta run", filepath.Base(dir), gotA)
		}
	}
	raw1, err1 := os.ReadFile(filepath.Join(dir1, "receipts.bin"))
	raw2, err2 := os.ReadFile(filepath.Join(dir2, "receipts.bin"))
	if err1 != nil || err2 != nil {
		t.Fatalf("read receipts: compact=%v rebuild=%v", err1, err2)
	}
	if !bytes.Equal(raw1, raw2) {
		t.Errorf("compact receipts.bin (%d bytes) differ from full rebuild (%d bytes)", len(raw1), len(raw2))
	}
}

// The rebuilt receipts unwrap a legacy Claude paste wrapper in stored records
// the way a rebuild's orphan reconstruction does, so a surviving session gets
// the same rules receipt from compaction as from rebuilding the index.
func TestForgetCompactionReceiptsUnwrapLegacyPrompts(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	root := os.Getenv("DEJA_CLAUDE_ROOT")
	proj := filepath.Join(root, "-proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(proj, "dead.jsonl"), claudeLine("dead", "2026-07-11T10:00:00Z", "deadneedle one"))
	dir1 := filepath.Join(tmp, "compact-index")
	if err := Ensure(dir1, "", true, nil); err != nil {
		t.Fatal(err)
	}
	m, err := readManifest(dir1)
	if err != nil {
		t.Fatal(err)
	}
	const key = "claude:wrapped"
	const wrappedPrompt = `<pasted_content id="1">always run TestWrapped check go test before commit</pasted_content id="1">`
	const wrappedAnswer = "TestWrapped check now passes before commit after go test"
	when := time.Date(2026, 7, 20, 10, 0, 0, 0, time.UTC)
	// A transcript the client deleted: only the records and the file row are
	// left, so a rebuild reconstructs the session from the records.
	orphanPath := filepath.Join(proj, "wrapped.jsonl")
	m.Files[orphanPath] = FileState{Path: orphanPath}
	recs := map[string][]Record{key: {
		{Key: key, Role: "user", Text: wrappedPrompt, Time: when, SourcePath: orphanPath},
		{Key: key, Role: "assistant", Text: wrappedAnswer, Time: when.Add(time.Minute), SourcePath: orphanPath},
	}}
	metas := map[string]SessionMeta{key: {
		ID: "wrapped", Harness: "claude", Project: "app", Path: orphanPath,
		Started: when, Updated: when.Add(time.Minute),
	}}
	if err = appendImportedRecords(dir1, &m, recs, metas); err != nil {
		t.Fatal(err)
	}
	dir2 := filepath.Join(tmp, "rebuild-index")
	copyDir(t, dir1, dir2)
	// A format the compact pass does not rewrite asks for the full rebuild,
	// which reconstructs the surviving session from the same records.
	m2, err := readManifest(dir2)
	if err != nil {
		t.Fatal(err)
	}
	m2.Format = onDiskFormat - 1
	if err := writeManifestOnly(dir2, m2); err != nil {
		t.Fatal(err)
	}
	if _, err := Forget(dir1, ForgetOptions{Session: "dead"}); err != nil {
		t.Fatalf("compact Forget = %v", err)
	}
	if runs := ReadIndexRuns(dir1); len(runs) == 0 || runs[len(runs)-1].Mode != "compact" {
		t.Fatalf("index runs after compact forget = %+v, want a compact pass", runs)
	}
	if _, err := Forget(dir2, ForgetOptions{Session: "dead"}); err != nil {
		t.Fatalf("fallback Forget = %v", err)
	}
	if runs := ReadIndexRuns(dir2); len(runs) == 0 || runs[len(runs)-1].Mode == "compact" {
		t.Fatalf("index runs after forced fallback = %+v, want a rebuild", runs)
	}
	for _, dir := range []string{dir1, dir2} {
		got := strings.Join(evidence.Open(dir).Lookup("claude", "wrapped", wrappedAnswer), "\n")
		if got == "" {
			t.Errorf("%s: surviving wrapped session has no receipt", filepath.Base(dir))
			continue
		}
		if want := "User: always run TestWrapped check go test before commit"; !strings.Contains(got, want) {
			t.Errorf("%s: receipt = %q, want it to contain %q", filepath.Base(dir), got, want)
		}
	}
	raw1, err1 := os.ReadFile(filepath.Join(dir1, "receipts.bin"))
	raw2, err2 := os.ReadFile(filepath.Join(dir2, "receipts.bin"))
	if err1 != nil || err2 != nil {
		t.Fatalf("read receipts: compact=%v rebuild=%v", err1, err2)
	}
	if !bytes.Equal(raw1, raw2) {
		t.Errorf("compact receipts.bin (%d bytes) differ from full rebuild (%d bytes)", len(raw1), len(raw2))
	}
}

// Index states the compaction pass cannot rewrite safely ask for the full
// rebuild, which heals the index with the forgotten session gone.
func TestForgetCompactionFallsBackOnUnsafeIndexStates(t *testing.T) {
	cases := []struct {
		name    string
		corrupt func(t *testing.T, dir string)
	}{
		{"legacy format", func(t *testing.T, dir string) {
			t.Helper()
			m, err := readManifest(dir)
			if err != nil {
				t.Fatal(err)
			}
			m.Format = onDiskFormat - 1
			if err := writeManifestOnly(dir, m); err != nil {
				t.Fatal(err)
			}
		}},
		{"other version", func(t *testing.T, dir string) {
			t.Helper()
			m, err := readManifest(dir)
			if err != nil {
				t.Fatal(err)
			}
			m.Version = version - 1
			if err := writeManifestOnly(dir, m); err != nil {
				t.Fatal(err)
			}
		}},
		{"scoped build", func(t *testing.T, dir string) {
			t.Helper()
			m, err := readManifest(dir)
			if err != nil {
				t.Fatal(err)
			}
			m.Scope = "project:/work/app"
			if err := writeManifestOnly(dir, m); err != nil {
				t.Fatal(err)
			}
		}},
		{"partial build", func(t *testing.T, dir string) {
			t.Helper()
			m, err := readManifest(dir)
			if err != nil {
				t.Fatal(err)
			}
			m.PartialOf = 1
			if err := writeManifestOnly(dir, m); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := hermeticIndexEnv(t)
			dir, _ := writeClaudeTwo(t, tmp)
			tc.corrupt(t, dir)
			res, err := Forget(dir, ForgetOptions{Session: "s1"})
			if err != nil || res.Sessions != 1 || res.Tombstones != 1 || res.Deferred {
				t.Fatalf("Forget = (%+v, %v)", res, err)
			}
			keys := IndexedSessionKeys(dir)
			if keys["claude:s1"] || !keys["claude:s2"] {
				t.Errorf("IndexedSessionKeys = %v, want only claude:s2", keys)
			}
			if ss, serr := Search(dir, search.Options{Query: "keepneedle", All: true}); serr != nil || len(ss) != 1 {
				t.Errorf("Search(keepneedle) = (%+v, %v), want s2", ss, serr)
			}
			if raw, rerr := os.ReadFile(filepath.Join(dir, "records.bin")); rerr != nil || bytes.Contains(raw, []byte("deadneedle")) {
				t.Errorf("records.bin after fallback: err=%v holds dead text=%v", rerr, bytes.Contains(raw, []byte("deadneedle")))
			}
			if runs := ReadIndexRuns(dir); len(runs) == 0 || runs[len(runs)-1].Mode == "compact" {
				t.Errorf("index runs = %+v, want a rebuild not compaction", runs)
			}
		})
	}
}

// Markers an interrupted append or scrub left ask the compaction pass for the
// full rebuild when they are still there under the lock.
func TestCompactForgottenFallsBackOnInterruptedMarkers(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	dir, _ := writeClaudeTwo(t, tmp)
	for _, marker := range []string{appendPendingFile, scrubPendingFile} {
		if err := os.WriteFile(filepath.Join(dir, marker), []byte("0"), 0o600); err != nil {
			t.Fatal(err)
		}
		if ok, err := compactForgotten(dir, map[string]bool{"claude:s1": true}); err != nil || ok {
			t.Fatalf("compactForgotten with %s = (%v, %v), want fallback", marker, ok, err)
		}
		if err := os.Remove(filepath.Join(dir, marker)); err != nil {
			t.Fatal(err)
		}
	}
	// With the markers cleared the same index compacts.
	if ok, err := compactForgotten(dir, map[string]bool{"claude:s1": true}); err != nil || !ok {
		t.Fatalf("compactForgotten after clearing markers = (%v, %v), want applied", ok, err)
	}
}

// A manifest-only compaction update that cannot be written is returned to the
// caller instead of silently counting as compacted.
func TestCompactForgottenSurfacesManifestWriteError(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	dir, _ := writeClaudeTwo(t, tmp)
	workspace := t.TempDir()
	live := compactionState("kept-native", workspace, time.Unix(20, 0))
	dead := compactionState("dead-native", workspace, time.Unix(21, 0))
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.Compactions = map[string]CompactionState{
		compactionKey(live.SessionID, live.Workspace): live,
		compactionKey(dead.SessionID, dead.Workspace): dead,
	}
	if manifestErr := writeManifestOnly(dir, m); manifestErr != nil {
		t.Fatal(manifestErr)
	}
	// A directory where the atomic manifest temp file would be opened makes
	// writeManifestOnly fail on every platform.
	if mkdirErr := os.Mkdir(filepath.Join(dir, "manifest.gob.tmp"), 0o755); mkdirErr != nil {
		t.Fatal(mkdirErr)
	}
	ok, err := compactForgotten(dir, map[string]bool{"codex:dead-native": true})
	if err == nil || ok {
		t.Fatalf("compactForgotten = (%v, %v), want the manifest write error", ok, err)
	}
}

func TestCompactWriteFailedSplitsCorruptFromOtherErrors(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "idx.tmp")
	if err := mkdirIndexAll(filepath.Join(tmp, "buckets")); err != nil {
		t.Fatal(err)
	}
	if err := stampIndexOwner(tmp); err != nil {
		t.Fatal(err)
	}
	ok, err := compactWriteFailed(tmp, fmt.Errorf("%w: torn record", errCorruptIndex))
	if ok || err != nil {
		t.Fatalf("corrupt error: compactWriteFailed = (%v, %v), want fallback", ok, err)
	}
	if _, statErr := os.Stat(tmp); !os.IsNotExist(statErr) {
		t.Fatalf("staging directory not cleaned up: %v", statErr)
	}
	other := errors.New("disk full")
	keep := filepath.Join(t.TempDir(), "keep.tmp")
	ok, err = compactWriteFailed(keep, other)
	if !ok || !errors.Is(err, other) {
		t.Fatalf("other error: compactWriteFailed = (%v, %v), want passthrough", ok, err)
	}
}

// Errors from the compaction write and from the fallback rebuild reach the
// Forget caller instead of being reported as a successful forget.
func TestForgetReturnsCompactionWriteAndFallbackErrors(t *testing.T) {
	t.Run("compaction write", func(t *testing.T) {
		tmp := hermeticIndexEnv(t)
		dir, _ := writeClaudeTwo(t, tmp)
		write(t, dir+".tmp", "blocks staging")
		if _, err := Forget(dir, ForgetOptions{Session: "s1"}); err == nil {
			t.Fatal("Forget returned nil with the compaction staging path blocked")
		}
	})
	t.Run("fallback rebuild", func(t *testing.T) {
		tmp := hermeticIndexEnv(t)
		dir, _ := writeClaudeTwo(t, tmp)
		m, err := readManifest(dir)
		if err != nil {
			t.Fatal(err)
		}
		m.Format = onDiskFormat - 1
		if err = writeManifestOnly(dir, m); err != nil {
			t.Fatal(err)
		}
		write(t, dir+".tmp", "blocks staging")
		if _, err = Forget(dir, ForgetOptions{Session: "s1"}); err == nil {
			t.Fatal("Forget returned nil with the fallback staging path blocked")
		}
	})
}

func TestRebuildReceiptsHandlesSearchOnlyOrphansAndCorruptRecords(t *testing.T) {
	t.Run("search only", func(t *testing.T) {
		tmp := hermeticIndexEnv(t)
		dir := filepath.Join(tmp, "index")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		rebuildReceipts(dir, Manifest{SearchOnly: true})
		if _, err := os.Stat(filepath.Join(dir, "receipts.bin")); !os.IsNotExist(err) {
			t.Fatalf("SearchOnly wrote receipts: %v", err)
		}
	})
	t.Run("orphan record ignored", func(t *testing.T) {
		tmp := hermeticIndexEnv(t)
		dir := filepath.Join(tmp, "index")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		f, err := os.Create(filepath.Join(dir, "records.bin"))
		if err != nil {
			t.Fatal(err)
		}
		tbl := newRecordTables()
		records := []Record{
			{Key: "claude:orphan", SourcePath: "/orphan.jsonl", Role: "assistant", Text: "Orphan answer unmatched 1234567890"},
			{Key: "claude:live", SourcePath: "/live.jsonl", Role: "user", Text: "payments_client gives up on the first timeout, fix it"},
			{Key: "claude:live", SourcePath: "/live.jsonl", Role: "command", Text: "grep -n retry_limit payments_client.go"},
			{Key: "claude:live", SourcePath: "/live.jsonl", Role: "tool-output", Text: "12: retry_limit = 0 // payments_client"},
			{Key: "claude:live", SourcePath: "/live.jsonl", Role: "assistant", Text: "Fixed: retry_limit in payments_client was 0, set it to 5"},
		}
		for _, r := range records {
			if _, err = writeRecord(f, r, tbl); err != nil {
				_ = f.Close()
				t.Fatal(err)
			}
		}
		if err = f.Close(); err != nil {
			t.Fatal(err)
		}
		m := Manifest{RecordStrings: tbl.strs, Sessions: map[string]SessionMeta{
			"claude:live": {ID: "live", Harness: "claude", Project: "app", Path: "/live.jsonl"},
		}}
		rebuildReceipts(dir, m)
		if _, err := os.Stat(filepath.Join(dir, "receipts.bin")); err != nil {
			t.Fatalf("receipts.bin not written for live session: %v", err)
		}
		if got := evidence.Open(dir).Lookup("claude", "live", records[4].Text); len(got) == 0 {
			t.Fatal("live session receipt missing")
		}
	})
	t.Run("corrupt records drop stale receipts", func(t *testing.T) {
		tmp := hermeticIndexEnv(t)
		dir := filepath.Join(tmp, "index")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "receipts.bin"), []byte("stale receipts"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "records.bin"), []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, 0o600); err != nil {
			t.Fatal(err)
		}
		m := Manifest{Sessions: map[string]SessionMeta{"claude:live": {ID: "live", Harness: "claude", Path: "/live.jsonl"}}}
		rebuildReceipts(dir, m)
		if _, err := os.Stat(filepath.Join(dir, "receipts.bin")); !os.IsNotExist(err) {
			t.Fatalf("stale receipts kept after record read error: %v", err)
		}
	})
}
