package index

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/model"
)

func hermeticBranchEnv(t *testing.T) (tmp, claudeRoot, dir string) {
	t.Helper()
	tmp = hermeticIndexEnv(t)
	t.Setenv("CODEX_HOME", filepath.Join(tmp, "codex"))
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(tmp, "claude-config"))
	t.Setenv("GEMINI_CLI_HOME", filepath.Join(tmp, "gemini-cli"))
	t.Setenv("CURSOR_CONFIG_DIR", filepath.Join(tmp, "cursor-config"))
	t.Setenv("AIDER_CHAT_HISTORY_FILE", filepath.Join(tmp, "aider.history.md"))
	claudeRoot = os.Getenv("DEJA_CLAUDE_ROOT")
	if err := os.MkdirAll(claudeRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(tmp, "index.db")
	return tmp, claudeRoot, dir
}

func fakeGitHubToken() string {
	return "ghp_" + strings.Repeat("a1B2", 6)
}

func claudeBranchUserLine(sid, text string) string {
	return fmt.Sprintf(`{"type":"user","sessionId":%q,"timestamp":"2026-12-01T10:00:00Z","message":{"role":"user","content":%q}}`, sid, text)
}

func claudeBranchBashLine(sid, ts, id, cmd, branch string) string {
	if branch == "" {
		return fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":%q,"name":"Bash","input":{"command":%q}}]}}`, sid, ts, id, cmd)
	}
	return fmt.Sprintf(`{"type":"assistant","sessionId":%q,"gitBranch":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":%q,"name":"Bash","input":{"command":%q}}]}}`, sid, branch, ts, id, cmd)
}

func writeFileChecked(t *testing.T, path, body string, mtime time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if !mtime.IsZero() {
		if chErr := os.Chtimes(path, mtime, mtime); chErr != nil {
			t.Fatal(chErr)
		}
	}
}

func appendFileChecked(t *testing.T, path, extra string, mtime time.Time) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, wErr := f.WriteString(extra); wErr != nil {
		_ = f.Close()
		t.Fatal(wErr)
	}
	if cErr := f.Close(); cErr != nil {
		t.Fatal(cErr)
	}
	if !mtime.IsZero() {
		if chErr := os.Chtimes(path, mtime, mtime); chErr != nil {
			t.Fatal(chErr)
		}
	}
}

func commandBranchesForKey(t *testing.T, dir, key, cmdText string) []string {
	t.Helper()
	recs, err := ReadRecords(dir)
	if err != nil {
		t.Fatalf("ReadRecords: %v", err)
	}
	var branches []string
	for _, r := range recs {
		if r.Record.Key == key && r.Record.Role == roleCommand && r.Record.Text == cmdText {
			branches = append(branches, r.Record.Branch)
		}
	}
	slices.Sort(branches)
	return branches
}

func TestWriteSessionsKeepsDistinctBranchesAndDropsSameBranchDuplicates(t *testing.T) {
	tmp, _, dir := hermeticBranchEnv(t)
	when := time.Date(2026, 12, 1, 10, 0, 1, 0, time.UTC)
	ss := []model.Session{
		{
			ID:      "primary-branch-dedupe",
			Harness: "codex",
			Project: "proj",
			Path:    filepath.Join(tmp, "codex", "sessions", "2026", "12", "01", "rollout-primary.jsonl"),
			Started: when,
			Updated: when,
			Messages: []model.Message{
				{Role: "user", Text: "run test suite across branches", Time: when},
				{Role: roleCommand, Text: "$ pytest -q", Time: when, Branch: "feat/branch-a"},
				{Role: roleCommand, Text: "$ pytest -q", Time: when, Branch: "feat/branch-a"}, // true duplicate
				{Role: roleCommand, Text: "$ pytest -q", Time: when, Branch: "feat/branch-b"},
				{Role: roleCommand, Text: "$ pytest -q", Time: when, Branch: ""},
				{Role: roleCommand, Text: "$ pytest -q", Time: when, Branch: ""}, // true empty-branch duplicate
			},
		},
	}
	if err := os.MkdirAll(filepath.Join(dir+".tmp", "buckets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeSessions(dir+".tmp", dir, ss, nil, ""); err != nil {
		t.Fatalf("writeSessions: %v", err)
	}

	got := commandBranchesForKey(t, dir, "codex:primary-branch-dedupe", "$ pytest -q")
	want := []string{"", "feat/branch-a", "feat/branch-b"}
	if !slices.Equal(got, want) {
		t.Fatalf("primary writeSessions command branches = %q, want %q", got, want)
	}
}

func TestIngestLifecycleKeepsDistinctBranchesAcrossInitialAppendReplaceRestartAndRebuild(t *testing.T) {
	_, claudeRoot, dir := hermeticBranchEnv(t)
	projDir := filepath.Join(claudeRoot, "-work-branch-lifecycle")
	sessionPath := filepath.Join(projDir, "life-1.jsonl")
	const sid = "life-1"
	const key = "claude:life-1"
	const tsCmd = "2026-12-01T10:00:01Z"
	const cmd = "pytest -q"
	const cmdRecord = "$ pytest -q"

	// Phase 1: initial indexing (primary ingest) with same-timestamp command on
	// feat/a, a true duplicate on feat/a, feat/b, and an empty/unknown branch.
	initialBody := strings.Join([]string{
		claudeBranchUserLine(sid, "check command branch lifecycle"),
		claudeBranchBashLine(sid, tsCmd, "t1", cmd, "feat/a"),
		claudeBranchBashLine(sid, tsCmd, "t2", cmd, "feat/a"),
		claudeBranchBashLine(sid, tsCmd, "t3", cmd, "feat/b"),
		claudeBranchBashLine(sid, tsCmd, "t4", cmd, ""),
		claudeBranchBashLine(sid, tsCmd, "t5", cmd, ""),
	}, "\n") + "\n"
	baseTime := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	writeFileChecked(t, sessionPath, initialBody, baseTime)

	if err := Ensure(dir, "claude", false, nil); err != nil {
		t.Fatalf("initial Ensure: %v", err)
	}
	wantInitial := []string{"", "feat/a", "feat/b"}
	if got := commandBranchesForKey(t, dir, key, cmdRecord); !slices.Equal(got, wantInitial) {
		t.Fatalf("initial ingest branches = %q, want %q", got, wantInitial)
	}

	// Phase 2: incremental indexing (append) adding same-timestamp feat/c plus
	// a repeat of already-stored feat/a (exercises dropStoredRepeats + appendPrepared seenMsgs.dup).
	appendExtra := strings.Join([]string{
		claudeBranchBashLine(sid, tsCmd, "t6", cmd, "feat/a"),
		claudeBranchBashLine(sid, tsCmd, "t7", cmd, "feat/c"),
	}, "\n") + "\n"
	appendFileChecked(t, sessionPath, appendExtra, baseTime.Add(2*time.Second))

	var appendLog bytes.Buffer
	if err := Ensure(dir, "claude", false, &appendLog); err != nil {
		t.Fatalf("incremental append Ensure: %v", err)
	}
	if !strings.Contains(appendLog.String(), "updated 1 file") {
		t.Fatalf("expected append path, got progress:\n%s", appendLog.String())
	}
	wantAfterAppend := []string{"", "feat/a", "feat/b", "feat/c"}
	if got := commandBranchesForKey(t, dir, key, cmdRecord); !slices.Equal(got, wantAfterAppend) {
		t.Fatalf("incremental append branches = %q, want %q", got, wantAfterAppend)
	}

	// Phase 3: record replacement (rewrite earlier content so append cannot resume -> replacePass).
	replacedBody := strings.Join([]string{
		claudeBranchUserLine(sid, "check command branch lifecycle rewritten"),
		claudeBranchBashLine(sid, tsCmd, "t1", cmd, "feat/a"),
		claudeBranchBashLine(sid, tsCmd, "t2", cmd, "feat/b"),
		claudeBranchBashLine(sid, tsCmd, "t3", cmd, "feat/b"),
		claudeBranchBashLine(sid, tsCmd, "t4", cmd, "feat/d"),
		claudeBranchBashLine(sid, tsCmd, "t5", cmd, ""),
	}, "\n") + "\n"
	writeFileChecked(t, sessionPath, replacedBody, baseTime.Add(4*time.Second))

	var replaceLog bytes.Buffer
	if err := Ensure(dir, "claude", false, &replaceLog); err != nil {
		t.Fatalf("replacePass Ensure: %v", err)
	}
	if !strings.Contains(replaceLog.String(), replacementPassMarker) {
		t.Fatalf("expected replace pass (%q), got progress:\n%s", replacementPassMarker, replaceLog.String())
	}
	wantAfterReplace := []string{"", "feat/a", "feat/b", "feat/d"}
	if got := commandBranchesForKey(t, dir, key, cmdRecord); !slices.Equal(got, wantAfterReplace) {
		t.Fatalf("replacePass branches = %q, want %q", got, wantAfterReplace)
	}

	// Phase 4: recovery after restart / reopen (invalidate caches, reopen via FindByIdentity + DeepVerify, then append again).
	invalidateSnapshot(dir)
	reopened, ok, err := FindByIdentity(dir, "claude", sid)
	if err != nil || !ok {
		t.Fatalf("FindByIdentity after reopen: ok=%v err=%v", ok, err)
	}
	var reopenedBranches []string
	for _, msg := range reopened.Messages {
		if msg.Role == roleCommand && msg.Text == cmdRecord {
			reopenedBranches = append(reopenedBranches, msg.Branch)
		}
	}
	slices.Sort(reopenedBranches)
	if !slices.Equal(reopenedBranches, wantAfterReplace) {
		t.Fatalf("reopened session branches = %q, want %q", reopenedBranches, wantAfterReplace)
	}
	report, err := DeepVerify(dir)
	if err != nil {
		t.Fatalf("DeepVerify after reopen: %v", err)
	}
	if !report.Clean() {
		t.Fatalf("DeepVerify reported findings after reopen: %+v", report.Findings)
	}

	// Append after reopen to verify recovery state handles distinct branches.
	appendFileChecked(t, sessionPath, claudeBranchBashLine(sid, tsCmd, "t6", cmd, "feat/e")+"\n", baseTime.Add(6*time.Second))
	var reopenAppendLog bytes.Buffer
	if aErr := Ensure(dir, "claude", false, &reopenAppendLog); aErr != nil {
		t.Fatalf("append after reopen Ensure: %v", aErr)
	}
	if !strings.Contains(reopenAppendLog.String(), "updated 1 file") {
		t.Fatalf("expected append path after reopen, got:\n%s", reopenAppendLog.String())
	}
	wantAfterReopenAppend := []string{"", "feat/a", "feat/b", "feat/d", "feat/e"}
	if got := commandBranchesForKey(t, dir, key, cmdRecord); !slices.Equal(got, wantAfterReopenAppend) {
		t.Fatalf("append after reopen branches = %q, want %q", got, wantAfterReopenAppend)
	}

	// Phase 5: full re-indexing (forced rebuild -> rebuildWithTombstones).
	if rErr := Ensure(dir, "claude", true, nil); rErr != nil {
		t.Fatalf("full rebuild Ensure: %v", rErr)
	}
	if got := commandBranchesForKey(t, dir, key, cmdRecord); !slices.Equal(got, wantAfterReopenAppend) {
		t.Fatalf("full rebuild branches = %q, want %q", got, wantAfterReopenAppend)
	}
	reportAfterRebuild, err := DeepVerify(dir)
	if err != nil {
		t.Fatalf("DeepVerify after rebuild: %v", err)
	}
	if !reportAfterRebuild.Clean() {
		t.Fatalf("DeepVerify reported findings after rebuild: %+v", reportAfterRebuild.Findings)
	}
}

func TestCommandSessionsAndDeepVerifyRespectBranches(t *testing.T) {
	when := time.Date(2026, 12, 1, 10, 0, 1, 0, time.UTC)
	s := model.Session{
		ID:      "cmd-view-1",
		Harness: "claude",
		Project: "proj",
		Path:    "/tmp/a/cmd-view-1.jsonl",
		Messages: []model.Message{
			{Role: roleCommand, Text: "$ go test ./...", Time: when, Branch: "feat/a"},
			{Role: roleCommand, Text: "$ go test ./...", Time: when, Branch: "feat/a"},
			{Role: roleCommand, Text: "$ go test ./...", Time: when, Branch: "feat/b"},
			{Role: roleCommand, Text: "$ go test ./...", Time: when, Branch: ""},
		},
	}
	m := Manifest{
		Sessions: map[string]SessionMeta{
			s.Key(): {ID: s.ID, Harness: s.Harness, Project: s.Project, Path: s.Path},
		},
	}
	out := commandSessions([]model.Session{s}, m, nil)
	if len(out) != 1 {
		t.Fatalf("commandSessions returned %d sessions, want 1", len(out))
	}
	got := make([]string, 0, len(out[0].Messages))
	for _, msg := range out[0].Messages {
		got = append(got, msg.Branch)
	}
	slices.Sort(got)
	want := []string{"", "feat/a", "feat/b"}
	if !slices.Equal(got, want) {
		t.Fatalf("commandSessions branches = %q, want %q", got, want)
	}
}

func TestDeepVerifyDetectsCollapsedBranchAsParseDrift(t *testing.T) {
	_, claudeRoot, dir := hermeticBranchEnv(t)
	projDir := filepath.Join(claudeRoot, "-work-deepverify")
	sessionPath := filepath.Join(projDir, "dv-1.jsonl")
	const sid = "dv-1"
	const tsCmd = "2026-12-01T10:00:01Z"

	body := strings.Join([]string{
		claudeBranchUserLine(sid, "deep verify branch drift"),
		claudeBranchBashLine(sid, tsCmd, "t1", "pytest -q", "feat/a"),
		claudeBranchBashLine(sid, tsCmd, "t2", "pytest -q", "feat/b"),
	}, "\n") + "\n"
	writeFileChecked(t, sessionPath, body, time.Now().Add(-2*time.Second).Truncate(time.Second))

	if err := Ensure(dir, "claude", false, nil); err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	// Simulate an index that lost one branch record by rewriting records.bin
	// with only feat/a while keeping manifest.Files in sync.
	m, err := readManifest(dir)
	if err != nil {
		t.Fatalf("readManifest: %v", err)
	}
	recs, err := ReadRecords(dir)
	if err != nil {
		t.Fatalf("ReadRecords: %v", err)
	}
	tbl := newRecordTables()
	rf, err := createLog(filepath.Join(dir, "records.bin"))
	if err != nil {
		t.Fatalf("createLog: %v", err)
	}
	rw, err := newRecordWriter(rf, tbl)
	if err != nil {
		_ = rf.Close()
		t.Fatalf("newRecordWriter: %v", err)
	}
	for _, or := range recs {
		if or.Record.Role == roleCommand && or.Record.Branch == "feat/b" {
			continue
		}
		if _, wErr := rw.write(or.Record); wErr != nil {
			_ = rw.Close()
			t.Fatalf("rw.write: %v", wErr)
		}
	}
	if cErr := rw.Close(); cErr != nil {
		t.Fatalf("rw.Close: %v", cErr)
	}
	m.RecordStrings = tbl.strs
	if wmErr := writeManifest(dir, m); wmErr != nil {
		t.Fatalf("writeManifest: %v", wmErr)
	}
	invalidateSnapshot(dir)

	report, err := DeepVerify(dir)
	if err != nil {
		t.Fatalf("DeepVerify: %v", err)
	}
	foundDrift := false
	for _, f := range report.Findings {
		if f.Kind == "parse-drift" {
			foundDrift = true
		}
	}
	if !foundDrift {
		t.Fatalf("DeepVerify missed missing branch record; findings=%+v", report.Findings)
	}
}

func TestRebuildPreservesBranchForImportedAndOrphanedSessions(t *testing.T) {
	_, claudeRoot, dir := hermeticBranchEnv(t)
	projDir := filepath.Join(claudeRoot, "-work-orphan-import")
	orphanPath := filepath.Join(projDir, "orphan-1.jsonl")
	const tsCmd = "2026-12-01T10:00:01Z"

	writeFileChecked(t, orphanPath, strings.Join([]string{
		claudeBranchUserLine("orphan-1", "orphan session with branches"),
		claudeBranchBashLine("orphan-1", tsCmd, "t1", "pytest -q", "feat/orphan-a"),
		claudeBranchBashLine("orphan-1", tsCmd, "t2", "pytest -q", "feat/orphan-b"),
	}, "\n")+"\n", time.Now().Add(-5*time.Second).Truncate(time.Second))

	if err := Ensure(dir, "claude", false, nil); err != nil {
		t.Fatalf("initial Ensure: %v", err)
	}

	// Inject a sync-imported session with two same-timestamp branched commands
	// into the index so rebuild must carry it via importedSessions().
	m, err := readManifest(dir)
	if err != nil {
		t.Fatalf("readManifest: %v", err)
	}
	when := time.Date(2026, 12, 1, 10, 0, 1, 0, time.UTC)
	impKey := "codex:imp-branch-1"
	m.Sessions[impKey] = SessionMeta{
		ID:      "imp-branch-1",
		Harness: "codex",
		Project: "imported:proj",
		Path:    syncImportPath,
		Started: when,
		Updated: when,
		Ord:     nextSessionOrd(m.Sessions),
		From:    "peer-a",
	}
	tbl := tablesFromManifest(m)
	rf, err := openIndexFileWrite(filepath.Join(dir, "records.bin"), os.O_WRONLY|os.O_APPEND)
	if err != nil {
		t.Fatalf("open records.bin: %v", err)
	}
	rw, err := newRecordWriter(rf, tbl)
	if err != nil {
		_ = rf.Close()
		t.Fatalf("newRecordWriter: %v", err)
	}
	for _, rec := range []Record{
		{Key: impKey, SourcePath: syncImportPath, Role: "user", Text: "imported session", Time: when},
		{Key: impKey, SourcePath: syncImportPath, Role: roleCommand, Text: "$ make test", Time: when, Branch: "feat/imp-a"},
		{Key: impKey, SourcePath: syncImportPath, Role: roleCommand, Text: "$ make test", Time: when, Branch: "feat/imp-b"},
	} {
		if _, wErr := rw.write(rec); wErr != nil {
			_ = rw.Close()
			t.Fatalf("rw.write imported: %v", wErr)
		}
	}
	if cErr := rw.Close(); cErr != nil {
		t.Fatalf("rw.Close imported: %v", cErr)
	}
	m.RecordStrings = tbl.strs
	if wmErr := writeManifest(dir, m); wmErr != nil {
		t.Fatalf("writeManifest imported: %v", wmErr)
	}

	// Delete the orphan transcript while leaving the store dir alive, then force full rebuild.
	if rmErr := os.Remove(orphanPath); rmErr != nil {
		t.Fatalf("remove orphan transcript: %v", rmErr)
	}
	if rErr := Ensure(dir, "claude", true, nil); rErr != nil {
		t.Fatalf("forced rebuild Ensure: %v", rErr)
	}

	gotOrphan := commandBranchesForKey(t, dir, "claude:orphan-1", "$ pytest -q")
	wantOrphan := []string{"feat/orphan-a", "feat/orphan-b"}
	if !slices.Equal(gotOrphan, wantOrphan) {
		t.Fatalf("rebuilt orphaned session branches = %q, want %q", gotOrphan, wantOrphan)
	}

	gotImported := commandBranchesForKey(t, dir, impKey, "$ make test")
	wantImported := []string{"feat/imp-a", "feat/imp-b"}
	if !slices.Equal(gotImported, wantImported) {
		t.Fatalf("rebuilt imported session branches = %q, want %q", gotImported, wantImported)
	}
}

func TestKeptTurnsAndReplacePassGotAgainRespectBranch(t *testing.T) {
	_, claudeRoot, dir := hermeticBranchEnv(t)
	dirA := filepath.Join(claudeRoot, "-work-copy-a")
	dirB := filepath.Join(claudeRoot, "-work-copy-b")
	pathA := filepath.Join(dirA, "shared-1.jsonl")
	pathB := filepath.Join(dirB, "shared-1.jsonl")
	const sid = "shared-1"
	const key = "claude:shared-1"
	const tsCmd = "2026-12-01T10:00:01Z"

	baseTime := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	// Copy A holds feat/a and feat/b; Copy B holds feat/a and feat/b initially.
	writeFileChecked(t, pathA, strings.Join([]string{
		claudeBranchUserLine(sid, "shared session"),
		claudeBranchBashLine(sid, tsCmd, "t1", "pytest -q", "feat/a"),
		claudeBranchBashLine(sid, tsCmd, "t2", "pytest -q", "feat/b"),
	}, "\n")+"\n", baseTime)
	writeFileChecked(t, pathB, strings.Join([]string{
		claudeBranchUserLine(sid, "shared session"),
		claudeBranchBashLine(sid, tsCmd, "t1", "pytest -q", "feat/a"),
		claudeBranchBashLine(sid, tsCmd, "t2", "pytest -q", "feat/b"),
	}, "\n")+"\n", baseTime)

	if err := Ensure(dir, "claude", false, nil); err != nil {
		t.Fatalf("initial Ensure: %v", err)
	}

	// Delete Copy A (stays kept in manifest) so Copy B is the live copy.
	if err := os.Remove(pathA); err != nil {
		t.Fatalf("remove copy A: %v", err)
	}
	if err := Ensure(dir, "claude", false, nil); err != nil {
		t.Fatalf("post-delete Ensure: %v", err)
	}

	// Now rewrite Copy B so it keeps feat/b ONLY and drops feat/a.
	// replacePass.gotAgain MUST recognize feat/a was NOT read again (even though
	// feat/b shares the same timestamp/role/text!) and preserve feat/a under kept copy A.
	writeFileChecked(t, pathB, strings.Join([]string{
		claudeBranchUserLine(sid, "shared session rewritten"),
		claudeBranchBashLine(sid, tsCmd, "t2", "pytest -q", "feat/b"),
	}, "\n")+"\n", baseTime.Add(4*time.Second))

	if err := Ensure(dir, "claude", false, nil); err != nil {
		t.Fatalf("replacePass Ensure with kept copy: %v", err)
	}
	got := commandBranchesForKey(t, dir, key, "$ pytest -q")
	want := []string{"feat/a", "feat/b"}
	if !slices.Equal(got, want) {
		t.Fatalf("replacePass with kept copy branches = %q, want %q", got, want)
	}

	// Force rebuild: keptTurnsOf + keptSource must also distinguish feat/a vs feat/b.
	if err := Ensure(dir, "claude", true, nil); err != nil {
		t.Fatalf("rebuild with kept copy Ensure: %v", err)
	}
	gotRebuild := commandBranchesForKey(t, dir, key, "$ pytest -q")
	if !slices.Equal(gotRebuild, want) {
		t.Fatalf("rebuild with kept copy branches = %q, want %q", gotRebuild, want)
	}
}

func TestHeldBeforeRespectsBranchAndRedactedBranch(t *testing.T) {
	_, claudeRoot, dir := hermeticBranchEnv(t)
	dirA := filepath.Join(claudeRoot, "-work-held-a")
	dirB := filepath.Join(claudeRoot, "-work-held-b")
	pathA := filepath.Join(dirA, "held-1.jsonl")
	pathB := filepath.Join(dirB, "held-1.jsonl")
	const sid = "held-1"
	const key = "claude:held-1"
	const tsCmd = "2026-12-01T10:00:01Z"
	awsTok := "AKIA" + strings.Repeat("ABCD", 4)
	branchWithSecret := "feat/" + awsTok

	baseTime := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	// Copy A has both feat/a and secret branch; Copy B initially has feat/a only.
	writeFileChecked(t, pathA, strings.Join([]string{
		claudeBranchUserLine(sid, "heldBefore shared session"),
		claudeBranchBashLine(sid, tsCmd, "t1", "pytest -q", "feat/a"),
		claudeBranchBashLine(sid, tsCmd, "t2", "pytest -q", branchWithSecret),
	}, "\n")+"\n", baseTime)
	writeFileChecked(t, pathB, strings.Join([]string{
		claudeBranchUserLine(sid, "heldBefore shared session"),
		claudeBranchBashLine(sid, tsCmd, "t1", "pytest -q", "feat/a"),
	}, "\n")+"\n", baseTime)

	if err := Ensure(dir, "claude", false, nil); err != nil {
		t.Fatalf("initial Ensure: %v", err)
	}
	// Delete Copy A so its records stay kept under pathA (elsewhere).
	if err := os.Remove(pathA); err != nil {
		t.Fatalf("remove pathA: %v", err)
	}
	if err := Ensure(dir, "claude", false, nil); err != nil {
		t.Fatalf("post-delete Ensure: %v", err)
	}

	// Append to Copy B: a repeat of feat/a (held before by pathB, stored under kept pathA),
	// plus a brand-new branch feat/c at the same timestamp.
	appendFileChecked(t, pathB, strings.Join([]string{
		claudeBranchBashLine(sid, tsCmd, "t3", "pytest -q", "feat/a"),
		claudeBranchBashLine(sid, tsCmd, "t4", "pytest -q", "feat/c"),
	}, "\n")+"\n", baseTime.Add(2*time.Second))

	if err := Ensure(dir, "claude", false, nil); err != nil {
		t.Fatalf("append Ensure: %v", err)
	}
	got := commandBranchesForKey(t, dir, key, "$ pytest -q")
	want := []string{"feat/[redacted:aws-access-key]", "feat/a", "feat/c"}
	if !slices.Equal(got, want) {
		t.Fatalf("heldBefore append branches = %q, want %q", got, want)
	}
}

func TestCompactedInPlaceAndMessageFingerprintAndCopiesHoldingTailRespectBranch(t *testing.T) {
	t.Run("compactedInPlace and carryCompactedAway preserve branch", func(t *testing.T) {
		tmp, _, dir := hermeticBranchEnv(t)
		when := time.Date(2026, 12, 1, 10, 0, 1, 0, time.UTC)
		srcPath := filepath.Join(tmp, "continue", "c1.json")
		orig := []model.Session{{
			ID:      "cmp-1",
			Harness: "continue",
			Project: "proj",
			Path:    srcPath,
			Started: when,
			Updated: when,
			Messages: []model.Message{
				{Role: "user", Text: "before compaction", Time: when},
				{Role: roleCommand, Text: "$ pytest -q", Time: when, Branch: "feat/a"},
				{Role: roleCommand, Text: "$ pytest -q", Time: when, Branch: "feat/b"},
			},
		}}
		if err := os.MkdirAll(filepath.Join(dir+".tmp", "buckets"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := writeSessions(dir+".tmp", dir, orig, nil, ""); err != nil {
			t.Fatalf("writeSessions: %v", err)
		}
		// Now the transcript compacted to a summary + only feat/b.
		afterCompaction := []model.Session{{
			ID:      "cmp-1",
			Harness: "continue",
			Project: "proj",
			Path:    srcPath,
			Started: when,
			Updated: when,
			Messages: []model.Message{
				{Role: "summary", Text: "compacted summary", Time: when},
				{Role: roleCommand, Text: "$ pytest -q", Time: when, Branch: "feat/b"},
			},
		}}
		carried := carryCompactedAway(dir, afterCompaction)
		var got []string
		for _, msg := range carried[0].Messages {
			if msg.Role == roleCommand && msg.Text == "$ pytest -q" {
				got = append(got, msg.Branch)
			}
		}
		slices.Sort(got)
		want := []string{"feat/a", "feat/b"}
		if !slices.Equal(got, want) {
			t.Fatalf("carryCompactedAway command branches = %q, want %q", got, want)
		}
	})

	t.Run("messageFingerprint distinguishes branches while preserving branchless hash", func(t *testing.T) {
		when := time.Date(2026, 12, 1, 10, 0, 1, 0, time.UTC)
		msgEmpty := model.Message{Role: roleCommand, Text: "$ pytest -q", Time: when}
		msgA := model.Message{Role: roleCommand, Text: "$ pytest -q", Time: when, Branch: "feat/a"}
		msgB := model.Message{Role: roleCommand, Text: "$ pytest -q", Time: when, Branch: "feat/b"}

		fpEmpty := messageFingerprint(msgEmpty)
		const wantLegacyBranchlessFP = uint64(0xf0b6daeaa1fffd56)
		if fpEmpty != wantLegacyBranchlessFP {
			t.Fatalf("branchless messageFingerprint = %x, want legacy %x", fpEmpty, wantLegacyBranchlessFP)
		}
		fpA := messageFingerprint(msgA)
		fpB := messageFingerprint(msgB)
		if fpA == fpB || fpA == fpEmpty || fpB == fpEmpty {
			t.Fatalf("messageFingerprint collided across branches: empty=%x a=%x b=%x", fpEmpty, fpA, fpB)
		}
		var meta SessionMeta
		meta.LastMsg = fpA
		tail := newMessages(&meta, []model.Message{msgB})
		if len(tail) != 1 || tail[0].Branch != "feat/b" {
			t.Fatalf("newMessages dropped distinct-branch message after LastMsg: got %+v", tail)
		}
	})

	t.Run("coversKept and holdsKeptRecords normalize branch and distinguish branches", func(t *testing.T) {
		tmp, _, dir := hermeticBranchEnv(t)
		when := time.Date(2026, 12, 1, 10, 0, 1, 0, time.UTC)
		awsSecret := "AKIA" + strings.Repeat("ABCD", 4)
		keptPath := filepath.Join(tmp, "claude", "-work-kept", "kept-1.jsonl")
		orig := []model.Session{{
			ID:      "kept-1",
			Harness: "claude",
			Project: "proj",
			Path:    keptPath,
			Started: when,
			Updated: when,
			Messages: []model.Message{
				{Role: roleCommand, Text: "$ pytest -q", Time: when, Branch: "feat/" + awsSecret},
			},
		}}
		if err := os.MkdirAll(filepath.Join(dir+".tmp", "buckets"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := writeSessions(dir+".tmp", dir, orig, nil, ""); err != nil {
			t.Fatalf("writeSessions: %v", err)
		}
		m, err := readManifest(dir)
		if err != nil {
			t.Fatalf("readManifest: %v", err)
		}
		meta := m.Sessions["claude:kept-1"]

		// Arrival with raw unredacted branch + whitespace must match stored redacted branch.
		rawMatch := model.Session{
			ID:      "kept-1",
			Harness: "claude",
			Messages: []model.Message{
				{Role: roleCommand, Text: "$ pytest -q", Time: when, Branch: "  feat/" + awsSecret + "  "},
			},
		}
		if !coversKept(rawMatch, meta) {
			t.Fatal("coversKept rejected raw arrival matching redacted branch")
		}
		if !holdsKeptRecords(dir, m, rawMatch, keptPath) {
			t.Fatal("holdsKeptRecords rejected raw arrival matching redacted branch")
		}

		// Arrival with same timestamp/role/text on a different branch must NOT match.
		otherBranch := model.Session{
			ID:      "kept-1",
			Harness: "claude",
			Messages: []model.Message{
				{Role: roleCommand, Text: "$ pytest -q", Time: when, Branch: "feat/other"},
			},
		}
		if coversKept(otherBranch, meta) {
			t.Fatal("coversKept matched a different branch at the same timestamp")
		}
		if holdsKeptRecords(dir, m, otherBranch, keptPath) {
			t.Fatal("holdsKeptRecords matched a different branch at the same timestamp")
		}
	})

	t.Run("copiesHoldingTail does not match a copy that only holds another branch", func(t *testing.T) {
		_, claudeRoot, dir := hermeticBranchEnv(t)
		pathA := filepath.Join(claudeRoot, "-work-tail-a", "same.jsonl")
		pathB := filepath.Join(claudeRoot, "-work-tail-b", "same.jsonl")
		const sid = "same"
		const tsCmd = "2026-12-01T10:00:01Z"

		baseTime := time.Now().Add(-10 * time.Second).Truncate(time.Second)
		writeFileChecked(t, pathA, strings.Join([]string{
			claudeBranchUserLine(sid, "tail copy check"),
			claudeBranchBashLine(sid, tsCmd, "t1", "pytest -q", "feat/a"),
		}, "\n")+"\n", baseTime)
		writeFileChecked(t, pathB, strings.Join([]string{
			claudeBranchUserLine(sid, "tail copy check"),
		}, "\n")+"\n", baseTime)

		if err := Ensure(dir, "claude", false, nil); err != nil {
			t.Fatalf("Ensure: %v", err)
		}
		old, err := readManifest(dir)
		if err != nil {
			t.Fatalf("readManifest: %v", err)
		}
		of := old.Files[pathB]
		appendFileChecked(t, pathB, claudeBranchBashLine(sid, tsCmd, "t2", "pytest -q", "feat/b")+"\n", baseTime.Add(2*time.Second))

		matched := copiesHoldingTail(dir, "claude", old, pathB, of, []string{pathA})
		if len(matched) != 0 {
			t.Fatalf("copiesHoldingTail matched %v for a different branch, want none", matched)
		}
	})
}

func TestPreRedactSessionsCountsBranchRedactionsAndHandlesUnicodeEdgeCases(t *testing.T) {
	_, claudeRoot, _ := hermeticBranchEnv(t)
	sessionPath := filepath.Join(claudeRoot, "-work-redact", "sec-1.jsonl")
	awsSecret := "AKIA" + strings.Repeat("ABCD", 4)
	ghSecret := fakeGitHubToken()
	when := time.Date(2026, 12, 1, 10, 0, 1, 0, time.UTC)

	t.Run("secrets only in branch are accounted in Redacted, RedactionRules, and FileState", func(t *testing.T) {
		m := Manifest{
			Files: map[string]FileState{
				sessionPath: {Path: sessionPath},
			},
		}
		ss := []model.Session{{
			ID:      "sec-branch-only",
			Harness: "claude",
			Path:    sessionPath,
			Messages: []model.Message{
				{Role: roleCommand, Text: "$ pytest -q", Time: when, Branch: "feat/" + awsSecret},
			},
		}}
		preRedactSessions(&m, ss)

		gotBranch := ss[0].Messages[0].Branch
		if strings.Contains(gotBranch, awsSecret) || !strings.Contains(gotBranch, "[redacted:aws-access-key]") {
			t.Fatalf("branch was not redacted cleanly: %q", gotBranch)
		}
		if m.Redacted != 1 {
			t.Fatalf("m.Redacted = %d, want 1", m.Redacted)
		}
		if got := m.RedactionRules["claude:aws-access-key"]; got != 1 {
			t.Fatalf("m.RedactionRules[claude:aws-access-key] = %d, want 1 (all=%v)", got, m.RedactionRules)
		}
		if got := m.Files[sessionPath].Redactions; got != 1 {
			t.Fatalf("fs.Redactions = %d, want 1", got)
		}
		if len(m.IngestFiles) != 0 {
			t.Fatalf("branch redaction should not touch IngestFiles/Clipped: %+v", m.IngestFiles)
		}
	})

	t.Run("secrets in both text and branch combine counts accurately without double counting", func(t *testing.T) {
		m := Manifest{
			Files: map[string]FileState{
				sessionPath: {Path: sessionPath},
			},
		}
		ss := []model.Session{{
			ID:      "sec-both",
			Harness: "claude",
			Path:    sessionPath,
			Messages: []model.Message{
				{Role: roleCommand, Text: "$ export KEY=" + awsSecret, Time: when, Branch: "feat/" + ghSecret},
				{Role: roleCommand, Text: "$ echo " + awsSecret, Time: when.Add(time.Second), Branch: "fix/" + awsSecret},
			},
		}}
		preRedactSessions(&m, ss)

		if m.Redacted != 4 {
			t.Fatalf("m.Redacted = %d, want 4", m.Redacted)
		}
		if got := m.RedactionRules["claude:aws-access-key"]; got != 3 {
			t.Fatalf("m.RedactionRules[claude:aws-access-key] = %d, want 3 (all=%v)", got, m.RedactionRules)
		}
		if got := m.RedactionRules["claude:github-token"]; got != 1 {
			t.Fatalf("m.RedactionRules[claude:github-token] = %d, want 1 (all=%v)", got, m.RedactionRules)
		}
		if got := m.Files[sessionPath].Redactions; got != 4 {
			t.Fatalf("fs.Redactions = %d, want 4", got)
		}

		// Second pass with nil manifest (as writeSessionsWithSync does before cooccur)
		// must not panic or alter already-redacted values.
		preRedactSessions(nil, ss)
		if m.Redacted != 4 {
			t.Fatalf("m.Redacted drifted after nil-manifest pass: %d", m.Redacted)
		}
		// Re-running with manifest on already-redacted messages must add zero counts (idempotent).
		preRedactSessions(&m, ss)
		if m.Redacted != 4 || m.Files[sessionPath].Redactions != 4 {
			t.Fatalf("double-counted already-redacted messages: Redacted=%d fs=%d", m.Redacted, m.Files[sessionPath].Redactions)
		}
	})

	t.Run("empty, whitespace, NFD, and >256-byte Unicode branch names stay valid UTF-8 and do not mark Clipped", func(t *testing.T) {
		m := Manifest{
			Files: map[string]FileState{
				sessionPath: {Path: sessionPath},
			},
		}
		longEmoji := "  feat/" + strings.Repeat("🔥", 80) + "  "
		longCyrillicWithSecret := "feat/" + awsSecret + "-" + strings.Repeat("тест", 60)
		nfdBranch := "feat/cafe\u0301"
		ss := []model.Session{{
			ID:      "sec-unicode",
			Harness: "claude",
			Path:    sessionPath,
			Messages: []model.Message{
				{Role: roleCommand, Text: "$ echo 1", Time: when, Branch: ""},
				{Role: roleCommand, Text: "$ echo 2", Time: when.Add(time.Second), Branch: "   \t\n  "},
				{Role: roleCommand, Text: "$ echo 3", Time: when.Add(2 * time.Second), Branch: longEmoji},
				{Role: roleCommand, Text: "$ echo 4", Time: when.Add(3 * time.Second), Branch: longCyrillicWithSecret},
				{Role: roleCommand, Text: "$ echo 5", Time: when.Add(4 * time.Second), Branch: nfdBranch},
			},
		}}
		preRedactSessions(&m, ss)

		if got := ss[0].Messages[0].Branch; got != "" {
			t.Fatalf("empty branch = %q, want empty", got)
		}
		if got := ss[0].Messages[1].Branch; got != "" {
			t.Fatalf("whitespace branch = %q, want empty", got)
		}
		gotEmoji := ss[0].Messages[2].Branch
		if len(gotEmoji) == 0 || len(gotEmoji) > 256 || !utf8.ValidString(gotEmoji) || !strings.HasPrefix(gotEmoji, "feat/") {
			t.Fatalf("long emoji branch invalid: len=%d valid=%v val=%q", len(gotEmoji), utf8.ValidString(gotEmoji), gotEmoji)
		}
		gotCyr := ss[0].Messages[3].Branch
		if len(gotCyr) == 0 || len(gotCyr) > 256 || !utf8.ValidString(gotCyr) {
			t.Fatalf("long cyrillic branch invalid: len=%d valid=%v", len(gotCyr), utf8.ValidString(gotCyr))
		}
		if strings.Contains(gotCyr, awsSecret) || !strings.Contains(gotCyr, "[redacted:aws-access-key]") {
			t.Fatalf("secret in >256-byte branch was not redacted before truncation: %q", gotCyr)
		}
		if got := ss[0].Messages[4].Branch; got != "feat/café" {
			t.Fatalf("NFD branch = %q, want NFC %q", got, "feat/café")
		}
		if m.Redacted != 1 || m.RedactionRules["claude:aws-access-key"] != 1 || m.Files[sessionPath].Redactions != 1 {
			t.Fatalf("unexpected redaction counts for long branch: Redacted=%d rules=%v fs=%d", m.Redacted, m.RedactionRules, m.Files[sessionPath].Redactions)
		}
		if e := m.IngestFiles[sessionPath]; e.Clipped != 0 {
			t.Fatalf("branch cap falsely incremented Clipped = %d", e.Clipped)
		}
	})

	t.Run("parallel sessions race-free accounting", func(t *testing.T) {
		const nSessions = 24
		files := make(map[string]FileState, nSessions)
		ss := make([]model.Session, nSessions)
		for i := range nSessions {
			p := filepath.Join(claudeRoot, "-work-par", fmt.Sprintf("p-%d.jsonl", i))
			files[p] = FileState{Path: p}
			ss[i] = model.Session{
				ID:      fmt.Sprintf("par-%d", i),
				Harness: "claude",
				Path:    p,
				Messages: []model.Message{
					{Role: roleCommand, Text: "$ pytest -q", Time: when, Branch: "feat/" + awsSecret},
					{Role: roleCommand, Text: "$ echo " + ghSecret, Time: when.Add(time.Second), Branch: "fix/" + ghSecret},
				},
			}
		}
		m := Manifest{Files: files}
		preRedactSessions(&m, ss)

		if m.Redacted != nSessions*3 {
			t.Fatalf("parallel m.Redacted = %d, want %d", m.Redacted, nSessions*3)
		}
		if got := m.RedactionRules["claude:aws-access-key"]; got != nSessions {
			t.Fatalf("parallel aws-access-key = %d, want %d", got, nSessions)
		}
		if got := m.RedactionRules["claude:github-token"]; got != nSessions*2 {
			t.Fatalf("parallel github-token = %d, want %d", got, nSessions*2)
		}
		for p, fs := range m.Files {
			if fs.Redactions != 3 {
				t.Fatalf("parallel fs[%s].Redactions = %d, want 3", p, fs.Redactions)
			}
		}
	})
}

func TestLegacyBranchlessRecordCompatibilityAndRecordPrefixValidation(t *testing.T) {
	_, claudeRoot, dir := hermeticBranchEnv(t)
	projDir := filepath.Join(claudeRoot, "-work-legacy")
	sessionPath := filepath.Join(projDir, "leg-1.jsonl")
	const sid = "leg-1"
	const key = "claude:leg-1"
	const tsCmd = "2026-12-01T10:00:01Z"
	when := time.Date(2026, 12, 1, 10, 0, 1, 0, time.UTC)

	// Seed a real index first, then overwrite records.bin with a pre-branch raw
	// legacy frame (no trailing branch field) to prove full compatibility.
	baseTime := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	writeFileChecked(t, sessionPath, strings.Join([]string{
		claudeBranchUserLine(sid, "legacy branchless session"),
		claudeBranchBashLine(sid, tsCmd, "t1", "pytest -q", ""),
	}, "\n")+"\n", baseTime)
	if err := Ensure(dir, "claude", false, nil); err != nil {
		t.Fatalf("Ensure legacy seed: %v", err)
	}
	m, err := readManifest(dir)
	if err != nil {
		t.Fatalf("readManifest: %v", err)
	}
	tbl := newRecordTables()
	var buf bytes.Buffer
	writeRawFrame := func(role, text string, at time.Time) {
		body := binary.LittleEndian.AppendUint64(nil, uint64(recordNanos(at))) //nolint:gosec // test fixture timestamp bits
		body = appendField(body, text)
		var frame []byte
		frame = binary.AppendUvarint(frame, tbl.intern(key))
		frame = binary.AppendUvarint(frame, tbl.intern(sessionPath))
		frame = binary.AppendUvarint(frame, tbl.intern(role))
		frame = append(frame, recordRaw)
		frame = append(frame, body...)
		var hdr [4]byte
		binary.LittleEndian.PutUint32(hdr[:], uint32(len(frame))) //nolint:gosec // test frame length is small
		buf.Write(hdr[:])
		buf.Write(frame)
	}
	writeRawFrame("user", "legacy branchless session", when.Add(-time.Second))
	writeRawFrame(roleCommand, "$ pytest -q", when)
	if wErr := os.WriteFile(filepath.Join(dir, "records.bin"), buf.Bytes(), 0o600); wErr != nil {
		t.Fatalf("write legacy records.bin: %v", wErr)
	}
	m.RecordStrings = tbl.strs
	if wmErr := writeManifest(dir, m); wmErr != nil {
		t.Fatalf("writeManifest legacy: %v", wmErr)
	}
	invalidateSnapshot(dir)

	// Append a branched run + a duplicate branchless run at the same timestamp.
	appendFileChecked(t, sessionPath, strings.Join([]string{
		claudeBranchBashLine(sid, tsCmd, "t2", "pytest -q", ""),
		claudeBranchBashLine(sid, tsCmd, "t3", "pytest -q", "feat/new-branch"),
	}, "\n")+"\n", baseTime.Add(2*time.Second))
	if aErr := Ensure(dir, "claude", false, nil); aErr != nil {
		t.Fatalf("Ensure append on legacy record: %v", aErr)
	}
	got := commandBranchesForKey(t, dir, key, "$ pytest -q")
	want := []string{"", "feat/new-branch"}
	if !slices.Equal(got, want) {
		t.Fatalf("legacy record + append branches = %q, want %q", got, want)
	}

	// Also verify recordPrefix rejects a raw frame whose text field itself is truncated.
	var badFrame []byte
	badFrame = binary.AppendUvarint(badFrame, tbl.intern("codex:trunc"))
	badFrame = binary.AppendUvarint(badFrame, tbl.intern("/tmp/trunc.jsonl"))
	badFrame = binary.AppendUvarint(badFrame, tbl.intern(roleCommand))
	badFrame = append(badFrame, recordRaw)
	badFrame = binary.LittleEndian.AppendUint64(badFrame, uint64(recordNanos(when))) //nolint:gosec // test fixture timestamp bits
	badFrame = binary.AppendUvarint(badFrame, 50)
	badFrame = append(badFrame, "cut"...)
	if _, _, _, _, ok := recordPrefix(badFrame); ok {
		t.Fatal("recordPrefix accepted truncated text field in recordRaw frame")
	}
	if _, decErr := decodeRecord(badFrame, tbl); !errors.Is(decErr, errShortRecord) {
		t.Fatalf("decodeRecord truncated text err = %v, want errShortRecord", decErr)
	}
}

func TestSeenKeyDistinguishesBranchesAndResistsBoundaryCollision(t *testing.T) {
	when := time.Date(2026, 12, 1, 10, 0, 1, 123, time.UTC)
	seen := msgSeen{}
	if seen.dup("codex:s1", roleCommand, when, "$ pytest -q", "feat/a") {
		t.Fatal("first sight on feat/a reported duplicate")
	}
	if !seen.dup("codex:s1", roleCommand, when.In(time.FixedZone("cet", 3600)), "$ pytest -q", "feat/a") {
		t.Fatal("same instant in different timezone on feat/a was not deduplicated")
	}
	if seen.dup("codex:s1", roleCommand, when, "$ pytest -q", "feat/b") {
		t.Fatal("distinct branch feat/b collided with feat/a")
	}
	if seen.dup("codex:s1", roleCommand, when, "$ pytest -q", "") {
		t.Fatal("empty branch collided with named branch")
	}
	if !seen.dup("codex:s1", roleCommand, when, "$ pytest -q", "") {
		t.Fatal("duplicate empty branch was not deduplicated")
	}
	if seenKey("k", roleCommand, when, "a\x00b", "c") == seenKey("k", roleCommand, when, "a", "b\x00c") {
		t.Fatal("seenKey collided across text/branch NUL boundary")
	}
}

func TestEnsureEndToEndCountsBranchRedactionsWithoutDoubleCounting(t *testing.T) {
	_, claudeRoot, dir := hermeticBranchEnv(t)
	projDir := filepath.Join(claudeRoot, "-work-e2e-redact")
	sessionPath := filepath.Join(projDir, "e2e-sec.jsonl")
	const sid = "e2e-sec"
	awsSecret := "AKIA" + strings.Repeat("ABCD", 4)
	ghSecret := fakeGitHubToken()

	baseTime := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	writeFileChecked(t, sessionPath, strings.Join([]string{
		claudeBranchUserLine(sid, "check e2e branch redaction"),
		claudeBranchBashLine(sid, "2026-12-01T10:00:01Z", "t1", "pytest -q", "feat/"+awsSecret),
	}, "\n")+"\n", baseTime)

	if err := Ensure(dir, "claude", false, nil); err != nil {
		t.Fatalf("initial Ensure: %v", err)
	}
	m, err := readManifest(dir)
	if err != nil {
		t.Fatalf("readManifest initial: %v", err)
	}
	if m.Redacted != 1 || m.RedactionRules["claude:aws-access-key"] != 1 || m.Files[sessionPath].Redactions != 1 {
		t.Fatalf("initial branch-only redaction counts wrong: Redacted=%d rules=%v fs=%d", m.Redacted, m.RedactionRules, m.Files[sessionPath].Redactions)
	}

	// Incremental append adding a meaningful command with secrets in BOTH text and branch.
	appendFileChecked(t, sessionPath, claudeBranchBashLine(sid, "2026-12-01T10:00:02Z", "t2", "pytest -k "+ghSecret, "fix/"+awsSecret)+"\n", baseTime.Add(2*time.Second))
	if aErr := Ensure(dir, "claude", false, nil); aErr != nil {
		t.Fatalf("append Ensure: %v", aErr)
	}
	m, err = readManifest(dir)
	if err != nil {
		t.Fatalf("readManifest append: %v", err)
	}
	if m.Redacted != 3 || m.RedactionRules["claude:aws-access-key"] != 2 || m.RedactionRules["claude:github-token"] != 1 || m.Files[sessionPath].Redactions != 3 {
		t.Fatalf("append combined redaction counts wrong: Redacted=%d rules=%v fs=%d", m.Redacted, m.RedactionRules, m.Files[sessionPath].Redactions)
	}

	// Full rebuild must produce the exact same counts (no double counting) and leak zero secrets.
	if rErr := Ensure(dir, "claude", true, nil); rErr != nil {
		t.Fatalf("rebuild Ensure: %v", rErr)
	}
	m, err = readManifest(dir)
	if err != nil {
		t.Fatalf("readManifest rebuild: %v", err)
	}
	if m.Redacted != 3 || m.RedactionRules["claude:aws-access-key"] != 2 || m.RedactionRules["claude:github-token"] != 1 || m.Files[sessionPath].Redactions != 3 {
		t.Fatalf("rebuild redaction counts wrong: Redacted=%d rules=%v fs=%d", m.Redacted, m.RedactionRules, m.Files[sessionPath].Redactions)
	}
	recs, err := ReadRecords(dir)
	if err != nil {
		t.Fatalf("ReadRecords rebuild: %v", err)
	}
	for _, r := range recs {
		if strings.Contains(r.Record.Text, awsSecret) || strings.Contains(r.Record.Text, ghSecret) ||
			strings.Contains(r.Record.Branch, awsSecret) || strings.Contains(r.Record.Branch, ghSecret) {
			t.Fatalf("raw secret leaked into record: %+v", r.Record)
		}
	}
}
