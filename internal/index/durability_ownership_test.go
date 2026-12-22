package index

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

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
