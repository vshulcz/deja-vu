package index

import (
	"cmp"
	"crypto/sha256"
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	frictionSidecarFile    = "friction.gob"
	frictionSidecarVersion = 1
)

// FrictionSessionHit records one normalized friction signature observed in a
// session's tool output along with its newest matching line and timestamp.
type FrictionSessionHit struct {
	Sig  uint64
	Line string
	Last time.Time
}

// FrictionSessionCache holds the pre-extracted friction facts for a single
// session so `deja friction` can apply ignore/policy/harness rules at read
// time without re-scanning records.bin on unchanged sessions.
type FrictionSessionCache struct {
	UpdatedNano   int64
	Words         int
	Path          string
	Ord           uint32
	HasToolOutput bool
	HasFriction   bool
	Hits          []FrictionSessionHit
}

type frictionSidecar struct {
	Version     int
	Generation  string
	RecordsSize int64
	LogFP       []byte
	Sessions    map[string]FrictionSessionCache
}

var (
	frictionCacheWriteMu sync.Mutex
	frictionCacheScans   atomic.Int64
)

var frictionCacheMemo struct {
	mu             sync.Mutex
	dir            string
	generation     string
	recordsSize    int64
	sidecarExists  bool
	sidecarSize    int64
	sidecarModNano int64
	sessionLen     int
	cache          frictionSidecar
}

// ScanFrictionSessions yields per-session extracted friction data for every
// visible session in dir, using the self-stamped friction.gob sidecar keyed by
// manifest state so unchanged sessions do not re-read records.bin.
func ScanFrictionSessions(dir string, fn func(SessionMeta, FrictionSessionCache)) error {
	if dir == "" {
		dir = DefaultDir()
	}
	m, err := readVisibleManifest(dir)
	if err != nil {
		return err
	}
	if len(m.Sessions) == 0 {
		return nil
	}
	cache, err := loadOrUpdateFrictionCache(dir, m)
	if err != nil {
		return err
	}
	for k, meta := range m.Sessions {
		entry, ok := cache.Sessions[k]
		if !ok {
			continue
		}
		fn(meta, entry)
	}
	return nil
}

func frictionSessionMatchesStamp(c FrictionSessionCache, meta SessionMeta) bool {
	return c.UpdatedNano == meta.Updated.UnixNano() &&
		c.Words == meta.Words &&
		c.Path == meta.Path &&
		c.Ord == meta.Ord
}

func frictionCacheComplete(cache frictionSidecar, m Manifest) bool {
	if cache.Sessions == nil || len(cache.Sessions) != len(m.Sessions) {
		return false
	}
	for k, meta := range m.Sessions {
		c, ok := cache.Sessions[k]
		if !ok || !frictionSessionMatchesStamp(c, meta) {
			return false
		}
	}
	return true
}

func loadOrUpdateFrictionCache(dir string, m Manifest) (frictionSidecar, error) {
	sidecarPath := filepath.Join(dir, frictionSidecarFile)
	scExists, scSize, scMod := statSidecar(sidecarPath)

	if memo, ok := lookupFrictionMemo(dir, m, scExists, scSize, scMod); ok {
		return memo, nil
	}

	frictionCacheWriteMu.Lock()
	defer frictionCacheWriteMu.Unlock()

	scExists, scSize, scMod = statSidecar(sidecarPath)
	if memo, ok := lookupFrictionMemo(dir, m, scExists, scSize, scMod); ok {
		return memo, nil
	}

	recordsPath := filepath.Join(dir, "records.bin")
	var baseSessions map[string]FrictionSessionCache
	if scExists {
		var disk frictionSidecar
		if readGob(sidecarPath, &disk) == nil &&
			disk.Version == frictionSidecarVersion &&
			disk.Sessions != nil &&
			disk.Generation == m.Generation &&
			m.RecordsSize >= disk.RecordsSize &&
			(disk.RecordsSize == 0 || frictionLogPrefixIs(recordsPath, disk.RecordsSize, disk.LogFP)) {
			if disk.RecordsSize == m.RecordsSize && frictionCacheComplete(disk, m) {
				storeFrictionMemo(dir, m, scExists, scSize, scMod, disk)
				return disk, nil
			}
			baseSessions = disk.Sessions
		}
	}
	if baseSessions == nil {
		baseSessions = reusableFrictionMemoSessions(recordsPath, dir, m, scExists, scSize, scMod)
	}

	nextSessions := make(map[string]FrictionSessionCache, len(m.Sessions))
	dirty := make(map[string]bool)
	for k, meta := range m.Sessions {
		if prev, ok := baseSessions[k]; ok && frictionSessionMatchesStamp(prev, meta) {
			nextSessions[k] = prev
			continue
		}
		dirty[k] = true
	}

	if err := extractDirtyFrictionSessions(dir, m, dirty, nextSessions); err != nil {
		return frictionSidecar{}, err
	}

	recSize, fpArr, fpErr := logFingerprint(recordsPath)
	var fp []byte
	if fpErr == nil {
		fp = fpArr[:]
	} else {
		recSize = m.RecordsSize
	}
	built := frictionSidecar{
		Version:     frictionSidecarVersion,
		Generation:  m.Generation,
		RecordsSize: recSize,
		LogFP:       fp,
		Sessions:    nextSessions,
	}
	if err := writeGobAtomic(sidecarPath, built); err != nil {
		return frictionSidecar{}, err
	}
	scExists, scSize, scMod = statSidecar(sidecarPath)
	storeFrictionMemo(dir, m, scExists, scSize, scMod, built)
	return built, nil
}

func extractDirtyFrictionSessions(dir string, m Manifest, dirty map[string]bool, nextSessions map[string]FrictionSessionCache) error {
	if len(dirty) == 0 {
		return nil
	}
	atomic.AddInt64(&recordLogScans, 1)
	frictionCacheScans.Add(1)

	tbl := tablesFromManifest(m)
	f, err := openRecordFile(filepath.Join(dir, "records.bin"), tbl)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	fi, err := f.Stat()
	if err != nil {
		return err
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
			return scanErr
		}
	}

	type span struct {
		key  string
		offs []int64
	}
	spans := make([]span, 0, len(dirty))
	for k := range dirty {
		offs := slices.DeleteFunc(byKey[k], tbl.isDead)
		if len(offs) == 0 {
			continue
		}
		slices.Sort(offs)
		spans = append(spans, span{key: k, offs: offs})
	}
	slices.SortFunc(spans, func(a, b span) int {
		return cmp.Or(cmp.Compare(a.offs[0], b.offs[0]), cmp.Compare(a.key, b.key))
	})

	extracted := make([]FrictionSessionCache, len(spans))
	var readErr atomic.Value
	parallelForRanked(len(spans), func(i int) {
		if readErr.Load() != nil {
			return
		}
		sp := spans[i]
		meta := m.Sessions[sp.key]
		entry := FrictionSessionCache{
			UpdatedNano: meta.Updated.UnixNano(),
			Words:       meta.Words,
			Path:        meta.Path,
			Ord:         meta.Ord,
		}
		bySig := map[uint64]*FrictionSessionHit{}
		var hitOrder []uint64
		if recErr := eachRecordAt(f, sp.offs, tbl, func(r Record) {
			if r.Key != sp.key || r.Role != roleToolOutput || foreignPath(r.SourcePath, meta) {
				return
			}
			entry.HasToolOutput = true
			for raw := range strings.SplitSeq(r.Text, "\n") {
				if !entry.HasFriction {
					if _, ok := FrictionLine(raw); ok {
						entry.HasFriction = true
					}
				}
				line, sig, ok := FrictionSignature(raw)
				if !ok {
					continue
				}
				h := bySig[sig]
				if h == nil {
					h = &FrictionSessionHit{Sig: sig, Line: line, Last: r.Time}
					bySig[sig] = h
					hitOrder = append(hitOrder, sig)
					continue
				}
				if r.Time.After(h.Last) || h.Line == "" {
					h.Last = r.Time
					h.Line = line
				}
			}
		}); recErr != nil {
			readErr.CompareAndSwap(nil, recErr)
			return
		}
		if len(hitOrder) > 0 {
			entry.Hits = make([]FrictionSessionHit, 0, len(hitOrder))
			for _, sig := range hitOrder {
				entry.Hits = append(entry.Hits, *bySig[sig])
			}
		}
		extracted[i] = entry
	})
	if err, ok := readErr.Load().(error); ok && err != nil {
		return err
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
		nextSessions[k] = FrictionSessionCache{
			UpdatedNano: meta.Updated.UnixNano(),
			Words:       meta.Words,
			Path:        meta.Path,
			Ord:         meta.Ord,
		}
	}
	return nil
}

func lookupFrictionMemo(dir string, m Manifest, scExists bool, scSize, scMod int64) (frictionSidecar, bool) {
	frictionCacheMemo.mu.Lock()
	defer frictionCacheMemo.mu.Unlock()
	if frictionCacheMemo.dir != dir ||
		frictionCacheMemo.generation != m.Generation ||
		frictionCacheMemo.recordsSize != m.RecordsSize ||
		frictionCacheMemo.sessionLen != len(m.Sessions) ||
		frictionCacheMemo.sidecarExists != scExists ||
		(scExists && (frictionCacheMemo.sidecarSize != scSize || frictionCacheMemo.sidecarModNano != scMod)) {
		return frictionSidecar{}, false
	}
	if !frictionCacheComplete(frictionCacheMemo.cache, m) {
		return frictionSidecar{}, false
	}
	return frictionCacheMemo.cache, true
}

func reusableFrictionMemoSessions(recordsPath, dir string, m Manifest, scExists bool, scSize, scMod int64) map[string]FrictionSessionCache {
	frictionCacheMemo.mu.Lock()
	defer frictionCacheMemo.mu.Unlock()
	if frictionCacheMemo.dir != dir ||
		frictionCacheMemo.generation != m.Generation ||
		m.RecordsSize < frictionCacheMemo.recordsSize ||
		frictionCacheMemo.sidecarExists != scExists ||
		(scExists && (frictionCacheMemo.sidecarSize != scSize || frictionCacheMemo.sidecarModNano != scMod)) {
		return nil
	}
	if frictionCacheMemo.recordsSize > 0 && !frictionLogPrefixIs(recordsPath, frictionCacheMemo.recordsSize, frictionCacheMemo.cache.LogFP) {
		return nil
	}
	return frictionCacheMemo.cache.Sessions
}

func invalidateFrictionMemo(dir string) {
	frictionCacheMemo.mu.Lock()
	if frictionCacheMemo.dir == dir {
		frictionCacheMemo.dir = ""
		frictionCacheMemo.cache = frictionSidecar{}
	}
	frictionCacheMemo.mu.Unlock()
}

func storeFrictionMemo(dir string, m Manifest, scExists bool, scSize, scMod int64, cache frictionSidecar) {
	frictionCacheMemo.mu.Lock()
	frictionCacheMemo.dir = dir
	frictionCacheMemo.generation = m.Generation
	frictionCacheMemo.recordsSize = m.RecordsSize
	frictionCacheMemo.sidecarExists = scExists
	frictionCacheMemo.sidecarSize = scSize
	frictionCacheMemo.sidecarModNano = scMod
	frictionCacheMemo.sessionLen = len(m.Sessions)
	frictionCacheMemo.cache = cache
	frictionCacheMemo.mu.Unlock()
}

func frictionLogPrefixIs(recordsPath string, size int64, fp []byte) bool {
	if len(fp) != sha256.Size {
		return false
	}
	var want [sha256.Size]byte
	copy(want[:], fp)
	return logPrefixIs(recordsPath, size, want)
}
