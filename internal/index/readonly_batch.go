package index

import (
	"crypto/sha256"
	"sync"
	"sync/atomic"
)

const (
	maxBatchOverlayEntries       = 4096
	maxBatchPostingsEntries      = 16384
	maxBatchMissingBucketEntries = 4096
	maxBatchCooccurEntries       = 16384
)

const (
	cooccurBatchUnset uint8 = iota
	cooccurBatchMissingGob
	cooccurBatchFallback
	cooccurBatchStamp
)

type batchPostingsEntry struct {
	deadLen int
	list    []posting
}

type cooccurBatchState struct {
	mode  uint8
	size  uint64
	stamp [sha256.Size]byte
	terms map[string][]string
}

type batchRecordOffsets struct {
	missing     bool
	logPath     string
	logSize     int64
	covered     int64
	records     int64
	bytes       []byte
	nkeys       int
	dirStart    int
	dataStart   int
	tailReady   bool
	tailRecords int64
	tailByKey   map[string][]int64
}

type dirBatchCache struct {
	epoch          uint64
	overlays       map[string][]string
	posts          map[string]batchPostingsEntry
	missingBuckets map[string]bool
	cooccur        cooccurBatchState
	recOffsets     *batchRecordOffsets
}

var (
	readOnlyBatchDepth atomic.Int32
	readOnlyBatchMu    sync.Mutex
	readOnlyBatchDirs  map[string]*dirBatchCache
)

// EnterReadOnlyBatch enables a process-local cache for bucket overlay discovery,
// dead-filtered postings, co-occurrence lookups, and record-offset tables during
// a read-only batch and returns an idempotent callback that tears down the cache
// when the outermost batch exits.
func EnterReadOnlyBatch() func() {
	readOnlyBatchMu.Lock()
	if readOnlyBatchDepth.Add(1) == 1 && readOnlyBatchDirs == nil {
		readOnlyBatchDirs = map[string]*dirBatchCache{}
	}
	readOnlyBatchMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			readOnlyBatchMu.Lock()
			if readOnlyBatchDepth.Add(-1) <= 0 {
				readOnlyBatchDirs = nil
			}
			readOnlyBatchMu.Unlock()
		})
	}
}

func inReadOnlyBatch() bool {
	return readOnlyBatchDepth.Load() > 0
}

func clearReadOnlyBatch() {
	readOnlyBatchMu.Lock()
	readOnlyBatchDirs = nil
	readOnlyBatchMu.Unlock()
}

func batchNormAndEpoch(dir string, ensure bool) (string, uint64, bool) {
	if !inReadOnlyBatch() {
		return "", 0, false
	}
	norm := normSnapshotDir(dir)
	if norm == "" {
		return "", 0, false
	}
	var ep uint64
	if ensure {
		ep = ensureSnapshotEpoch(norm)
	} else {
		ep = snapshotEpoch(norm)
	}
	if ep == 0 {
		return "", 0, false
	}
	return norm, ep, true
}

func batchDirCacheLocked(norm string, epoch uint64) *dirBatchCache {
	if readOnlyBatchDirs == nil {
		readOnlyBatchDirs = map[string]*dirBatchCache{}
	}
	dc := readOnlyBatchDirs[norm]
	if dc == nil || dc.epoch != epoch {
		dc = &dirBatchCache{
			epoch:          epoch,
			overlays:       map[string][]string{},
			posts:          map[string]batchPostingsEntry{},
			missingBuckets: map[string]bool{},
		}
		readOnlyBatchDirs[norm] = dc
	}
	return dc
}

func getBatchDirLocked(norm string, epoch uint64) *dirBatchCache {
	if !inReadOnlyBatch() || readOnlyBatchDirs == nil {
		return nil
	}
	dc := readOnlyBatchDirs[norm]
	if dc == nil || dc.epoch != epoch {
		return nil
	}
	return dc
}

func batchBucketLayers(dir, p string) ([]string, bool) {
	norm, ep, ok := batchNormAndEpoch(dir, false)
	if !ok {
		return nil, false
	}
	readOnlyBatchMu.Lock()
	defer readOnlyBatchMu.Unlock()
	dc := getBatchDirLocked(norm, ep)
	if dc == nil {
		return nil, false
	}
	layers, hit := dc.overlays[p]
	if !hit {
		return nil, false
	}
	return layers, true
}

func storeBatchBucketLayers(dir, p string, layers []string) {
	norm, ep, ok := batchNormAndEpoch(dir, true)
	if !ok {
		return
	}
	readOnlyBatchMu.Lock()
	defer readOnlyBatchMu.Unlock()
	if !inReadOnlyBatch() {
		return
	}
	dc := batchDirCacheLocked(norm, ep)
	if len(dc.overlays) >= maxBatchOverlayEntries {
		clear(dc.overlays)
	}
	dc.overlays[p] = layers
}

func batchTokenPostings(dir, tok string, deadLen int) ([]posting, bool) {
	norm, ep, ok := batchNormAndEpoch(dir, false)
	if !ok {
		return nil, false
	}
	readOnlyBatchMu.Lock()
	defer readOnlyBatchMu.Unlock()
	dc := getBatchDirLocked(norm, ep)
	if dc == nil {
		return nil, false
	}
	e, hit := dc.posts[tok]
	if !hit || e.deadLen != deadLen {
		return nil, false
	}
	return e.list, true
}

func storeBatchTokenPostings(dir, tok string, deadLen int, posts []posting) {
	norm, ep, ok := batchNormAndEpoch(dir, true)
	if !ok {
		return
	}
	readOnlyBatchMu.Lock()
	defer readOnlyBatchMu.Unlock()
	if !inReadOnlyBatch() {
		return
	}
	dc := batchDirCacheLocked(norm, ep)
	if len(dc.posts) >= maxBatchPostingsEntries {
		clear(dc.posts)
	}
	dc.posts[tok] = batchPostingsEntry{deadLen: deadLen, list: posts}
}

func batchMissingBucket(dir, p string) bool {
	norm, ep, ok := batchNormAndEpoch(dir, false)
	if !ok {
		return false
	}
	readOnlyBatchMu.Lock()
	defer readOnlyBatchMu.Unlock()
	dc := getBatchDirLocked(norm, ep)
	return dc != nil && dc.missingBuckets[p]
}

func storeBatchMissingBucket(dir, p string) {
	norm, ep, ok := batchNormAndEpoch(dir, true)
	if !ok {
		return
	}
	readOnlyBatchMu.Lock()
	defer readOnlyBatchMu.Unlock()
	if !inReadOnlyBatch() {
		return
	}
	dc := batchDirCacheLocked(norm, ep)
	if len(dc.missingBuckets) >= maxBatchMissingBucketEntries {
		clear(dc.missingBuckets)
	}
	dc.missingBuckets[p] = true
}

func batchCooccurBegin(dir string, terms []string) (cached map[string][]string, missing []string, size uint64, stamp [sha256.Size]byte, mode uint8) {
	norm, ep, ok := batchNormAndEpoch(dir, false)
	if !ok {
		return nil, nil, 0, stamp, cooccurBatchUnset
	}
	readOnlyBatchMu.Lock()
	defer readOnlyBatchMu.Unlock()
	dc := getBatchDirLocked(norm, ep)
	if dc == nil || dc.cooccur.mode == cooccurBatchUnset {
		return nil, nil, 0, stamp, cooccurBatchUnset
	}
	if dc.cooccur.mode != cooccurBatchStamp {
		return nil, nil, 0, stamp, dc.cooccur.mode
	}
	size, stamp = dc.cooccur.size, dc.cooccur.stamp
	cached = make(map[string][]string, len(terms))
	seenMiss := map[string]bool{}
	for _, t := range terms {
		if t == "" || t == cooccurDiscourseKey {
			continue
		}
		if vals, hit := dc.cooccur.terms[t]; hit {
			if len(vals) > 0 {
				cached[t] = vals
			}
			continue
		}
		if !seenMiss[t] {
			seenMiss[t] = true
			missing = append(missing, t)
		}
	}
	return cached, missing, size, stamp, cooccurBatchStamp
}

func storeBatchCooccurMode(dir string, mode uint8) {
	norm, ep, ok := batchNormAndEpoch(dir, true)
	if !ok {
		return
	}
	readOnlyBatchMu.Lock()
	defer readOnlyBatchMu.Unlock()
	if !inReadOnlyBatch() {
		return
	}
	dc := batchDirCacheLocked(norm, ep)
	dc.cooccur = cooccurBatchState{mode: mode}
}

func storeBatchCooccurStamp(dir string, size uint64, stamp [sha256.Size]byte) {
	norm, ep, ok := batchNormAndEpoch(dir, true)
	if !ok {
		return
	}
	readOnlyBatchMu.Lock()
	defer readOnlyBatchMu.Unlock()
	if !inReadOnlyBatch() {
		return
	}
	dc := batchDirCacheLocked(norm, ep)
	if dc.cooccur.mode == cooccurBatchStamp && dc.cooccur.size == size && dc.cooccur.stamp == stamp && dc.cooccur.terms != nil {
		return
	}
	dc.cooccur = cooccurBatchState{
		mode:  cooccurBatchStamp,
		size:  size,
		stamp: stamp,
		terms: map[string][]string{},
	}
}

func storeBatchCooccurTerms(dir string, queried []string, res map[string][]string) {
	norm, ep, ok := batchNormAndEpoch(dir, true)
	if !ok {
		return
	}
	readOnlyBatchMu.Lock()
	defer readOnlyBatchMu.Unlock()
	if !inReadOnlyBatch() {
		return
	}
	dc := batchDirCacheLocked(norm, ep)
	if dc.cooccur.mode != cooccurBatchStamp {
		return
	}
	if dc.cooccur.terms == nil {
		dc.cooccur.terms = map[string][]string{}
	}
	if len(dc.cooccur.terms)+len(queried) > maxBatchCooccurEntries {
		clear(dc.cooccur.terms)
	}
	for _, t := range queried {
		if t == "" || t == cooccurDiscourseKey {
			continue
		}
		dc.cooccur.terms[t] = res[t]
	}
}

func batchRecOffsets(dir, logPath string, logSize int64) (*batchRecordOffsets, bool) {
	norm, ep, ok := batchNormAndEpoch(dir, false)
	if !ok {
		return nil, false
	}
	readOnlyBatchMu.Lock()
	defer readOnlyBatchMu.Unlock()
	dc := getBatchDirLocked(norm, ep)
	if dc == nil || dc.recOffsets == nil {
		return nil, false
	}
	ro := dc.recOffsets
	if ro.logPath != logPath || ro.logSize != logSize {
		return nil, false
	}
	return ro, true
}

func storeBatchRecOffsets(dir string, ro *batchRecordOffsets) {
	norm, ep, ok := batchNormAndEpoch(dir, true)
	if !ok {
		return
	}
	readOnlyBatchMu.Lock()
	defer readOnlyBatchMu.Unlock()
	if !inReadOnlyBatch() {
		return
	}
	dc := batchDirCacheLocked(norm, ep)
	dc.recOffsets = ro
}

func batchRecOffsetsTail(dir, logPath string, logSize, covered int64) (map[string][]int64, int64, bool) {
	norm, ep, ok := batchNormAndEpoch(dir, false)
	if !ok {
		return nil, 0, false
	}
	readOnlyBatchMu.Lock()
	defer readOnlyBatchMu.Unlock()
	dc := getBatchDirLocked(norm, ep)
	if dc == nil || dc.recOffsets == nil || dc.recOffsets.missing {
		return nil, 0, false
	}
	ro := dc.recOffsets
	if ro.logPath != logPath || ro.logSize != logSize || ro.covered != covered || !ro.tailReady {
		return nil, 0, false
	}
	return ro.tailByKey, ro.tailRecords, true
}

func storeBatchRecOffsetsTail(dir, logPath string, logSize, covered, tailRecords int64, tail map[string][]int64) {
	norm, ep, ok := batchNormAndEpoch(dir, true)
	if !ok {
		return
	}
	readOnlyBatchMu.Lock()
	defer readOnlyBatchMu.Unlock()
	if !inReadOnlyBatch() {
		return
	}
	dc := batchDirCacheLocked(norm, ep)
	if dc.recOffsets == nil || dc.recOffsets.missing {
		return
	}
	ro := dc.recOffsets
	if ro.logPath != logPath || ro.logSize != logSize || ro.covered != covered {
		return
	}
	ro.tailReady = true
	ro.tailRecords = tailRecords
	ro.tailByKey = tail
}
