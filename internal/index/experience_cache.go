package index

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
)

var (
	experienceWriteMu      sync.Mutex
	experienceRecordScans  atomic.Int64
	experienceRegexEvals   atomic.Int64
	experienceGlossRedacts atomic.Int64
)

var experienceMemo struct {
	mu             sync.Mutex
	dir            string
	generation     string
	recordsSize    int64
	sidecarExists  bool
	sidecarSize    int64
	sidecarModNano int64
	sessionLen     int
	cache          experienceSidecar
}

var (
	experienceMineHookMu sync.RWMutex
	experienceMineHook   func(key string)
)

func setExperienceMineHook(fn func(string)) func() {
	experienceMineHookMu.Lock()
	prev := experienceMineHook
	experienceMineHook = fn
	experienceMineHookMu.Unlock()
	return func() {
		experienceMineHookMu.Lock()
		experienceMineHook = prev
		experienceMineHookMu.Unlock()
	}
}

func callExperienceMineHook(key string) {
	experienceMineHookMu.RLock()
	fn := experienceMineHook
	experienceMineHookMu.RUnlock()
	if fn != nil {
		fn(key)
	}
}

func extractDirtyExperienceSessions(dir string, m Manifest, dirty map[string]bool, nextSessions map[string]experienceSessionCache) bool {
	if len(dirty) == 0 {
		return true
	}
	atomic.AddInt64(&recordLogScans, 1)
	experienceRecordScans.Add(1)
	tbl := tablesFromManifest(m)
	f, openErr := openRecordFile(filepath.Join(dir, "records.bin"), tbl)
	if openErr != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	fi, fiErr := f.Stat()
	if fiErr != nil {
		return false
	}

	byKey := make(map[string][]int64, len(dirty))
	var start int64
	if ro, roErr := readRecordOffsetsFor(dir, f, dirty); roErr == nil {
		if ro.byKey != nil {
			byKey = ro.byKey
		}
		start = ro.covered
	}
	if start < fi.Size() {
		if _, scanErr := scanRecordOffsets(f, tbl, start, fi.Size(), byKey); scanErr != nil &&
			!errors.Is(scanErr, io.EOF) &&
			!errors.Is(scanErr, io.ErrUnexpectedEOF) &&
			!errors.Is(scanErr, errShortRecord) {
			return false
		}
	}

	spans := make([]remineSpan, 0, len(dirty))
	for k := range dirty {
		offs := slices.DeleteFunc(byKey[k], tbl.isDead)
		if len(offs) == 0 {
			continue
		}
		slices.Sort(offs)
		offs = windowExpOffsets(offs)
		spans = append(spans, remineSpan{key: k, offs: offs})
	}
	slices.SortFunc(spans, func(a, b remineSpan) int {
		return cmp.Or(cmp.Compare(a.offs[0], b.offs[0]), cmp.Compare(a.key, b.key))
	})

	extracted := make([]experienceSessionCache, len(spans))
	var readFailed atomic.Bool
	parallelForRanked(len(spans), func(i int) {
		if readFailed.Load() {
			return
		}
		sp := spans[i]
		meta := m.Sessions[sp.key]
		s := sessionFromMeta(meta)
		if recErr := eachRecordAt(f, sp.offs, tbl, func(r Record) {
			if r.Key != sp.key || foreignPath(r.SourcePath, meta) {
				return
			}
			s.Messages = append(s.Messages, model.Message{Role: r.Role, Text: r.Text, Time: r.Time, Branch: r.Branch})
		}); recErr != nil {
			readFailed.Store(true)
			return
		}
		callExperienceMineHook(sp.key)
		extracted[i] = extractSessionExperience(meta, s)
		spans[i].offs = nil
	})
	if readFailed.Load() {
		return false
	}

	done := make(map[string]bool, len(spans))
	for i, sp := range spans {
		nextSessions[sp.key] = extracted[i]
		done[sp.key] = true
	}
	for k := range dirty {
		if done[k] {
			continue
		}
		meta := m.Sessions[k]
		callExperienceMineHook(k)
		nextSessions[k] = extractSessionExperience(meta, sessionFromMeta(meta))
	}
	return true
}

func invalidateExperienceMemo(dir string) {
	experienceMemo.mu.Lock()
	if dir == "" || experienceMemo.dir == dir {
		experienceMemo.dir = ""
		experienceMemo.cache = experienceSidecar{}
	}
	experienceMemo.mu.Unlock()
}

func statSidecar(path string) (exists bool, size, modNano int64) {
	fi, err := os.Stat(path)
	if err != nil {
		return false, 0, 0
	}
	return true, fi.Size(), fi.ModTime().UnixNano()
}

func sessionIgnoredOrDeja(pol policy.Policy, excluded map[string]bool, meta SessionMeta) bool {
	return meta.Harness == "deja" || metaIgnoredOrExcluded(pol, excluded, meta)
}

func sessionCacheMatchesStamp(c experienceSessionCache, meta SessionMeta) bool {
	return c.UpdatedNano == meta.Updated.UnixNano() && c.Words == meta.Words && c.Path == meta.Path
}

func cacheSatisfiesExperienceQuery(cache experienceSidecar, m Manifest, projects []string, pol policy.Policy, excluded map[string]bool) bool {
	if cache.Sessions == nil {
		return false
	}
	if len(projects) == 0 && !cache.Complete {
		return false
	}
	for k, meta := range m.Sessions {
		skip := sessionIgnoredOrDeja(pol, excluded, meta)
		c, ok := cache.Sessions[k]
		if skip {
			if ok && !c.Skipped {
				return false
			}
			if len(projects) == 0 && !ok {
				return false
			}
			continue
		}
		if len(projects) > 0 && !projectMatchesAny(meta.Project, meta.Path, projects) {
			continue
		}
		if !ok || c.Skipped || !sessionCacheMatchesStamp(c, meta) {
			return false
		}
	}
	return true
}

func isCompleteExperienceCache(sessions map[string]experienceSessionCache, metas map[string]SessionMeta, pol policy.Policy, excluded map[string]bool) bool {
	for k, meta := range metas {
		c, ok := sessions[k]
		if sessionIgnoredOrDeja(pol, excluded, meta) {
			if !ok || !c.Skipped {
				return false
			}
			continue
		}
		if !ok || c.Skipped || !sessionCacheMatchesStamp(c, meta) {
			return false
		}
	}
	return true
}

func lookupExperienceMemo(dir string, m Manifest, projects []string, pol policy.Policy, excluded map[string]bool, persist, scExists bool, scSize, scMod int64) (experienceSidecar, bool) {
	if persist && !scExists {
		return experienceSidecar{}, false
	}
	experienceMemo.mu.Lock()
	defer experienceMemo.mu.Unlock()
	if experienceMemo.dir != dir ||
		experienceMemo.generation != m.Generation ||
		experienceMemo.recordsSize != m.RecordsSize ||
		experienceMemo.sessionLen != len(m.Sessions) ||
		experienceMemo.sidecarExists != scExists ||
		(scExists && (experienceMemo.sidecarSize != scSize || experienceMemo.sidecarModNano != scMod)) {
		return experienceSidecar{}, false
	}
	if !cacheSatisfiesExperienceQuery(experienceMemo.cache, m, projects, pol, excluded) {
		return experienceSidecar{}, false
	}
	return experienceMemo.cache, true
}

func reusableMemoSessions(dir string, m Manifest, scExists bool, scSize, scMod int64) map[string]experienceSessionCache {
	experienceMemo.mu.Lock()
	defer experienceMemo.mu.Unlock()
	if experienceMemo.dir != dir ||
		experienceMemo.generation != m.Generation ||
		experienceMemo.recordsSize != m.RecordsSize ||
		experienceMemo.sidecarExists != scExists ||
		(scExists && (experienceMemo.sidecarSize != scSize || experienceMemo.sidecarModNano != scMod)) {
		return nil
	}
	return experienceMemo.cache.Sessions
}

func storeExperienceMemo(dir string, m Manifest, scExists bool, scSize, scMod int64, cache experienceSidecar) {
	experienceMemo.mu.Lock()
	experienceMemo.dir = dir
	experienceMemo.generation = m.Generation
	experienceMemo.recordsSize = m.RecordsSize
	experienceMemo.sidecarExists = scExists
	experienceMemo.sidecarSize = scSize
	experienceMemo.sidecarModNano = scMod
	experienceMemo.sessionLen = len(m.Sessions)
	experienceMemo.cache = cache
	experienceMemo.mu.Unlock()
}

func experienceLogPrefixIs(recordsPath string, size int64, fp []byte) bool {
	if len(fp) != sha256.Size {
		return false
	}
	var want [sha256.Size]byte
	copy(want[:], fp)
	return logPrefixIs(recordsPath, size, want)
}

func readExperienceSidecarState(sidecarPath, recordsPath string, m Manifest, recSize int64) (disk experienceSidecar, diskReusable, diskFresh bool) {
	disk, err := readExperienceSidecar(sidecarPath, nil)
	if err != nil || disk.Version != experienceSidecarVersion || disk.Sessions == nil {
		return experienceSidecar{}, false, false
	}
	if disk.Generation != m.Generation || recSize < disk.RecordsSize {
		return disk, false, false
	}
	if disk.RecordsSize > 0 && !experienceLogPrefixIs(recordsPath, disk.RecordsSize, disk.LogFP) {
		return disk, false, false
	}
	diskReusable = true
	diskFresh = m.RecordsSize == disk.RecordsSize && recSize == disk.RecordsSize
	return disk, diskReusable, diskFresh
}

// readFreshScopedExperienceSidecar answers a project-scoped query from a fresh
// sidecar while retaining only the queried projects' sessions: it checks the
// header first and then decodes the records one at a time, keeping matching
// sessions and dropping the rest (#6861). ok is false when the sidecar is
// missing, invalid, stale, or lacks an entry the query needs, so the caller
// falls back to the full read that the rebuild and write paths use.
func readFreshScopedExperienceSidecar(sidecarPath, recordsPath string, m Manifest, recSize int64, projects []string, pol policy.Policy, excluded map[string]bool) (experienceSidecar, bool) {
	r, err := openExperienceSidecar(sidecarPath)
	if err != nil {
		return experienceSidecar{}, false
	}
	defer r.Close()
	hdr := r.header
	if hdr.Version != experienceSidecarVersion || hdr.Generation != m.Generation ||
		recSize < hdr.RecordsSize || m.RecordsSize != hdr.RecordsSize || recSize != hdr.RecordsSize {
		return experienceSidecar{}, false
	}
	if hdr.RecordsSize > 0 && !experienceLogPrefixIs(recordsPath, hdr.RecordsSize, hdr.LogFP) {
		return experienceSidecar{}, false
	}
	keep := func(key string) bool {
		meta, ok := m.Sessions[key]
		return ok && projectMatchesAny(meta.Project, meta.Path, projects)
	}
	disk, err := r.readSessions(keep)
	if err != nil || !cacheSatisfiesExperienceQuery(disk, m, projects, pol, excluded) {
		return experienceSidecar{}, false
	}
	return disk, true
}

// countDirtyExperienceSessions returns how many sessions matching projects lack a valid cached entry.
func countDirtyExperienceSessions(m Manifest, projects []string, pol policy.Policy, excluded map[string]bool, reusableDisk, reusableMem map[string]experienceSessionCache) int {
	n := 0
	for k, meta := range m.Sessions {
		if sessionIgnoredOrDeja(pol, excluded, meta) {
			continue
		}
		if prev, ok := reusableDisk[k]; ok && !prev.Skipped && sessionCacheMatchesStamp(prev, meta) {
			continue
		}
		if prev, ok := reusableMem[k]; ok && !prev.Skipped && sessionCacheMatchesStamp(prev, meta) {
			continue
		}
		if len(projects) == 0 || projectMatchesAny(meta.Project, meta.Path, projects) {
			n++
		}
	}
	return n
}

// capDirtyExperienceKeys keeps only the maxDirty newest dirty session keys ordered by sessionChronologyLess.
func capDirtyExperienceKeys(m Manifest, dirty map[string]bool, maxDirty int) map[string]bool {
	if maxDirty <= 0 || len(dirty) <= maxDirty {
		return dirty
	}
	keys := make([]string, 0, len(dirty))
	for k := range dirty {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b string) int {
		ma, mb := m.Sessions[a], m.Sessions[b]
		if sessionChronologyLess(ma, mb) {
			return 1
		}
		if sessionChronologyLess(mb, ma) {
			return -1
		}
		return cmp.Compare(b, a)
	})
	capped := make(map[string]bool, maxDirty)
	for _, k := range keys[:maxDirty] {
		capped[k] = true
	}
	return capped
}

func loadOrUpdateExperienceCacheMode(dir string, m Manifest, projects []string, pol policy.Policy, excluded map[string]bool, persist bool, maxDirty int) (experienceSidecar, bool) {
	sidecarPath := filepath.Join(dir, experienceSidecarFile)
	recordsPath := filepath.Join(dir, "records.bin")

	fi, statErr := os.Stat(recordsPath)
	recSize := int64(0)
	if statErr == nil {
		recSize = fi.Size()
	}
	scExists, scSize, scMod := statSidecar(sidecarPath)

	if memo, ok := lookupExperienceMemo(dir, m, projects, pol, excluded, persist, scExists, scSize, scMod); ok {
		return memo, false
	}

	if len(projects) > 0 {
		// A fresh sidecar that answers this project-scoped query only has to
		// carry the queried projects' sessions, so decode it keeping just those
		// and never hold the rest of the store (#6861). Anything not answered
		// here - stale, invalid or incomplete sidecar - falls through to the
		// full read below, which the rebuild and write paths need.
		if scoped, ok := readFreshScopedExperienceSidecar(sidecarPath, recordsPath, m, recSize, projects, pol, excluded); ok {
			storeExperienceMemo(dir, m, scExists, scSize, scMod, scoped)
			return scoped, false
		}
	}

	disk, diskReusable, diskFresh := readExperienceSidecarState(sidecarPath, recordsPath, m, recSize)
	if diskFresh && cacheSatisfiesExperienceQuery(disk, m, projects, pol, excluded) {
		storeExperienceMemo(dir, m, scExists, scSize, scMod, disk)
		return disk, false
	}

	capped := false
	if maxDirty > 0 && persist {
		var reusableDiskPre map[string]experienceSessionCache
		if diskReusable {
			reusableDiskPre = disk.Sessions
		}
		reusableMemPre := reusableMemoSessions(dir, m, scExists, scSize, scMod)
		if countDirtyExperienceSessions(m, projects, pol, excluded, reusableDiskPre, reusableMemPre) > maxDirty {
			// Skip sidecar locking and persistence so cold foreground hooks never block on full-store remine.
			persist = false
			capped = true
		}
	}

	if persist {
		unlockSidecar, sidecarLocked, lockErr := tryLockWriteFile(sidecarPath + ".lock")
		switch {
		case lockErr != nil:
			persist = false
		case !sidecarLocked:
			if diskReusable && disk.Sessions != nil {
				return disk, false
			}
			return experienceSidecar{Version: experienceSidecarVersion, Sessions: map[string]experienceSessionCache{}}, false
		default:
			defer unlockSidecar()
			experienceWriteMu.Lock()
			defer experienceWriteMu.Unlock()

			fi, statErr = os.Stat(recordsPath)
			recSize = 0
			if statErr == nil {
				recSize = fi.Size()
			}
			scExists, scSize, scMod = statSidecar(sidecarPath)
			if memo, ok := lookupExperienceMemo(dir, m, projects, pol, excluded, true, scExists, scSize, scMod); ok {
				return memo, false
			}
			disk, diskReusable, diskFresh = readExperienceSidecarState(sidecarPath, recordsPath, m, recSize)
			if diskFresh && cacheSatisfiesExperienceQuery(disk, m, projects, pol, excluded) {
				storeExperienceMemo(dir, m, scExists, scSize, scMod, disk)
				return disk, false
			}
		}
	}
	if !persist {
		if memo, ok := lookupExperienceMemo(dir, m, projects, pol, excluded, false, scExists, scSize, scMod); ok {
			return memo, false
		}
	}

	var reusableDisk map[string]experienceSessionCache
	if diskReusable {
		reusableDisk = disk.Sessions
	}
	var reusableMem map[string]experienceSessionCache
	if !persist {
		reusableMem = reusableMemoSessions(dir, m, scExists, scSize, scMod)
	}

	nextSessions, dirty := partitionExperienceSessions(m, projects, pol, excluded, reusableDisk, reusableMem)

	if maxDirty > 0 && len(dirty) > maxDirty {
		dirty = capDirtyExperienceKeys(m, dirty, maxDirty)
		capped = true
	}

	if len(dirty) > 0 && !extractDirtyExperienceSessions(dir, m, dirty, nextSessions) {
		// Degrade cleanly if the record log is momentarily missing on empty/in-flight store.
		return experienceSidecar{Version: experienceSidecarVersion, Sessions: nextSessions}, capped
	}

	out := experienceSidecar{
		Version:     experienceSidecarVersion,
		Generation:  m.Generation,
		RecordsSize: m.RecordsSize,
		LogFP:       stampExperienceSidecarLogFP(recordsPath, m.RecordsSize, recSize, statErr),
		Complete:    isCompleteExperienceCache(nextSessions, m.Sessions, pol, excluded),
		Sessions:    nextSessions,
	}
	if persist && !capped {
		// Acquire the main index lock only for the atomic write so mining never stalls reads.
		if unlockDir, dirOK, dirErr := tryLockDir(dir); dirErr == nil && dirOK {
			if curM, mErr := readVisibleManifest(dir); mErr == nil && curM.Generation == m.Generation && curM.RecordsSize == m.RecordsSize {
				if writeExperienceSidecarAtomic(sidecarPath, out) == nil {
					scExists, scSize, scMod = statSidecar(sidecarPath)
				}
			}
			unlockDir()
		}
	}
	if !capped {
		storeExperienceMemo(dir, m, scExists, scSize, scMod, out)
	}
	return out, capped
}

func partitionExperienceSessions(m Manifest, projects []string, pol policy.Policy, excluded map[string]bool, reusableDisk, reusableMem map[string]experienceSessionCache) (map[string]experienceSessionCache, map[string]bool) {
	nextSessions := make(map[string]experienceSessionCache, len(m.Sessions))
	dirty := map[string]bool{}
	for k, meta := range m.Sessions {
		if sessionIgnoredOrDeja(pol, excluded, meta) {
			nextSessions[k] = experienceSessionCache{Skipped: true}
			continue
		}
		if prev, ok := reusableDisk[k]; ok && !prev.Skipped && sessionCacheMatchesStamp(prev, meta) {
			nextSessions[k] = prev
			continue
		}
		if prev, ok := reusableMem[k]; ok && !prev.Skipped && sessionCacheMatchesStamp(prev, meta) {
			nextSessions[k] = prev
			continue
		}
		if len(projects) == 0 || projectMatchesAny(meta.Project, meta.Path, projects) {
			dirty[k] = true
		}
	}
	return nextSessions, dirty
}

func stampExperienceSidecarLogFP(recordsPath string, recordsSize, actualSize int64, statErr error) []byte {
	if statErr != nil || recordsSize <= 0 || actualSize < recordsSize {
		return nil
	}
	fpFile, err := os.Open(recordsPath)
	if err != nil {
		return nil
	}
	defer fpFile.Close()
	fp, err := recordLogFingerprint(fpFile, recordsSize)
	if err != nil {
		return nil
	}
	return append([]byte(nil), fp[:]...)
}

func redactSessionForExperience(s model.Session, redactFn func(string) string) model.Session {
	if redactFn == nil || len(s.Messages) == 0 {
		return s
	}
	msgs := make([]model.Message, len(s.Messages))
	copy(msgs, s.Messages)
	for i := range msgs {
		msgs[i].Text = redactFn(msgs[i].Text)
	}
	s.Messages = msgs
	return s
}

func mineExperienceSessionsLocked(m Manifest, ss []model.Session, redactFn func(string) string) map[string]experienceSessionCache {
	pol, excluded := metaIgnoredOrExcludedLoad()
	byKey := make(map[string]model.Session, len(ss))
	for _, s := range ss {
		k := s.Key()
		meta, ok := m.Sessions[k]
		if !ok {
			continue
		}
		if prev, exists := byKey[k]; !exists || (meta.Path != "" && s.Path == meta.Path && prev.Path != meta.Path) {
			byKey[k] = s
		}
	}
	sessions := make(map[string]experienceSessionCache, len(m.Sessions))
	type expWorkItem struct {
		key  string
		meta SessionMeta
	}
	work := make([]expWorkItem, 0, len(m.Sessions))
	for k, meta := range m.Sessions {
		if sessionIgnoredOrDeja(pol, excluded, meta) {
			sessions[k] = experienceSessionCache{Skipped: true}
			continue
		}
		work = append(work, expWorkItem{key: k, meta: meta})
	}
	extracted := make([]experienceSessionCache, len(work))
	parallelForRanked(len(work), func(i int) {
		w := work[i]
		s, ok := byKey[w.key]
		if !ok {
			s = sessionFromMeta(w.meta)
		} else {
			s = redactSessionForExperience(s, redactFn)
		}
		extracted[i] = extractSessionExperience(w.meta, s)
	})
	for i, w := range work {
		sessions[w.key] = extracted[i]
	}
	return sessions
}

func writeExperienceSidecarLocked(dir string, m Manifest, sessions map[string]experienceSessionCache, complete bool) {
	if m.SearchOnly || sessions == nil {
		return
	}
	recordsPath := filepath.Join(dir, "records.bin")
	recSize := m.RecordsSize
	if fi, err := os.Stat(recordsPath); err == nil {
		recSize = fi.Size()
	}
	out := experienceSidecar{
		Version:     experienceSidecarVersion,
		Generation:  m.Generation,
		RecordsSize: recSize,
		Complete:    complete,
		Sessions:    sessions,
	}
	if recSize > 0 {
		if f, err := os.Open(recordsPath); err == nil {
			if fp, fpErr := recordLogFingerprint(f, recSize); fpErr == nil {
				out.LogFP = append([]byte(nil), fp[:]...)
			}
			_ = f.Close()
		}
	}
	if writeExperienceSidecarAtomic(filepath.Join(dir, experienceSidecarFile), out) == nil {
		invalidateExperienceMemo(dir)
	}
}

func buildExperienceSidecarLocked(dir string, m Manifest, ss []model.Session, redactFn func(string) string) {
	if m.SearchOnly {
		return
	}
	sessions := mineExperienceSessionsLocked(m, ss, redactFn)
	writeExperienceSidecarLocked(dir, m, sessions, true)
}

func refreshExperienceSidecarLocked(dir string, m Manifest, forceKeys map[string]bool) {
	if m.SearchOnly {
		return
	}
	sidecarPath := filepath.Join(dir, experienceSidecarFile)
	disk, readErr := readExperienceSidecar(sidecarPath, nil)
	if readErr != nil || disk.Version != experienceSidecarVersion || disk.Sessions == nil {
		return
	}
	pol, excluded := metaIgnoredOrExcludedLoad()
	seenProj := make(map[string]bool)
	for _, entry := range disk.Sessions {
		if !entry.Skipped && entry.Project != "" {
			seenProj[strings.ToLower(strings.TrimSpace(entry.Project))] = true
		}
	}
	nextSessions := make(map[string]experienceSessionCache, len(m.Sessions))
	dirty := map[string]bool{}
	for k, meta := range m.Sessions {
		if sessionIgnoredOrDeja(pol, excluded, meta) {
			nextSessions[k] = experienceSessionCache{Skipped: true}
			continue
		}
		prev, hasPrev := disk.Sessions[k]
		if hasPrev && !prev.Skipped && !forceKeys[k] && sessionCacheMatchesStamp(prev, meta) {
			nextSessions[k] = prev
			continue
		}
		projKey := strings.ToLower(strings.TrimSpace(meta.Project))
		if disk.Complete || hasPrev || (projKey != "" && seenProj[projKey]) {
			dirty[k] = true
		}
	}
	if len(dirty) > 0 && !extractDirtyExperienceSessions(dir, m, dirty, nextSessions) {
		return
	}
	complete := isCompleteExperienceCache(nextSessions, m.Sessions, pol, excluded)
	writeExperienceSidecarLocked(dir, m, nextSessions, complete)
}

func windowExpSlice[T any](xs []T) []T {
	if len(xs) <= maxExpSessionMessages {
		return xs
	}
	out := make([]T, 0, expHeadMessages+expTailMessages)
	out = append(out, xs[:expHeadMessages]...)
	out = append(out, xs[len(xs)-expTailMessages:]...)
	return out
}

func windowExpOffsets(offs []int64) []int64 { return windowExpSlice(offs) }

func windowExpMessages(ms []model.Message) []model.Message { return windowExpSlice(ms) }
