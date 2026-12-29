package index

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/team"
	"github.com/vshulcz/deja-vu/internal/vault"
)

func TestStagingAndParkedCleanupPreservesUnownedDirs(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "index.db")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := stampIndexOwner(dir); err != nil {
		t.Fatal(err)
	}

	tmpDir := dir + ".tmp"
	parkedDir := dir + ".old.1"
	for _, d := range []string{tmpDir, parkedDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "important.txt"), []byte("keep-me"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	SweepStaleTmp(dir)
	if err := removeOwnedStagingDir(tmpDir); err == nil {
		t.Fatal("expected removeOwnedStagingDir to refuse unowned directory")
	}
	if stuck, err := clearParked(dir); stuck != parkedDir || err == nil {
		t.Fatalf("clearParked = (%q, %v), want (%q, non-nil)", stuck, err, parkedDir)
	}
	if got := newestParked(dir); got != "" {
		t.Fatalf("newestParked = %q, want empty for unowned dir", got)
	}

	for _, d := range []string{tmpDir, parkedDir} {
		b, err := os.ReadFile(filepath.Join(d, "important.txt"))
		if err != nil || string(b) != "keep-me" {
			t.Fatalf("user file in %s altered: %q, err=%v", d, b, err)
		}
	}
}

func TestInitEmptyIndexRefusesToTruncateExistingRecords(t *testing.T) {
	dir := t.TempDir()
	want := []byte("existing-record-log-bytes")
	logPath := filepath.Join(dir, "records.bin")
	if err := os.WriteFile(logPath, want, 0o600); err != nil {
		t.Fatal(err)
	}

	err := initEmptyIndex(dir)
	if !errors.Is(err, errCorruptIndex) {
		t.Fatalf("initEmptyIndex err = %v, want errCorruptIndex", err)
	}
	got, readErr := os.ReadFile(logPath)
	if readErr != nil || !bytes.Equal(got, want) {
		t.Fatalf("records.bin = %q (err=%v), want %q", got, readErr, want)
	}
}

func TestSwapIndexDirPreservesSidecarsWhenSecondRenameFails(t *testing.T) {
	t.Run("restores_live_dir", func(t *testing.T) {
		root := t.TempDir()
		dir := filepath.Join(root, "index.db")
		tmp := filepath.Join(root, "index.db.tmp")
		for _, d := range []string{dir, tmp} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := stampIndexOwner(d); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, teamEntriesFile), []byte(`{"v":1}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "deferred"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "deferred", "note.json"), []byte("note-body"), 0o600); err != nil {
			t.Fatal(err)
		}

		swapErr := errors.New("injected second rename failure")
		origRename := renameFile
		renameFile = func(from, to string) error {
			if from == tmp && to == dir {
				return swapErr
			}
			return origRename(from, to)
		}
		t.Cleanup(func() { renameFile = origRename })

		err := swapIndexDir(dir, tmp)
		if !errors.Is(err, swapErr) {
			t.Fatalf("swapIndexDir err = %v, want %v", err, swapErr)
		}
		if b, rErr := os.ReadFile(filepath.Join(dir, teamEntriesFile)); rErr != nil || string(b) != `{"v":1}` {
			t.Fatalf("restored teamEntriesFile = %q, err=%v", b, rErr)
		}
		if b, rErr := os.ReadFile(filepath.Join(dir, "deferred", "note.json")); rErr != nil || string(b) != "note-body" {
			t.Fatalf("restored deferred/note.json = %q, err=%v", b, rErr)
		}
	})

	t.Run("parked_copy_intact_when_restore_also_fails", func(t *testing.T) {
		root := t.TempDir()
		dir := filepath.Join(root, "index.db")
		tmp := filepath.Join(root, "index.db.tmp")
		old := dir + ".old"
		for _, d := range []string{dir, tmp} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := stampIndexOwner(d); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, teamEntriesFile), []byte(`{"v":1}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, "deferred"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "deferred", "note.json"), []byte("note-body"), 0o600); err != nil {
			t.Fatal(err)
		}

		swapErr := errors.New("injected second rename failure")
		restoreErr := errors.New("injected restore failure")
		origRename := renameFile
		renameFile = func(from, to string) error {
			if from == tmp && to == dir {
				return swapErr
			}
			if from == old && to == dir {
				return restoreErr
			}
			return origRename(from, to)
		}
		t.Cleanup(func() { renameFile = origRename })

		err := swapIndexDir(dir, tmp)
		if !errors.Is(err, swapErr) || !errors.Is(err, restoreErr) {
			t.Fatalf("swapIndexDir err = %v, want joined %v and %v", err, swapErr, restoreErr)
		}
		if b, rErr := os.ReadFile(filepath.Join(old, teamEntriesFile)); rErr != nil || string(b) != `{"v":1}` {
			t.Fatalf("parked teamEntriesFile = %q, err=%v", b, rErr)
		}
		if b, rErr := os.ReadFile(filepath.Join(old, "deferred", "note.json")); rErr != nil || string(b) != "note-body" {
			t.Fatalf("parked deferred/note.json = %q, err=%v", b, rErr)
		}
	})
}

func TestRebuildFailsClosedWhenImportedOrOrphanRecordsCorrupt(t *testing.T) {
	t.Run("imported", func(t *testing.T) {
		dir := t.TempDir()
		logPath := filepath.Join(dir, "records.bin")
		if err := os.WriteFile(logPath, bytes.Repeat([]byte("a"), 64), 0o600); err != nil {
			t.Fatal(err)
		}
		m := Manifest{
			Version:       version,
			Files:         map[string]FileState{syncImportPath: {Size: 64}},
			Sessions:      map[string]SessionMeta{"claude:imp1": {ID: "imp1", Harness: "claude", Path: syncImportPath}},
			RecordStrings: []string{syncImportPath},
		}
		if err := writeManifest(dir, m); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(logPath, 8); err != nil {
			t.Fatal(err)
		}
		if _, err := importedSessions(dir); err == nil {
			t.Fatal("expected importedSessions to fail closed on truncated records.bin")
		}
	})

	t.Run("orphan", func(t *testing.T) {
		root := t.TempDir()
		dir := filepath.Join(root, "index")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		srcDir := filepath.Join(root, "proj")
		if err := os.MkdirAll(srcDir, 0o700); err != nil {
			t.Fatal(err)
		}
		gonePath := filepath.Join(srcDir, "gone.jsonl")
		logPath := filepath.Join(dir, "records.bin")
		if err := os.WriteFile(logPath, bytes.Repeat([]byte("b"), 64), 0o600); err != nil {
			t.Fatal(err)
		}
		m := Manifest{
			Version:  version,
			Files:    map[string]FileState{gonePath: {Size: 100}},
			Sessions: map[string]SessionMeta{"claude:orph1": {ID: "orph1", Harness: "claude", Path: gonePath}},
		}
		if err := writeManifest(dir, m); err != nil {
			t.Fatal(err)
		}
		if err := os.Truncate(logPath, 8); err != nil {
			t.Fatal(err)
		}
		if _, err := orphanedSessions(dir, "", nil); err == nil {
			t.Fatal("expected orphanedSessions to fail closed on truncated records.bin")
		}
	})
}

// A session its store no longer holds lives in the record log alone, so a
// rebuild that cannot read the log has to stop. With every session still in
// the store it goes on, and repairs the log.
func TestRebuildOverACorruptLogKeepsASessionItsStoreDropped(t *testing.T) {
	const (
		first  = "# aider chat started at 2026-08-01 09:00:00\n\n#### rename the florpwidget\n\nrenamed it\n"
		second = "# aider chat started at 2026-08-02 09:00:00\n\n#### paint the snarfgadget\n\npainted it\n"
	)
	for _, c := range []struct {
		name    string
		dropped bool
		exclude string
		forget  bool
		wantErr bool
	}{
		{name: "dropped from the store", dropped: true, wantErr: true},
		{name: "still in the store"},
		{name: "dropped and excluded", dropped: true, exclude: "*"},
		{name: "dropped and forgotten", dropped: true, forget: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			hist, dir := aiderZoneEnv(t)
			parityWrite(t, hist, first, false)
			parityPass(t, dir, false)
			if c.dropped {
				parityWrite(t, hist, second, false)
				parityPass(t, dir, false)
			}
			if got := sessionsFor(t, dir, "florpwidget"); len(got) != 1 {
				t.Fatalf("premise: the first session is not in the index: %v", got)
			}
			m, err := readManifest(dir)
			if err != nil {
				t.Fatal(err)
			}
			dead := map[string]bool{}
			if c.forget {
				for key := range m.Sessions {
					dead[key] = true
				}
			}
			if c.exclude != "" {
				t.Setenv("DEJA_EXCLUDE_PROJECTS", c.exclude)
			}
			logPath := filepath.Join(dir, "records.bin")
			if err := os.Truncate(logPath, 8); err != nil {
				t.Fatal(err)
			}
			err = rebuildWithTombstones(dir, "", m.Scope, currentFiles(""), nil, dead)
			if (err != nil) != c.wantErr {
				t.Fatalf("rebuild error = %v, want one: %v", err, c.wantErr)
			}
			after, err := readManifest(dir)
			if err != nil {
				t.Fatal(err)
			}
			if c.wantErr && after.Generation != m.Generation {
				t.Error("the rebuild that failed replaced the index")
			}
			if !c.wantErr && after.Generation == m.Generation {
				t.Error("the rebuild did not replace the damaged index")
			}
		})
	}
}

func TestRecoverAppendedTailHonorsManifestSizeAndRetainsMalformedMarker(t *testing.T) {
	t.Run("uses_manifest_size_floor", func(t *testing.T) {
		dir := t.TempDir()
		committed := bytes.Repeat([]byte("x"), 40)
		logPath := filepath.Join(dir, "records.bin")
		if err := os.WriteFile(logPath, committed, 0o600); err != nil {
			t.Fatal(err)
		}
		m := Manifest{Version: version, Files: map[string]FileState{}, Sessions: map[string]SessionMeta{}}
		if err := writeManifest(dir, m); err != nil {
			t.Fatal(err)
		}
		withTail := append(append([]byte(nil), committed...), bytes.Repeat([]byte("y"), 16)...)
		if err := os.WriteFile(logPath, withTail, 0o600); err != nil {
			t.Fatal(err)
		}
		pendingPath := filepath.Join(dir, appendPendingFile)
		if err := os.WriteFile(pendingPath, []byte("1"), 0o600); err != nil {
			t.Fatal(err)
		}
		recoverAppendedTail(dir)
		fi, err := os.Stat(logPath)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Size() != int64(len(committed)) {
			t.Fatalf("records.bin size = %d, want %d", fi.Size(), len(committed))
		}
		if _, err := os.Stat(pendingPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected append.pending to be cleared after truncating to manifest size, err=%v", err)
		}
	})

	t.Run("truncates_back_to_zero_on_empty_modern_store", func(t *testing.T) {
		dir := t.TempDir()
		if err := initEmptyIndex(dir); err != nil {
			t.Fatal(err)
		}
		logPath := filepath.Join(dir, "records.bin")
		if err := os.WriteFile(logPath, bytes.Repeat([]byte("z"), 12), 0o600); err != nil {
			t.Fatal(err)
		}
		pendingPath := filepath.Join(dir, appendPendingFile)
		if err := os.WriteFile(pendingPath, []byte("0"), 0o600); err != nil {
			t.Fatal(err)
		}
		recoverAppendedTail(dir)
		fi, err := os.Stat(logPath)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Size() != 0 {
			t.Fatalf("records.bin size = %d, want 0", fi.Size())
		}
		if _, statErr := os.Stat(pendingPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected append.pending to be cleared after truncating to 0, err=%v", statErr)
		}
	})

	t.Run("retains_malformed_marker_when_manifest_unreadable", func(t *testing.T) {
		dir := t.TempDir()
		pendingPath := filepath.Join(dir, appendPendingFile)
		if err := os.WriteFile(pendingPath, []byte("not-a-number"), 0o600); err != nil {
			t.Fatal(err)
		}
		recoverAppendedTail(dir)
		if _, err := os.Stat(pendingPath); err != nil {
			t.Fatalf("expected malformed append.pending to remain on disk, err=%v", err)
		}
		if reason := recordsBaseDamage(dir, Manifest{}, false); reason == "" {
			t.Fatal("expected recordsBaseDamage to report unrecovered append.pending")
		}
	})
}

func TestEnsureTeamIndexPropagatesLockError(t *testing.T) {
	root := t.TempDir()
	idxDir := filepath.Join(root, "index")
	if err := os.MkdirAll(idxDir, 0o700); err != nil {
		t.Fatal(err)
	}
	blockingFile := filepath.Join(root, "state-blocker")
	if err := os.WriteFile(blockingFile, []byte("not-a-dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_TEAM_STATE_DIR", blockingFile)
	if _, err := lockTeamIndex(idxDir); err == nil {
		t.Fatal("expected lockTeamIndex to return lockDir error when state dir is a file")
	}
}

func TestCommitManifestSyncsSessionsBinAndSealedManifest(t *testing.T) {
	countSyncs := func(t *testing.T, fn func()) int {
		t.Helper()
		orig := syncCommitHook
		calls := 0
		syncCommitHook = func(f *os.File) error {
			calls++
			return orig(f)
		}
		t.Cleanup(func() { syncCommitHook = orig })
		fn()
		return calls
	}

	t.Run("unencrypted", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "buckets"), 0o700); err != nil {
			t.Fatal(err)
		}
		m := Manifest{Version: version, Files: map[string]FileState{}, Sessions: map[string]SessionMeta{"s1": {ID: "s1"}}}
		calls := countSyncs(t, func() {
			if err := commitManifest(dir, m, false, false); err != nil {
				t.Fatal(err)
			}
		})
		if calls < 2 {
			t.Fatalf("syncCommitHook calls = %d, want >= 2", calls)
		}
	})

	t.Run("vault_enabled", func(t *testing.T) {
		root := t.TempDir()
		dir := filepath.Join(root, "index")
		if err := os.MkdirAll(filepath.Join(dir, "buckets"), 0o700); err != nil {
			t.Fatal(err)
		}
		vault.ClearCache()
		t.Cleanup(vault.ClearCache)
		oldIter := vault.KDFIterations
		vault.KDFIterations = 1000
		t.Cleanup(func() { vault.KDFIterations = oldIter })
		t.Setenv("DEJA_VAULT_FILE", filepath.Join(root, "vault.json"))
		t.Setenv("DEJA_VAULT_BACKEND", "passphrase")
		t.Setenv("DEJA_VAULT_PASSPHRASE", "sync-check-pass")
		if _, err := vault.Init(dir, "sync-check-pass", 0); err != nil {
			t.Fatal(err)
		}
		m := Manifest{Version: version, Files: map[string]FileState{}, Sessions: map[string]SessionMeta{"s1": {ID: "s1"}}}
		calls := countSyncs(t, func() {
			if err := commitManifest(dir, m, false, false); err != nil {
				t.Fatal(err)
			}
		})
		if calls < 2 {
			t.Fatalf("vault syncCommitHook calls = %d, want >= 2", calls)
		}
	})
}

func TestRecordsBaseDamageDetectsMissingFilesWhenRecordsSizeZero(t *testing.T) {
	dir := t.TempDir()
	m := Manifest{RecordsSize: 0, Sessions: map[string]SessionMeta{"s1": {ID: "s1"}}}
	if reason := recordsBaseDamage(dir, m, false); reason == "" {
		t.Fatal("expected damage when records.bin is missing and sessions exist")
	}
	if err := os.WriteFile(filepath.Join(dir, "records.bin"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if reason := recordsBaseDamage(dir, m, false); reason == "" {
		t.Fatal("expected damage when buckets directory is missing and sessions exist")
	}

	emptyDir := t.TempDir()
	if err := initEmptyIndex(emptyDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(emptyDir, "records.bin"), []byte("uncommitted"), 0o600); err != nil {
		t.Fatal(err)
	}
	mEmpty, err := readManifest(emptyDir)
	if err != nil {
		t.Fatal(err)
	}
	if recordsIntact(emptyDir, mEmpty) {
		t.Fatal("expected recordsIntact to flag uncommitted bytes appended to empty stamped store")
	}
	if !recordsReadable(emptyDir, mEmpty) {
		t.Fatal("expected recordsReadable to tolerate uncommitted tail on empty stamped store")
	}
}

func TestScrubSwappedRetainsPendingMarkerOnSidecarError(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "buckets"), 0o700); err != nil {
		t.Fatal(err)
	}
	tbl := newRecordTables()
	rf, err := os.Create(filepath.Join(dir, "records.bin"))
	if err != nil {
		t.Fatal(err)
	}
	rw, err := newRecordWriter(rf, tbl)
	if err != nil {
		t.Fatal(err)
	}
	if _, wErr := rw.write(Record{Key: "claude:s1", SourcePath: "/tmp/s1.jsonl", Role: "user", Text: "hello world scrub", Time: time.Now()}); wErr != nil {
		t.Fatal(wErr)
	}
	if cErr := rw.Close(); cErr != nil {
		t.Fatal(cErr)
	}
	if mErr := markScrubPending(dir); mErr != nil {
		t.Fatal(mErr)
	}
	// Replace a fingerprint-stamped sidecar with a directory so restamp fails.
	if mkErr := os.MkdirAll(filepath.Join(dir, experienceSidecarFile), 0o700); mkErr != nil {
		t.Fatal(mkErr)
	}
	m := Manifest{
		Version:       version,
		Files:         map[string]FileState{},
		Sessions:      map[string]SessionMeta{},
		RecordStrings: tbl.strs,
		DeadRecords:   []int64{0},
	}
	scrubSwapped(dir, m, []int64{0})
	if _, stErr := os.Stat(filepath.Join(dir, scrubPendingFile)); stErr != nil {
		t.Fatalf("expected %s to remain after restamp failure, err=%v", scrubPendingFile, stErr)
	}
}

func TestManifestInspectionAndFingerprintHelpers(t *testing.T) {
	missingDir := filepath.Join(t.TempDir(), "missing")
	if _, err := IndexedFilePaths(missingDir); err == nil {
		t.Fatal("expected IndexedFilePaths to fail for missing index")
	}
	if got := ImportedSessionCounts(missingDir); got != nil {
		t.Fatalf("ImportedSessionCounts(missing) = %v, want nil", got)
	}
	if got := ImportedByMachine(missingDir); got != nil {
		t.Fatalf("ImportedByMachine(missing) = %v, want nil", got)
	}
	if got := HarnessKeptCounts(missingDir); got != nil {
		t.Fatalf("HarnessKeptCounts(missing) = %v, want nil", got)
	}
	if ExclusionsChanged(missingDir) {
		t.Fatal("expected ExclusionsChanged(missing) to be false")
	}
	if ProjectAliasesChanged(missingDir) {
		t.Fatal("expected ProjectAliasesChanged(missing) to be false")
	}

	dir := t.TempDir()
	cfgDir := filepath.Join(t.TempDir(), "config")
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("DEJA_INDEX_DIR", dir)
	t.Setenv("DEJA_EXCLUDE_HARNESSES", "codex")

	liveParent := filepath.Join(t.TempDir(), "store")
	if err := os.MkdirAll(liveParent, 0o700); err != nil {
		t.Fatal(err)
	}
	liveFile := filepath.Join(liveParent, "live.jsonl")
	if err := os.WriteFile(liveFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	keptFile := filepath.Join(liveParent, "deleted.jsonl")

	m := Manifest{
		Version: version,
		Files: map[string]FileState{
			keptFile: {Size: 10},
			liveFile: {Size: 20},
		},
		Sessions: map[string]SessionMeta{
			"claude:imported-1": {ID: "imported-1", Harness: "claude", From: "laptop-a", Path: ""},
			"codex:imported-2":  {ID: "imported-2", Harness: "codex", From: "box-b", Path: liveFile},
			"claude:repo-1":     {ID: "repo-1", Harness: "claude", From: "repo", Path: keptFile},
			"claude:kept-2":     {ID: "kept-2", Harness: "claude", Path: keptFile},
		},
		ExcludeFingerprint: "stale-exclude-fp",
		AliasFingerprint:   "",
	}
	if err := writeManifest(dir, m); err != nil {
		t.Fatal(err)
	}

	gotPaths, err := IndexedFilePaths("")
	if err != nil {
		t.Fatalf("IndexedFilePaths: %v", err)
	}
	wantPaths := []string{keptFile, liveFile}
	if !reflect.DeepEqual(gotPaths, wantPaths) {
		t.Fatalf("IndexedFilePaths = %v, want %v", gotPaths, wantPaths)
	}

	imp := ImportedSessionCounts("")
	if imp["claude"] != 1 || imp["codex"] != 1 {
		t.Fatalf("ImportedSessionCounts = %v, want claude=1 codex=1", imp)
	}

	byMachine := ImportedByMachine("")
	if byMachine["laptop-a"] != 1 || byMachine["box-b"] != 0 || byMachine["repo"] != 0 {
		t.Fatalf("ImportedByMachine = %v, want only laptop-a=1", byMachine)
	}

	kept := HarnessKeptCounts("")
	if kept["claude"] != 2 || kept["codex"] != 0 {
		t.Fatalf("HarnessKeptCounts = %v, want claude=2 codex=0", kept)
	}

	if !ExclusionsChanged(dir) {
		t.Fatal("expected ExclusionsChanged to detect mismatched fingerprint")
	}

	if ProjectAliasesChanged(dir) {
		t.Fatal("expected ProjectAliasesChanged to be false with empty alias fingerprint and no file")
	}
	aliasPath := sources.ProjectAliasPath()
	if mkErr := os.MkdirAll(filepath.Dir(aliasPath), 0o700); mkErr != nil {
		t.Fatal(mkErr)
	}
	aliasRoot := filepath.Join(t.TempDir(), "widget")
	if wErr := os.WriteFile(aliasPath, []byte(aliasRoot+" = widget\n"), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	if !ProjectAliasesChanged(dir) {
		t.Fatal("expected ProjectAliasesChanged to detect written project alias file")
	}
}

func TestOrphanManifestReadErrAndParkingOverflow(t *testing.T) {
	t.Run("orphan_read_errors", func(t *testing.T) {
		dir := t.TempDir()
		if got := orphanManifestReadErr(dir, "", nil, vault.ErrLocked); !errors.Is(got, vault.ErrLocked) {
			t.Fatalf("orphanManifestReadErr(locked) = %v, want ErrLocked", got)
		}
		if got := orphanManifestReadErr(dir, "", nil, os.ErrPermission); !errors.Is(got, os.ErrPermission) {
			t.Fatalf("orphanManifestReadErr(perm) = %v, want ErrPermission", got)
		}

		codexHome := filepath.Join(t.TempDir(), ".codex")
		t.Setenv("CODEX_HOME", codexHome)
		t.Setenv("DEJA_CODEX_ROOT", codexHome)
		storeParent := filepath.Join(codexHome, "sessions")
		if err := os.MkdirAll(storeParent, 0o700); err != nil {
			t.Fatal(err)
		}
		activeFile := filepath.Join(storeParent, "active.jsonl")
		if err := os.WriteFile(activeFile, []byte("ok"), 0o600); err != nil {
			t.Fatal(err)
		}
		// history.jsonl under CODEX_HOME resolves to kind codex-history -> harness codex.
		codexGone := filepath.Join(codexHome, "history.jsonl")

		m := Manifest{
			Version: version,
			Files: map[string]FileState{
				syncImportPath: {Size: 1},
				activeFile:     {Size: 2},
				codexGone:      {Size: 3},
			},
			Sessions: map[string]SessionMeta{},
		}
		if err := writeManifest(dir, m); err != nil {
			t.Fatal(err)
		}
		// Corrupt sessions.bin so readManifest fails and orphanManifestReadErr inspects manifest.gob.
		if err := os.WriteFile(filepath.Join(dir, "sessions.bin"), []byte("bad"), 0o600); err != nil {
			t.Fatal(err)
		}
		files := map[string]FileState{activeFile: {Size: 2}}
		if _, err := orphanedSessions(dir, "claude", files); err != nil {
			t.Fatalf("expected nil error when only another harness has deleted orphan, got %v", err)
		}
		if _, err := orphanedSessions(dir, "", files); err == nil {
			t.Fatal("expected error when manifest.gob lists a deleted orphan and sessions.bin is corrupt")
		}
		if _, err := orphanedSessions(dir, "codex", files); err == nil {
			t.Fatal("expected error when matching harness has a deleted orphan and sessions.bin is corrupt")
		}
	})

	t.Run("parking_cap_and_nested_state_copy", func(t *testing.T) {
		root := t.TempDir()
		dir := filepath.Join(root, "index.db")
		tmp := filepath.Join(root, "index.db.tmp")
		for _, d := range []string{dir, tmp} {
			if err := os.MkdirAll(d, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := stampIndexOwner(d); err != nil {
				t.Fatal(err)
			}
		}
		subDir := filepath.Join(dir, "deferred", "sub")
		if err := os.MkdirAll(subDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(subDir, "item.json"), []byte(`{"k":1}`), 0o600); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(root, "outside.txt")
		if err := os.WriteFile(target, []byte("ext"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, "deferred", "skip-link")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, "warmup.sentinel")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(tmp, importedFile), []byte("keep-dst"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, importedFile), []byte("src"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := stageIndexState(dir, tmp); err != nil {
			t.Fatalf("stageIndexState: %v", err)
		}
		if b, err := os.ReadFile(filepath.Join(tmp, "deferred", "sub", "item.json")); err != nil || string(b) != `{"k":1}` {
			t.Fatalf("nested deferred item = %q, err=%v", b, err)
		}
		if _, err := os.Lstat(filepath.Join(tmp, "deferred", "skip-link")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected nested symlink to be skipped, err=%v", err)
		}
		if _, err := os.Lstat(filepath.Join(tmp, "warmup.sentinel")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected top-level symlink to be skipped, err=%v", err)
		}
		if b, err := os.ReadFile(filepath.Join(tmp, importedFile)); err != nil || string(b) != "keep-dst" {
			t.Fatalf("existing destination overwritten: %q, err=%v", b, err)
		}

		for _, parked := range []string{dir + ".old", dir + ".old.16"} {
			if err := os.MkdirAll(parked, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := stampIndexOwner(parked); err != nil {
				t.Fatal(err)
			}
		}
		if got := nextParking(dir); got != "" {
			t.Fatalf("nextParking = %q, want empty at cap", got)
		}
		origRemove := removeParked
		origOS := renameOS
		removeParked = func(string) error { return syscall.Errno(32) }
		renameOS = "windows"
		t.Cleanup(func() {
			removeParked = origRemove
			renameOS = origOS
		})
		if err := swapIndexDir(dir, tmp); err == nil || !strings.Contains(err.Error(), "and more behind") {
			t.Fatalf("swapIndexDir err = %v, want parking overflow message", err)
		}
	})
}

func TestLookupTeamCardAndQueryScoringBranches(t *testing.T) {
	idxDir, teamsDir := setupTeamIndexEnv(t)
	repo := initTestRepoWithOrigin(t, "https://github.com/acme/widget.git")
	entry := setupLocalTeamCheckout(t, teamsDir, "eng", "Engineering", nil, true)

	evFix := makeSignedTeamEvent(t, entry.ID, "github.com/acme/widget", "alice-111111", "2026-10-01T10:00:00Z",
		team.KindFix, "net/reset", "database connection reset by peer in cmd/worker.go",
		"## Fix\nRetry on transient reset in cmd/worker.go.", team.StatusVerified,
		[]team.FileRef{{Path: "cmd/worker.go", Blob: "deadbeef"}}, nil)
	evGotcha := makeSignedTeamEvent(t, entry.ID, "github.com/acme/widget", "bob-222222", "2026-10-01T11:00:00Z",
		team.KindGotcha, "", "pool timeout signature line alpha beta",
		"## Gotcha\nKeep pool idle timeout above read timeout.", team.StatusUnverified,
		[]team.FileRef{{Path: "internal/db/pool.go"}}, nil)
	evOther := makeSignedTeamEvent(t, entry.ID, "github.com/acme/other", "alice-111111", "2026-10-01T12:00:00Z",
		team.KindDecision, "worker/note", "Worker retry ownership",
		"## Decision\nOwned by cmd/worker.go.", team.StatusVerified, nil, nil)

	if _, err := team.AppendEvent(context.Background(), &entry, evFix, team.WriteOptions{Direct: true}); err != nil {
		t.Fatalf("append evFix: %v", err)
	}
	bobEntry := entry
	bobEntry.MemberID = "bob-222222"
	if _, err := team.AppendEvent(context.Background(), &bobEntry, evGotcha, team.WriteOptions{Direct: true}); err != nil {
		t.Fatalf("append evGotcha: %v", err)
	}
	if _, err := team.AppendEvent(context.Background(), &entry, evOther, team.WriteOptions{Direct: true}); err != nil {
		t.Fatalf("append evOther: %v", err)
	}

	if err := EnsureTeamIndex(idxDir, true); err != nil {
		t.Fatalf("EnsureTeamIndex force: %v", err)
	}
	if err := EnsureTeamIndex(idxDir, false); err != nil {
		t.Fatalf("EnsureTeamIndex cached: %v", err)
	}

	ctx := context.Background()
	if _, err := LookupTeamCard(ctx, idxDir, "   ", repo, ""); err == nil || !strings.Contains(err.Error(), "missing team card ID") {
		t.Fatalf("LookupTeamCard(empty) err = %v", err)
	}
	if _, err := LookupTeamCard(ctx, idxDir, evFix.ID, repo, "nope"); err == nil || !strings.Contains(err.Error(), "unknown team") {
		t.Fatalf("LookupTeamCard(unknown team) err = %v", err)
	}
	if _, err := LookupTeamCard(ctx, idxDir, "zzzzzz", repo, ""); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("LookupTeamCard(missing) err = %v", err)
	}
	gotExact, err := LookupTeamCard(ctx, idxDir, evFix.ID, repo, "eng")
	if err != nil {
		t.Fatalf("LookupTeamCard(exact): %v", err)
	}
	if !gotExact.Stale {
		t.Fatalf("expected stale flag for mismatched HEAD blob on cmd/worker.go")
	}
	// Find a unique prefix for evFix.ID that does not match the other two IDs.
	prefix := evFix.ID[:8]
	gotPrefix, err := LookupTeamCard(ctx, idxDir, prefix, repo, "")
	if err != nil || gotPrefix.ID != evFix.ID {
		t.Fatalf("LookupTeamCard(prefix %q) = (%v, %v), want %s", prefix, gotPrefix, err, evFix.ID)
	}

	if res, qErr := QueryTeamCards(ctx, idxDir, TeamQueryOptions{Scope: query.ScopePersonal, Query: "database"}); qErr != nil || res.Total != 0 {
		t.Fatalf("personal scope = (%v, %v), want empty", res, qErr)
	}
	if _, qErr := QueryTeamCards(ctx, idxDir, TeamQueryOptions{Scope: query.ScopeTeam, Regex: "["}); qErr == nil {
		t.Fatal("expected invalid regex error")
	}
	if _, qErr := QueryTeamCards(ctx, idxDir, TeamQueryOptions{Scope: query.ScopeTeam, TeamID: "unknown"}); qErr == nil {
		t.Fatal("expected unknown team error")
	}

	otherRes, err := QueryTeamCards(ctx, idxDir, TeamQueryOptions{
		Scope:   query.ScopeTeam,
		Project: "acme/other",
		Files:   []string{"cmd/worker.go"},
	})
	if err != nil || otherRes.Total != 1 || otherRes.Hits[0].ID != evOther.ID || otherRes.Hits[0].BaseScore != 0.85 {
		t.Fatalf("other project file-in-body query = (%+v, %v), want evOther with BaseScore 0.85", otherRes, err)
	}

	recallRes, err := QueryTeamCards(ctx, idxDir, TeamQueryOptions{
		Scope:   query.ScopeTeam,
		RepoDir: repo,
		Mode:    "recall",
		Query:   "pool timeout",
	})
	if err != nil || recallRes.Total != 0 {
		t.Fatalf("recall mode should hide unverified card: (%+v, %v)", recallRes, err)
	}

	blameRes, err := QueryTeamCards(ctx, idxDir, TeamQueryOptions{
		Scope:   query.ScopeTeam,
		RepoDir: repo,
		Mode:    "blame",
		Files:   []string{"internal/db/pool.go"},
	})
	if err != nil || blameRes.Total != 1 || blameRes.Hits[0].ID != evGotcha.ID {
		t.Fatalf("blame mode should include unverified card on exactFile: (%+v, %v)", blameRes, err)
	}

	fixRes, err := QueryTeamCards(ctx, idxDir, TeamQueryOptions{
		Scope:   query.ScopeTeam,
		RepoDir: repo,
		Mode:    "fix",
		Query:   "pool timeout signature line alpha beta",
	})
	if err != nil || fixRes.Total != 1 || fixRes.Hits[0].ID != evGotcha.ID || fixRes.Hits[0].BaseScore < 1.75 {
		t.Fatalf("fix mode should include unverified card with exactSig boost: (%+v, %v)", fixRes, err)
	}

	unverifiedCard := team.Card{Kind: team.KindGotcha, Status: team.StatusUnverified, Summary: "alpha"}
	if allowCardForQuery(unverifiedCard, TeamQueryOptions{VerifiedOnly: true}, "fix", true, true) {
		t.Fatal("expected VerifiedOnly to reject unverified card")
	}
	if allowCardForQuery(unverifiedCard, TeamQueryOptions{Kinds: []string{team.KindDecision}}, "fix", true, true) {
		t.Fatal("expected Kinds filter to reject gotcha card")
	}
	if !allowCardForQuery(unverifiedCard, TeamQueryOptions{}, "audit", false, true) {
		t.Fatal("expected default mode to allow unverified card on errMatch")
	}
	if allowCardForQuery(unverifiedCard, TeamQueryOptions{}, "audit", false, false) {
		t.Fatal("expected default mode to reject unverified card without file/err match")
	}
	if score, matched := scoreCardMatch(unverifiedCard, "fix", "---", nil, nil, nil, nil, true, true, true); !matched || score < 2.0 {
		t.Fatalf("scoreCardMatch(symbol query) = (%v, %v), want matched with boost", score, matched)
	}
	if _, matched := scoreCardMatch(unverifiedCard, "recall", "---", nil, nil, nil, nil, false, false, false); matched {
		t.Fatal("expected unmatched symbol query to return false")
	}
	if _, err := readTeamEntries(filepath.Join(idxDir, "missing-entries.json")); err == nil {
		t.Fatal("expected readTeamEntries error on missing file")
	}
	if _, err := readTeamSources(filepath.Join(idxDir, "missing-sources.json")); err == nil {
		t.Fatal("expected readTeamSources error on missing file")
	}
	badEntries := filepath.Join(idxDir, "bad-entries.json")
	if err := os.WriteFile(badEntries, []byte(`{"v":99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readTeamEntries(badEntries); err == nil {
		t.Fatal("expected readTeamEntries version error")
	}
	badSources := filepath.Join(idxDir, "bad-sources.json")
	if err := os.WriteFile(badSources, []byte(`{"v":99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readTeamSources(badSources); err == nil {
		t.Fatal("expected readTeamSources version error")
	}
	if !matchesTeamProject("github.com/acme/widget", "", "https://github.com/acme/widget.git") {
		t.Fatal("expected normalized remote match in matchesTeamProject")
	}
	if !matchesTeamProject("github.com/acme/widget", "", "github.com/acme/widget") {
		t.Fatal("expected EqualFold match in matchesTeamProject")
	}
	if !matchesTeamProject("github.com/acme/widget", "", "") {
		t.Fatal("expected empty project filters to match")
	}
}
