package index

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/evidence"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/search"
)

// writeClaudeTwo seeds two Claude transcripts with distinct needles.
func writeClaudeTwo(t *testing.T, tmp string) (dir, s1, s2 string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	proj := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-proj")
	s1 = filepath.Join(proj, "s1.jsonl")
	s2 = filepath.Join(proj, "s2.jsonl")
	write(t, s1, claudeLine("s1", "2026-07-11T10:00:00Z", "deadneedle one")+
		claudeLine("s1", "2026-07-11T10:00:01Z", "deadneedle two"))
	write(t, s2, claudeLine("s2", "2026-07-11T11:00:00Z", "keepneedle stays"))
	dir = filepath.Join(tmp, "index")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	return dir, s1, s2
}

// A default `deja forget` compacts the existing index instead of re-reading
// the stores: the forgotten session's records, postings and manifest row are
// gone physically, the other session keeps what the index held, and a
// transcript the index has never read is not picked up by the forget (#6955).
func TestForgetCompactsFromIndexWithoutReadingTranscripts(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	dir, _, s2 := writeClaudeTwo(t, tmp)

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
	dir, _, _ := writeClaudeTwo(t, tmp)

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
	dir, _, _ := writeClaudeTwo(t, tmp)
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
	dir, _, _ := writeClaudeTwo(t, tmp)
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
	dir, _, _ := writeClaudeTwo(t, tmp)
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
	if err := writeManifestOnly(dir, m); err != nil {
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

// A default forget leaves no byte of the forgotten session's content in any
// file of the index directory: records, sessions catalog, buckets,
// recooffsets, manifest, receipts, compaction packets and the derived
// sidecars the build writes from session text.
func TestForgetLeavesNoContentResidue(t *testing.T) {
	tmp := hermeticIndexEnv(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	proj := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-proj")
	const needle = "qzxresidue9"
	deadPath := filepath.Join(proj, "residue1.jsonl")
	// Shaped so the session produces a receipt whose text quotes the failing
	// run and its output, with the needle in both the output and the answer.
	write(t, deadPath, hPrompt("app", "residue1", 1, 0, "why does "+needle+" TestResidue fail in slug_test.go")+
		hBash("app", "residue1", 1, 1, "residue1a", "go test -run TestResidue ./slug",
			"--- FAIL: TestResidue (0.00s)\n    slug_test.go:41: "+needle+" got \"a-b\" want a_b\nFAIL", true)+
		hSay("app", "residue1", 1, 2, "TestResidue failed at slug_test.go:41 because "+needle+" got a-b, want a_b"))
	write(t, filepath.Join(proj, "residue2.jsonl"), claudeLine("residue2", "2026-06-02T10:00:00Z", "kepttopic stays"))
	dir := filepath.Join(tmp, "index")
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	// A compaction packet for the same session carries its text in the
	// manifest too.
	workspace := t.TempDir()
	packet := compactionState("residue1", workspace, time.Now())
	packet.Harness = "claude"
	packet.Project = "app"
	packet.TranscriptPath = deadPath
	packet.Data = model.CompactionContext{Conclusions: []model.ContextFact{{Text: "compaction " + needle + " note"}}}
	if _, err := PutCompaction(dir, packet); err != nil {
		t.Fatal(err)
	}

	// Premise: the needle really is in records and receipts before forget.
	before := indexFilesContaining(t, dir, needle)
	has := map[string]bool{}
	for _, p := range before {
		has[filepath.Base(p)] = true
	}
	if !has["records.bin"] || !has["receipts.bin"] || !has["manifest.gob"] {
		t.Fatalf("premise: needle in index files before forget = %v, want records.bin, receipts.bin and manifest.gob", before)
	}

	res, err := Forget(dir, ForgetOptions{Session: "residue1"})
	if err != nil || res.Sessions != 1 || res.Tombstones != 1 || res.Deferred {
		t.Fatalf("Forget = (%+v, %v), want the one session, not deferred", res, err)
	}
	if hits := indexFilesContaining(t, dir, needle); len(hits) > 0 {
		t.Errorf("forgotten content survives forget in %v", hits)
	}

	// The tombstone mirror is written into the swapped index and names the
	// forgotten session; the staging directory is gone.
	if !readTombstoneFile(tombstoneMirrorPath(dir))["claude:residue1"] {
		t.Error("the tombstone mirror does not name the forgotten session")
	}
	if _, err := os.Stat(dir + ".tmp"); !os.IsNotExist(err) {
		t.Errorf("staging directory left behind: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, recordOffsetsFile)); err != nil {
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
	dir, _, _ := writeClaudeTwo(t, tmp)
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
