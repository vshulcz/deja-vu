package main

import (
	"encoding/binary"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/sources"
)

type repoFileEntry struct {
	rel       string
	stem      string
	pkg       string
	stemWords map[string]bool
	declExact map[string]bool
	declWords map[string]bool
	bodyWords map[string]int
}

type projectNamesCacheEntry struct {
	names []string
	at    time.Time
}

var projectNamesCache sync.Map

func cachedProjectNameCandidates(cwd string) []string {
	if cwd == "" {
		return nil
	}
	if v, ok := projectNamesCache.Load(cwd); ok {
		if cached, ok := v.(projectNamesCacheEntry); ok && time.Since(cached.at) < 2*time.Second {
			return cached.names
		}
	}
	names := digest.ProjectNameCandidates(cwd)
	projectNamesCache.Store(cwd, projectNamesCacheEntry{names: names, at: time.Now()})
	return names
}

var remoteProjectsCache sync.Map

// hookProjectCandidates returns primary project names for cwd followed by any
// sibling clones in dir sharing the same canonical Git remote, preserving
// primary[0] for cooldown keys and honoring excludes and auto-activation policy
// (#6819).
func hookProjectCandidates(dir, cwd string) []string {
	primary := cachedProjectNameCandidates(cwd)
	if len(primary) == 0 || dir == "" || !index.HasManifest(dir) || !index.IsCurrentVersion(dir) {
		return primary
	}
	ex := sources.NewExcluder()
	pol := policy.Load()
	if pol.Ignored(cwd, "") {
		return primary
	}
	for _, p := range primary {
		if ex.Match(p) || pol.Ignored(cwd, p) || !pol.Allows(policy.ActivationAuto, p) {
			return primary
		}
	}
	rem := sources.RepoRemoteForDir(cwd)
	if rem == "" {
		return primary
	}
	cacheKey := dir + "\x00" + rem
	var extra []string
	if v, ok := remoteProjectsCache.Load(cacheKey); ok {
		if cached, ok := v.(projectNamesCacheEntry); ok && time.Since(cached.at) < 2*time.Second {
			extra = cached.names
		}
	}
	if extra == nil {
		fetched := index.ProjectsForRemote(dir, rem)
		if fetched == nil {
			fetched = []string{}
		}
		remoteProjectsCache.Store(cacheKey, projectNamesCacheEntry{names: fetched, at: time.Now()})
		extra = fetched
	}
	if len(extra) == 0 {
		return primary
	}
	out := slices.Clone(primary)
	for _, p := range extra {
		if p == "" || slices.Contains(out, p) || ex.Match(p) || !pol.Allows(policy.ActivationAuto, p) {
			continue
		}
		out = append(out, p)
	}
	return out
}

type cachedSessionRelFiles struct {
	id      string
	project string
	rels    []string
}

type fileSessionDFCacheEntry struct {
	at        time.Time
	metaCount int
	projKey   string
	rows      []cachedSessionRelFiles
}

var fileSessionDFCache sync.Map

type symbolDeclLoc struct {
	rel  string
	line int
	sig  string
}

type repoSymbolMap struct {
	at           time.Time
	evalEpoch    uint64
	cwd          string
	files        []repoFileEntry
	byStem       map[string][]string
	byStemSuffix map[string][]int
	byDir        map[string]int
	stemDF       map[string]int
	declDF       map[string]int
	structDF     map[string]int
	bodyDF       map[string]int
	firstDecl    map[string]symbolDeclLoc
	dirMtimes    map[string]int64
	fileMtimes   map[string]int64
	fileSizes    map[string]int64
	numFiles     int
	capped       bool
	timedOut     bool
}

const (
	repoSymbolDiskMagic   = "DJSYMM01"
	repoSymbolDiskTTL     = 60 * time.Second
	repoSymbolDiskVersion = 3
	repoSymbolDiskHdrLen  = 8 + 4 + 1 + 8
	maxSymDiskStrings     = 4_000_000
	maxSymDiskEntries     = 4_000_000
)

const (
	maxRepoSymbolMapEntries = 4
	maxFileSessionDFEntries = 4
	maxOrientTreeEntries    = 8
)

var (
	repoSymbolMapCache                   sync.Map
	repoSymbolMapWalks                   atomic.Int64
	maxRepoSymbolFileBytes               int64 = 256 << 10
	repoSymbolScanMaxFiles                     = 2000
	repoSymbolScanMaxBytes               int64 = 16 << 20
	repoSymbolScanBudget                       = 2 * time.Second
	repoSymbolScanMinFilesBeforeDeadline       = 128
	repoSymbolScanHook                   func(string)
)

func repoSymbolMapMtimesMatch(cached repoSymbolMap) bool {
	if len(cached.dirMtimes) == 0 {
		return false
	}
	for p, mt := range cached.dirMtimes {
		fi, err := os.Stat(p)
		if err != nil || fi.ModTime().UnixNano() != mt {
			return false
		}
	}
	for p, mt := range cached.fileMtimes {
		fi, err := os.Stat(p)
		if err != nil || fi.ModTime().UnixNano() != mt {
			return false
		}
		if sz, ok := cached.fileSizes[p]; ok && fi.Size() != sz {
			return false
		}
	}
	return true
}

func repoSymbolMapFresh(cached repoSymbolMap) bool {
	if cached.at.IsZero() || time.Since(cached.at) >= 5*time.Second {
		return false
	}
	return repoSymbolMapMtimesMatch(cached)
}

func repoSymbolDiskPath(dir, scanRoot, cwd string) string {
	dir = filepath.Clean(dir)
	h := fnv.New64a()
	_, _ = h.Write([]byte(scanRoot + "\x00" + cwd))
	return fmt.Sprintf("%s.symmap-%016x", dir, h.Sum64())
}

func repoSymbolDiskCacheAllowed() (string, bool) {
	return repoSymbolDiskCacheAllowedFor("")
}

func repoSymbolDiskCacheAllowedFor(dir string) (string, bool) {
	if repoSymbolScanHook != nil ||
		maxRepoSymbolFileBytes != 256<<10 ||
		repoSymbolScanMaxFiles != 2000 ||
		repoSymbolScanMaxBytes != 16<<20 ||
		repoSymbolScanBudget != 2*time.Second ||
		repoSymbolScanMinFilesBeforeDeadline != 128 {
		return "", false
	}
	if dir == "" {
		dir = getActiveDejaDir()
	}
	if dir == "" || !index.HasManifest(dir) {
		return "", false
	}
	return dir, true
}

func repoCheckoutRefreshAllowed(dir string) bool {
	return dir != "" && index.HasManifest(dir) && !index.RebuildInProgress(dir)
}

type symStrWriter struct {
	ids   map[string]uint32
	strs  []string
	bytes int
}

func (w *symStrWriter) id(s string) uint32 {
	if id, ok := w.ids[s]; ok {
		return id
	}
	if w.ids == nil {
		w.ids = make(map[string]uint32, 1024)
	}
	id := uint32(len(w.strs)) //nolint:gosec // bounded by maxSymDiskStrings check before write
	w.ids[s] = id
	w.strs = append(w.strs, s)
	w.bytes += len(s)
	return id
}

type symBinWriter struct {
	b    []byte
	strs symStrWriter
}

func (w *symBinWriter) uvarint(v uint64) {
	w.b = binary.AppendUvarint(w.b, v)
}

func (w *symBinWriter) varint(v int64) {
	w.b = binary.AppendVarint(w.b, v)
}

func (w *symBinWriter) str(s string) {
	w.uvarint(uint64(w.strs.id(s)))
}

func (w *symBinWriter) nilableLen(n int, nonNil bool) bool {
	if !nonNil {
		w.uvarint(0)
		return false
	}
	w.uvarint(uint64(n) + 1) //nolint:gosec // n is a non-negative Go slice/map length
	return true
}

func (w *symBinWriter) strSlice(ss []string) {
	if !w.nilableLen(len(ss), ss != nil) {
		return
	}
	for _, s := range ss {
		w.str(s)
	}
}

func (w *symBinWriter) strBoolMap(m map[string]bool) {
	if !w.nilableLen(len(m), m != nil) {
		return
	}
	for k := range m {
		w.str(k)
	}
}

func (w *symBinWriter) strIntMap(m map[string]int) {
	if !w.nilableLen(len(m), m != nil) {
		return
	}
	for k, v := range m {
		w.str(k)
		w.varint(int64(v))
	}
}

func (w *symBinWriter) strInt64Map(m map[string]int64) {
	if !w.nilableLen(len(m), m != nil) {
		return
	}
	for k, v := range m {
		w.str(k)
		w.varint(v)
	}
}

type symBinReader struct {
	b    []byte
	strs []string
}

func (r *symBinReader) uvarint() (uint64, bool) {
	v, n := binary.Uvarint(r.b)
	if n <= 0 {
		return 0, false
	}
	r.b = r.b[n:]
	return v, true
}

func (r *symBinReader) varint() (int64, bool) {
	v, n := binary.Varint(r.b)
	if n <= 0 {
		return 0, false
	}
	r.b = r.b[n:]
	return v, true
}

func (r *symBinReader) str() (string, bool) {
	id, ok := r.uvarint()
	if !ok || id >= uint64(len(r.strs)) {
		return "", false
	}
	return r.strs[id], true
}

func (r *symBinReader) nilableLen() (int, bool, bool) {
	v, ok := r.uvarint()
	if !ok {
		return 0, false, false
	}
	if v == 0 {
		return 0, false, true
	}
	n := v - 1
	if n > maxSymDiskEntries {
		return 0, false, false
	}
	return int(n), true, true
}

func (r *symBinReader) strSlice() ([]string, bool) {
	n, nonNil, ok := r.nilableLen()
	if !ok || !nonNil {
		return nil, ok
	}
	if n > len(r.b) {
		return nil, false
	}
	out := make([]string, n)
	for i := range n {
		s, sok := r.str()
		if !sok {
			return nil, false
		}
		out[i] = s
	}
	return out, true
}

func (r *symBinReader) strBoolMap() (map[string]bool, bool) {
	n, nonNil, ok := r.nilableLen()
	if !ok || !nonNil {
		return nil, ok
	}
	if n > len(r.b) {
		return nil, false
	}
	out := make(map[string]bool, n)
	for range n {
		k, sok := r.str()
		if !sok {
			return nil, false
		}
		out[k] = true
	}
	return out, true
}

func (r *symBinReader) strIntMap() (map[string]int, bool) {
	n, nonNil, ok := r.nilableLen()
	if !ok || !nonNil {
		return nil, ok
	}
	if n*2 > len(r.b) {
		return nil, false
	}
	out := make(map[string]int, n)
	for range n {
		k, sok := r.str()
		if !sok {
			return nil, false
		}
		v, vok := r.varint()
		if !vok {
			return nil, false
		}
		out[k] = int(v)
	}
	return out, true
}

func (r *symBinReader) strInt64Map() (map[string]int64, bool) {
	n, nonNil, ok := r.nilableLen()
	if !ok || !nonNil {
		return nil, ok
	}
	if n*2 > len(r.b) {
		return nil, false
	}
	out := make(map[string]int64, n)
	for range n {
		k, sok := r.str()
		if !sok {
			return nil, false
		}
		v, vok := r.varint()
		if !vok {
			return nil, false
		}
		out[k] = v
	}
	return out, true
}

func encodeRepoSymbolMap(idx repoSymbolMap) ([]byte, bool) {
	if idx.timedOut {
		return nil, false
	}
	var hdr [repoSymbolDiskHdrLen]byte
	copy(hdr[:8], repoSymbolDiskMagic)
	binary.LittleEndian.PutUint32(hdr[8:12], repoSymbolDiskVersion)
	if idx.capped {
		hdr[12] = 1
	}
	var atNano int64
	if !idx.at.IsZero() {
		atNano = idx.at.UnixNano()
	}
	binary.LittleEndian.PutUint64(hdr[13:21], uint64(atNano))

	var w symBinWriter
	if w.nilableLen(len(idx.files), idx.files != nil) {
		for _, f := range idx.files {
			w.str(f.rel)
			w.str(f.stem)
			w.str(f.pkg)
			w.strBoolMap(f.stemWords)
			w.strBoolMap(f.declExact)
			w.strBoolMap(f.declWords)
			w.strIntMap(f.bodyWords)
		}
	}
	if w.nilableLen(len(idx.byStem), idx.byStem != nil) {
		for k, ss := range idx.byStem {
			w.str(k)
			w.strSlice(ss)
		}
	}
	w.strIntMap(idx.byDir)
	w.strIntMap(idx.stemDF)
	w.strIntMap(idx.declDF)
	w.strIntMap(idx.structDF)
	w.strIntMap(idx.bodyDF)
	if w.nilableLen(len(idx.firstDecl), idx.firstDecl != nil) {
		for k, loc := range idx.firstDecl {
			w.str(k)
			w.str(loc.rel)
			w.varint(int64(loc.line))
			w.str(loc.sig)
		}
	}
	w.strInt64Map(idx.dirMtimes)
	w.strInt64Map(idx.fileMtimes)
	w.strInt64Map(idx.fileSizes)
	if len(w.strs.strs) > maxSymDiskStrings || w.strs.bytes > int(^uint32(0)>>1) {
		return nil, false
	}

	out := make([]byte, repoSymbolDiskHdrLen, repoSymbolDiskHdrLen+24+len(w.strs.strs)*2+w.strs.bytes+len(w.b))
	copy(out, hdr[:])
	out = binary.AppendUvarint(out, uint64(max(0, idx.numFiles)))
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

func parseRepoSymbolHeader(data []byte) (time.Time, bool) {
	at, ok, _ := parseRepoSymbolHeaderSnapshot(data, false)
	return at, ok
}

func parseRepoSymbolHeaderSnapshot(data []byte, allowExpired bool) (time.Time, bool, bool) {
	if len(data) < repoSymbolDiskHdrLen || string(data[:8]) != repoSymbolDiskMagic {
		return time.Time{}, false, false
	}
	if binary.LittleEndian.Uint32(data[8:12]) != repoSymbolDiskVersion || data[12] > 1 {
		return time.Time{}, false, false
	}
	atNano := int64(binary.LittleEndian.Uint64(data[13:21])) //nolint:gosec // signed UnixNano bit-preserved in fixed header
	if atNano == 0 {
		return time.Time{}, false, false
	}
	at := time.Unix(0, atNano)
	expired := time.Since(at) >= repoSymbolDiskTTL
	if expired && !allowExpired {
		return time.Time{}, false, true
	}
	return at, true, expired
}

func (r *symBinReader) readSymStringPool() (int, bool) {
	numFiles, ok := r.uvarint()
	if !ok || numFiles > maxSymDiskEntries {
		return 0, false
	}
	strCount, ok := r.uvarint()
	if !ok || strCount > maxSymDiskStrings {
		return 0, false
	}
	poolBytes, ok := r.uvarint()
	if !ok || poolBytes > uint64(len(r.b)) || poolBytes > uint64(^uint32(0)>>1) {
		return 0, false
	}
	if strCount > uint64(len(r.b))-poolBytes {
		return 0, false
	}
	offsets := make([]uint32, strCount+1)
	var cursor uint64
	for i := range int(strCount) {
		slen, lok := r.uvarint()
		if !lok || slen > poolBytes-cursor {
			return 0, false
		}
		cursor += slen
		offsets[i+1] = uint32(cursor) //nolint:gosec // cursor <= poolBytes <= math.MaxInt32
	}
	if cursor != poolBytes || uint64(len(r.b)) < poolBytes {
		return 0, false
	}
	pool := string(r.b[:poolBytes])
	r.b = r.b[poolBytes:]
	strs := make([]string, strCount)
	for i := range int(strCount) {
		strs[i] = pool[offsets[i]:offsets[i+1]]
	}
	r.strs = strs
	return int(numFiles), true
}

func (r *symBinReader) readFileEntries() ([]repoFileEntry, bool) {
	nFiles, filesNonNil, ok := r.nilableLen()
	if !ok || nFiles > len(r.b) {
		return nil, false
	}
	if !filesNonNil {
		return nil, true
	}
	files := make([]repoFileEntry, nFiles)
	for i := range nFiles {
		rel, ok1 := r.str()
		stem, ok2 := r.str()
		pkg, ok3 := r.str()
		sw, ok4 := r.strBoolMap()
		de, ok5 := r.strBoolMap()
		dw, ok6 := r.strBoolMap()
		bw, ok7 := r.strIntMap()
		if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 || !ok7 {
			return nil, false
		}
		files[i] = repoFileEntry{
			rel:       rel,
			stem:      stem,
			pkg:       pkg,
			stemWords: sw,
			declExact: de,
			declWords: dw,
			bodyWords: bw,
		}
	}
	return files, true
}

func (r *symBinReader) readStemSliceMap() (map[string][]string, bool) {
	nStem, stemNonNil, ok := r.nilableLen()
	if !ok || nStem > len(r.b) {
		return nil, false
	}
	if !stemNonNil {
		return nil, true
	}
	byStem := make(map[string][]string, nStem)
	for range nStem {
		k, okK := r.str()
		ss, okS := r.strSlice()
		if !okK || !okS {
			return nil, false
		}
		byStem[k] = ss
	}
	return byStem, true
}

func (r *symBinReader) readFirstDeclMap() (map[string]symbolDeclLoc, bool) {
	nDecls, declsNonNil, ok := r.nilableLen()
	if !ok || nDecls*4 > len(r.b) {
		return nil, false
	}
	if !declsNonNil {
		return nil, true
	}
	firstDecl := make(map[string]symbolDeclLoc, nDecls)
	for range nDecls {
		k, okK := r.str()
		rel, okR := r.str()
		line, okL := r.varint()
		sig, okS := r.str()
		if !okK || !okR || !okL || !okS {
			return nil, false
		}
		firstDecl[k] = symbolDeclLoc{rel: rel, line: int(line), sig: sig}
	}
	return firstDecl, true
}

func decodeRepoSymbolMap(data []byte, cwd string) (repoSymbolMap, bool) {
	idx, ok, _ := decodeRepoSymbolMapSnapshot(data, cwd, false)
	return idx, ok
}

func decodeRepoSymbolMapSnapshot(data []byte, cwd string, allowExpired bool) (repoSymbolMap, bool, bool) {
	at, ok, expired := parseRepoSymbolHeaderSnapshot(data, allowExpired)
	if !ok {
		return repoSymbolMap{}, false, expired
	}
	r := symBinReader{b: data[repoSymbolDiskHdrLen:]}
	numFiles, ok := r.readSymStringPool()
	if !ok {
		return repoSymbolMap{}, false, false
	}
	files, okFiles := r.readFileEntries()
	byStem, okStem := r.readStemSliceMap()
	byDir, ok1 := r.strIntMap()
	stemDF, ok2 := r.strIntMap()
	declDF, ok3 := r.strIntMap()
	structDF, ok4 := r.strIntMap()
	bodyDF, ok5 := r.strIntMap()
	firstDecl, okDecls := r.readFirstDeclMap()
	dirMtimes, ok6 := r.strInt64Map()
	fileMtimes, ok7 := r.strInt64Map()
	fileSizes, ok8 := r.strInt64Map()
	if !okFiles || !okStem || !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !okDecls || !ok6 || !ok7 || !ok8 || len(r.b) != 0 {
		return repoSymbolMap{}, false, false
	}

	var cleanCWD string
	if cwd != "" {
		cleanCWD = filepath.Clean(cwd)
	}
	idx := repoSymbolMap{
		at:         at,
		cwd:        cleanCWD,
		files:      files,
		byStem:     byStem,
		byDir:      byDir,
		stemDF:     stemDF,
		declDF:     declDF,
		structDF:   structDF,
		bodyDF:     bodyDF,
		firstDecl:  firstDecl,
		dirMtimes:  dirMtimes,
		fileMtimes: fileMtimes,
		fileSizes:  fileSizes,
		numFiles:   numFiles,
		capped:     data[12] == 1,
	}
	populateStemSuffixIndex(&idx)
	return idx, true, expired
}

func populateStemSuffixIndex(idx *repoSymbolMap) {
	if idx == nil || len(idx.files) == 0 {
		return
	}
	m := make(map[string][]int, len(idx.files))
	for fi, f := range idx.files {
		stem := f.stem
		for pos := 0; pos < len(stem); {
			us := strings.IndexByte(stem[pos:], '_')
			if us < 0 {
				break
			}
			start := pos + us + 1
			sub := stem[start:]
			if len(sub) >= 10 && !slices.Contains(m[sub], fi) {
				m[sub] = append(m[sub], fi)
			}
			pos = start
		}
	}
	idx.byStemSuffix = m
}

func loadRepoSymbolMapFromDisk(dir, scanRoot, cwd string) (repoSymbolMap, bool) {
	idx, ok, _ := loadRepoSymbolMapDiskSnapshot(dir, scanRoot, cwd, false)
	return idx, ok
}

func loadRepoSymbolMapDiskSnapshot(dir, scanRoot, cwd string, allowExpired bool) (repoSymbolMap, bool, bool) {
	data, err := os.ReadFile(repoSymbolDiskPath(dir, scanRoot, cwd))
	if err != nil {
		return repoSymbolMap{}, false, false
	}
	idx, ok, expired := decodeRepoSymbolMapSnapshot(data, cwd, allowExpired)
	if !ok || !repoSymbolMapMtimesMatch(idx) {
		return repoSymbolMap{}, false, false
	}
	return idx, true, expired
}

func saveRepoSymbolMapToDisk(dir, scanRoot, cwd string, idx repoSymbolMap) {
	data, ok := encodeRepoSymbolMap(idx)
	if !ok {
		return
	}
	_ = atomicfile.Write(repoSymbolDiskPath(dir, scanRoot, cwd), data, 0o600)
}

func repoSymbolMapCached(dir, cwd string) (repoSymbolMap, bool, bool) {
	if cwd == "" || policy.SourceHintsOff() {
		return repoSymbolMap{}, true, false
	}
	scanRoot := safeScanRoot(cwd)
	if scanRoot == "" {
		return repoSymbolMap{}, true, false
	}
	return repoSymbolMapCachedForRoot(dir, scanRoot, cwd, true)
}

func repoSymbolMapCachedForRoot(dir, scanRoot, cwd string, allowExpired bool) (repoSymbolMap, bool, bool) {
	ep := currentReadOnlyEvalEpoch()
	cleanCWD := filepath.Clean(cwd)
	if v, ok := repoSymbolMapCache.Load(scanRoot); ok {
		if cached, ok := v.(repoSymbolMap); ok && cached.cwd == cleanCWD && !cached.at.IsZero() {
			if ep != 0 && cached.evalEpoch == ep {
				return cached, true, false
			}
			expired := time.Since(cached.at) >= 5*time.Second
			if (!expired || allowExpired) && repoSymbolMapMtimesMatch(cached) {
				if ep != 0 {
					cached.evalEpoch = ep
					cached.at = time.Now()
					expired = false
					storeBoundedSyncMap(&repoSymbolMapCache, scanRoot, cached, maxRepoSymbolMapEntries)
				}
				return cached, true, expired
			}
		}
	}
	if diskDir, ok := repoSymbolDiskCacheAllowedFor(dir); ok {
		if disk, hit, expired := loadRepoSymbolMapDiskSnapshot(diskDir, scanRoot, cwd, allowExpired); hit {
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
			storeBoundedSyncMap(&repoSymbolMapCache, scanRoot, disk, maxRepoSymbolMapEntries)
			return disk, true, expired
		}
	}
	return repoSymbolMap{}, false, false
}

func loadRepoSymbolMap(cwd string) repoSymbolMap {
	return loadRepoSymbolMapTo("", cwd)
}

func loadRepoSymbolMapTo(dir, cwd string) repoSymbolMap {
	if cwd == "" || policy.SourceHintsOff() {
		return repoSymbolMap{}
	}
	scanRoot := safeScanRoot(cwd)
	if scanRoot == "" {
		return repoSymbolMap{}
	}
	cleanCWD := filepath.Clean(cwd)
	if cached, hit, expired := repoSymbolMapCachedForRoot(dir, scanRoot, cwd, false); hit && !expired {
		return cached
	}
	fi, err := os.Stat(scanRoot)
	if err != nil || !fi.IsDir() {
		return repoSymbolMap{}
	}
	idx := repoSymbolMap{
		cwd:        cleanCWD,
		byStem:     map[string][]string{},
		byDir:      map[string]int{},
		stemDF:     map[string]int{},
		declDF:     map[string]int{},
		structDF:   map[string]int{},
		bodyDF:     map[string]int{},
		firstDecl:  map[string]symbolDeclLoc{},
		dirMtimes:  map[string]int64{},
		fileMtimes: map[string]int64{},
		fileSizes:  map[string]int64{},
	}
	repoSymbolMapWalks.Add(1)
	scanStart := time.Now()
	var bytesRead int64
	_ = filepath.WalkDir(scanRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil //nolint:nilerr // unreadable paths skipped during best-effort walk
		}
		if d.IsDir() {
			name := d.Name()
			if p != scanRoot && (isSkippedScanDir(name) || name == "testdata") {
				return filepath.SkipDir
			}
			// Use os.Stat so recorded directory mtimes match repoSymbolMapMtimesMatch
			// on Windows NTFS, where DirEntry.Info reads the parent directory's cached
			// entry rather than the directory's own file record.
			if info, infoErr := os.Stat(p); infoErr == nil {
				idx.dirMtimes[p] = info.ModTime().UnixNano()
			}
			return nil
		}
		if len(idx.files) >= repoSymbolScanMaxFiles {
			idx.capped = true
			return filepath.SkipAll
		}
		if repoSymbolScanMaxBytes > 0 && bytesRead >= repoSymbolScanMaxBytes {
			idx.capped = true
			return filepath.SkipAll
		}
		if repoSymbolScanBudget > 0 && len(idx.files) >= repoSymbolScanMinFilesBeforeDeadline && time.Since(scanStart) >= repoSymbolScanBudget {
			idx.capped = true
			idx.timedOut = true
			return filepath.SkipAll
		}
		if !indexWalkedRepoFileBounded(cwd, scanRoot, p, d, &idx, &bytesRead) {
			return filepath.SkipAll
		}
		return nil
	})
	idx.numFiles = len(idx.files)
	populateStemSuffixIndex(&idx)
	if idx.numFiles > 64 {
		idx.fileMtimes = nil
		idx.fileSizes = nil
	}
	idx.at = time.Now()
	idx.evalEpoch = currentReadOnlyEvalEpoch()
	storeBoundedSyncMap(&repoSymbolMapCache, scanRoot, idx, maxRepoSymbolMapEntries)
	if !inReadOnlyEval() {
		if diskDir, ok := repoSymbolDiskCacheAllowedFor(dir); ok && len(idx.dirMtimes) > 0 && !idx.timedOut {
			saveRepoSymbolMapToDisk(diskDir, scanRoot, cwd, idx)
		}
	}
	return idx
}

func ensureRepoFileByRelWith(cwd string, qWords map[string]bool, symIdx *repoSymbolMap, byRel *map[string]repoFileEntry, loader func(string) repoSymbolMap) {
	if policy.SourceHintsOff() || len(qWords) == 0 || *byRel != nil || symIdx.numFiles != 0 {
		return
	}
	*symIdx = loader(cwd)
	*byRel = buildRepoFileByRel(*symIdx)
}

func indexWalkedRepoFileBounded(cwd, scanRoot, p string, d fs.DirEntry, idx *repoSymbolMap, bytesRead *int64) bool {
	if !isLocalizableSourcePath(p, d.Name()) {
		return true
	}
	rel, err := filepath.Rel(cwd, p)
	if err != nil || strings.HasPrefix(rel, "..") {
		r2, err2 := filepath.Rel(scanRoot, p)
		if err2 != nil || strings.HasPrefix(r2, "..") {
			return true
		}
		rel = r2
	}
	info, infoErr := d.Info()
	if len(idx.files) < 64 {
		if st, stErr := os.Stat(p); stErr == nil {
			info, infoErr = st, nil
			idx.fileMtimes[p] = st.ModTime().UnixNano()
			idx.fileSizes[p] = st.Size()
		}
	}
	maxFile := maxRepoSymbolFileBytes
	if infoErr == nil && info.Mode().IsRegular() && info.Size() >= 0 && (maxFile <= 0 || info.Size() <= maxFile) {
		if repoSymbolScanMaxBytes > 0 && bytesRead != nil && *bytesRead+info.Size() > repoSymbolScanMaxBytes {
			idx.capped = true
			return false
		}
	}
	rel = filepath.ToSlash(rel)
	ext := filepath.Ext(d.Name())
	stem := strings.ToLower(strings.TrimSuffix(d.Name(), ext))
	pkg := strings.ToLower(filepath.Base(filepath.Dir(rel)))
	if pkg == "." {
		pkg = ""
	}
	entry := repoFileEntry{
		rel:       rel,
		stem:      stem,
		pkg:       pkg,
		stemWords: map[string]bool{},
		declExact: map[string]bool{},
		declWords: map[string]bool{},
		bodyWords: map[string]int{},
	}
	seenStruct := map[string]bool{}
	seenBody := map[string]bool{}
	for _, w := range splitIdentifierWords(stem) {
		addIndexedStructWord(w, entry.stemWords, seenStruct)
	}
	addIndexedStructWord(pkg, nil, seenStruct)
	if infoErr == nil && info.Mode().IsRegular() && info.Size() >= 0 && (maxFile <= 0 || info.Size() <= maxFile) {
		if repoSymbolScanHook != nil {
			repoSymbolScanHook(p)
		}
		if content, n, ok := readBoundedRepoSource(p, maxFile); ok {
			if bytesRead != nil {
				*bytesRead += n
			}
			indexRepoFileDecls(rel, content, &entry, seenStruct, idx.firstDecl)
			indexFileBodyWords(content, entry.bodyWords, seenBody)
		}
	}
	idx.files = append(idx.files, entry)
	idx.byStem[stem] = append(idx.byStem[stem], rel)
	if dirRel := filepath.ToSlash(filepath.Dir(rel)); dirRel != "." {
		idx.byDir[dirRel]++
	}
	idx.stemDF[stem]++
	for dName := range entry.declExact {
		idx.declDF[dName]++
	}
	for w := range seenStruct {
		idx.structDF[w]++
	}
	for w := range seenBody {
		idx.bodyDF[w]++
	}
	return true
}

func readBoundedRepoSource(p string, maxFile int64) (string, int64, bool) {
	f, err := os.Open(p)
	if err != nil {
		return "", 0, false
	}
	defer f.Close()
	var r io.Reader = f
	if maxFile > 0 {
		r = io.LimitReader(f, maxFile+1)
	}
	raw, err := io.ReadAll(r)
	if err != nil {
		return "", 0, false
	}
	n := int64(len(raw))
	if maxFile > 0 && n > maxFile {
		return "", n, false
	}
	return string(raw), n, true
}

func addIndexedStructWord(w string, target, seenStruct map[string]bool) {
	if len(w) < 3 || localizeStopWords[w] || commonThreeLetterStopWords[w] {
		return
	}
	if target != nil {
		target[w] = true
	}
	seenStruct[w] = true
	if r := asciiMorphRoot(w); r != w && len(r) >= 4 && !localizeStopWords[r] {
		if target != nil {
			target[r] = true
		}
		seenStruct[r] = true
	}
}

func indexRepoFileDecls(rel, content string, entry *repoFileEntry, seenStruct map[string]bool, firstDecl map[string]symbolDeclLoc) {
	lines := strings.Split(content, "\n")
	for i := 0; i < len(lines); i++ {
		collapsed, endIdx := collapseDeclarationWindow(lines, i)
		if collapsed == "" {
			continue
		}
		if id, sig := parseDeclarationLine(collapsed); id != "" && sig != "" {
			lowID := strings.ToLower(id)
			entry.declExact[lowID] = true
			seenStruct[lowID] = true
			if prev, exists := firstDecl[lowID]; !exists || len(rel) < len(prev.rel) {
				firstDecl[lowID] = symbolDeclLoc{
					rel:  rel,
					line: i + 1,
					sig:  clipDeclSignature(sig),
				}
			}
			for _, w := range splitIdentifierWords(id) {
				addIndexedStructWord(w, entry.declWords, seenStruct)
			}
		}
		if endIdx > i {
			i = endIdx
		}
	}
}

var commonFourLetterBodyStop = map[string]bool{
	"func": true, "type": true, "true": true, "null": true, "none": true,
	"self": true, "this": true, "else": true, "case": true, "goto": true,
	"byte": true, "uint": true, "bool": true, "char": true, "void": true,
	"long": true, "enum": true, "impl": true, "move": true, "loop": true,
	"main": true, "init": true, "test": true, "mock": true, "stub": true,
	"todo": true, "errs": true, "args": true, "opts": true, "name": true,
	"path": true, "data": true, "item": true, "list": true, "text": true,
	"line": true, "user": true, "call": true, "want": true, "have": true,
	"chan": true, "iota": true, "into": true, "from": true, "with": true,
	"when": true, "then": true, "that": true, "what": true, "only": true,
	"each": true, "more": true, "some": true, "used": true, "note": true,
	"done": true, "prev": true, "next": true, "last": true,
}

func indexFileBodyWords(content string, bodyWords map[string]int, seenBody map[string]bool) {
	// After eight identical spellings, every emitted word has reached its
	// frequency cap. Bound the temporary table even for unique-heavy files.
	var repeats map[string]uint8
	if len(content) >= 4096 {
		repeats = make(map[string]uint8, 128)
	}
	addBodyToken := func(w string, borrowed bool) {
		n := bodyWords[w]
		if n >= 8 || localizeStopWords[w] || commonFourLetterBodyStop[w] {
			return
		}
		// Tokens may be slices of content. Retain only the small key, not
		// the entire source file through a map entry.
		if borrowed {
			w = strings.Clone(w)
		}
		bodyWords[w] = n + 1
		seenBody[w] = true
	}
	flush := func(tok string) {
		if len(tok) < 4 || len(tok) > 48 {
			return
		}
		if repeats != nil {
			if n, ok := repeats[tok]; ok {
				if n == 8 {
					return
				}
				repeats[tok] = n + 1
			} else if len(repeats) < 256 {
				repeats[tok] = 1
			}
		}
		low := strings.ToLower(tok)
		borrowed := low == tok
		addBodyToken(low, borrowed)
		if r := asciiMorphRoot(low); r != low && len(r) >= 5 {
			addBodyToken(r, borrowed)
		}
		if hasMixedCaseOrUnderscore(tok) {
			visitASCIIBodyIdentifierWords(tok, func(word string) {
				if len(word) < 5 {
					return
				}
				sub := strings.ToLower(word)
				borrowed := sub == word
				addBodyToken(sub, borrowed)
				if r := asciiMorphRoot(sub); r != sub && len(r) >= 5 {
					addBodyToken(r, borrowed)
				}
			})
		}
	}
	// The grammar is ASCII only; every non-ASCII byte is a separator,
	// just as a non-ASCII rune was. Slice tokens without decoding/copying.
	start := 0
	for i := 0; i < len(content); i++ {
		c := content[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' {
			continue
		}
		flush(content[start:i])
		start = i + 1
	}
	flush(content[start:])
}

// Body tokens are already ASCII. Visit the same camel/snake-case subwords
// as splitIdentifierWords without allocating a rune buffer or result slice.
func visitASCIIBodyIdentifierWords(tok string, visit func(string)) {
	start := 0
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if c == '_' {
			if start < i {
				visit(tok[start:i])
			}
			start = i + 1
			continue
		}
		if i <= start || c < 'A' || c > 'Z' {
			continue
		}
		prev := tok[i-1]
		if (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z' && i+1 < len(tok) && tok[i+1] >= 'a' && tok[i+1] <= 'z') {
			visit(tok[start:i])
			start = i
		}
	}
	if start < len(tok) {
		visit(tok[start:])
	}
}
