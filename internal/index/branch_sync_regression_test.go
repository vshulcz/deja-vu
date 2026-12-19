package index

import (
	"encoding/json"
	"hash/fnv"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/utf8cut"
)

func newBranchSyncEnv(t *testing.T) (tmp, dir string) {
	t.Helper()
	tmp = hermeticIndexEnv(t)
	dir = filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", dir)
	t.Setenv("DEJA_POLICY_FILE", filepath.Join(tmp, "policy.json"))
	t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
	t.Setenv("DEJA_EXCLUDE_HARNESSES", "")
	t.Setenv("DEJA_INDEX_COMMANDS", "")
	t.Setenv("DEJA_INDEX_TOOL_OUTPUT", "")
	t.Setenv("CODEX_HOME", filepath.Join(tmp, "codex-home"))
	t.Setenv("GEMINI_CLI_HOME", filepath.Join(tmp, "gemini-home"))
	t.Setenv("CURSOR_CONFIG_DIR", filepath.Join(tmp, "cursor-config"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(tmp, "claude-config"))
	t.Setenv("AIDER_CHAT_HISTORY_FILE", filepath.Join(tmp, "aider.md"))
	return tmp, dir
}

func appendLocalTestRecords(t *testing.T, dir string, meta SessionMeta, recs []Record) {
	t.Helper()
	if !HasManifest(dir) {
		if err := initEmptyIndex(dir); err != nil {
			t.Fatalf("initEmptyIndex: %v", err)
		}
	}
	m, err := readManifest(dir)
	if err != nil {
		t.Fatalf("readManifest: %v", err)
	}
	rf, err := openIndexFileWrite(filepath.Join(dir, "records.bin"), os.O_CREATE|os.O_WRONLY|os.O_APPEND)
	if err != nil {
		t.Fatalf("open records.bin: %v", err)
	}
	tbl := tablesFromManifest(m)
	rw, err := newRecordWriter(rf, tbl)
	if err != nil {
		_ = rf.Close()
		t.Fatalf("newRecordWriter: %v", err)
	}
	if m.Sessions == nil {
		m.Sessions = map[string]SessionMeta{}
	}
	key := meta.Key()
	if old, ok := m.Sessions[key]; ok {
		meta.Ord = old.Ord
	} else {
		meta.Ord = nextSessionOrd(m.Sessions)
	}
	buckets := bucketPostings{}
	for _, r := range recs {
		off, writeErr := rw.write(r)
		if writeErr != nil {
			_ = rw.Close()
			t.Fatalf("rw.write: %v", writeErr)
		}
		eachIndexKey(tokenizedPart(r.Role, r.Text), r.Time, func(tok string) {
			b := bucket(tok)
			if buckets[b] == nil {
				buckets[b] = map[string][]posting{}
			}
			buckets[b][tok] = append(buckets[b][tok], posting{Off: off, Sid: meta.Ord, Tool: isToolRole(r.Role)})
		})
	}
	if closeErr := rw.Close(); closeErr != nil {
		t.Fatalf("rw.Close: %v", closeErr)
	}
	m.RecordStrings = tbl.strs
	m.Sessions[key] = meta
	stale, err := addOverlays(filepath.Join(dir, "buckets"), filepath.Join(dir, "buckets"), buckets, m.DeadRecords)
	if err != nil {
		t.Fatalf("addOverlays: %v", err)
	}
	m.bucketsLeaving = staleCount(stale)
	if writeErr := writeManifest(dir, m); writeErr != nil {
		t.Fatalf("writeManifest: %v", writeErr)
	}
	dropStale(stale)
}

func readAllBatchRecords(t *testing.T, batchDir string) []SyncRecord {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(batchDir, "*.jsonl"))
	if err != nil {
		t.Fatalf("glob batch: %v", err)
	}
	slices.Sort(paths)
	var out []SyncRecord
	for _, p := range paths {
		if readErr := readSyncFile(p, func(sr SyncRecord) error {
			out = append(out, sr)
			return nil
		}); readErr != nil {
			t.Fatalf("readSyncFile(%s): %v", p, readErr)
		}
	}
	return out
}

func assertNoRawSecretInDir(t *testing.T, dir, secret string) {
	t.Helper()
	checked := 0
	var walk func(string)
	walk = func(p string) {
		info, err := os.Stat(p)
		if err != nil {
			return
		}
		if info.IsDir() {
			entries, readErr := os.ReadDir(p)
			if readErr != nil {
				return
			}
			for _, entry := range entries {
				walk(filepath.Join(p, entry.Name()))
			}
			return
		}
		data, readErr := os.ReadFile(p)
		if readErr != nil {
			return
		}
		checked++
		if strings.Contains(string(data), secret) {
			t.Errorf("raw secret survived on disk in %s", p)
		}
	}
	walk(dir)
	if checked == 0 {
		t.Fatalf("no files found under %s", dir)
	}
}

// TestBranchSyncExportNormalAndIncrementalBoundary covers normal branch export,
// incremental export boundary identity across branches at the same timestamp,
// legacy recordIdentity compatibility, and export-side branch normalization.
func TestBranchSyncExportNormalAndIncrementalBoundary(t *testing.T) {
	t.Run("recordIdentity preserves legacy hash for empty branch and distinguishes branches", func(t *testing.T) {
		base := Record{Key: "claude:s1", Role: roleCommand, Text: "$ pytest -q  → exit 1"}
		h := fnv.New64a()
		_, _ = h.Write([]byte(base.Key))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(base.Role))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(base.Text))
		wantLegacy := h.Sum64()

		if got := recordIdentity(base); got != wantLegacy {
			t.Fatalf("recordIdentity(empty branch) = %x, want legacy %x", got, wantLegacy)
		}
		recA := base
		recA.Branch = "main"
		recB := base
		recB.Branch = "feat/auth"

		idEmpty := recordIdentity(base)
		idA := recordIdentity(recA)
		idB := recordIdentity(recB)
		if idA == idB {
			t.Fatalf("recordIdentity collided across branches main and feat/auth (%x)", idA)
		}
		if idA == idEmpty || idB == idEmpty {
			t.Fatalf("recordIdentity collided between named and empty branch (empty=%x main=%x feat/auth=%x)", idEmpty, idA, idB)
		}
	})

	t.Run("incremental export emits same-timestamp command added on branch B and stays idempotent", func(t *testing.T) {
		tmp, dir := newBranchSyncEnv(t)
		ts := time.Date(2026, 12, 1, 10, 0, 5, 0, time.UTC)
		srcPath := filepath.Join(tmp, "claude", "-work-app", "s-boundary.jsonl")
		meta := SessionMeta{
			ID:      "s-boundary",
			Harness: "claude",
			Project: "work/app",
			Path:    srcPath,
			Started: ts,
			Updated: ts,
		}
		key := meta.Key()
		cmdText := "$ pytest -q  → exit 1"

		appendLocalTestRecords(t, dir, meta, []Record{
			{Key: key, SourcePath: srcPath, Role: roleCommand, Text: cmdText, Time: ts, Branch: "main"},
		})

		// Export 1: branch A ("main") goes out and commits the watermark boundary.
		out1 := filepath.Join(tmp, "out1")
		n1, commit1, err := ExportDeferred(dir, out1, "peer-a")
		if err != nil {
			t.Fatalf("first ExportDeferred: %v", err)
		}
		if n1 != 1 {
			t.Fatalf("first export = %d records, want 1", n1)
		}
		if err = commit1(); err != nil {
			t.Fatalf("commit1: %v", err)
		}
		batch1 := readAllBatchRecords(t, out1)
		if len(batch1) != 1 || batch1[0].Branch != "main" {
			t.Fatalf("batch1 = %+v, want 1 record on branch main", batch1)
		}

		// Later, an identical command with the exact same timestamp appears on branch B.
		appendLocalTestRecords(t, dir, meta, []Record{
			{Key: key, SourcePath: srcPath, Role: roleCommand, Text: cmdText, Time: ts, Branch: "feat/auth"},
		})

		// Export 2: incremental export MUST emit branch B (and NOT resend branch A).
		out2 := filepath.Join(tmp, "out2")
		n2, commit2, err := ExportDeferred(dir, out2, "peer-a")
		if err != nil {
			t.Fatalf("second ExportDeferred: %v", err)
		}
		if n2 != 1 {
			t.Fatalf("second incremental export = %d records, want 1 (same-timestamp branch B)", n2)
		}
		if err = commit2(); err != nil {
			t.Fatalf("commit2: %v", err)
		}
		batch2 := readAllBatchRecords(t, out2)
		if len(batch2) != 1 || batch2[0].Branch != "feat/auth" {
			t.Fatalf("batch2 = %+v, want 1 record on branch feat/auth", batch2)
		}

		// Export 3: re-running incremental export without changes MUST emit 0 records.
		out3 := filepath.Join(tmp, "out3")
		n3, commit3, err := ExportDeferred(dir, out3, "peer-a")
		if err != nil {
			t.Fatalf("third ExportDeferred: %v", err)
		}
		if n3 != 0 {
			t.Fatalf("third incremental export = %d records, want 0", n3)
		}
		if err = commit3(); err != nil {
			t.Fatalf("commit3: %v", err)
		}

		// Also verify full round-trip import of out1 + out2 into a peer index yields both branches.
		peerDir := filepath.Join(tmp, "peer.db")
		if imp1, impErr := Import(peerDir, out1); impErr != nil || imp1 != 1 {
			t.Fatalf("peer import out1 = %d, %v; want 1, nil", imp1, impErr)
		}
		if imp2, impErr := Import(peerDir, out2); impErr != nil || imp2 != 1 {
			t.Fatalf("peer import out2 = %d, %v; want 1, nil", imp2, impErr)
		}
		peerRecs, readErr := ReadRecords(peerDir)
		if readErr != nil {
			t.Fatalf("ReadRecords(peerDir): %v", readErr)
		}
		branches := make([]string, 0, len(peerRecs))
		for _, r := range peerRecs {
			branches = append(branches, r.Record.Branch)
		}
		slices.Sort(branches)
		wantBranches := []string{"feat/auth", "main"}
		if !slices.Equal(branches, wantBranches) {
			t.Fatalf("peer stored branches = %v, want %v", branches, wantBranches)
		}
	})

	t.Run("normal export redacts trims and caps long Unicode branch and omits empty branch in JSON", func(t *testing.T) {
		tmp, dir := newBranchSyncEnv(t)
		ts := time.Date(2026, 12, 1, 11, 0, 0, 0, time.UTC)
		const secret = "ghp_abcdefghijklmnop0123456789QRSTUV"
		longUnicode := "  feat/" + strings.Repeat("ж", 150) + "  "
		srcPath := filepath.Join(tmp, "claude", "-work-exp", "s-norm.jsonl")
		meta := SessionMeta{
			ID:      "s-norm",
			Harness: "claude",
			Project: "work/exp",
			Path:    srcPath,
			Started: ts,
			Updated: ts.Add(2 * time.Second),
		}
		key := meta.Key()
		appendLocalTestRecords(t, dir, meta, []Record{
			{Key: key, SourcePath: srcPath, Role: roleCommand, Text: "$ go test ./a", Time: ts, Branch: "  feat/" + secret + "  "},
			{Key: key, SourcePath: srcPath, Role: roleCommand, Text: "$ go test ./b", Time: ts.Add(time.Second), Branch: longUnicode},
			{Key: key, SourcePath: srcPath, Role: roleCommand, Text: "$ go test ./c", Time: ts.Add(2 * time.Second), Branch: ""},
		})

		out := filepath.Join(tmp, "out-norm")
		n, err := Export(dir, out)
		if err != nil {
			t.Fatalf("Export: %v", err)
		}
		if n != 3 {
			t.Fatalf("Export = %d records, want 3", n)
		}
		assertNoRawSecretInDir(t, out, secret)

		exported := readAllBatchRecords(t, out)
		if len(exported) != 3 {
			t.Fatalf("exported len = %d, want 3", len(exported))
		}
		byText := map[string]SyncRecord{}
		for _, rec := range exported {
			byText[rec.Text] = rec
		}
		if got := byText["$ go test ./a"].Branch; got != "feat/[redacted:github-token]" {
			t.Errorf("secret branch exported as %q, want %q", got, "feat/[redacted:github-token]")
		}
		gotLong := byText["$ go test ./b"].Branch
		wantLong := utf8cut.Bytes(strings.TrimSpace(longUnicode), 256)
		if len(gotLong) > 256 || !utf8.ValidString(gotLong) || gotLong != wantLong {
			t.Errorf("long Unicode branch exported as len=%d valid=%v %q, want len=%d %q",
				len(gotLong), utf8.ValidString(gotLong), gotLong, len(wantLong), wantLong)
		}
		if got := byText["$ go test ./c"].Branch; got != "" {
			t.Errorf("empty branch exported as %q, want empty", got)
		}
		// Empty branch must be omitted from the wire JSON (omitempty).
		batchFiles, globErr := filepath.Glob(filepath.Join(out, "*.jsonl"))
		if globErr != nil || len(batchFiles) == 0 {
			t.Fatalf("glob out-norm: %v (%d files)", globErr, len(batchFiles))
		}
		rawWire, readWireErr := os.ReadFile(batchFiles[0])
		if readWireErr != nil {
			t.Fatal(readWireErr)
		}
		for line := range strings.SplitSeq(strings.TrimSpace(string(rawWire)), "\n") {
			if strings.Contains(line, "$ go test ./c") && strings.Contains(line, `"branch"`) {
				t.Errorf("empty branch was not omitted from wire JSON: %s", line)
			}
		}

		// Verify ExportFull + ExportRelay also carry normalized branch on relayed records.
		peerDir := filepath.Join(tmp, "peer-relay.db")
		if impN, impErr := Import(peerDir, out); impErr != nil || impN != 3 {
			t.Fatalf("Import for relay = %d, %v; want 3, nil", impN, impErr)
		}
		relayOut := filepath.Join(tmp, "out-relay")
		if rn, rerr := ExportRelay(peerDir, relayOut, ""); rerr != nil || rn != 3 {
			t.Fatalf("ExportRelay = %d, %v; want 3, nil", rn, rerr)
		}
		relayed := readAllBatchRecords(t, relayOut)
		relayedByText := map[string]SyncRecord{}
		for _, rec := range relayed {
			relayedByText[rec.Text] = rec
		}
		if relayedByText["$ go test ./b"].Branch != wantLong {
			t.Errorf("relayed long branch = %q, want %q", relayedByText["$ go test ./b"].Branch, wantLong)
		}
	})
}

// TestBranchSyncImportDedupeAndRepeatedReimport verifies that identical commands
// at the same timestamp on different branches do not collide on import, while
// true duplicates on the same branch (within a batch or across re-imports) are
// deduplicated.
func TestBranchSyncImportDedupeAndRepeatedReimport(t *testing.T) {
	t.Run("cross-batch same-timestamp different branch does not collide", func(t *testing.T) {
		tmp, dir := newBranchSyncEnv(t)
		ts := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
		cmdText := "$ pytest -q  → exit 1"

		batchA := filepath.Join(tmp, "batchA")
		writeSyncBatch(t, batchA, []SyncRecord{
			{Harness: "claude", SessionID: "s-cross", Project: "work/app", Role: roleCommand, Text: cmdText, Time: ts, Branch: "main"},
		})
		if n1, err := Import(dir, batchA); err != nil || n1 != 1 {
			t.Fatalf("batchA Import = %d, %v; want 1, nil", n1, err)
		}

		batchB := filepath.Join(tmp, "batchB")
		writeSyncBatch(t, batchB, []SyncRecord{
			{Harness: "claude", SessionID: "s-cross", Project: "work/app", Role: roleCommand, Text: cmdText, Time: ts, Branch: "feat/auth"},
		})
		n2, err := Import(dir, batchB)
		if err != nil {
			t.Fatalf("batchB Import: %v", err)
		}
		if n2 != 1 {
			t.Fatalf("batchB Import = %d records, want 1 (same timestamp on feat/auth must not collide with main)", n2)
		}
		if n3, err3 := Import(dir, batchB); err3 != nil || n3 != 0 {
			t.Fatalf("batchB re-import = %d, %v; want 0, nil", n3, err3)
		}
	})

	t.Run("same-batch multi-branch distinctness and true duplicate collapse", func(t *testing.T) {
		tmp, dir := newBranchSyncEnv(t)
		ts := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
		cmdText := "$ pytest -q  → exit 1"

		batch1 := filepath.Join(tmp, "batch1")
		writeSyncBatch(t, batch1, []SyncRecord{
			{Harness: "claude", SessionID: "s-dup", Project: "work/app", Role: roleCommand, Text: cmdText, Time: ts, Branch: "main"},
			// True duplicate on branch "main" inside the same batch.
			{Harness: "claude", SessionID: "s-dup", Project: "work/app", Role: roleCommand, Text: cmdText, Time: ts, Branch: "main"},
			// Same command & timestamp on branch B.
			{Harness: "claude", SessionID: "s-dup", Project: "work/app", Role: roleCommand, Text: cmdText, Time: ts, Branch: "feat/auth"},
			// Same command & timestamp with unknown/empty branch.
			{Harness: "claude", SessionID: "s-dup", Project: "work/app", Role: roleCommand, Text: cmdText, Time: ts, Branch: ""},
		})

		n, err := Import(dir, batch1)
		if err != nil {
			t.Fatalf("first Import: %v", err)
		}
		if n != 3 {
			t.Fatalf("first Import added %d records, want 3 (main, feat/auth, empty; duplicate main dropped)", n)
		}

		recs, err := ReadRecords(dir)
		if err != nil {
			t.Fatalf("ReadRecords: %v", err)
		}
		gotBranches := make([]string, 0, len(recs))
		for _, r := range recs {
			gotBranches = append(gotBranches, r.Record.Branch)
		}
		slices.Sort(gotBranches)
		if want := []string{"", "feat/auth", "main"}; !slices.Equal(gotBranches, want) {
			t.Fatalf("stored branches = %v, want %v", gotBranches, want)
		}

		// Repeated re-import of the same batch must be strictly idempotent.
		if n2, err2 := Import(dir, batch1); err2 != nil || n2 != 0 {
			t.Fatalf("repeated Import = %d, %v; want 0, nil", n2, err2)
		}

		// Whitespace-padded copy of an already-imported branch dedupes; a new branch at the same timestamp imports.
		batch2 := filepath.Join(tmp, "batch2")
		writeSyncBatch(t, batch2, []SyncRecord{
			{Harness: "claude", SessionID: "s-dup", Project: "work/app", Role: roleCommand, Text: cmdText, Time: ts, Branch: "  feat/auth  "},
			{Harness: "claude", SessionID: "s-dup", Project: "work/app", Role: roleCommand, Text: cmdText, Time: ts, Branch: "   "},
			{Harness: "claude", SessionID: "s-dup", Project: "work/app", Role: roleCommand, Text: cmdText, Time: ts, Branch: "fix/login"},
		})
		n3, err := Import(dir, batch2)
		if err != nil {
			t.Fatalf("second batch Import: %v", err)
		}
		if n3 != 1 {
			t.Fatalf("second batch Import added %d records, want 1 (only fix/login)", n3)
		}

		recsAfter, err := ReadRecords(dir)
		if err != nil {
			t.Fatalf("ReadRecords after batch2: %v", err)
		}
		afterBranches := make([]string, 0, len(recsAfter))
		for _, r := range recsAfter {
			afterBranches = append(afterBranches, r.Record.Branch)
		}
		slices.Sort(afterBranches)
		if want := []string{"", "feat/auth", "fix/login", "main"}; !slices.Equal(afterBranches, want) {
			t.Fatalf("stored branches after batch2 = %v, want %v", afterBranches, want)
		}
	})
}

// TestBranchSyncImportMatchesLocalRecordsByBranch verifies loadLocalContent and
// recordContentKey match local and imported records on the same branch while
// keeping different branches (and empty branch) distinct.
func TestBranchSyncImportMatchesLocalRecordsByBranch(t *testing.T) {
	tmp, dir := newBranchSyncEnv(t)
	ts := time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC)

	// Build a genuine local Claude session with one command on branch "main".
	projDir := filepath.Join(tmp, "claude", "-work-atlas")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	claudeLines := []string{
		`{"type":"user","sessionId":"shared-1","cwd":"/work/atlas","gitBranch":"main","timestamp":"2026-12-01T12:59:59Z","message":{"role":"user","content":"run pytest"}}`,
		`{"type":"assistant","sessionId":"shared-1","cwd":"/work/atlas","gitBranch":"main","timestamp":"2026-12-01T13:00:00Z","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"pytest -q"}}]}}`,
	}
	if err := os.WriteFile(filepath.Join(projDir, "shared-1.jsonl"), []byte(strings.Join(claudeLines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("Ensure local index: %v", err)
	}

	// Read the exact command text stored locally so our sync batch matches it verbatim.
	localRecs, err := ReadRecords(dir)
	if err != nil {
		t.Fatalf("ReadRecords(local): %v", err)
	}
	var localCmd Record
	for _, r := range localRecs {
		if r.Record.Role == roleCommand {
			localCmd = r.Record
			break
		}
	}
	if localCmd.Text == "" || localCmd.Branch != "main" {
		t.Fatalf("unexpected local command record: %+v", localCmd)
	}

	// Peer batch carries the same session/timestamp/command on:
	// - "main" (matches local -> skipped as own)
	// - "  main  " (normalizes to "main" -> matches local -> skipped as own)
	// - "feat/auth" (distinct branch -> MUST import)
	// - "" (empty/unknown branch -> MUST import)
	batch := filepath.Join(tmp, "peer-batch")
	writeSyncBatch(t, batch, []SyncRecord{
		{Harness: "claude", SessionID: "shared-1", Project: "work/atlas", Role: roleCommand, Text: localCmd.Text, Time: ts, Branch: "main"},
		{Harness: "claude", SessionID: "shared-1", Project: "work/atlas", Role: roleCommand, Text: localCmd.Text, Time: ts, Branch: "  main  "},
		{Harness: "claude", SessionID: "shared-1", Project: "work/atlas", Role: roleCommand, Text: localCmd.Text, Time: ts, Branch: "feat/auth"},
		{Harness: "claude", SessionID: "shared-1", Project: "work/atlas", Role: roleCommand, Text: localCmd.Text, Time: ts, Branch: ""},
	})

	added, err := Import(dir, batch)
	if err != nil {
		t.Fatalf("Import against local session: %v", err)
	}
	if added != 2 {
		t.Fatalf("Import added %d records, want 2 (feat/auth and empty branch; both main copies skipped as own)", added)
	}
	if skippedOwn := ImportSkippedOwn(); skippedOwn != 2 {
		t.Fatalf("ImportSkippedOwn = %d, want 2", skippedOwn)
	}

	// Re-importing the exact same batch adds 0 records and still skips the 2 local-matching records as own.
	added2, err := Import(dir, batch)
	if err != nil {
		t.Fatalf("second Import against local session: %v", err)
	}
	if added2 != 0 {
		t.Fatalf("second Import added %d records, want 0", added2)
	}
	if skippedOwn2 := ImportSkippedOwn(); skippedOwn2 != 2 {
		t.Fatalf("second ImportSkippedOwn = %d, want 2", skippedOwn2)
	}

	// Reverse case: local record with empty branch matches empty-branch import but not named-branch import.
	tmp2, dir2 := newBranchSyncEnv(t)
	src2 := filepath.Join(tmp2, "claude", "-work-legacy", "s-empty.jsonl")
	meta2 := SessionMeta{ID: "s-empty", Harness: "claude", Project: "work/legacy", Path: src2, Started: ts, Updated: ts}
	appendLocalTestRecords(t, dir2, meta2, []Record{
		{Key: meta2.Key(), SourcePath: src2, Role: roleCommand, Text: "$ go test ./...", Time: ts, Branch: ""},
	})
	batchEmpty := filepath.Join(tmp2, "batch-empty")
	writeSyncBatch(t, batchEmpty, []SyncRecord{
		{Harness: "claude", SessionID: "s-empty", Project: "work/legacy", Role: roleCommand, Text: "$ go test ./...", Time: ts, Branch: ""},
		{Harness: "claude", SessionID: "s-empty", Project: "work/legacy", Role: roleCommand, Text: "$ go test ./...", Time: ts, Branch: "main"},
	})
	nEmpty, err := Import(dir2, batchEmpty)
	if err != nil {
		t.Fatalf("Import against branchless local: %v", err)
	}
	if nEmpty != 1 || ImportSkippedOwn() != 1 {
		t.Fatalf("Import against branchless local: added=%d ownSkipped=%d, want 1 and 1", nEmpty, ImportSkippedOwn())
	}
}

func TestBranchSyncCanonicalSpellingMatchesLocalAndPeer(t *testing.T) {
	tmp, dir := newBranchSyncEnv(t)
	ts := time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC)
	meta := SessionMeta{ID: "original", Harness: "claude", Project: "work/atlas", Path: filepath.Join(tmp, "claude", "original.jsonl"), Started: ts, Updated: ts}
	const cmd = "$ pytest -q"
	appendLocalTestRecords(t, dir, meta, []Record{
		{Key: meta.Key(), SourcePath: meta.Path, Role: roleCommand, Text: cmd, Time: ts, Branch: "feat/café"},
	})
	batch := filepath.Join(tmp, "accented")
	record := SyncRecord{Harness: meta.Harness, SessionID: meta.ID, Project: meta.Project, Role: roleCommand, Text: cmd, Time: ts, Branch: "feat/cafe\u0301"}
	peer := record
	peer.SessionID = "peer"
	composed := peer
	composed.Branch = "feat/café"
	writeSyncBatch(t, batch, []SyncRecord{record, peer, composed})
	if n, err := Import(dir, batch); err != nil || n != 1 || ImportSkippedOwn() != 1 {
		t.Fatalf("want one peer record and one local match, added=%d local=%d err=%v", n, ImportSkippedOwn(), err)
	}
	if n, err := Import(dir, batch); err != nil || n != 0 {
		t.Fatalf("re-import added %d, want zero, err=%v", n, err)
	}
}

// TestBranchSyncLegacyCompatTombstonesAndForget verifies backward compatibility
// with branchless legacy dedupe keys, legacy JSONL logs without "branch",
// session tombstones, forget/unforget recovery, and day-bucket content tombstones.
func TestBranchSyncLegacyCompatTombstonesAndForget(t *testing.T) {
	t.Run("legacy branchless dedupe key and recordContentKey stay identical", func(t *testing.T) {
		tmp, dir := newBranchSyncEnv(t)
		ts := time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC)
		text := "legacy branchless prompt"

		h := fnv.New64a()
		_, _ = h.Write([]byte(text))
		legacyHash := h.Sum64()
		wantLegacyKey := "claude:leg-1:" + ts.UTC().Format(time.RFC3339Nano) + ":user:" + strconv.FormatUint(legacyHash, 16)
		if got := recordContentKey("claude", "leg-1", "user", ts, legacyHash); got != wantLegacyKey {
			t.Fatalf("recordContentKey = %q, want %q", got, wantLegacyKey)
		}

		// Pre-seed index with an already-live imported session and legacy branchless ledger key
		// AND an ancient time-only key for leg-2.
		if err := initEmptyIndex(dir); err != nil {
			t.Fatal(err)
		}
		m, err := readManifest(dir)
		if err != nil {
			t.Fatal(err)
		}
		imp1 := ImportedSessionID("claude", "leg-1")
		imp2 := ImportedSessionID("claude", "leg-2")
		m.Sessions[model.SessionKey("claude", imp1)] = SessionMeta{ID: imp1, Harness: "claude", Project: importedProjectPrefix + "p", Path: syncImportPath, OrigID: "leg-1", Ord: 0}
		m.Sessions[model.SessionKey("claude", imp2)] = SessionMeta{ID: imp2, Harness: "claude", Project: importedProjectPrefix + "p", Path: syncImportPath, OrigID: "leg-2", Ord: 1}
		m.ImportedRecords = map[string]bool{
			wantLegacyKey: true,
			"claude:leg-2:" + ts.UTC().Format(time.RFC3339Nano): true,
		}
		if err = writeManifest(dir, m); err != nil {
			t.Fatal(err)
		}

		// Legacy JSONL lines with no "branch" field at all.
		batch := filepath.Join(tmp, "legacy-batch")
		if err = os.MkdirAll(batch, 0o755); err != nil {
			t.Fatal(err)
		}
		rawLines := `{"harness":"claude","session_id":"leg-1","project":"p","role":"user","text":"legacy branchless prompt","time":"2026-12-01T14:00:00Z"}` + "\n" +
			`{"harness":"claude","session_id":"leg-2","project":"p","role":"user","text":"ancient time-only record","time":"2026-12-01T14:00:00Z"}` + "\n" +
			`{"harness":"claude","session_id":"leg-3","project":"p","role":"user","text":"fresh legacy record","time":"2026-12-01T14:00:00Z"}` + "\n"
		if err = os.WriteFile(filepath.Join(batch, "deja-sync-legacy.jsonl"), []byte(rawLines), 0o600); err != nil {
			t.Fatal(err)
		}

		n, err := Import(dir, batch)
		if err != nil {
			t.Fatalf("Import legacy batch: %v", err)
		}
		if n != 1 {
			t.Fatalf("Import legacy batch added %d records, want 1 (leg-1 and leg-2 must dedupe on legacy keys)", n)
		}
		// Verify the freshly imported branchless record wrote the exact legacy dedupe key format.
		h3 := fnv.New64a()
		_, _ = h3.Write([]byte("fresh legacy record"))
		wantKey3 := "claude:leg-3:" + ts.UTC().Format(time.RFC3339Nano) + ":user:" + strconv.FormatUint(h3.Sum64(), 16)
		mAfter, err := readManifest(dir)
		if err != nil {
			t.Fatal(err)
		}
		dedupeAfter, err := readImportedRecords(dir, mAfter.ImportedRecords)
		if err != nil {
			t.Fatal(err)
		}
		if !dedupeAfter[wantKey3] {
			t.Fatalf("fresh branchless import did not write legacy key %q; ledger=%v", wantKey3, dedupeAfter)
		}
		if nAgain, errAgain := Import(dir, batch); errAgain != nil || nAgain != 0 {
			t.Fatalf("re-import legacy batch = %d, %v; want 0, nil", nAgain, errAgain)
		}
	})

	t.Run("forget tombstone wipe and unforget preserve multi-branch recovery", func(t *testing.T) {
		tmp, dir := newBranchSyncEnv(t)
		ts := time.Date(2026, 12, 1, 14, 30, 0, 0, time.UTC)
		batch := filepath.Join(tmp, "batch-forget")
		writeSyncBatch(t, batch, []SyncRecord{
			{Harness: "claude", SessionID: "s-fgt", Project: "work/app", Role: roleCommand, Text: "$ pytest -q", Time: ts, Branch: "main"},
			{Harness: "claude", SessionID: "s-fgt", Project: "work/app", Role: roleCommand, Text: "$ pytest -q", Time: ts, Branch: "feat/auth"},
		})

		if n, err := Import(dir, batch); err != nil || n != 2 {
			t.Fatalf("initial Import = %d, %v; want 2, nil", n, err)
		}
		impID := ImportedSessionID("claude", "s-fgt")
		if _, err := Forget(dir, ForgetOptions{Session: "claude:" + impID}); err != nil {
			t.Fatalf("Forget: %v", err)
		}

		// Re-import while tombstoned must drop both records and report forgotten.
		if n, err := Import(dir, batch); err != nil || n != 0 || ImportSkippedForgotten() != 2 {
			t.Fatalf("re-import after Forget: n=%d err=%v forgotten=%d, want 0, nil, 2", n, err, ImportSkippedForgotten())
		}

		// Wipe index cache (keeping tombstones) and re-import: must stay forgotten.
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
		if n, err := Import(dir, batch); err != nil || n != 0 || ImportSkippedForgotten() != 2 {
			t.Fatalf("re-import after cache wipe: n=%d err=%v forgotten=%d, want 0, nil, 2", n, err, ImportSkippedForgotten())
		}

		// Unforget lifts tombstone; re-import restores BOTH branches cleanly.
		if lifted, err := Unforget(dir, "claude:"+impID, nil); err != nil || lifted != 1 {
			t.Fatalf("Unforget = %d, %v; want 1, nil", lifted, err)
		}
		if n, err := Import(dir, batch); err != nil || n != 2 {
			t.Fatalf("re-import after Unforget = %d, %v; want 2, nil", n, err)
		}
		if n, err := Import(dir, batch); err != nil || n != 0 {
			t.Fatalf("idempotent re-import after Unforget = %d, %v; want 0, nil", n, err)
		}
	})

	t.Run("forgotten day-bucket note content tombstone stays compatible", func(t *testing.T) {
		tmp, dir := newBranchSyncEnv(t)
		notesFile := os.Getenv("DEJA_NOTES_FILE")
		noteLine := `{"ts":"2026-07-20T10:00:00Z","project":"work/app","text":"avoid caching mutable slice pointers"}` + "\n"
		if err := os.WriteFile(notesFile, []byte(noteLine), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := Ensure(dir, "", true, nil); err != nil {
			t.Fatalf("Ensure notes: %v", err)
		}
		metas, err := AllMeta(dir)
		if err != nil {
			t.Fatal(err)
		}
		var noteSessID string
		for _, meta := range metas {
			if meta.Harness == "deja" && strings.HasPrefix(meta.ID, "deja-20") {
				noteSessID = meta.ID
				break
			}
		}
		if noteSessID == "" {
			t.Fatalf("no day-bucket note session indexed: %+v", metas)
		}
		if _, err = Forget(dir, ForgetOptions{Session: "deja:" + noteSessID}); err != nil {
			t.Fatalf("Forget day-bucket note: %v", err)
		}
		// Peer sends the same day note under a different timezone bucket id.
		peerBatch := filepath.Join(tmp, "peer-note")
		writeSyncBatch(t, peerBatch, []SyncRecord{
			{
				Harness:   "deja",
				SessionID: "deja-2026-07-21",
				Project:   "work/app",
				Role:      "user",
				Text:      "avoid caching mutable slice pointers",
				Time:      time.Date(2026, 7, 20, 10, 0, 0, 0, time.UTC),
			},
		})
		n, err := Import(dir, peerBatch)
		if err != nil {
			t.Fatalf("Import forgotten day note: %v", err)
		}
		if n != 0 || ImportSkippedForgotten() != 1 {
			t.Fatalf("forgotten day note: n=%d forgotten=%d, want 0 and 1", n, ImportSkippedForgotten())
		}
	})
}

// TestBranchSyncImportRedactionCountsAndRollback verifies receiver-side
// redaction of sr.Branch, redaction counts in file.redacted/file.rules and
// manifest Redacted/RedactionRules (branch-only and combined with text),
// no raw secret persisted to disk, re-redacted idempotence, and rollback on
// truncated files.
func TestBranchSyncImportRedactionCountsAndRollback(t *testing.T) {
	const ghSecret = "ghp_abcdefghijklmnop0123456789QRSTUV"
	awsSecret := "AKIA" + "IOSFODNN7EXAMPLE"

	t.Run("synthetic secret only in sr.Branch is redacted trimmed counted and idempotent", func(t *testing.T) {
		tmp, dir := newBranchSyncEnv(t)
		ts := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)

		batch := filepath.Join(tmp, "branch-secret")
		writeSyncBatch(t, batch, []SyncRecord{
			{
				Harness:   "claude",
				SessionID: "s-bsec",
				Project:   "work/app",
				Role:      roleCommand,
				Text:      "$ pytest -q  → exit 0",
				Time:      ts,
				Branch:    "  feat/" + ghSecret + "  ",
			},
		})

		n, err := Import(dir, batch)
		if err != nil {
			t.Fatalf("Import: %v", err)
		}
		if n != 1 {
			t.Fatalf("Import = %d, want 1", n)
		}

		recs, err := ReadRecords(dir)
		if err != nil {
			t.Fatalf("ReadRecords: %v", err)
		}
		if len(recs) != 1 {
			t.Fatalf("stored %d records, want 1", len(recs))
		}
		wantBranch := "feat/[redacted:github-token]"
		if recs[0].Record.Branch != wantBranch {
			t.Fatalf("stored Record.Branch = %q, want %q", recs[0].Record.Branch, wantBranch)
		}
		assertNoRawSecretInDir(t, dir, ghSecret)

		m, err := readManifest(dir)
		if err != nil {
			t.Fatalf("readManifest: %v", err)
		}
		if m.Redacted != 1 {
			t.Fatalf("m.Redacted = %d, want 1", m.Redacted)
		}
		if got := m.RedactionRules["claude:github-token"]; got != 1 {
			t.Fatalf("m.RedactionRules = %v, want claude:github-token=1", m.RedactionRules)
		}

		// Re-importing the raw batch must dedupe and not climb redaction counts.
		if n2, err2 := Import(dir, batch); err2 != nil || n2 != 0 {
			t.Fatalf("re-import raw = %d, %v; want 0, nil", n2, err2)
		}
		// Importing a peer copy with already-redacted branch must also dedupe.
		redactedBatch := filepath.Join(tmp, "branch-redacted")
		writeSyncBatch(t, redactedBatch, []SyncRecord{
			{
				Harness:   "claude",
				SessionID: "s-bsec",
				Project:   "work/app",
				Role:      roleCommand,
				Text:      "$ pytest -q  → exit 0",
				Time:      ts,
				Branch:    wantBranch,
			},
		})
		if n3, err3 := Import(dir, redactedBatch); err3 != nil || n3 != 0 {
			t.Fatalf("re-import redacted copy = %d, %v; want 0, nil", n3, err3)
		}
		mAfter, err := readManifest(dir)
		if err != nil {
			t.Fatal(err)
		}
		if mAfter.Redacted != 1 || mAfter.RedactionRules["claude:github-token"] != 1 {
			t.Fatalf("counts changed after re-imports: redacted=%d rules=%v", mAfter.Redacted, mAfter.RedactionRules)
		}
	})

	t.Run("synthetic secrets simultaneously in sr.Text and sr.Branch sum accurately", func(t *testing.T) {
		tmp, dir := newBranchSyncEnv(t)
		ts := time.Date(2026, 12, 1, 15, 30, 0, 0, time.UTC)

		batch := filepath.Join(tmp, "both-secrets")
		writeSyncBatch(t, batch, []SyncRecord{
			{
				Harness:   "claude",
				SessionID: "s-both-diff",
				Project:   "work/app",
				Role:      roleCommand,
				Text:      "$ aws s3 ls --key " + awsSecret,
				Time:      ts,
				Branch:    "feat/" + ghSecret,
			},
			{
				Harness:   "claude",
				SessionID: "s-both-same",
				Project:   "work/app",
				Role:      roleCommand,
				Text:      "$ echo " + awsSecret,
				Time:      ts.Add(time.Second),
				Branch:    "fix/" + awsSecret,
			},
		})

		n, err := Import(dir, batch)
		if err != nil {
			t.Fatalf("Import: %v", err)
		}
		if n != 2 {
			t.Fatalf("Import = %d, want 2", n)
		}
		assertNoRawSecretInDir(t, dir, ghSecret)
		assertNoRawSecretInDir(t, dir, awsSecret)

		m, err := readManifest(dir)
		if err != nil {
			t.Fatal(err)
		}
		if m.Redacted != 4 {
			t.Fatalf("m.Redacted = %d, want 4 (2 text + 2 branch)", m.Redacted)
		}
		if m.RedactionRules["claude:aws-access-key"] != 3 || m.RedactionRules["claude:github-token"] != 1 {
			t.Fatalf("m.RedactionRules = %v, want aws-access-key=3 and github-token=1", m.RedactionRules)
		}

		// Also verify file.redacted and file.rules directly on imp.add.
		if err = initEmptyIndex(filepath.Join(tmp, "direct.db")); err != nil {
			t.Fatal(err)
		}
		dm, err := readManifest(filepath.Join(tmp, "direct.db"))
		if err != nil {
			t.Fatal(err)
		}
		dm.ImportedRecords = map[string]bool{}
		imp := newImporter(filepath.Join(tmp, "direct.db"))
		imp.m = &dm
		var dedupeLog []string
		file := &importFile{dedupe: &dedupeLog, rules: map[string]int{}}
		if addErr := imp.add(SyncRecord{
			Harness:   "codex",
			SessionID: "direct-1",
			Project:   "work/app",
			Role:      roleCommand,
			Text:      "$ echo " + awsSecret,
			Time:      ts,
			Branch:    "feat/" + ghSecret,
		}, file); addErr != nil {
			t.Fatalf("imp.add: %v", addErr)
		}
		if file.redacted != 2 || file.rules["codex:aws-access-key"] != 1 || file.rules["codex:github-token"] != 1 {
			t.Fatalf("file redaction accounting = redacted:%d rules:%v, want 2 and aws=1, github=1", file.redacted, file.rules)
		}
	})

	t.Run("truncated file rolls back branch redaction counts and dedupe keys", func(t *testing.T) {
		tmp, dir := newBranchSyncEnv(t)
		ts := time.Date(2026, 12, 1, 16, 0, 0, 0, time.UTC)

		in := filepath.Join(tmp, "trunc-batch")
		if err := os.MkdirAll(in, 0o755); err != nil {
			t.Fatal(err)
		}
		validRec, err := json.Marshal(SyncRecord{
			Harness:   "claude",
			SessionID: "s-trunc",
			Project:   "work/app",
			Role:      roleCommand,
			Text:      "$ pytest -q",
			Time:      ts,
			Branch:    "feat/" + ghSecret,
		})
		if err != nil {
			t.Fatal(err)
		}
		batchFile := filepath.Join(in, "deja-sync-trunc.jsonl")
		torn := `{"harness":"claude","session_id":"s-trunc","project":"work/app","role":"command","text":"$ cut`
		if err = os.WriteFile(batchFile, append(append(validRec, '\n'), []byte(torn)...), 0o600); err != nil {
			t.Fatal(err)
		}

		n, err := Import(dir, in)
		if err == nil {
			t.Fatal("truncated file was unexpectedly accepted")
		}
		if n != 0 {
			t.Fatalf("truncated file imported %d records, want 0", n)
		}
		m, err := readManifest(dir)
		if err != nil {
			t.Fatal(err)
		}
		if m.Redacted != 0 || len(m.RedactionRules) != 0 {
			t.Fatalf("truncated file left branch redaction counts behind: redacted=%d rules=%v", m.Redacted, m.RedactionRules)
		}
		assertNoRawSecretInDir(t, dir, ghSecret)

		// After repairing the file, retry must import the record cleanly and count the branch redaction once.
		if err = os.WriteFile(batchFile, append(validRec, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		nRetry, err := Import(dir, in)
		if err != nil {
			t.Fatalf("repaired retry Import: %v", err)
		}
		if nRetry != 1 {
			t.Fatalf("repaired retry Import = %d, want 1", nRetry)
		}
		mRetry, err := readManifest(dir)
		if err != nil {
			t.Fatal(err)
		}
		if mRetry.Redacted != 1 || mRetry.RedactionRules["claude:github-token"] != 1 {
			t.Fatalf("repaired retry counts: redacted=%d rules=%v, want 1 and github-token=1", mRetry.Redacted, mRetry.RedactionRules)
		}
	})
}

// TestBranchSyncLongUnicodeBranchNormalization verifies 256-byte UTF-8-safe
// capping, whitespace trimming, and dedupe equivalence on long multibyte
// Unicode branch names and secrets spanning the 256-byte boundary.
func TestBranchSyncLongUnicodeBranchNormalization(t *testing.T) {
	tmp, dir := newBranchSyncEnv(t)
	ts := time.Date(2026, 12, 1, 17, 0, 0, 0, time.UTC)
	const secret = "ghp_abcdefghijklmnop0123456789QRSTUV"

	cases := []struct {
		name      string
		sessionID string
		rawBranch string
		hasSecret bool
	}{
		{
			name:      "2-byte Cyrillic over 256 bytes with whitespace",
			sessionID: "uni-2b",
			rawBranch: "  feat/" + strings.Repeat("ж", 150) + "  ",
		},
		{
			name:      "3-byte CJK over 256 bytes with whitespace",
			sessionID: "uni-3b",
			rawBranch: "\tfix/" + strings.Repeat("語", 100) + "\n ",
		},
		{
			name:      "4-byte emoji over 256 bytes with whitespace",
			sessionID: "uni-4b",
			rawBranch: "  ops/" + strings.Repeat("🚀", 80) + "  ",
		},
		{
			name:      "combining marks over 256 bytes",
			sessionID: "uni-comb",
			rawBranch: "feat/" + strings.Repeat("e\u0301", 150),
		},
		{
			name:      "secret straddling 256-byte cap redacted before truncation",
			sessionID: "uni-sec",
			rawBranch: "feat/" + strings.Repeat("a", 240) + "-" + secret,
			hasSecret: true,
		},
	}

	recs := make([]SyncRecord, 0, len(cases))
	for i, tc := range cases {
		recs = append(recs, SyncRecord{
			Harness:   "claude",
			SessionID: tc.sessionID,
			Project:   "work/unicode",
			Role:      roleCommand,
			Text:      "$ go test ./case/" + strconv.Itoa(i),
			Time:      ts.Add(time.Duration(i) * time.Second),
			Branch:    tc.rawBranch,
		})
	}
	batch := filepath.Join(tmp, "unicode-batch")
	writeSyncBatch(t, batch, recs)

	n, err := Import(dir, batch)
	if err != nil {
		t.Fatalf("Import unicode batch: %v", err)
	}
	if n != len(cases) {
		t.Fatalf("Import unicode batch = %d, want %d", n, len(cases))
	}
	assertNoRawSecretInDir(t, dir, secret)

	stored, err := ReadRecords(dir)
	if err != nil {
		t.Fatalf("ReadRecords: %v", err)
	}
	byText := map[string]Record{}
	for _, r := range stored {
		byText[r.Record.Text] = r.Record
	}

	cappedCopies := make([]SyncRecord, 0, len(cases))
	for i, tc := range cases {
		key := "$ go test ./case/" + strconv.Itoa(i)
		got, ok := byText[key]
		if !ok {
			t.Fatalf("%s: missing stored record", tc.name)
		}
		if len(got.Branch) > 256 {
			t.Errorf("%s: len(Branch) = %d, want <= 256", tc.name, len(got.Branch))
		}
		if !utf8.ValidString(got.Branch) {
			t.Errorf("%s: Branch is invalid UTF-8: %q", tc.name, got.Branch)
		}
		if got.Branch != strings.TrimSpace(got.Branch) {
			t.Errorf("%s: Branch still has surrounding whitespace: %q", tc.name, got.Branch)
		}
		if tc.hasSecret {
			if strings.Contains(got.Branch, secret[:12]) {
				t.Errorf("%s: secret prefix survived in capped branch: %q", tc.name, got.Branch)
			}
		} else {
			normalized := strings.TrimSpace(tc.rawBranch)
			if tc.sessionID == "uni-comb" {
				// Local ingest composes the accent before applying the byte limit.
				normalized = "feat/" + strings.Repeat("é", 150)
			}
			want := utf8cut.Bytes(normalized, 256)
			if got.Branch != want {
				t.Errorf("%s: Branch = %q (len %d), want %q (len %d)", tc.name, got.Branch, len(got.Branch), want, len(want))
			}
		}
		cappedCopies = append(cappedCopies, SyncRecord{
			Harness:   "claude",
			SessionID: tc.sessionID,
			Project:   "work/unicode",
			Role:      roleCommand,
			Text:      key,
			Time:      ts.Add(time.Duration(i) * time.Second),
			Branch:    got.Branch,
		})
	}

	// Re-importing already-capped copies must dedupe completely (0 added).
	batchCapped := filepath.Join(tmp, "unicode-capped")
	writeSyncBatch(t, batchCapped, cappedCopies)
	if n2, err2 := Import(dir, batchCapped); err2 != nil || n2 != 0 {
		t.Fatalf("re-importing capped Unicode copies = %d, %v; want 0, nil", n2, err2)
	}
}
