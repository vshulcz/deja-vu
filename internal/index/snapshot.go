package index

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
)

// maxCachedSnapshots bounds how many distinct index directories stay warm in memory.
const maxCachedSnapshots = 4

// indexSnapshot holds all cached manifest and derived state for one index
// directory at a single monotonic epoch.
type indexSnapshot struct {
	epoch uint64

	fi           os.FileInfo
	sessions     os.FileInfo
	m            Manifest
	manifestOK   bool
	views        *metaViews
	tombGlobalFI os.FileInfo
	tombMirrorFI os.FileInfo
	visibleOK    bool
	visibleM     Manifest
	visibleViews *metaViews

	coreFI os.FileInfo
	coreM  Manifest
	coreOK bool

	slimFI           os.FileInfo
	slimSessionsFI   os.FileInfo
	slimM            Manifest
	slimOK           bool
	slimViews        *metaViews
	slimTombGlobalFI os.FileInfo
	slimTombMirrorFI os.FileInfo
	slimVisibleOK    bool
	slimVisibleM     Manifest
	slimVisibleViews *metaViews

	catalogSig string
	catalogIdx *tokenIndex
	catalogOK  bool

	byPath map[string]*cachedBucketDir

	cooccurStat os.FileInfo
	cooccurMap  map[string][]string

	fixesFI    os.FileInfo
	fixesPairs []FixPair
	fixesOK    bool

	sessionFactsFI os.FileInfo
	sessionFacts   map[string]SessionFact
	sessionFactsOK bool

	commandsFI os.FileInfo
	commands   []CommandUse
	commandsOK bool

	fileCountTarget string
	fileCountMtime  int64
	fileCount       int
	fileCountOK     bool
}

func (s *indexSnapshot) clearDerived() {
	s.catalogSig, s.catalogIdx, s.catalogOK = "", nil, false
	s.byPath = nil
	s.cooccurStat, s.cooccurMap = nil, nil
	s.fixesFI, s.fixesPairs, s.fixesOK = nil, nil, false
	s.sessionFactsFI, s.sessionFacts, s.sessionFactsOK = nil, nil, false
	s.commandsFI, s.commands, s.commandsOK = nil, nil, false
	s.fileCountTarget, s.fileCountMtime, s.fileCount, s.fileCountOK = "", 0, 0, false
	s.tombGlobalFI, s.tombMirrorFI = nil, nil
	s.visibleM, s.visibleOK, s.visibleViews = Manifest{}, false, nil
	s.slimTombGlobalFI, s.slimTombMirrorFI = nil, nil
	s.slimVisibleM, s.slimVisibleOK, s.slimVisibleViews = Manifest{}, false, nil
}

func (s *indexSnapshot) clearAll() {
	s.fi, s.sessions, s.m, s.manifestOK, s.views = nil, nil, Manifest{}, false, nil
	s.coreFI, s.coreM, s.coreOK = nil, Manifest{}, false
	s.slimFI, s.slimSessionsFI, s.slimM, s.slimOK, s.slimViews = nil, nil, Manifest{}, false, nil
	s.clearDerived()
}

func (s *indexSnapshot) hasDerived() bool {
	return s.catalogOK ||
		len(s.byPath) > 0 ||
		s.cooccurStat != nil ||
		s.cooccurMap != nil ||
		s.fixesOK ||
		s.sessionFactsOK ||
		s.commandsOK ||
		s.fileCountOK ||
		s.visibleOK ||
		s.slimVisibleOK
}

// snapshotStore manages per-directory indexSnapshot entries and monotonic epochs.
type snapshotStore struct {
	mu    sync.Mutex
	seq   uint64
	order []string
	byDir map[string]*indexSnapshot
}

// snapshots is the unified per-directory cache store for internal/index.
var snapshots = snapshotStore{byDir: map[string]*indexSnapshot{}}

func normSnapshotDir(dir string) string {
	if dir == "" {
		return ""
	}
	return filepath.Clean(dir)
}

func indexDirForBucketsPath(p string) (indexDir, target string) {
	clean := normSnapshotDir(p)
	if clean == "" {
		return "", ""
	}
	if filepath.Base(clean) == "buckets" {
		return filepath.Dir(clean), clean
	}
	return clean, clean
}

func (s *snapshotStore) nextEpochLocked() uint64 {
	s.seq++
	return s.seq
}

func (s *snapshotStore) touchLocked(norm string) {
	if norm == "" {
		return
	}
	for i, d := range s.order {
		if d == norm {
			if i == len(s.order)-1 {
				return
			}
			copy(s.order[i:], s.order[i+1:])
			s.order[len(s.order)-1] = norm
			return
		}
	}
	s.order = append(s.order, norm)
	for len(s.order) > maxCachedSnapshots {
		oldest := s.order[0]
		s.order = s.order[1:]
		delete(s.byDir, oldest)
	}
}

func (s *snapshotStore) getOrCreateLocked(norm string) *indexSnapshot {
	if norm == "" {
		return &indexSnapshot{epoch: s.nextEpochLocked()}
	}
	if snap := s.byDir[norm]; snap != nil {
		return snap
	}
	snap := &indexSnapshot{epoch: s.nextEpochLocked()}
	s.byDir[norm] = snap
	s.touchLocked(norm)
	return snap
}

func snapshotEpoch(dir string) uint64 {
	norm := normSnapshotDir(dir)
	if norm == "" {
		return 0
	}
	snapshots.mu.Lock()
	defer snapshots.mu.Unlock()
	snap := snapshots.byDir[norm]
	if snap == nil {
		return 0
	}
	return snap.epoch
}

func ensureSnapshotEpoch(dir string) uint64 {
	norm := normSnapshotDir(dir)
	if norm == "" {
		return 0
	}
	snapshots.mu.Lock()
	defer snapshots.mu.Unlock()
	return snapshots.getOrCreateLocked(norm).epoch
}

func invalidateSnapshot(dir string) {
	norm := normSnapshotDir(dir)
	if norm == "" {
		return
	}
	snapshots.mu.Lock()
	snap := snapshots.getOrCreateLocked(norm)
	snap.clearAll()
	snap.epoch = snapshots.nextEpochLocked()
	snapshots.touchLocked(norm)
	snapshots.mu.Unlock()
	clearReadOnlyBatch()
	invalidateExperienceMemo(norm)
}

func invalidateDerivedSnapshot(dir string) {
	norm := normSnapshotDir(dir)
	if norm == "" {
		return
	}
	snapshots.mu.Lock()
	snap := snapshots.getOrCreateLocked(norm)
	snap.clearDerived()
	snap.epoch = snapshots.nextEpochLocked()
	snapshots.touchLocked(norm)
	snapshots.mu.Unlock()
	clearReadOnlyBatch()
	invalidateExperienceMemo(norm)
}

func moveSnapshot(tmp, dir string) {
	defer clearReadOnlyBatch()
	src := normSnapshotDir(tmp)
	dst := normSnapshotDir(dir)
	snapshots.mu.Lock()
	defer snapshots.mu.Unlock()
	var srcSnap *indexSnapshot
	if src != "" {
		srcSnap = snapshots.byDir[src]
		delete(snapshots.byDir, src)
		if i := slices.Index(snapshots.order, src); i >= 0 {
			snapshots.order = slices.Delete(snapshots.order, i, i+1)
		}
	}
	if dst == "" {
		return
	}
	dstSnap := snapshots.getOrCreateLocked(dst)
	dstSnap.clearAll()
	if srcSnap != nil && srcSnap.manifestOK {
		dstSnap.fi = srcSnap.fi
		dstSnap.sessions = srcSnap.sessions
		dstSnap.m = srcSnap.m
		dstSnap.manifestOK = true
		dstSnap.views = srcSnap.views
	}
	if srcSnap != nil && srcSnap.coreOK {
		dstSnap.coreFI = srcSnap.coreFI
		dstSnap.coreM = srcSnap.coreM
		dstSnap.coreOK = true
	}
	if srcSnap != nil && srcSnap.slimOK {
		dstSnap.slimFI = srcSnap.slimFI
		dstSnap.slimSessionsFI = srcSnap.slimSessionsFI
		dstSnap.slimM = srcSnap.slimM
		dstSnap.slimOK = true
		dstSnap.slimViews = srcSnap.slimViews
	}
	dstSnap.epoch = snapshots.nextEpochLocked()
	snapshots.touchLocked(dst)
}

func invalidateFixesFor(dir string) {
	norm := normSnapshotDir(dir)
	if norm == "" {
		return
	}
	snapshots.mu.Lock()
	snap := snapshots.getOrCreateLocked(norm)
	snap.fixesFI, snap.fixesPairs, snap.fixesOK = nil, nil, false
	snap.epoch = snapshots.nextEpochLocked()
	snapshots.touchLocked(norm)
	snapshots.mu.Unlock()
}

func invalidateAllFixes() {
	snapshots.mu.Lock()
	for _, snap := range snapshots.byDir {
		snap.fixesFI, snap.fixesPairs, snap.fixesOK = nil, nil, false
		snap.epoch = snapshots.nextEpochLocked()
	}
	snapshots.mu.Unlock()
}

func resetAllSnapshots() {
	snapshots.mu.Lock()
	snapshots.order = nil
	snapshots.byDir = map[string]*indexSnapshot{}
	snapshots.mu.Unlock()
	clearReadOnlyBatch()
	invalidateExperienceMemo("")
}

// ReleaseCaches rests the freshness keeper until the next query and drops
// this process's snapshot store: manifests, session tables and views, token
// catalogs, bucket directories, co-occurrence, fix pairs and file counts.
// Reads after release start from disk as on the first call. Running readers
// keep the references they hold, but a load publishing against a dropped
// snapshot's epoch cannot cache its result.
func ReleaseCaches() {
	if k := keeper.Load(); k != nil {
		k.checkMu.Lock()
		defer k.checkMu.Unlock()
		k.queried.Store(keepReleased)
	}
	resetAllSnapshots()
}

func resetAllSnapshotsForTest() {
	resetAllSnapshots()
}

func cachedViewsFor(m Manifest) *metaViews {
	snapshots.mu.Lock()
	for _, d := range slices.Backward(snapshots.order) {
		snap := snapshots.byDir[d]
		if snap == nil {
			continue
		}
		if snap.manifestOK {
			if snap.views != nil && sameTable(snap.views.sessions, m.Sessions) {
				v := snap.views
				snapshots.mu.Unlock()
				return v
			}
			if snap.visibleOK && snap.visibleViews != nil && sameTable(snap.visibleViews.sessions, m.Sessions) {
				v := snap.visibleViews
				snapshots.mu.Unlock()
				return v
			}
		}
		if snap.slimOK {
			if snap.slimViews != nil && sameTable(snap.slimViews.sessions, m.Sessions) {
				v := snap.slimViews
				snapshots.mu.Unlock()
				return v
			}
			if snap.slimVisibleOK && snap.slimVisibleViews != nil && sameTable(snap.slimVisibleViews.sessions, m.Sessions) {
				v := snap.slimVisibleViews
				snapshots.mu.Unlock()
				return v
			}
		}
	}
	snapshots.mu.Unlock()
	return &metaViews{sessions: m.Sessions}
}

func invalidateTombstoneSnapshots() {
	snapshots.mu.Lock()
	for _, snap := range snapshots.byDir {
		if snap == nil {
			continue
		}
		snap.tombGlobalFI, snap.tombMirrorFI = nil, nil
		snap.visibleM, snap.visibleOK, snap.visibleViews = Manifest{}, false, nil
		snap.slimTombGlobalFI, snap.slimTombMirrorFI = nil, nil
		snap.slimVisibleM, snap.slimVisibleOK, snap.slimVisibleViews = Manifest{}, false, nil
		snap.fixesFI, snap.fixesPairs, snap.fixesOK = nil, nil, false
	}
	snapshots.mu.Unlock()
}

// cachedBucketDirs is the bucket directories a lookup in dir would find in
// memory: the ones read on their own, and the catalog's.
func cachedBucketDirs(dir string) map[string]*cachedBucketDir {
	norm := normSnapshotDir(dir)
	if norm == "" {
		return nil
	}
	snapshots.mu.Lock()
	defer snapshots.mu.Unlock()
	snap := snapshots.byDir[norm]
	if snap == nil {
		return nil
	}
	var out map[string]*cachedBucketDir
	if snap.catalogOK && len(snap.catalogIdx.dirOf) > 0 {
		out = maps.Clone(snap.catalogIdx.dirOf)
	}
	if len(snap.byPath) > 0 {
		if out == nil {
			out = make(map[string]*cachedBucketDir, len(snap.byPath))
		}
		maps.Copy(out, snap.byPath)
	}
	return out
}

func snapshotBucketDir(dir, p string) *cachedBucketDir {
	norm := normSnapshotDir(dir)
	if norm == "" {
		return nil
	}
	snapshots.mu.Lock()
	defer snapshots.mu.Unlock()
	snap := snapshots.byDir[norm]
	if snap == nil {
		return nil
	}
	if d := snap.byPath[p]; d != nil {
		return d
	}
	if snap.catalogOK && snap.catalogIdx != nil {
		return snap.catalogIdx.dirOf[p]
	}
	return nil
}

// warmFileIdentity resolves lazy OS file identity outside snapshots.mu so
// os.SameFile comparisons under the lock never issue syscalls (on Windows,
// os.Stat defers CreateFileW until the first os.SameFile call).
func warmFileIdentity(fi os.FileInfo) {
	if fi != nil {
		_ = os.SameFile(fi, fi)
	}
}

func storeManifestAtEpoch(dir string, wantEpoch uint64, fi, si os.FileInfo, m Manifest) bool {
	norm := normSnapshotDir(dir)
	if norm == "" {
		return false
	}
	warmFileIdentity(fi)
	warmFileIdentity(si)
	snapshots.mu.Lock()
	defer snapshots.mu.Unlock()
	snap := snapshots.byDir[norm]
	if snap == nil || snap.epoch != wantEpoch {
		return false
	}
	if snap.manifestOK && (!sameGeneration(snap.fi, fi) || !sameGeneration(snap.sessions, si)) {
		snap.clearDerived()
		snap.epoch = snapshots.nextEpochLocked()
	}
	snap.fi, snap.sessions = fi, si
	snap.m, snap.manifestOK = m, true
	snap.views = &metaViews{sessions: m.Sessions}
	coreOnly := m
	coreOnly.Sessions = nil
	coreOnly.sessionsSlim = false
	snap.coreFI, snap.coreM, snap.coreOK = fi, coreOnly, true
	snap.tombGlobalFI, snap.tombMirrorFI = nil, nil
	snap.visibleM, snap.visibleOK, snap.visibleViews = Manifest{}, false, nil
	snapshots.touchLocked(norm)
	return true
}

func storeCoreAtEpoch(dir string, wantEpoch uint64, fi os.FileInfo, m Manifest) bool {
	norm := normSnapshotDir(dir)
	if norm == "" {
		return false
	}
	warmFileIdentity(fi)
	snapshots.mu.Lock()
	defer snapshots.mu.Unlock()
	snap := snapshots.byDir[norm]
	if snap == nil || snap.epoch != wantEpoch {
		return false
	}
	snap.coreFI, snap.coreM, snap.coreOK = fi, m, true
	snapshots.touchLocked(norm)
	return true
}

func storeSlimAtEpoch(dir string, wantEpoch uint64, fi, si os.FileInfo, m Manifest) bool {
	norm := normSnapshotDir(dir)
	if norm == "" {
		return false
	}
	warmFileIdentity(fi)
	warmFileIdentity(si)
	snapshots.mu.Lock()
	defer snapshots.mu.Unlock()
	snap := snapshots.byDir[norm]
	if snap == nil || snap.epoch != wantEpoch {
		return false
	}
	if snap.slimOK && (!sameGeneration(snap.slimFI, fi) || !sameGeneration(snap.slimSessionsFI, si)) {
		snap.clearDerived()
		snap.epoch = snapshots.nextEpochLocked()
	}
	snap.slimFI, snap.slimSessionsFI = fi, si
	snap.slimM, snap.slimOK = m, true
	snap.slimViews = &metaViews{sessions: m.Sessions}
	coreOnly := m
	coreOnly.Sessions = nil
	coreOnly.sessionsSlim = false
	snap.coreFI, snap.coreM, snap.coreOK = fi, coreOnly, true
	snap.slimTombGlobalFI, snap.slimTombMirrorFI = nil, nil
	snap.slimVisibleM, snap.slimVisibleOK, snap.slimVisibleViews = Manifest{}, false, nil
	snapshots.touchLocked(norm)
	return true
}

// storeManifestAndSlimAtEpoch stores a full-session fallback manifest into both
// the full and slim snapshot slots under one lock acquisition so a generation
// bump does not invalidate wantEpoch between the two stores.
func storeManifestAndSlimAtEpoch(dir string, wantEpoch uint64, fi, si os.FileInfo, m Manifest) bool {
	norm := normSnapshotDir(dir)
	if norm == "" {
		return false
	}
	warmFileIdentity(fi)
	warmFileIdentity(si)
	snapshots.mu.Lock()
	defer snapshots.mu.Unlock()
	snap := snapshots.byDir[norm]
	if snap == nil || snap.epoch != wantEpoch {
		return false
	}
	if (snap.manifestOK && (!sameGeneration(snap.fi, fi) || !sameGeneration(snap.sessions, si))) ||
		(snap.slimOK && (!sameGeneration(snap.slimFI, fi) || !sameGeneration(snap.slimSessionsFI, si))) {
		snap.clearDerived()
		snap.epoch = snapshots.nextEpochLocked()
	}
	views := &metaViews{sessions: m.Sessions}
	snap.fi, snap.sessions = fi, si
	snap.m, snap.manifestOK = m, true
	snap.views = views
	snap.slimFI, snap.slimSessionsFI = fi, si
	snap.slimM, snap.slimOK = m, true
	snap.slimViews = views
	coreOnly := m
	coreOnly.Sessions = nil
	coreOnly.sessionsSlim = false
	snap.coreFI, snap.coreM, snap.coreOK = fi, coreOnly, true
	snap.tombGlobalFI, snap.tombMirrorFI = nil, nil
	snap.visibleM, snap.visibleOK, snap.visibleViews = Manifest{}, false, nil
	snap.slimTombGlobalFI, snap.slimTombMirrorFI = nil, nil
	snap.slimVisibleM, snap.slimVisibleOK, snap.slimVisibleViews = Manifest{}, false, nil
	snapshots.touchLocked(norm)
	return true
}

func storeCatalogAtEpoch(dir string, wantEpoch uint64, sig string, idx *tokenIndex) bool {
	norm := normSnapshotDir(dir)
	if norm == "" {
		return false
	}
	for _, d := range idx.dirs {
		warmFileIdentity(d.dir.stat)
	}
	snapshots.mu.Lock()
	defer snapshots.mu.Unlock()
	snap := snapshots.byDir[norm]
	if snap == nil || snap.epoch != wantEpoch {
		return false
	}
	snap.catalogSig, snap.catalogIdx, snap.catalogOK = sig, idx, true
	// A directory the catalog holds is looked up there from now on
	// (bucketDirOf); the copy read on its own goes.
	for p, d := range snap.byPath {
		if c := idx.dirOf[p]; c != nil && sameFileVersion(c.stat, d.stat) {
			delete(snap.byPath, p)
		}
	}
	snapshots.touchLocked(norm)
	return true
}

const maxCachedBucketDirs = 96

func storeBucketDirAtEpoch(dir string, wantEpoch uint64, p string, d *cachedBucketDir) bool {
	norm := normSnapshotDir(dir)
	if norm == "" {
		return false
	}
	if d != nil {
		warmFileIdentity(d.stat)
	}
	snapshots.mu.Lock()
	defer snapshots.mu.Unlock()
	snap := snapshots.byDir[norm]
	if snap == nil || snap.epoch != wantEpoch {
		return false
	}
	if snap.byPath == nil {
		snap.byPath = map[string]*cachedBucketDir{}
	}
	if _, exists := snap.byPath[p]; !exists {
		for len(snap.byPath) >= maxCachedBucketDirs {
			for k := range snap.byPath {
				delete(snap.byPath, k)
				break
			}
		}
	}
	snap.byPath[p] = d
	snapshots.touchLocked(norm)
	return true
}

func storeCooccurAtEpoch(dir string, wantEpoch uint64, fi os.FileInfo, m map[string][]string) bool {
	norm := normSnapshotDir(dir)
	if norm == "" {
		return false
	}
	warmFileIdentity(fi)
	snapshots.mu.Lock()
	defer snapshots.mu.Unlock()
	snap := snapshots.byDir[norm]
	if snap == nil || snap.epoch != wantEpoch {
		return false
	}
	snap.cooccurStat, snap.cooccurMap = fi, m
	snapshots.touchLocked(norm)
	return true
}

func storeFixesAtEpoch(dir string, wantEpoch uint64, fi os.FileInfo, pairs []FixPair) bool {
	norm := normSnapshotDir(dir)
	if norm == "" {
		return false
	}
	warmFileIdentity(fi)
	snapshots.mu.Lock()
	defer snapshots.mu.Unlock()
	snap := snapshots.byDir[norm]
	if snap == nil || snap.epoch != wantEpoch {
		return false
	}
	snap.fixesFI, snap.fixesPairs, snap.fixesOK = fi, pairs, true
	snapshots.touchLocked(norm)
	return true
}

func storeSessionFactsAtEpoch(dir string, wantEpoch uint64, fi os.FileInfo, facts map[string]SessionFact) bool {
	norm := normSnapshotDir(dir)
	if norm == "" {
		return false
	}
	warmFileIdentity(fi)
	snapshots.mu.Lock()
	defer snapshots.mu.Unlock()
	snap := snapshots.byDir[norm]
	if snap == nil || snap.epoch != wantEpoch {
		return false
	}
	snap.sessionFactsFI, snap.sessionFacts, snap.sessionFactsOK = fi, facts, true
	snapshots.touchLocked(norm)
	return true
}

func storeCommandsAtEpoch(dir string, wantEpoch uint64, fi os.FileInfo, cmds []CommandUse) bool {
	norm := normSnapshotDir(dir)
	if norm == "" {
		return false
	}
	warmFileIdentity(fi)
	snapshots.mu.Lock()
	defer snapshots.mu.Unlock()
	snap := snapshots.byDir[norm]
	if snap == nil || snap.epoch != wantEpoch {
		return false
	}
	snap.commandsFI, snap.commands, snap.commandsOK = fi, cmds, true
	snapshots.touchLocked(norm)
	return true
}

func storeBucketFileCountAtEpoch(dir string, wantEpoch uint64, target string, mtime int64, n int) bool {
	norm := normSnapshotDir(dir)
	if norm == "" {
		return false
	}
	snapshots.mu.Lock()
	defer snapshots.mu.Unlock()
	snap := snapshots.byDir[norm]
	if snap == nil || snap.epoch != wantEpoch {
		return false
	}
	snap.fileCountTarget, snap.fileCountMtime, snap.fileCount, snap.fileCountOK = target, mtime, n, true
	snapshots.touchLocked(norm)
	return true
}
