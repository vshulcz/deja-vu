package index

import (
	"bytes"
	"encoding/gob"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"

	"github.com/vshulcz/deja-vu/internal/model"
)

const (
	// ingestStateFile stores per-file ingest tracking maps outside manifest.gob
	// so cold read-only queries and hooks skip decoding them (following #6136).
	ingestStateFile = "ingest.gob"
	// exportStateFile stores sync export watermarks and boundaries outside
	// manifest.gob so ordinary reads and ingest rewrites skip them.
	exportStateFile = "export.gob"
)

type ingestState struct {
	Files       map[string]FileState
	Empty       map[string]gobSessionMeta
	Deferred    map[string]FileState
	IngestFiles map[string]FileIngest
}

type exportState struct {
	ExportWatermarks map[string]int64
	ExportBoundary   map[string][]uint64
}

var (
	ingestSidecarDecodes atomic.Int64
	exportSidecarDecodes atomic.Int64
)

func readIngestState(dir string, core manifestCore) (ingestState, error) {
	var out ingestState
	if err := readGob(filepath.Join(dir, ingestStateFile), &out); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return ingestState{}, err
		}
		if core.SplitIngest {
			return ingestState{}, err
		}
		// Legacy monolithic manifest.gob fallback.
		return ingestState{
			Files:       core.Files,
			Empty:       core.Empty,
			Deferred:    core.Deferred,
			IngestFiles: core.IngestFiles,
		}, nil
	}
	ingestSidecarDecodes.Add(1)
	return out, nil
}

func readExportState(dir string, core manifestCore) (exportState, error) {
	var out exportState
	if err := readGob(filepath.Join(dir, exportStateFile), &out); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return exportState{}, err
		}
		return exportState{
			ExportWatermarks: core.ExportWatermarks,
			ExportBoundary:   core.ExportBoundary,
		}, nil
	}
	exportSidecarDecodes.Add(1)
	return out, nil
}

func writeIngestState(dir string, st ingestState) error {
	return writeGobAtomic(filepath.Join(dir, ingestStateFile), st)
}

func writeExportState(dir string, st exportState) error {
	// Always write export.gob (even when empty) so clearing watermarks or
	// boundaries overwrites stale sidecar data and prevents stageIndexState
	// from resurrecting an older file across directory swaps. Empty clears
	// use writeSealedAtomicStat to avoid adding an extra commit fsync barrier
	// on ordinary builds that have no export state.
	p := filepath.Join(dir, exportStateFile)
	if len(st.ExportWatermarks) == 0 && len(st.ExportBoundary) == 0 {
		var buf bytes.Buffer
		if err := gob.NewEncoder(&buf).Encode(st); err != nil {
			return err
		}
		_, err := writeSealedAtomicStat(p, buf.Bytes())
		return err
	}
	return writeGobAtomic(p, st)
}

func readManifestCore(dir string) (manifestCore, error) {
	if err := ensureVaultUnlocked(dir); err != nil {
		return manifestCore{}, err
	}
	manifestDecodes.Add(1)
	var core manifestCore
	if err := readGob(filepath.Join(dir, "manifest.gob"), &core); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			invalidateManifestCache(dir)
		}
		return manifestCore{}, err
	}
	return core, nil
}

// readManifestIngest loads manifest.gob core plus ingest.gob without decoding
// sessions.bin, export.gob, or imported.gob.
func readManifestIngest(dir string) (Manifest, error) {
	core, err := readManifestCore(dir)
	if err != nil {
		return Manifest{}, err
	}
	ing, err := readIngestState(dir, core)
	if err != nil {
		return Manifest{}, err
	}
	m := manifestFromCore(core, nil)
	m.Files = ing.Files
	m.Empty = fromGobSessionMetaMap(ing.Empty)
	m.Deferred = ing.Deferred
	m.IngestFiles = ing.IngestFiles
	m.ingestLoaded = true
	m.vaultDir = canonicalVaultDir(dir)
	return m, nil
}

// readManifestCoreSessions loads manifest.gob core plus full sessions.bin
// (or legacy sessions.gob) without decoding ingest.gob, export.gob, or
// imported.gob.
func readManifestCoreSessions(dir string) (Manifest, error) {
	core, err := readManifestCore(dir)
	if err != nil {
		return Manifest{}, err
	}
	sessions, err := readSessionsCatalog(dir)
	if err != nil {
		return Manifest{}, err
	}
	m := manifestFromCore(core, sessions)
	m.vaultDir = canonicalVaultDir(dir)
	return m, nil
}

// hydrateIngestState loads ingest.gob (or legacy core maps) onto a manifest
// returned by readManifestCoreOnlyCached / readManifestCached / readVisible*.
func hydrateIngestState(dir string, m Manifest) (Manifest, error) {
	if m.ingestLoaded {
		return m, nil
	}
	core := manifestCore{
		SplitIngest: m.splitIngest,
		Files:       m.Files,
		Empty:       toGobSessionMetaMap(m.Empty),
		Deferred:    m.Deferred,
		IngestFiles: m.IngestFiles,
	}
	ing, err := readIngestState(dir, core)
	if err != nil {
		return Manifest{}, err
	}
	m.Files = ing.Files
	m.Empty = fromGobSessionMetaMap(ing.Empty)
	m.Deferred = ing.Deferred
	m.IngestFiles = ing.IngestFiles
	m.ingestLoaded = true
	return m, nil
}

// readManifestCoreOnlyCached caches only manifest.gob core (no sessions.bin,
// ingest.gob, export.gob, or imported.gob). Callers must not mutate m.
func readManifestCoreOnlyCached(dir string) (Manifest, error) {
	if err := ensureVaultUnlocked(dir); err != nil {
		return Manifest{}, err
	}
	fi, err := os.Stat(filepath.Join(dir, "manifest.gob"))
	if err != nil {
		core, rerr := readManifestCore(dir)
		if rerr != nil {
			return Manifest{}, rerr
		}
		m := manifestFromCore(core, nil)
		m.vaultDir = canonicalVaultDir(dir)
		return m, nil
	}
	norm := normSnapshotDir(dir)
	warmFileIdentity(fi)
	snapshots.mu.Lock()
	snap := snapshots.getOrCreateLocked(norm)
	if snap.coreOK && sameGeneration(snap.coreFI, fi) {
		snapshots.touchLocked(norm)
		m := snap.coreM
		snapshots.mu.Unlock()
		return m, nil
	}
	wantEpoch := snap.epoch
	snapshots.mu.Unlock()
	core, err := readManifestCore(dir)
	if err != nil {
		return Manifest{}, err
	}
	m := manifestFromCore(core, nil)
	m.vaultDir = canonicalVaultDir(dir)
	storeCoreAtEpoch(dir, wantEpoch, fi, m)
	return m, nil
}

// readManifestCoreSessionsCached returns manifest.gob core paired with the
// compact sessions_idx.bin table (falling back to full sessions.bin decode
// when sessions_idx.bin is absent or invalid). It never decodes ingest.gob,
// export.gob, or imported.gob. Callers must not mutate m.
func readManifestCoreSessionsCached(dir string) (Manifest, error) {
	if err := ensureVaultUnlocked(dir); err != nil {
		return Manifest{}, err
	}
	fi, err := os.Stat(filepath.Join(dir, "manifest.gob"))
	if err != nil {
		return readManifestCoreSessions(dir)
	}
	si, err := statSessionsFile(dir)
	if err != nil {
		return readManifestCoreSessions(dir)
	}
	norm := normSnapshotDir(dir)
	warmFileIdentity(fi)
	warmFileIdentity(si)
	var (
		cachedCore Manifest
		haveCore   bool
	)
	snapshots.mu.Lock()
	snap := snapshots.getOrCreateLocked(norm)
	if snap.slimOK && sameGeneration(snap.slimFI, fi) && sameGeneration(snap.slimSessionsFI, si) {
		snapshots.touchLocked(norm)
		m := snap.slimM
		snapshots.mu.Unlock()
		return m, nil
	}
	if snap.coreOK && sameGeneration(snap.coreFI, fi) {
		cachedCore = snap.coreM
		haveCore = true
	}
	wantEpoch := snap.epoch
	snapshots.mu.Unlock()

	var m Manifest
	if haveCore {
		m = cachedCore
		m.Sessions = nil
		m.sessionsSlim = false
	} else {
		core, err := readManifestCore(dir)
		if err != nil {
			return Manifest{}, err
		}
		m = manifestFromCore(core, nil)
		m.vaultDir = canonicalVaultDir(dir)
	}
	slim, _, idxErr := readSessionsIdx(dir)
	isSlim := idxErr == nil
	if idxErr != nil {
		full, catErr := readSessionsCatalog(dir)
		if catErr != nil {
			return Manifest{}, catErr
		}
		slim = full
		m.Sessions = full
		m.sessionsSlim = false
		storeManifestAndSlimAtEpoch(dir, wantEpoch, fi, si, m)
		return m, nil
	}
	m.Sessions = slim
	m.sessionsSlim = isSlim
	storeSlimAtEpoch(dir, wantEpoch, fi, si, m)
	return m, nil
}

// readVisibleCoreManifest is readVisibleManifest backed by sessions_idx.bin
// when available. When full SessionMeta fields are needed for specific winning
// sessions, call hydrateWinningSessions; when needed across the whole corpus,
// call ensureFullSessions.
func readVisibleCoreManifest(dir string) (Manifest, error) {
	if dir == "" {
		dir = DefaultDir()
	}
	raw, err := readManifestCoreSessionsCached(dir)
	if err != nil {
		return Manifest{}, err
	}
	gfi, _ := os.Stat(tombstonePath())
	mfi, _ := os.Stat(tombstoneMirrorPath(dir))
	if gfi == nil && mfi == nil {
		return raw, nil
	}
	warmFileIdentity(gfi)
	warmFileIdentity(mfi)
	norm := normSnapshotDir(dir)
	var wantEpoch uint64
	if norm != "" {
		snapshots.mu.Lock()
		if snap := snapshots.byDir[norm]; snap != nil && snap.slimOK && sameTable(snap.slimM.Sessions, raw.Sessions) {
			if snap.slimVisibleOK && sameGeneration(snap.slimTombGlobalFI, gfi) && sameGeneration(snap.slimTombMirrorFI, mfi) {
				vis := snap.slimVisibleM
				snapshots.touchLocked(norm)
				snapshots.mu.Unlock()
				return vis, nil
			}
			wantEpoch = snap.epoch
		}
		snapshots.mu.Unlock()
	}
	vis := withoutTombstonedSessions(dir, raw)
	if norm != "" && wantEpoch != 0 {
		gfi2, _ := os.Stat(tombstonePath())
		mfi2, _ := os.Stat(tombstoneMirrorPath(dir))
		warmFileIdentity(gfi2)
		warmFileIdentity(mfi2)
		if sameGeneration(gfi, gfi2) && sameGeneration(mfi, mfi2) {
			snapshots.mu.Lock()
			if snap := snapshots.byDir[norm]; snap != nil && snap.epoch == wantEpoch && snap.slimOK && sameTable(snap.slimM.Sessions, raw.Sessions) {
				snap.slimTombGlobalFI = gfi
				snap.slimTombMirrorFI = mfi
				snap.slimVisibleM = vis
				if sameTable(vis.Sessions, raw.Sessions) {
					snap.slimVisibleViews = snap.slimViews
				} else {
					snap.slimVisibleViews = &metaViews{sessions: vis.Sessions}
				}
				snap.slimVisibleOK = true
				snapshots.touchLocked(norm)
			}
			snapshots.mu.Unlock()
		}
	}
	return vis, nil
}

// ensureFullSessions upgrades a slim manifest to the cached full manifest.
func ensureFullSessions(dir string, m Manifest) (Manifest, error) {
	if !m.sessionsSlim {
		return m, nil
	}
	return readVisibleManifest(dir)
}

// hydrateWinningSessions populates full SessionMeta fields (Title, Touched,
// Settled, Model, Tokens, ToolCalls, Rules, etc.) on only the returned winning
// sessions using the sorted sessions.bin directory. It is a no-op when m
// already holds full SessionMeta rows.
func hydrateWinningSessions(dir string, m Manifest, ss []model.Session) {
	if !m.sessionsSlim || len(ss) == 0 {
		return
	}
	keys := make([]string, len(ss))
	for i := range ss {
		keys[i] = ss[i].Key()
	}
	full, err := readSessionsBinKeys(dir, keys)
	if err != nil {
		return
	}
	for i := range ss {
		meta, ok := full[ss[i].Key()]
		if !ok {
			continue
		}
		hydrated := sessionFromMeta(meta)
		hydrated.Messages = ss[i].Messages
		hydrated.Held = ss[i].Held
		ss[i] = hydrated
	}
}

func hydrateMeta(dir string, m Manifest, meta SessionMeta) SessionMeta {
	if !m.sessionsSlim {
		return meta
	}
	if full, ok, err := readSessionsBinKey(dir, meta.Key()); err == nil && ok {
		return full
	}
	return meta
}

func hydrateMetas(dir string, m Manifest, metas []SessionMeta) []SessionMeta {
	if !m.sessionsSlim || len(metas) == 0 {
		return metas
	}
	keys := make([]string, len(metas))
	for i := range metas {
		keys[i] = metas[i].Key()
	}
	full, err := readSessionsBinKeys(dir, keys)
	if err != nil {
		return metas
	}
	out := make([]SessionMeta, len(metas))
	for i, meta := range metas {
		if f, ok := full[meta.Key()]; ok {
			out[i] = f
		} else {
			out[i] = meta
		}
	}
	return out
}

// HasImportedOrigins reports whether any indexed session carries an OrigID,
// checking the sessions_idx.bin header without decoding sessions.bin when the
// sidecar is present.
func HasImportedOrigins(dir string) bool {
	if dir == "" {
		dir = DefaultDir()
	}
	if ensureVaultUnlocked(dir) != nil {
		return false
	}
	if _, flags, err := readSessionsIdxHeader(dir); err == nil {
		return flags&sessionsIdxFlagHasOrigID != 0
	}
	m, err := readVisibleManifest(dir)
	if err != nil {
		return false
	}
	for _, meta := range m.Sessions {
		if meta.OrigID != "" {
			return true
		}
	}
	return false
}

// hasSessionRevokes reports whether any indexed session carries Revokes,
// checking the sessions_idx.bin header without decoding sessions.bin when the
// sidecar is present.
func hasSessionRevokes(dir string) bool {
	if _, flags, err := readSessionsIdxHeader(dir); err == nil {
		return flags&sessionsIdxFlagHasRevokes != 0
	}
	return true
}
