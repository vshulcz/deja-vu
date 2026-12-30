package index

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/query"
)

func testColdReadHome(t *testing.T) (dir, proj string) {
	t.Helper()
	tmp := hermeticIndexEnv(t)
	proj = filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-tmp-coldread")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(tmp, "idx")
	t.Setenv("DEJA_INDEX_DIR", dir)
	return dir, proj
}

func TestManifestIngestExportSidecarSplitAndLegacy(t *testing.T) {
	dir, proj := testColdReadHome(t)
	s1 := `{"type":"user","sessionId":"s1","cwd":"/tmp/coldread","timestamp":"2026-06-01T10:00:00Z","message":{"role":"user","content":"alpha sidecarsplitneedle one"}}` + "\n" +
		`{"type":"assistant","sessionId":"s1","cwd":"/tmp/coldread","timestamp":"2026-06-01T10:01:00Z","message":{"role":"assistant","content":"answered alpha"}}` + "\n"
	s2 := `{"type":"user","sessionId":"s2","cwd":"/tmp/coldread","timestamp":"2026-06-02T10:00:00Z","message":{"role":"user","content":"beta othertopic two"}}` + "\n" +
		`{"type":"assistant","sessionId":"s2","cwd":"/tmp/coldread","timestamp":"2026-06-02T10:01:00Z","message":{"role":"assistant","content":"answered beta"}}` + "\n"
	p1 := filepath.Join(proj, "s1.jsonl")
	p2 := filepath.Join(proj, "s2.jsonl")
	if err := os.WriteFile(p1, []byte(s1), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p2, []byte(s2), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}

	// Add export/deferred/empty/ingest diagnostics through writeManifest.
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	m.ExportWatermarks = map[string]int64{"claude": 1700000000}
	m.ExportBoundary = map[string][]uint64{"claude": {11, 22}}
	m.Deferred = map[string]FileState{filepath.Join(proj, "def.jsonl.zst"): {Path: filepath.Join(proj, "def.jsonl.zst"), Size: 42}}
	m.Empty = map[string]SessionMeta{"claude:empty-1": {ID: "empty-1", Harness: "claude", Path: p2}}
	m.IngestFiles = map[string]FileIngest{p1: {Malformed: 2}}
	if err = writeManifest(dir, m); err != nil {
		t.Fatal(err)
	}

	var core manifestCore
	if err = readGob(filepath.Join(dir, "manifest.gob"), &core); err != nil {
		t.Fatal(err)
	}
	if !core.SplitIngest || !core.HasFiles {
		t.Fatalf("manifestCore flags = (SplitIngest=%v, HasFiles=%v), want (true, true)", core.SplitIngest, core.HasFiles)
	}
	if len(core.Files) != 0 || len(core.Empty) != 0 || len(core.Deferred) != 0 || len(core.IngestFiles) != 0 {
		t.Fatalf("manifest.gob retained ingest maps: Files=%d Empty=%d Deferred=%d IngestFiles=%d",
			len(core.Files), len(core.Empty), len(core.Deferred), len(core.IngestFiles))
	}
	if len(core.ExportWatermarks) != 0 || len(core.ExportBoundary) != 0 {
		t.Fatalf("manifest.gob retained export maps: wm=%d boundary=%d",
			len(core.ExportWatermarks), len(core.ExportBoundary))
	}

	// Cold core-only and slim reads must not decode ingest.gob or export.gob.
	resetAllSnapshots()
	ingestSidecarDecodes.Store(0)
	exportSidecarDecodes.Store(0)
	if !IsCurrentVersion(dir) || !ReadableSnapshot(dir) || ReadStateOf(dir) != ReadStateCurrent {
		t.Fatal("core-only predicates failed on split store")
	}
	if ManifestSourcesReadAt(dir).IsZero() {
		t.Fatal("ManifestSourcesReadAt returned zero for store with HasFiles=true")
	}
	if cov := SnapshotCoverage(dir); cov.Sessions != 2 {
		t.Fatalf("SnapshotCoverage.Sessions = %d, want 2", cov.Sessions)
	}
	if _, err = readVisibleCoreManifest(dir); err != nil {
		t.Fatal(err)
	}
	if got := ingestSidecarDecodes.Load(); got != 0 {
		t.Fatalf("cold read decoded ingest.gob %d times, want 0", got)
	}
	if got := exportSidecarDecodes.Load(); got != 0 {
		t.Fatalf("cold read decoded export.gob %d times, want 0", got)
	}

	// Explicit ingest/export readers see all sidecar data.
	paths, err := IndexedFilePaths(dir)
	if err != nil || !slices.Contains(paths, p1) || !slices.Contains(paths, p2) {
		t.Fatalf("IndexedFilePaths = (%v, %v), want %s and %s", paths, err, p1, p2)
	}
	full, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(full.Files) != 2 || len(full.Deferred) != 1 || len(full.Empty) != 1 ||
		full.ExportWatermarks["claude"] != 1700000000 || len(full.ExportBoundary["claude"]) != 2 {
		t.Fatalf("full readManifest lost sidecar data: files=%d deferred=%d empty=%d wm=%v boundary=%v",
			len(full.Files), len(full.Deferred), len(full.Empty), full.ExportWatermarks, full.ExportBoundary)
	}

	// Legacy monolithic manifest.gob fallback (no ingest.gob / export.gob).
	legacyDir := t.TempDir()
	legacyCore := core
	legacyCore.SplitIngest = false
	legacyCore.HasFiles = false
	legacyCore.Files = full.Files
	legacyCore.Empty = toGobSessionMetaMap(full.Empty)
	legacyCore.Deferred = full.Deferred
	legacyCore.IngestFiles = full.IngestFiles
	legacyCore.ExportWatermarks = full.ExportWatermarks
	legacyCore.ExportBoundary = full.ExportBoundary
	if err = writeGobAtomic(filepath.Join(legacyDir, "manifest.gob"), legacyCore); err != nil {
		t.Fatal(err)
	}
	if _, err = writeSessionsBinAtomicStat(filepath.Join(legacyDir, "sessions.bin"), full.Sessions); err != nil {
		t.Fatal(err)
	}
	resetAllSnapshots()
	legacyRead, err := readManifest(legacyDir)
	if err != nil {
		t.Fatalf("legacy readManifest failed: %v", err)
	}
	if len(legacyRead.Files) != 2 || legacyRead.ExportWatermarks["claude"] != 1700000000 {
		t.Fatalf("legacy readManifest mismatch: files=%d wm=%v", len(legacyRead.Files), legacyRead.ExportWatermarks)
	}
	if legacyPaths, lerr := IndexedFilePaths(legacyDir); lerr != nil || len(legacyPaths) != 2 {
		t.Fatalf("legacy IndexedFilePaths = (%v, %v)", legacyPaths, lerr)
	}
	// Rewriting migrates legacy monolithic manifest.gob into sidecars.
	if err = writeManifest(legacyDir, legacyRead); err != nil {
		t.Fatal(err)
	}
	var migratedCore manifestCore
	if err = readGob(filepath.Join(legacyDir, "manifest.gob"), &migratedCore); err != nil {
		t.Fatal(err)
	}
	if !migratedCore.SplitIngest || len(migratedCore.Files) != 0 || len(migratedCore.ExportWatermarks) != 0 {
		t.Fatalf("legacy store did not migrate to split sidecars: SplitIngest=%v files=%d wm=%d",
			migratedCore.SplitIngest, len(migratedCore.Files), len(migratedCore.ExportWatermarks))
	}

	// Negative controls: missing or corrupt ingest.gob on split store, corrupt export.gob.
	missingIngDir := t.TempDir()
	if err = writeGobAtomic(filepath.Join(missingIngDir, "manifest.gob"), core); err != nil {
		t.Fatal(err)
	}
	if _, err = writeSessionsBinAtomicStat(filepath.Join(missingIngDir, "sessions.bin"), full.Sessions); err != nil {
		t.Fatal(err)
	}
	if _, err = readManifest(missingIngDir); err == nil {
		t.Fatal("expected error reading split store with missing ingest.gob")
	}
	if _, err = readManifestIngest(missingIngDir); err == nil {
		t.Fatal("expected error from readManifestIngest with missing ingest.gob")
	}

	if err = os.WriteFile(filepath.Join(missingIngDir, ingestStateFile), []byte("not-gob"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = readManifestIngest(missingIngDir); err == nil {
		t.Fatal("expected error reading corrupt ingest.gob")
	}

	corruptExpDir := t.TempDir()
	if err = writeGobAtomic(filepath.Join(corruptExpDir, "manifest.gob"), core); err != nil {
		t.Fatal(err)
	}
	if err = writeIngestState(corruptExpDir, ingestState{Files: full.Files}); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(corruptExpDir, exportStateFile), []byte("not-gob"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = writeSessionsBinAtomicStat(filepath.Join(corruptExpDir, "sessions.bin"), full.Sessions); err != nil {
		t.Fatal(err)
	}
	if _, err = readManifest(corruptExpDir); err == nil {
		t.Fatal("expected error reading corrupt export.gob")
	}

	// Empty Files rebuild writes empty ingest.gob so swap cannot resurrect old Files.
	emptyDir := t.TempDir()
	emptyM := full
	emptyM.Files = map[string]FileState{}
	emptyM.Empty = nil
	emptyM.Deferred = nil
	emptyM.IngestFiles = nil
	if err = writeManifest(emptyDir, emptyM); err != nil {
		t.Fatal(err)
	}
	var emptyCore manifestCore
	if err = readGob(filepath.Join(emptyDir, "manifest.gob"), &emptyCore); err != nil {
		t.Fatal(err)
	}
	if !emptyCore.SplitIngest || emptyCore.HasFiles {
		t.Fatalf("empty rebuild core flags = (%v, %v), want (true, false)", emptyCore.SplitIngest, emptyCore.HasFiles)
	}
	if _, err = os.Stat(filepath.Join(emptyDir, ingestStateFile)); err != nil {
		t.Fatalf("empty rebuild did not write %s: %v", ingestStateFile, err)
	}
}

func TestLazySessionMetaDecoding(t *testing.T) {
	dir, proj := testColdReadHome(t)
	needle := "quicksilverlazyneedle"
	for i := range 25 {
		sid := "sess-" + string(rune('a'+i))
		body := "routine backend discussion about handlers and configs"
		if i == 12 {
			body = "found " + needle + " in coldread path"
		}
		line := `{"type":"user","sessionId":"` + sid + `","cwd":"/tmp/coldread","timestamp":"2026-06-0` + string(rune('1'+(i%9))) + `T10:00:00Z","message":{"role":"user","content":"` + body + `"}}` + "\n" +
			`{"type":"assistant","sessionId":"` + sid + `","cwd":"/tmp/coldread","timestamp":"2026-06-0` + string(rune('1'+(i%9))) + `T10:01:00Z","message":{"role":"assistant","content":"ok ` + body + `"}}` + "\n"
		if err := os.WriteFile(filepath.Join(proj, sid+".jsonl"), []byte(line), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}

	// Enrich session metadata with fields omitted from sessions_idx.bin.
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	winKey := "claude:sess-" + string(rune('a'+12))
	wm := m.Sessions[winKey]
	wm.Title = "Rich Winner Title"
	wm.Touched = []string{"/tmp/coldread/a.go", "/tmp/coldread/b.go", "/tmp/coldread/c.go"}
	wm.TouchHits = []int{5, 3, 1}
	wm.Settled = "Lazy metadata settled cleanly"
	wm.Rules = []string{"go test ./... -race"}
	wm.ToolCalls = map[string]int{"Edit": 4, "Bash": 2}
	m.Sessions[winKey] = wm
	if err = writeManifestMeta(dir, m); err != nil {
		t.Fatal(err)
	}

	fullFI, err := os.Stat(filepath.Join(dir, "sessions.bin"))
	if err != nil {
		t.Fatal(err)
	}
	idxFI, err := os.Stat(filepath.Join(dir, sessionsIdxFile))
	if err != nil {
		t.Fatal(err)
	}
	if idxFI.Size() >= fullFI.Size() {
		t.Fatalf("expected %s (%d B) smaller than sessions.bin (%d B)", sessionsIdxFile, idxFI.Size(), fullFI.Size())
	}

	// Cold exact search decodes sessions_idx.bin + ONLY the winning session row.
	resetAllSnapshots()
	sessionsFullDecodes.Store(0)
	sessionsIdxDecodes.Store(0)
	sessionsKeyDecodes.Store(0)
	ingestSidecarDecodes.Store(0)
	exportSidecarDecodes.Store(0)

	res, err := SearchDetailed(dir, query.Options{Query: needle})
	if err != nil {
		t.Fatalf("SearchDetailed: %v", err)
	}
	if len(res.Sessions) != 1 || res.Sessions[0].Key() != winKey {
		t.Fatalf("SearchDetailed sessions = %+v, want [%s]", res.Sessions, winKey)
	}
	if res.Sessions[0].Title != "Rich Winner Title" {
		t.Fatalf("winning session Title = %q, want %q", res.Sessions[0].Title, "Rich Winner Title")
	}
	if got := sessionsFullDecodes.Load(); got != 0 {
		t.Fatalf("cold SearchDetailed performed %d full sessions.bin decodes, want 0", got)
	}
	if got := sessionsIdxDecodes.Load(); got != 1 {
		t.Fatalf("cold SearchDetailed performed %d sessions_idx.bin decodes, want 1", got)
	}
	if got := sessionsKeyDecodes.Load(); got != 1 {
		t.Fatalf("cold SearchDetailed decoded %d session keys, want 1", got)
	}
	if got := ingestSidecarDecodes.Load(); got != 0 {
		t.Fatalf("cold SearchDetailed decoded ingest.gob %d times, want 0", got)
	}
	if got := exportSidecarDecodes.Load(); got != 0 {
		t.Fatalf("cold SearchDetailed decoded export.gob %d times, want 0", got)
	}

	// HasImportedOrigins and MarkUserRules avoid full sessions.bin decode.
	sessionsFullDecodes.Store(0)
	sessionsKeyDecodes.Store(0)
	if HasImportedOrigins(dir) {
		t.Fatal("HasImportedOrigins = true, want false")
	}
	winSess := res.Sessions[0]
	MarkUserRules(dir, &winSess, []string{winSess.Project})
	if !slices.Equal(winSess.UserRules, []string{"go test ./... -race"}) {
		t.Fatalf("MarkUserRules = %v, want [go test ./... -race]", winSess.UserRules)
	}
	if got := sessionsFullDecodes.Load(); got != 0 {
		t.Fatalf("HasImportedOrigins/MarkUserRules performed %d full decodes, want 0", got)
	}
	if got := sessionsKeyDecodes.Load(); got != 1 {
		t.Fatalf("MarkUserRules decoded %d keys, want 1", got)
	}

	// FindByIdentityInRoles also stays lazy.
	sessionsFullDecodes.Store(0)
	sessionsKeyDecodes.Store(0)
	found, ok, err := FindByIdentityInRoles(dir, "claude", winSess.ID, nil)
	if err != nil || !ok || found.Title != "Rich Winner Title" {
		t.Fatalf("FindByIdentityInRoles = (%q, %v, %v)", found.Title, ok, err)
	}
	if got := sessionsFullDecodes.Load(); got != 0 {
		t.Fatalf("FindByIdentityInRoles performed %d full decodes, want 0", got)
	}

	// Multi-term relevance search upgrades cleanly when zone fields are needed.
	resetAllSnapshots()
	relRes, err := SearchDetailed(dir, query.Options{Query: "routine handlers configs"})
	if err != nil || len(relRes.Sessions) == 0 {
		t.Fatalf("relevance SearchDetailed = (%d sessions, %v)", len(relRes.Sessions), err)
	}

	// readSessionsBinKeys handles empty, duplicates, unsorted, and unknown keys.
	if empty, rerr := readSessionsBinKeys(dir, nil); rerr != nil || len(empty) != 0 {
		t.Fatalf("readSessionsBinKeys(nil) = (%v, %v)", empty, rerr)
	}
	kA := "claude:sess-a"
	gotBatch, err := readSessionsBinKeys(dir, []string{"claude:missing", winKey, kA, winKey})
	if err != nil {
		t.Fatalf("readSessionsBinKeys: %v", err)
	}
	if len(gotBatch) != 2 || gotBatch[winKey].Title != "Rich Winner Title" || gotBatch[kA].ID != "sess-a" {
		t.Fatalf("readSessionsBinKeys mismatch: %+v", gotBatch)
	}
	if _, err = readSessionsBinKeys(dir, []string{"claude:missing"}); err != nil {
		t.Fatalf("readSessionsBinKeys(missing only): %v", err)
	}

	// Negative control: corrupt sessions_idx.bin falls back cleanly to sessions.bin.
	idxPath := filepath.Join(dir, sessionsIdxFile)
	origIdx, err := os.ReadFile(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	corrupt := bytes.Clone(origIdx)
	corrupt[len(corrupt)-1] ^= 0xff
	if err = os.WriteFile(idxPath, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err = readSessionsIdx(dir); !errors.Is(err, errCorruptIndex) {
		t.Fatalf("readSessionsIdx(bad CRC) = %v, want errCorruptIndex", err)
	}
	resetAllSnapshots()
	sessionsFullDecodes.Store(0)
	fallbackRes, err := SearchDetailed(dir, query.Options{Query: needle})
	if err != nil || len(fallbackRes.Sessions) != 1 || fallbackRes.Sessions[0].Title != "Rich Winner Title" {
		t.Fatalf("corrupt sidecar fallback SearchDetailed = (%+v, %v)", fallbackRes.Sessions, err)
	}
	if sessionsFullDecodes.Load() == 0 {
		t.Fatal("corrupt sidecar fallback did not decode sessions.bin")
	}

	// Negative control: missing sessions_idx.bin (legacy store) falls back cleanly.
	if err = os.Remove(idxPath); err != nil {
		t.Fatal(err)
	}
	resetAllSnapshots()
	sessionsFullDecodes.Store(0)
	missingRes, err := SearchDetailed(dir, query.Options{Query: needle})
	if err != nil || len(missingRes.Sessions) != 1 || missingRes.Sessions[0].Title != "Rich Winner Title" {
		t.Fatalf("missing sidecar fallback SearchDetailed = (%+v, %v)", missingRes.Sessions, err)
	}
	if sessionsFullDecodes.Load() == 0 {
		t.Fatal("missing sidecar fallback did not decode sessions.bin")
	}

	// Multi-term exact search whose relevance fallback returns empty must still hydrate winning Title.
	if err = writeManifestMeta(dir, m); err != nil {
		t.Fatal(err)
	}
	resetAllSnapshots()
	twoTerm, err := SearchDetailed(dir, query.Options{Query: "found " + needle, All: true})
	if err != nil || len(twoTerm.Sessions) != 1 || twoTerm.Sessions[0].Title != "Rich Winner Title" {
		t.Fatalf("two-term SearchDetailed = (%+v, %v), want Rich Winner Title", twoTerm.Sessions, err)
	}
}

func TestSidecarHelpersFallbackAndSwap(t *testing.T) {
	// HasImportedOrigins and hasSessionRevokes with and without sessions_idx.bin.
	dir := t.TempDir()
	sessions := make(map[string]SessionMeta, 40)
	keys := make([]string, 0, 40)
	for i := range 40 {
		id := "s-" + string(rune('a'+(i/26))) + string(rune('a'+(i%26)))
		key := "claude:" + id
		meta := SessionMeta{ID: id, Harness: "claude", Project: "p", Title: "title-" + id, Ord: uint32(i + 1)}
		if i == 3 {
			meta.OrigID = "peer-origin-3"
		}
		if i == 7 {
			meta.SessionDerived = SessionDerived{Revokes: []string{"old-cmd"}}
		}
		sessions[key] = meta
		keys = append(keys, key)
	}
	core := manifestCore{Version: version, Format: onDiskFormat, SplitIngest: true, HasFiles: true, HasSessions: true}
	if err := writeGobAtomic(filepath.Join(dir, "manifest.gob"), core); err != nil {
		t.Fatal(err)
	}
	if err := writeIngestState(dir, ingestState{Files: map[string]FileState{"/a.jsonl": {Path: "/a.jsonl", Size: 10}}}); err != nil {
		t.Fatal(err)
	}
	if err := writeExportState(dir, exportState{ExportWatermarks: map[string]int64{"claude": 99}}); err != nil {
		t.Fatal(err)
	}
	if _, err := writeSessionsBinWithIdxAtomicStat(dir, sessions); err != nil {
		t.Fatal(err)
	}

	// Exercise readSessionsBinKeys >32 target in-memory directory path.
	got, err := readSessionsBinKeys(dir, append(slices.Clone(keys), "claude:nonexistent"))
	if err != nil {
		t.Fatalf("readSessionsBinKeys(40+1): %v", err)
	}
	if len(got) != 40 || got[keys[3]].Title != "title-"+sessions[keys[3]].ID {
		t.Fatalf("readSessionsBinKeys(40+1) returned %d rows", len(got))
	}
	if !HasImportedOrigins(dir) {
		t.Fatal("HasImportedOrigins = false, want true when OrigID present")
	}
	if !hasSessionRevokes(dir) {
		t.Fatal("hasSessionRevokes = false, want true when Revokes present")
	}

	// Fallback when sessions_idx.bin is missing or truncated.
	if err = os.Remove(filepath.Join(dir, sessionsIdxFile)); err != nil {
		t.Fatal(err)
	}
	resetAllSnapshots()
	if !HasImportedOrigins(dir) {
		t.Fatal("HasImportedOrigins legacy fallback = false, want true")
	}
	if !hasSessionRevokes(dir) {
		t.Fatal("hasSessionRevokes legacy fallback = false, want true")
	}
	if err = os.WriteFile(filepath.Join(dir, sessionsIdxFile), []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = readSessionsIdxHeader(dir); !errors.Is(err, errCorruptIndex) {
		t.Fatalf("readSessionsIdxHeader(truncated) = %v, want errCorruptIndex", err)
	}

	// Swap stages ingest.gob, export.gob, and sessions_idx.bin when absent in replacement dir.
	if _, err = writeSessionsBinWithIdxAtomicStat(dir, sessions); err != nil {
		t.Fatal(err)
	}
	if err = stampIndexOwner(dir); err != nil {
		t.Fatal(err)
	}
	tmpSwap := t.TempDir()
	if err = stampIndexOwner(tmpSwap); err != nil {
		t.Fatal(err)
	}
	if err = writeGobAtomic(filepath.Join(tmpSwap, "manifest.gob"), core); err != nil {
		t.Fatal(err)
	}
	if err = swapIndexDir(dir, tmpSwap); err != nil {
		t.Fatalf("swapIndexDir: %v", err)
	}
	for _, name := range []string{ingestStateFile, exportStateFile, sessionsIdxFile} {
		if _, err = os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("swapIndexDir did not preserve %s: %v", name, err)
		}
	}

	// Cover missing-store and malformed-row edge cases.
	missingDir := t.TempDir()
	if _, err = readManifestCoreOnlyCached(missingDir); err == nil {
		t.Fatal("readManifestCoreOnlyCached on missing dir succeeded")
	}
	if _, err = readManifestCoreSessionsCached(missingDir); err == nil {
		t.Fatal("readManifestCoreSessionsCached on missing dir succeeded")
	}
	if HasImportedOrigins(missingDir) {
		t.Fatal("HasImportedOrigins on missing dir = true, want false")
	}
	if _, _, err = readSessionsBinTail(missingDir); err == nil {
		t.Fatal("readSessionsBinTail on missing dir succeeded")
	}
	if _, err = encodeSessionsIdx(sessions, []byte("short")); err == nil {
		t.Fatal("encodeSessionsIdx on short buffer succeeded")
	}
	if err = os.WriteFile(filepath.Join(missingDir, "sessions.bin"), []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = readSessionsBinKeys(missingDir, []string{"claude:a"}); !errors.Is(err, errCorruptIndex) {
		t.Fatalf("readSessionsBinKeys(truncated) = %v, want errCorruptIndex", err)
	}
	if _, _, err = readSessionsBinTail(missingDir); !errors.Is(err, errCorruptIndex) {
		t.Fatalf("readSessionsBinTail(truncated) = %v, want errCorruptIndex", err)
	}
	// Empty-slice helpers and non-slim passthroughs.
	fullM := Manifest{Sessions: sessions, sessionsSlim: false}
	if gotFull, ferr := ensureFullSessions(dir, fullM); ferr != nil || len(gotFull.Sessions) != 40 {
		t.Fatalf("ensureFullSessions(non-slim) = (%d, %v)", len(gotFull.Sessions), ferr)
	}
	if hm := hydrateMeta(dir, fullM, sessions[keys[0]]); hm.ID != sessions[keys[0]].ID {
		t.Fatalf("hydrateMeta(non-slim) mismatch: %+v", hm)
	}
	if hms := hydrateMetas(dir, fullM, []SessionMeta{sessions[keys[0]]}); len(hms) != 1 {
		t.Fatalf("hydrateMetas(non-slim) len = %d", len(hms))
	}
	slimM := Manifest{sessionsSlim: true}
	if hms := hydrateMetas(dir, slimM, []SessionMeta{sessions[keys[0]]}); len(hms) != 1 || hms[0].Title != sessions[keys[0]].Title {
		t.Fatalf("hydrateMetas(slim) mismatch: %+v", hms)
	}
	if hms := hydrateMetas(dir, slimM, nil); hms != nil {
		t.Fatalf("hydrateMetas(nil) = %v", hms)
	}
	// Corrupt payload row inside sessions_idx.bin (valid CRC, invalid prefix len).
	if err = os.WriteFile(filepath.Join(missingDir, "sessions.bin"), mustEncodeSessionsBin(t, sessions), 0o600); err != nil {
		t.Fatal(err)
	}
	binBytes, err := os.ReadFile(filepath.Join(missingDir, "sessions.bin"))
	if err != nil {
		t.Fatal(err)
	}
	badIdx, err := encodeSessionsIdx(sessions, binBytes)
	if err != nil {
		t.Fatal(err)
	}
	// Corrupt row count to mismatch payload bytes (valid header + valid CRC).
	binary.LittleEndian.PutUint32(badIdx[12:16], 1)
	body := badIdx[:len(badIdx)-sessionsIdxCRCSize]
	binary.LittleEndian.PutUint32(badIdx[len(badIdx)-sessionsIdxCRCSize:], crc32.Checksum(body, sessionsIdxCRC32Table))
	if err = os.WriteFile(filepath.Join(missingDir, sessionsIdxFile), badIdx, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err = readSessionsIdx(missingDir); !errors.Is(err, errCorruptIndex) {
		t.Fatalf("readSessionsIdx(count mismatch) = %v, want errCorruptIndex", err)
	}
	// Prefix length exceeding previous path length.
	if _, err = (&binReader{b: []byte{5, 0}}).prefixStr("ab"); err == nil {
		t.Fatal("prefixStr accepted prefix length > len(prev)")
	}
	if _, err = (&binReader{b: []byte{0, 5, 'a'}}).prefixStr("ab"); err == nil {
		t.Fatal("prefixStr accepted truncated suffix")
	}
	// Unsorted keys inside sessions_idx.bin.
	dupHeader := bytes.Clone(badIdx)
	binary.LittleEndian.PutUint32(dupHeader[12:16], 2)
	row1, err := encodeSessionsIdx(map[string]SessionMeta{"claude:z": {ID: "z", Harness: "claude"}}, binBytes)
	if err != nil {
		t.Fatal(err)
	}
	rawRow := row1[sessionsIdxHeaderSize : len(row1)-sessionsIdxCRCSize]
	var unsorted []byte
	unsorted = append(unsorted, dupHeader[:sessionsIdxHeaderSize]...)
	unsorted = append(unsorted, rawRow...)
	unsorted = append(unsorted, rawRow...)
	unsorted = binary.LittleEndian.AppendUint32(unsorted, crc32.Checksum(unsorted, sessionsIdxCRC32Table))
	if err = os.WriteFile(filepath.Join(missingDir, sessionsIdxFile), unsorted, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err = readSessionsIdx(missingDir); !errors.Is(err, errCorruptIndex) {
		t.Fatalf("readSessionsIdx(unsorted) = %v, want errCorruptIndex", err)
	}
}

func mustEncodeSessionsBin(t *testing.T, sessions map[string]SessionMeta) []byte {
	t.Helper()
	b, err := encodeSessionsBin(sessions)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSessionsIdxRoundTripAndEdgeCases(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 12, 30, 45, 123, time.FixedZone("IST", 5*3600+1800))
	sessions := map[string]SessionMeta{
		"claude:a": {
			ID: "a", Harness: "claude", Project: "org/proj", Path: "/workspace/org/proj/sessions/a.jsonl",
			From: "laptop", OrigID: "orig-a", Kind: model.KindSubagent, Parent: "root",
			Updated: t0, Started: t0.Add(-time.Hour), Ord: 1, Shared: true, NoText: true,
			SessionWatermark: SessionWatermark{Counted: 12, Words: 340},
			SessionDerived:   SessionDerived{Revokes: []string{"old rule"}},
		},
		"claude:b": {
			ID: "b", Harness: "claude", Project: "org/proj", Path: "/workspace/org/proj/sessions/b.jsonl",
			Updated: t0.Add(time.Minute), Ord: 2,
			SessionWatermark: SessionWatermark{Counted: 3, Words: 55},
		},
		"codex:u": {
			ID: "u", Harness: "codex", Project: "unicode/проект", Path: "",
			Ord: 3,
		},
	}

	dir := t.TempDir()
	binData, err := encodeSessionsBin(sessions)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = writeSealedCommitAtomicStat(filepath.Join(dir, "sessions.bin"), binData); err != nil {
		t.Fatal(err)
	}
	idxData, err := encodeSessionsIdx(sessions, binData)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = writeSealedCommitAtomicStat(filepath.Join(dir, sessionsIdxFile), idxData); err != nil {
		t.Fatal(err)
	}

	got, flags, err := readSessionsIdx(dir)
	if err != nil {
		t.Fatalf("readSessionsIdx: %v", err)
	}
	if flags&(sessionsIdxFlagHasOrigID|sessionsIdxFlagHasRevokes) != (sessionsIdxFlagHasOrigID | sessionsIdxFlagHasRevokes) {
		t.Fatalf("flags = %#x, want both OrigID and Revokes set", flags)
	}
	a := got["claude:a"]
	if a.Path != sessions["claude:a"].Path || a.OrigID != "orig-a" || a.Kind != model.KindSubagent ||
		a.Parent != "root" || a.From != "laptop" || a.Ord != 1 || a.Counted != 12 || a.Words != 340 ||
		!a.Shared || !a.NoText || !a.Updated.Equal(t0) || !a.Started.Equal(t0.Add(-time.Hour)) {
		t.Fatalf("round-trip mismatch for claude:a: %+v", a)
	}
	if got["claude:b"].Path != sessions["claude:b"].Path || got["codex:u"].Path != "" || got["codex:u"].Project != "unicode/проект" {
		t.Fatalf("round-trip mismatch for b/u: %+v / %+v", got["claude:b"], got["codex:u"])
	}

	// Table of malformed sidecar headers / payloads.
	cases := []struct {
		name   string
		mutate func([]byte) []byte
	}{
		{"truncated", func(b []byte) []byte { return b[:16] }},
		{"bad magic", func(b []byte) []byte { copy(b[0:8], "NOPE0000"); return b }},
		{"bad version", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[8:12], 99); return b }},
		{"bad header crc", func(b []byte) []byte { b[20] ^= 1; return b }},
		{"size mismatch", func(b []byte) []byte { binary.LittleEndian.PutUint64(b[24:32], uint64(len(binData)+1)); return b }},
		{"digest mismatch", func(b []byte) []byte { b[32] ^= 1; return b }},
		{"trailing byte", func(b []byte) []byte { return append(b[:len(b)-sessionsIdxCRCSize], 0, 0, 0, 0, 0) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			if _, werr := writeSealedCommitAtomicStat(filepath.Join(d, "sessions.bin"), binData); werr != nil {
				t.Fatal(werr)
			}
			buf := tc.mutate(bytes.Clone(idxData))
			if len(buf) >= sessionsIdxMinSize {
				body := buf[:len(buf)-sessionsIdxCRCSize]
				binary.LittleEndian.PutUint32(buf[len(buf)-sessionsIdxCRCSize:], crc32.Checksum(body, sessionsIdxCRC32Table))
			}
			if werr := os.WriteFile(filepath.Join(d, sessionsIdxFile), buf, 0o600); werr != nil {
				t.Fatal(werr)
			}
			if _, _, rerr := readSessionsIdx(d); !errors.Is(rerr, errCorruptIndex) {
				t.Fatalf("readSessionsIdx(%s) = %v, want errCorruptIndex", tc.name, rerr)
			}
		})
	}
}

func TestFallbackCacheAfterGenerationBump(t *testing.T) {
	dir := t.TempDir()
	writeStoreInto := func(target, gen, title string) {
		t.Helper()
		sessions := map[string]SessionMeta{
			"claude:s1": {ID: "s1", Harness: "claude", Project: "p", Title: title, Ord: 1},
		}
		m := Manifest{
			Version:     version,
			Format:      onDiskFormat,
			Generation:  gen,
			Sessions:    sessions,
			splitIngest: true,
			hasSessions: true,
		}
		if err := writeManifest(target, m); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(target, sessionsIdxFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}

	resetAllSnapshots()
	writeStoreInto(dir, "g1", "gen-one")
	if got, err := readManifestCached(dir); err != nil || got.Sessions["claude:s1"].Title != "gen-one" {
		t.Fatalf("warm readManifestCached = (%v, %v)", got.Generation, err)
	}

	// Simulate an external writer replacing manifest.gob + sessions.bin (without
	// invalidating this process's warm snapshot cache) and without sessions_idx.bin.
	ext := t.TempDir()
	writeStoreInto(ext, "g2", "gen-two-with-longer-title")
	for _, name := range []string{"manifest.gob", "sessions.bin", ingestStateFile} {
		data, err := os.ReadFile(filepath.Join(ext, name))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sessionsFullDecodes.Store(0)
	first, err := readManifestCoreSessionsCached(dir)
	if err != nil {
		t.Fatalf("first readManifestCoreSessionsCached: %v", err)
	}
	if first.Sessions["claude:s1"].Title != "gen-two-with-longer-title" {
		t.Fatalf("first title = %q, want gen-two-with-longer-title", first.Sessions["claude:s1"].Title)
	}
	second, err := readManifestCoreSessionsCached(dir)
	if err != nil {
		t.Fatalf("second readManifestCoreSessionsCached: %v", err)
	}
	if second.Sessions["claude:s1"].Title != "gen-two-with-longer-title" {
		t.Fatalf("second title = %q, want gen-two-with-longer-title", second.Sessions["claude:s1"].Title)
	}
	if got := sessionsFullDecodes.Load(); got != 1 {
		t.Fatalf("sessionsFullDecodes across two fallback reads after generation bump = %d, want 1", got)
	}
	// Verify coreM does not pin a full Sessions map.
	norm := normSnapshotDir(dir)
	snapshots.mu.Lock()
	snap := snapshots.byDir[norm]
	corePinned := snap != nil && snap.coreOK && len(snap.coreM.Sessions) > 0
	snapshots.mu.Unlock()
	if corePinned {
		t.Fatal("snap.coreM retained a full Sessions map")
	}
}

func TestExportSidecarClearDoesNotResurrect(t *testing.T) {
	dir := t.TempDir()
	base := Manifest{
		Version:  version,
		Format:   onDiskFormat,
		Sessions: map[string]SessionMeta{"claude:s1": {ID: "s1", Harness: "claude", Project: "p", Ord: 1}},
		ExportWatermarks: map[string]int64{
			"claude": 42,
		},
		ExportBoundary: map[string][]uint64{
			"claude": {1, 2, 3},
		},
	}
	if err := writeManifest(dir, base); err != nil {
		t.Fatal(err)
	}
	got, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.ExportWatermarks["claude"] != 42 || len(got.ExportBoundary["claude"]) != 3 {
		t.Fatalf("initial export maps missing: %+v / %+v", got.ExportWatermarks, got.ExportBoundary)
	}

	// Clear both maps via writeManifest.
	cleared := base
	cleared.ExportWatermarks = nil
	cleared.ExportBoundary = nil
	if err = writeManifest(dir, cleared); err != nil {
		t.Fatal(err)
	}
	got, err = readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.ExportWatermarks) != 0 || len(got.ExportBoundary) != 0 {
		t.Fatalf("cleared export maps resurrected: %+v / %+v", got.ExportWatermarks, got.ExportBoundary)
	}

	// Also verify clearing via writeManifestOnly when exportLoaded is true.
	if err = writeManifest(dir, base); err != nil {
		t.Fatal(err)
	}
	loaded, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	loaded.ExportWatermarks = nil
	loaded.ExportBoundary = nil
	if err = writeManifestOnly(dir, loaded); err != nil {
		t.Fatal(err)
	}
	got, err = readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.ExportWatermarks) != 0 || len(got.ExportBoundary) != 0 {
		t.Fatalf("writeManifestOnly cleared export maps resurrected: %+v / %+v", got.ExportWatermarks, got.ExportBoundary)
	}

	// Also verify swapIndexDir does not resurrect stale export.gob over an empty rebuild.
	if err = writeManifest(dir, base); err != nil {
		t.Fatal(err)
	}
	if err = stampIndexOwner(dir); err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	if err = stampIndexOwner(tmp); err != nil {
		t.Fatal(err)
	}
	if err = writeManifest(tmp, cleared); err != nil {
		t.Fatal(err)
	}
	if err = swapIndexDir(dir, tmp); err != nil {
		t.Fatalf("swapIndexDir: %v", err)
	}
	got, err = readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.ExportWatermarks) != 0 || len(got.ExportBoundary) != 0 {
		t.Fatalf("swapIndexDir resurrected stale export maps: %+v / %+v", got.ExportWatermarks, got.ExportBoundary)
	}
}

func TestSessionsIdxHeaderRejectsFlippedFlags(t *testing.T) {
	sessions := map[string]SessionMeta{
		"claude:s1": {
			ID:             "s1",
			Harness:        "claude",
			Project:        "p",
			OrigID:         "orig-1",
			Ord:            1,
			SessionDerived: SessionDerived{Revokes: []string{"old-rule"}},
		},
	}
	dir := t.TempDir()
	m := Manifest{
		Version:  version,
		Format:   onDiskFormat,
		Sessions: sessions,
	}
	if err := writeManifest(dir, m); err != nil {
		t.Fatal(err)
	}
	idxPath := filepath.Join(dir, sessionsIdxFile)
	origIdx, err := os.ReadFile(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		bit  byte
	}{
		{"HasOrigID bit flipped", 1 << 0},
		{"HasRevokes bit flipped", 1 << 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buf := bytes.Clone(origIdx)
			buf[16] ^= tc.bit
			if werr := os.WriteFile(idxPath, buf, 0o600); werr != nil {
				t.Fatal(werr)
			}
			resetAllSnapshots()
			if _, rerr := readSessionsIdxHeader(dir); !errors.Is(rerr, errCorruptIndex) {
				t.Fatalf("readSessionsIdxHeader(%s) = %v, want errCorruptIndex", tc.name, rerr)
			}
			if !HasImportedOrigins(dir) {
				t.Fatalf("HasImportedOrigins(%s) = false, want true via fallback", tc.name)
			}
			if !hasSessionRevokes(dir) {
				t.Fatalf("hasSessionRevokes(%s) = false, want true via fallback", tc.name)
			}
		})
	}
}

func TestSessionsIdxRowTruncationAllFields(t *testing.T) {
	t0 := time.Date(2026, 7, 1, 9, 15, 30, 0, time.UTC)
	sessions := map[string]SessionMeta{
		"claude:rich": {
			ID: "rich", Harness: "claude", Project: "org/repo",
			Path: "/workspace/org/repo/rich.jsonl", From: "laptop",
			OrigID: "orig-rich", Kind: model.KindSubagent, Parent: "parent-1",
			Updated: t0, Started: t0.Add(-10 * time.Minute), Ord: 7,
			Shared: true, NoText: true,
			SessionWatermark: SessionWatermark{Counted: 5, Words: 120},
			SessionDerived:   SessionDerived{Revokes: []string{"old-rule"}},
		},
	}
	binData := mustEncodeSessionsBin(t, sessions)
	idxData, err := encodeSessionsIdx(sessions, binData)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err = os.WriteFile(filepath.Join(dir, "sessions.bin"), binData, 0o600); err != nil {
		t.Fatal(err)
	}
	rawRow := idxData[sessionsIdxHeaderSize : len(idxData)-sessionsIdxCRCSize]
	for cut := range rawRow {
		buf := make([]byte, 0, sessionsIdxHeaderSize+cut+sessionsIdxCRCSize)
		buf = append(buf, idxData[:sessionsIdxHeaderSize]...)
		buf = append(buf, rawRow[:cut]...)
		buf = binary.LittleEndian.AppendUint32(buf, crc32.Checksum(buf, sessionsIdxCRC32Table))
		if err = os.WriteFile(filepath.Join(dir, sessionsIdxFile), buf, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, rerr := readSessionsIdx(dir); !errors.Is(rerr, errCorruptIndex) {
			t.Fatalf("readSessionsIdx(cut=%d/%d) = %v, want errCorruptIndex", cut, len(rawRow), rerr)
		}
	}
}

func TestSidecarErrorsHydrationAndTombstones(t *testing.T) {
	dir, _ := testColdReadHome(t)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	sessions := map[string]SessionMeta{
		"claude:live": {
			ID: "live", Harness: "claude", Project: "p", Ord: 1,
			SessionDerived: SessionDerived{
				Touched: []string{"cmd/deja/main.go"},
				Rules:   []string{"run tests with -race"},
			},
		},
		"claude:gone": {
			ID: "gone", Harness: "claude", Project: "p", Ord: 2,
			SessionDerived: SessionDerived{
				Touched: []string{"old.go"},
			},
		},
	}
	base := Manifest{
		Version:     version,
		Format:      onDiskFormat,
		Sessions:    sessions,
		Files:       map[string]FileState{"/live.jsonl": {Path: "/live.jsonl", Size: 12}},
		splitIngest: true,
		hasSessions: true,
	}
	if err := writeManifest(dir, base); err != nil {
		t.Fatal(err)
	}

	// Fast path when ingestLoaded is already true.
	already := Manifest{ingestLoaded: true, Files: map[string]FileState{"/x": {Path: "/x"}}}
	if got, err := hydrateIngestState(dir, already); err != nil || len(got.Files) != 1 {
		t.Fatalf("hydrateIngestState(loaded) = (%d, %v)", len(got.Files), err)
	}

	// MetaForKey without tombstones preserves Touched and Rules.
	resetAllSnapshots()
	liveMeta, ok := MetaForKey(dir, "claude:live")
	if !ok || !slices.Equal(liveMeta.Touched, []string{"cmd/deja/main.go"}) || !slices.Equal(liveMeta.Rules, []string{"run tests with -race"}) {
		t.Fatalf("MetaForKey(live, no tombstones) = (%+v, %v)", liveMeta, ok)
	}

	// readVisibleCoreManifest with tombstones excludes forgotten key and caches slimVisibleOK.
	if err := writeTombstones(map[string]bool{"claude:gone": true}); err != nil {
		t.Fatal(err)
	}
	resetAllSnapshots()
	vis1, err := readVisibleCoreManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, liveOK := vis1.Sessions["claude:live"]; !liveOK {
		t.Fatal("readVisibleCoreManifest dropped live session")
	}
	if _, goneOK := vis1.Sessions["claude:gone"]; goneOK {
		t.Fatal("readVisibleCoreManifest retained tombstoned session")
	}
	vis2, err := readVisibleCoreManifest("")
	if err != nil {
		t.Fatal(err)
	}
	if _, goneOK := vis2.Sessions["claude:gone"]; goneOK {
		t.Fatal("warm readVisibleCoreManifest(\"\") retained tombstoned session")
	}
	norm := normSnapshotDir(dir)
	snapshots.mu.Lock()
	snap := snapshots.byDir[norm]
	warmVis := snap != nil && snap.slimVisibleOK
	snapshots.mu.Unlock()
	if !warmVis {
		t.Fatal("expected slimVisibleOK warm cache after readVisibleCoreManifest")
	}

	// MetaForKey with tombstones preserves live Touched/Rules and hides tombstoned key.
	liveMeta, ok = MetaForKey(dir, "claude:live")
	if !ok || !slices.Equal(liveMeta.Touched, []string{"cmd/deja/main.go"}) || !slices.Equal(liveMeta.Rules, []string{"run tests with -race"}) {
		t.Fatalf("MetaForKey(live, tombstoned) = (%+v, %v)", liveMeta, ok)
	}
	if _, goneOK := MetaForKey(dir, "claude:gone"); goneOK {
		t.Fatal("MetaForKey(gone, tombstoned) = true, want false")
	}

	// hydrateWinningSessions and hydrateMeta fallback when key is absent or sessions.bin unreadable.
	slimM := Manifest{sessionsSlim: true}
	missingMeta := SessionMeta{ID: "ghost", Harness: "claude", Title: "fallback-title"}
	if got := hydrateMeta(dir, slimM, missingMeta); got.Title != "fallback-title" {
		t.Fatalf("hydrateMeta(missing key) = %+v, want fallback-title", got)
	}
	winners := []model.Session{{ID: "ghost", Harness: "claude", Title: "keep-title"}}
	hydrateWinningSessions(dir, slimM, winners)
	if winners[0].Title != "keep-title" {
		t.Fatalf("hydrateWinningSessions(missing key) = %+v", winners[0])
	}
	badDir := t.TempDir()
	if err = os.WriteFile(filepath.Join(badDir, "sessions.bin"), []byte("bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	hydrateWinningSessions(badDir, slimM, winners)
	if winners[0].Title != "keep-title" {
		t.Fatalf("hydrateWinningSessions(corrupt sessions.bin) = %+v", winners[0])
	}
	if got := hydrateMeta(badDir, slimM, missingMeta); got.Title != "fallback-title" {
		t.Fatalf("hydrateMeta(corrupt sessions.bin) = %+v", got)
	}

	// Missing ingest.gob when SplitIngest=true returns os.ErrNotExist.
	if err = os.Remove(filepath.Join(dir, ingestStateFile)); err != nil {
		t.Fatal(err)
	}
	if _, err = readManifestIngest(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("readManifestIngest(missing split ingest.gob) = %v, want ErrNotExist", err)
	}
	if _, err = hydrateIngestState(dir, Manifest{splitIngest: true}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("hydrateIngestState(missing split ingest.gob) = %v, want ErrNotExist", err)
	}

	// Corrupt ingest.gob and export.gob return decode errors.
	if err = os.WriteFile(filepath.Join(dir, ingestStateFile), []byte("not-a-gob"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = readManifestIngest(dir); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("readManifestIngest(corrupt ingest.gob) = %v, want decode error", err)
	}
	if err = writeIngestState(dir, ingestState{}); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, exportStateFile), []byte("not-a-gob"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err = readManifest(dir); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("readManifest(corrupt export.gob) = %v, want decode error", err)
	}
}

func TestSessionsBinKeyLookupCorruptGuards(t *testing.T) {
	sessions := map[string]SessionMeta{
		"claude:a": {ID: "a", Harness: "claude", Project: "p", Ord: 1},
	}
	valid := mustEncodeSessionsBin(t, sessions)
	cases := []struct {
		name   string
		mutate func([]byte) []byte
	}{
		{"bad magic", func(b []byte) []byte { copy(b[0:8], "NOPE0000"); return b }},
		{"bad version", func(b []byte) []byte { binary.LittleEndian.PutUint32(b[8:12], 99); return b }},
		{"dir offset out of bounds", func(b []byte) []byte { binary.LittleEndian.PutUint64(b[16:24], uint64(len(b)+8)); return b }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := t.TempDir()
			if err := os.WriteFile(filepath.Join(d, "sessions.bin"), tc.mutate(bytes.Clone(valid)), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, _, err := readSessionsBinKey(d, "claude:a"); !errors.Is(err, errCorruptIndex) {
				t.Fatalf("readSessionsBinKey(%s) = %v, want errCorruptIndex", tc.name, err)
			}
			if _, err := readSessionsBinKeys(d, []string{"claude:a"}); !errors.Is(err, errCorruptIndex) {
				t.Fatalf("readSessionsBinKeys(%s) = %v, want errCorruptIndex", tc.name, err)
			}
		})
	}
}
