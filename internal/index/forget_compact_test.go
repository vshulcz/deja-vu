package index

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
