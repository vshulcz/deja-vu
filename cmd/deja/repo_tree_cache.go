package main

import (
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
)

const (
	repoTreeDiskMagic   = "DJRTREE1"
	repoTreeDiskVersion = 1
	repoTreeDiskTTL     = 60 * time.Second
	repoTreeMaxFiles    = 8000
	repoTreeWalkBudget  = 250 * time.Millisecond
)

type repoFileTree struct {
	files     []string
	rel       map[string]bool
	base      map[string]bool
	byBase    map[string]string
	dirMtimes map[string]int64
	at        time.Time
	evalEpoch uint64
	truncated bool
}

var orientTreeCache sync.Map
var orientRepoTreeWalks atomic.Int64
var repoTreeMtimeChecks atomic.Int64

func populateRepoFileTreeMaps(t *repoFileTree) {
	t.rel = make(map[string]bool, len(t.files))
	t.base = make(map[string]bool, len(t.files))
	t.byBase = make(map[string]string, len(t.files))
	for _, slash := range t.files {
		t.rel[slash] = true
		b := strings.ToLower(filepath.Base(slash))
		t.base[b] = true
		if prev, exists := t.byBase[b]; !exists || len(slash) < len(prev) {
			t.byBase[b] = slash
		}
	}
}

func repoTreeDiskPath(dir, scanRoot string) string {
	dir = filepath.Clean(dir)
	cleanRoot := filepath.Clean(scanRoot)
	h := fnv.New64a()
	_, _ = h.Write([]byte(cleanRoot))
	return fmt.Sprintf("%s.repotree-%016x", dir, h.Sum64())
}

func repoTreeDirMtimesMatch(dirMtimes map[string]int64) bool {
	repoTreeMtimeChecks.Add(1)
	if len(dirMtimes) == 0 {
		return false
	}
	for p, mt := range dirMtimes {
		fi, err := os.Stat(p)
		if err != nil || !fi.IsDir() || fi.ModTime().UnixNano() != mt {
			return false
		}
	}
	return true
}

func encodeRepoFileTree(t repoFileTree) ([]byte, bool) {
	if t.truncated || len(t.dirMtimes) == 0 {
		return nil, false
	}
	var hdr [repoSymbolDiskHdrLen]byte
	copy(hdr[:8], repoTreeDiskMagic)
	binary.LittleEndian.PutUint32(hdr[8:12], repoTreeDiskVersion)
	hdr[12] = 0
	var atNano int64
	if !t.at.IsZero() {
		atNano = t.at.UnixNano()
	}
	if atNano == 0 {
		return nil, false
	}
	binary.LittleEndian.PutUint64(hdr[13:21], uint64(atNano))

	var w symBinWriter
	w.strSlice(t.files)
	w.strInt64Map(t.dirMtimes)
	if len(w.strs.strs) > maxSymDiskStrings || w.strs.bytes > int(^uint32(0)>>1) {
		return nil, false
	}

	out := make([]byte, repoSymbolDiskHdrLen, repoSymbolDiskHdrLen+24+len(w.strs.strs)*2+w.strs.bytes+len(w.b))
	copy(out, hdr[:])
	out = binary.AppendUvarint(out, uint64(len(t.files)))
	out = binary.AppendUvarint(out, uint64(len(w.strs.strs)))
	out = binary.AppendUvarint(out, uint64(w.strs.bytes)) //nolint:gosec // total string byte count >= 0
	for _, s := range w.strs.strs {
		out = binary.AppendUvarint(out, uint64(len(s)))
	}
	for _, s := range w.strs.strs {
		out = append(out, s...)
	}
	out = append(out, w.b...)
	return out, true
}

func decodeRepoFileTree(data []byte) (repoFileTree, bool) {
	t, ok, _ := decodeRepoFileTreeSnapshot(data, false)
	return t, ok
}

func decodeRepoFileTreeSnapshot(data []byte, allowExpired bool) (repoFileTree, bool, bool) {
	if len(data) < repoSymbolDiskHdrLen || string(data[:8]) != repoTreeDiskMagic {
		return repoFileTree{}, false, false
	}
	if binary.LittleEndian.Uint32(data[8:12]) != repoTreeDiskVersion || data[12] != 0 {
		return repoFileTree{}, false, false
	}
	atNano := int64(binary.LittleEndian.Uint64(data[13:21])) //nolint:gosec // signed UnixNano bit-preserved in fixed header
	if atNano == 0 {
		return repoFileTree{}, false, false
	}
	at := time.Unix(0, atNano)
	expired := time.Since(at) >= repoTreeDiskTTL
	if expired && !allowExpired {
		return repoFileTree{}, false, true
	}

	r := symBinReader{b: data[repoSymbolDiskHdrLen:]}
	numFiles, ok := r.readSymStringPool()
	if !ok {
		return repoFileTree{}, false, false
	}
	files, okFiles := r.strSlice()
	dirMtimes, okMtimes := r.strInt64Map()
	if !okFiles || !okMtimes || len(r.b) != 0 || len(files) != numFiles || len(dirMtimes) == 0 {
		return repoFileTree{}, false, false
	}

	t := repoFileTree{
		files:     files,
		dirMtimes: dirMtimes,
		at:        at,
	}
	populateRepoFileTreeMaps(&t)
	return t, true, expired
}

func orientRepoTreeCached(dir, cwd string) (repoFileTree, bool, bool) {
	cwd = safeScanRoot(cwd)
	if cwd == "" {
		return repoFileTree{}, true, false
	}
	return orientRepoTreeCachedForRoot(dir, cwd, true)
}

func lookupCachedRepoTree(cwd string, allowExpired bool, ep uint64) (repoFileTree, bool, bool) {
	v, ok := orientTreeCache.Load(cwd)
	if !ok {
		return repoFileTree{}, false, false
	}
	cached, ok := v.(repoFileTree)
	if !ok {
		return repoFileTree{}, false, false
	}
	switch {
	case cached.truncated:
		if time.Since(cached.at) < repoTreeWalkBudget {
			return cached, true, false
		}
	case ep != 0 && cached.evalEpoch == ep:
		return cached, true, false
	case repoTreeDirMtimesMatch(cached.dirMtimes):
		expired := time.Since(cached.at) >= repoTreeDiskTTL
		if expired && !allowExpired {
			return repoFileTree{}, false, false
		}
		if ep != 0 {
			cached.evalEpoch = ep
			cached.at = time.Now()
			expired = false
			storeBoundedSyncMap(&orientTreeCache, cwd, cached, maxOrientTreeEntries)
		}
		return cached, true, expired
	}
	return repoFileTree{}, false, false
}

func orientRepoTreeCachedForRoot(dir, cwd string, allowExpired bool) (repoFileTree, bool, bool) {
	ep := currentReadOnlyEvalEpoch()
	if cached, hit, expired := lookupCachedRepoTree(cwd, allowExpired, ep); hit {
		return cached, true, expired
	}

	diskDir, diskOK := repoSymbolDiskCacheAllowedFor(dir)
	if diskOK {
		if data, err := os.ReadFile(repoTreeDiskPath(diskDir, cwd)); err == nil {
			if disk, hit, expired := decodeRepoFileTreeSnapshot(data, allowExpired); hit && repoTreeDirMtimesMatch(disk.dirMtimes) {
				if !expired {
					disk.at = time.Now()
					if ep != 0 {
						disk.evalEpoch = ep
					}
				} else if ep != 0 && allowExpired {
					disk.at = time.Now()
					disk.evalEpoch = ep
					expired = false
				}
				storeBoundedSyncMap(&orientTreeCache, cwd, disk, maxOrientTreeEntries)
				return disk, true, expired
			}
		}
	}
	return repoFileTree{}, false, false
}

// orientRepoTree returns a bounded, mtime-validated file tree for cwd without
// creating any files inside the target repository.
func orientRepoTree(cwd string) repoFileTree {
	return orientRepoTreeTo("", cwd)
}

func orientRepoTreeTo(dir, cwd string) repoFileTree {
	cwd = safeScanRoot(cwd)
	if cwd == "" {
		return repoFileTree{}
	}
	if cached, hit, expired := orientRepoTreeCachedForRoot(dir, cwd, false); hit && !expired {
		return cached
	}

	t := repoFileTree{
		rel:    map[string]bool{},
		base:   map[string]bool{},
		byBase: map[string]string{},
	}
	fi, err := os.Stat(cwd)
	if err != nil || !fi.IsDir() {
		t.at = time.Now()
		return t
	}

	orientRepoTreeWalks.Add(1)
	dirMtimes := map[string]int64{
		cwd: fi.ModTime().UnixNano(),
	}
	count := 0
	scanStart := time.Now()
	_ = filepath.WalkDir(cwd, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			t.truncated = true
			return nil //nolint:nilerr // unreadable subdirectories are skipped during best-effort walk
		}
		if d.IsDir() {
			name := d.Name()
			if path != cwd && isSkippedScanDir(name) {
				return filepath.SkipDir
			}
			if path != cwd {
				// os.Stat refreshes directory metadata on Windows/NTFS where
				// ReadDir/DirEntry.Info can lag behind a just-created file.
				if info, infoErr := os.Stat(path); infoErr == nil {
					dirMtimes[path] = info.ModTime().UnixNano()
				} else {
					t.truncated = true
				}
			}
			return nil
		}
		count++
		if count > repoTreeMaxFiles || (count >= 64 && time.Since(scanStart) > repoTreeWalkBudget) {
			t.truncated = true
			return fs.SkipAll
		}
		if rel, rErr := filepath.Rel(cwd, path); rErr == nil {
			t.files = append(t.files, filepath.ToSlash(rel))
		}
		return nil
	})
	populateRepoFileTreeMaps(&t)
	t.dirMtimes = dirMtimes
	t.at = time.Now()
	t.evalEpoch = currentReadOnlyEvalEpoch()
	storeBoundedSyncMap(&orientTreeCache, cwd, t, maxOrientTreeEntries)

	if !inReadOnlyEval() {
		if diskDir, diskOK := repoSymbolDiskCacheAllowedFor(dir); diskOK && !t.truncated && len(t.dirMtimes) > 0 {
			if data, ok := encodeRepoFileTree(t); ok {
				_ = atomicfile.Write(repoTreeDiskPath(diskDir, cwd), data, 0o600)
			}
		}
	}
	return t
}

func (t repoFileTree) exists(named string) bool {
	if named == "" {
		return false
	}
	slash := filepath.ToSlash(named)
	if t.rel[slash] {
		return true
	}
	if !strings.Contains(slash, "/") {
		return t.base[strings.ToLower(slash)]
	}
	return false
}

func (t repoFileTree) resolveRel(named string) string {
	if named == "" {
		return ""
	}
	slash := strings.TrimPrefix(filepath.ToSlash(named), "./")
	if t.rel[slash] {
		return slash
	}
	if !strings.Contains(slash, "/") {
		return t.byBase[strings.ToLower(slash)]
	}
	return ""
}

// hasPathSegment reports whether slashRel contains seg as an exact path segment.
func hasPathSegment(slashRel, seg string) bool {
	if slashRel == "" || seg == "" {
		return false
	}
	for part := range strings.SplitSeq(slashRel, "/") {
		if part == seg {
			return true
		}
	}
	return false
}
