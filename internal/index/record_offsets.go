package index

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
)

// recordOffsetsFile lists, per session, where its records sit in records.bin.
// Loading one session used to walk the whole log, 200 MB on a real store, for
// every caller that wanted a few sessions: the session-start hook, recall's
// lineage and identity lookups, the friction texts.
//
// It is a cache the log is checked against, never the other way round. The
// header names how much of the log it covers and fingerprints that span, so a
// log rewritten under it is read whole as before; records past the covered
// span (an append since the table was written) are read by walking that tail
// alone. A table missing, stale or unreadable costs the walk it replaced and
// nothing else.
const recordOffsetsFile = "recoffsets.bin"

var recordOffsetsMagic = [8]byte{'D', 'J', 'R', 'O', 'F', 'F', '0', '1'}

// recordOffsetsHeaderSize is the magic, the covered size, the record count,
// the fingerprint and the key count.
const recordOffsetsHeaderSize = 8 + 8 + 8 + sha256.Size + 4

// recordOffsetsRefreshFloor is the tail a pass leaves to the readers' walk
// before it writes the table again. Readers walk an uncovered tail anyway, and
// rewriting the table on every append would cost each hook pass a few MB of
// writes for a tail a reader skips in a millisecond.
var recordOffsetsRefreshFloor int64 = 4 << 20

// recordOffsetsRefreshShare is the same floor as a share of the covered log.
var recordOffsetsRefreshShare int64 = 16

// recordLogFingerprint hashes three windows of the log's first size bytes:
// its start, its middle and its end. A log rewritten under a table changes
// at least one of them unless the rewrite reproduced those bytes exactly.
func recordLogFingerprint(f *os.File, size int64) ([sha256.Size]byte, error) {
	if size < 0 {
		return [sha256.Size]byte{}, fmt.Errorf("%w: negative record log size %d", errCorruptIndex, size)
	}
	const window = 4096
	h := sha256.New()
	var lenb [8]byte
	binary.LittleEndian.PutUint64(lenb[:], uint64(size))
	h.Write(lenb[:])
	buf := make([]byte, window)
	for _, at := range []int64{0, size / 2, size - window} {
		if at < 0 {
			at = 0
		}
		n := min(int64(window), size-at)
		if n <= 0 {
			continue
		}
		if _, err := f.ReadAt(buf[:n], at); err != nil {
			return [sha256.Size]byte{}, err
		}
		h.Write(buf[:n])
	}
	var out [sha256.Size]byte
	copy(out[:], h.Sum(nil))
	return out, nil
}

func keyHash(key string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	return h.Sum64()
}

// recordOffsets is a decoded table: every key's record offsets, ascending.
type recordOffsets struct {
	covered int64
	logSize int64
	records int64
	byKey   map[string][]int64
}

// scanRecordOffsets walks records.bin from start to end, reading only each
// record's key, and adds every record's offset under its key.
func scanRecordOffsets(f *os.File, t *recordTables, start, end int64, into map[string][]int64) (int64, error) {
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		return 0, err
	}
	r := bufio.NewReaderSize(io.LimitReader(f, end-start), 1024*1024)
	n, scanned, err := scanRecordOffsetsRange(r, t, start, end, nil, into)
	if err != nil {
		return 0, err
	}
	atomic.AddInt64(&recordOffsetsScanned, scanned)
	return n, nil
}

const maxCopyCheckTailWalkBytes int64 = 256 << 20

// scanRecordOffsetsTail scans headers in [start, end) without mutating f's
// cursor or recordOffsetsScanned, appending live offsets whose key is in want
// (or all live keys when want is nil).
func scanRecordOffsetsTail(f *os.File, t *recordTables, start, end int64, want map[string]bool, into map[string][]int64) (int64, error) {
	if start >= end {
		return 0, nil
	}
	sr := io.NewSectionReader(f, start, end-start)
	bufSize := int(min(max(end-start, 4096), 1024*1024))
	r := bufio.NewReaderSize(sr, bufSize)
	n, _, err := scanRecordOffsetsRange(r, t, start, end, want, into)
	return n, err
}

func scanRecordOffsetsRange(r *bufio.Reader, t *recordTables, start, end int64, want map[string]bool, into map[string][]int64) (int64, int64, error) {
	off := start
	dead := t.deadFrom(start)
	var n, scanned int64
	var hdr [4]byte
	for off < end {
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return 0, 0, err
		}
		size := int64(binary.LittleEndian.Uint32(hdr[:]))
		if size > maxRecordSize {
			return 0, 0, fmt.Errorf("%w: record length %d exceeds cap", errCorruptIndex, size)
		}
		head, err := r.Peek(int(min(size, binary.MaxVarintLen64)))
		if err != nil && len(head) == 0 {
			return 0, 0, err
		}
		kid, un := binary.Uvarint(head)
		if un <= 0 {
			return 0, 0, errShortRecord
		}
		if !dead.at(off) {
			key := t.lookup(kid)
			if want == nil || want[key] {
				into[key] = append(into[key], off)
				n++
			}
		}
		if _, err := r.Discard(int(size)); err != nil {
			return 0, 0, err
		}
		off += 4 + size
		scanned++
	}
	return n, scanned, nil
}

// recordOffsetsScanned counts the records walked to build offset tables; a
// test tells a pass that wrote its own table from one that walked the log.
var recordOffsetsScanned int64

// writeRecordOffsets brings the table in dir up to the first size bytes of
// its log. A table that still covers a prefix of the log is extended by
// walking the rest; anything else is built from a walk of the whole log. It
// is skipped while the uncovered tail is small, which readers walk themselves.
func writeRecordOffsets(dir string, t *recordTables, size int64) error {
	path := filepath.Join(dir, "records.bin")
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if fi, statErr := f.Stat(); statErr != nil {
		return statErr
	} else if fi.Size() < size {
		size = fi.Size()
	}
	byKey := map[string][]int64{}
	start, records := int64(0), int64(0)
	if covered, ok := recordOffsetsCover(dir, f); ok && covered <= size {
		if size-covered < max(recordOffsetsRefreshFloor, covered/recordOffsetsRefreshShare) || size == covered {
			return nil
		}
		if old, offsetsErr := readRecordOffsetsFor(dir, f, nil); offsetsErr == nil {
			byKey, start, records = old.byKey, old.covered, old.records
		}
	}
	n, err := scanRecordOffsets(f, t, start, size, byKey)
	if err != nil {
		// A log the walk cannot read to the end gets no table: readers walk it
		// as they did before, and say what is wrong with it.
		_ = os.Remove(filepath.Join(dir, recordOffsetsFile))
		return err
	}
	fp, err := recordLogFingerprint(f, size)
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, recordOffsetsFile), encodeRecordOffsets(size, records+n, fp, byKey))
}

func encodeRecordOffsets(covered, records int64, fp [sha256.Size]byte, byKey map[string][]int64) []byte {
	type entry struct {
		hash uint64
		key  string
	}
	entries := make([]entry, 0, len(byKey))
	for k := range byKey {
		entries = append(entries, entry{keyHash(k), k})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].hash != entries[j].hash {
			return entries[i].hash < entries[j].hash
		}
		return entries[i].key < entries[j].key
	})
	var data bytes.Buffer
	dir := make([]byte, 0, 16*len(entries))
	var tmp [binary.MaxVarintLen64]byte
	for _, e := range entries {
		dir = binary.LittleEndian.AppendUint64(dir, e.hash)
		dir = binary.LittleEndian.AppendUint64(dir, uint64(data.Len())) //nolint:gosec // lengths are non-negative
		data.Write(tmp[:binary.PutUvarint(tmp[:], uint64(len(e.key)))])
		data.WriteString(e.key)
		offs := byKey[e.key]
		// Deltas, so in log order, as a walk lists them. A pass appending to
		// the log gathers out of order a turn a rewrite moves to a session's
		// kept copy: written at the end, it comes ahead of the copy's own
		// records, which stay where they were (#5522).
		if !slices.IsSorted(offs) {
			slices.Sort(offs)
		}
		data.Write(tmp[:binary.PutUvarint(tmp[:], uint64(len(offs)))])
		prev := int64(0)
		for _, o := range offs {
			data.Write(tmp[:binary.PutUvarint(tmp[:], uint64(o-prev))]) //nolint:gosec // offsets ascend
			prev = o
		}
	}
	out := make([]byte, 0, recordOffsetsHeaderSize+len(dir)+data.Len())
	out = append(out, recordOffsetsMagic[:]...)
	out = binary.LittleEndian.AppendUint64(out, uint64(covered)) //nolint:gosec // file sizes are non-negative
	out = binary.LittleEndian.AppendUint64(out, uint64(records)) //nolint:gosec // record counts are non-negative
	out = append(out, fp[:]...)
	out = binary.LittleEndian.AppendUint32(out, uint32(len(entries))) //nolint:gosec // keys are far fewer than 2^32
	out = append(out, dir...)
	return append(out, data.Bytes()...)
}

var errNoRecordOffsets = errors.New("no record offsets")

// recordOffsetsDataStart validates the table key count against b and returns
// the key count, directory offset, and variable-length data offset.
func recordOffsetsDataStart(b []byte) (nkeys, dirStart, dataStart int, ok bool) {
	if len(b) < recordOffsetsHeaderSize {
		return 0, 0, 0, false
	}
	dirStart = recordOffsetsHeaderSize
	nkeysU := binary.LittleEndian.Uint32(b[24+sha256.Size:])
	if uint64(nkeysU) > uint64(len(b)-dirStart)/16 { //nolint:gosec // checked len(b) >= dirStart above
		return 0, 0, 0, false
	}
	nkeys = int(nkeysU)
	dataStart = dirStart + 16*nkeys
	return nkeys, dirStart, dataStart, true
}

// recordOffsetEntryAt reads entry i from the sorted directory and rejects any
// offset that exceeds the remaining data payload.
func recordOffsetEntryAt(b []byte, dirStart, dataStart, i int) (uint64, int) {
	p := dirStart + 16*i
	if i < 0 || p < dirStart || p+16 > dataStart || dataStart > len(b) {
		return 0, -1
	}
	rawOff := binary.LittleEndian.Uint64(b[p+8:])
	if rawOff > uint64(len(b)-dataStart) { //nolint:gosec // checked dataStart <= len(b) above
		return binary.LittleEndian.Uint64(b[p:]), -1
	}
	return binary.LittleEndian.Uint64(b[p:]), int(rawOff) //nolint:gosec // bounded to remaining payload length above
}

// decodeRecordOffsetList decodes a count-prefixed delta-uvarint offset list at
// p, rejecting deltas that overflow int64 or place an offset at or past maxOff.
func decodeRecordOffsetList(b []byte, p int, maxOff int64) ([]int64, bool) {
	if p < 0 || p >= len(b) || maxOff < 0 {
		return nil, false
	}
	cnt, n := binary.Uvarint(b[p:])
	if n <= 0 || cnt > uint64(len(b)-p-n) { //nolint:gosec // n bytes were read from b[p:]
		return nil, false
	}
	p += n
	offs := make([]int64, 0, cnt)
	prev := int64(0)
	for range cnt {
		d, dn := binary.Uvarint(b[p:])
		if dn <= 0 {
			return nil, false
		}
		delta, ok := u64ToInt64(d)
		if !ok || delta >= maxOff-prev {
			return nil, false
		}
		p += dn
		prev += delta
		offs = append(offs, prev)
	}
	return offs, true
}

// recordOffsetsCover reads only the table's header and reports how much of
// the open log f it covers, when it still fits f.
func recordOffsetsCover(dir string, f *os.File) (int64, bool) {
	tf, err := openIndexBlobFile(filepath.Join(dir, recordOffsetsFile))
	if err != nil {
		return 0, false
	}
	defer func() { _ = tf.Close() }()
	var b [recordOffsetsHeaderSize]byte
	if _, err = io.ReadFull(tf, b[:]); err != nil || !bytes.Equal(b[:8], recordOffsetsMagic[:]) {
		return 0, false
	}
	covered, covOK := u64ToInt64(binary.LittleEndian.Uint64(b[8:]))
	if fi, statErr := f.Stat(); !covOK || statErr != nil || fi.Size() < covered {
		return 0, false
	}
	got, err := recordLogFingerprint(f, covered)
	if err != nil || !bytes.Equal(got[:], b[24:24+sha256.Size]) {
		return 0, false
	}
	return covered, true
}

// readRecordOffsetsFor reads the table in dir and checks it against the open
// log f. With keys it decodes only those keys' entries; with nil keys, all of
// them.
func readRecordOffsetsFor(dir string, f *os.File, keys map[string]bool) (recordOffsets, error) {
	fi, err := f.Stat()
	if err != nil {
		return recordOffsets{}, errNoRecordOffsets
	}
	if inReadOnlyBatch() {
		if bo, ok := batchRecOffsets(dir, f.Name(), fi.Size()); ok {
			if bo.missing {
				return recordOffsets{}, errNoRecordOffsets
			}
			return decodeRecordOffsetsKeys(bo.bytes, bo.covered, bo.logSize, bo.records, bo.nkeys, bo.dirStart, bo.dataStart, keys)
		}
	}
	b, err := readIndexBytes(filepath.Join(dir, recordOffsetsFile))
	if err != nil {
		if inReadOnlyBatch() {
			storeBatchRecOffsets(dir, &batchRecordOffsets{missing: true, logPath: f.Name(), logSize: fi.Size()})
		}
		return recordOffsets{}, errNoRecordOffsets
	}
	if len(b) < recordOffsetsHeaderSize || !bytes.Equal(b[:8], recordOffsetsMagic[:]) {
		if inReadOnlyBatch() {
			storeBatchRecOffsets(dir, &batchRecordOffsets{missing: true, logPath: f.Name(), logSize: fi.Size()})
		}
		return recordOffsets{}, errNoRecordOffsets
	}
	covered, covOK := u64ToInt64(binary.LittleEndian.Uint64(b[8:]))
	records, recOK := u64ToInt64(binary.LittleEndian.Uint64(b[16:]))
	var fp [sha256.Size]byte
	copy(fp[:], b[24:24+sha256.Size])
	nkeys, dirStart, dataStart, ok := recordOffsetsDataStart(b)
	if !ok || !covOK || !recOK || fi.Size() < covered {
		if inReadOnlyBatch() {
			storeBatchRecOffsets(dir, &batchRecordOffsets{missing: true, logPath: f.Name(), logSize: fi.Size()})
		}
		return recordOffsets{}, errNoRecordOffsets
	}
	if got, fpErr := recordLogFingerprint(f, covered); fpErr != nil || got != fp {
		if inReadOnlyBatch() {
			storeBatchRecOffsets(dir, &batchRecordOffsets{missing: true, logPath: f.Name(), logSize: fi.Size()})
		}
		return recordOffsets{}, errNoRecordOffsets
	}
	if inReadOnlyBatch() {
		storeBatchRecOffsets(dir, &batchRecordOffsets{
			logPath:   f.Name(),
			logSize:   fi.Size(),
			covered:   covered,
			records:   records,
			bytes:     b,
			nkeys:     nkeys,
			dirStart:  dirStart,
			dataStart: dataStart,
		})
	}
	return decodeRecordOffsetsKeys(b, covered, fi.Size(), records, nkeys, dirStart, dataStart, keys)
}

// cacheRecordOffsets returns only records in the manifest's committed prefix.
// An append can advance either the log or its offset table before the reader
// finishes. A short read inside the prefix must not become a cached result.
func cacheRecordOffsets(dir string, f *os.File, t *recordTables, keys map[string]bool, size int64) (map[string][]int64, error) {
	if size < 0 {
		return nil, errCorruptIndex
	}
	ro, err := readRecordOffsetsFor(dir, f, keys)
	// A newer table may already omit records this snapshot still sees.
	if err != nil || ro.covered > size {
		ro = recordOffsets{byKey: make(map[string][]int64, len(keys))}
	}
	_, err = scanRecordOffsetsTail(f, t, ro.covered, size, keys, ro.byKey)
	return ro.byKey, err
}

func cacheLogFingerprint(path string, size int64) []byte {
	if size <= 0 {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	fp, err := recordLogFingerprint(f, size)
	if err != nil {
		return nil
	}
	return fp[:]
}

// readRecordOffsetsWithTailFor reads recoffsets.bin for keys and, when a
// bounded uncovered tail exists in records.bin, extends ro.byKey up to
// ro.logSize by scanning only record headers in [ro.covered, ro.logSize).
func readRecordOffsetsWithTailFor(dir string, f *os.File, t *recordTables, keys map[string]bool) (recordOffsets, error) {
	ro, err := readRecordOffsetsFor(dir, f, keys)
	if err != nil || ro.covered >= ro.logSize {
		return ro, err
	}
	if ro.logSize-ro.covered > maxCopyCheckTailWalkBytes {
		return recordOffsets{}, errNoRecordOffsets
	}
	if inReadOnlyBatch() {
		tail, tailN, ok := batchRecOffsetsTail(dir, f.Name(), ro.logSize, ro.covered)
		if !ok {
			tail = map[string][]int64{}
			var terr error
			tailN, terr = scanRecordOffsetsTail(f, t, ro.covered, ro.logSize, nil, tail)
			if terr != nil {
				return recordOffsets{}, errNoRecordOffsets
			}
			storeBatchRecOffsetsTail(dir, f.Name(), ro.logSize, ro.covered, tailN, tail)
		}
		if keys == nil {
			for k, offs := range tail {
				ro.byKey[k] = append(ro.byKey[k], offs...)
			}
		} else {
			for k := range keys {
				if offs := tail[k]; len(offs) > 0 {
					ro.byKey[k] = append(ro.byKey[k], offs...)
				}
			}
		}
		ro.records += tailN
		ro.covered = ro.logSize
		return ro, nil
	}
	tailN, terr := scanRecordOffsetsTail(f, t, ro.covered, ro.logSize, keys, ro.byKey)
	if terr != nil {
		return recordOffsets{}, errNoRecordOffsets
	}
	ro.records += tailN
	ro.covered = ro.logSize
	return ro, nil
}

func decodeRecordOffsetsKeys(b []byte, covered, logSize, records int64, nkeys, dirStart, dataStart int, keys map[string]bool) (recordOffsets, error) {
	out := recordOffsets{covered: covered, logSize: logSize, records: records, byKey: map[string][]int64{}}
	entryAt := func(i int) (uint64, int) {
		return recordOffsetEntryAt(b, dirStart, dataStart, i)
	}
	decode := func(at int, want string) bool {
		p := dataStart + at
		if p < dataStart || p >= len(b) {
			return false
		}
		kl, n := binary.Uvarint(b[p:])
		if n <= 0 || kl > uint64(len(b)-p-n) { //nolint:gosec // n bytes were read from b[p:]
			return false
		}
		p += n
		key := string(b[p : p+int(kl)]) //nolint:gosec // kl is checked against len(b) above
		p += int(kl)                    //nolint:gosec // kl is checked against len(b) above
		if want != "" && key != want {
			return true
		}
		offs, listOK := decodeRecordOffsetList(b, p, covered)
		if !listOK {
			return false
		}
		out.byKey[key] = offs
		return true
	}
	if keys == nil {
		for i := range nkeys {
			_, at := entryAt(i)
			if !decode(at, "") {
				return recordOffsets{}, errNoRecordOffsets
			}
		}
		return out, nil
	}
	for key := range keys {
		h := keyHash(key)
		i := sort.Search(nkeys, func(i int) bool { e, _ := entryAt(i); return e >= h })
		for ; i < nkeys; i++ {
			e, at := entryAt(i)
			if e != h {
				break
			}
			if !decode(at, key) {
				return recordOffsets{}, errNoRecordOffsets
			}
		}
	}
	return out, nil
}

// offsetsWalkShare: past one record in this many, the wanted records are read
// by walking the log rather than one by one.
var offsetsWalkShare int64 = 4

// recordOffsetReads counts keyed reads the table answered; tests use it to
// tell the table path from the walk.
var recordOffsetReads int64

// errOffsetsMismatch is a table entry that does not point at a record of its
// key: the table is wrong, and the caller walks the log instead.
var errOffsetsMismatch = errors.New("record offsets do not match the log")

const (
	// maxWindowedSessionRecords caps how many records ProjectRelevant loads
	// for one candidate session when recordoffsets.bin is available. Short
	// and medium sessions load whole; marathon sessions load the windows
	// around their matched offsets plus head and tail context while Session.Held
	// preserves the full message count for marathon narrowing (#5901).
	maxWindowedSessionRecords = 160
	recordMatchWindow         = 6
	maxAddressedOffsets       = 8192
	maxWindowedTailWalkBytes  = 16 << 20
)

// eachRecordForKeysByOffsetsHeadTail reads wanted keys' records using recoffsets.bin,
// bounding non-note keys to head+tail offsets when configured. ok is false when
// the table cannot answer, before fn has been called.
func eachRecordForKeysByOffsetsHeadTail(f *os.File, dir string, t *recordTables, want, roles map[string]bool, matchedByKey map[string][]int64, head, tail int, fn func(Record)) (bool, error) {
	ro, err := readRecordOffsetsFor(dir, f, want)
	if err != nil {
		return false, nil //nolint:nilerr // no table: the caller walks the log
	}
	limit := max(head, 0) + max(tail, 0)
	var offs []int64
	for k := range want {
		keyOffs := ro.byKey[k]
		if matchedByKey != nil {
			keyOffs = windowedKeyOffsets(keyOffs, matchedByKey[k])
		} else if limit > 0 && len(keyOffs) > limit && !strings.HasPrefix(k, "deja:") {
			keyOffs = slices.DeleteFunc(slices.Clone(keyOffs), t.isDead)
			keyOffs = sliceHeadTail(keyOffs, head, tail)
		}
		offs = append(offs, keyOffs...)
	}
	// Many sessions at once are walked: their records are held until the
	// table is known to be right, and a walk streams them instead. One session
	// is read by offset however long it is, since its caller holds all of it
	// anyway, and a marathon of a third of the log walked all 200 MB of it.
	// When the caller has already windowed each session (or total offsets fit
	// comfortably in maxAddressedOffsets), always use addressed reads rather
	// than walking an 855 MiB log (#5901).
	if matchedByKey == nil && head <= 0 && tail <= 0 && len(want) > 1 && len(offs) > maxAddressedOffsets && ro.records > 0 && int64(len(offs)) > ro.records/offsetsWalkShare {
		return false, nil
	}
	atomic.AddInt64(&recordOffsetReads, 1)
	slices.Sort(offs)
	offs = slices.DeleteFunc(offs, t.isDead)
	recs := make([]Record, 0, len(offs))
	// In spans, the way eachRecordAt reads postings: a session's records sit
	// back to back in the log, and a pread per record was most of what loading
	// a long session cost.
	var buf []byte
	for i := 0; i < len(offs); {
		start := offs[i]
		if start < 0 || start >= ro.covered {
			return false, nil
		}
		j := i + 1
		for j < len(offs) &&
			offs[j] >= offs[j-1] &&
			offs[j] < ro.covered &&
			offs[j]-offs[j-1] <= spanGapMax &&
			offs[j]-start < spanSizeMax {
			j++
		}
		size := int(offs[j-1]-start) + readAheadSize
		if cap(buf) < size {
			buf = make([]byte, size)
		}
		b := buf[:size]
		n, err := f.ReadAt(b, start)
		if err != nil && !errors.Is(err, io.EOF) {
			n = 0
		}
		b = b[:n]
		for _, off := range offs[i:j] {
			rec, keep, whole, err := recordInSpan(b, int(off-start), t, want, roles)
			if err == nil && !whole {
				rec, keep, err = readRecordAtInRoles(f, off, t, want, roles)
			}
			if err != nil {
				if errors.Is(err, errOffsetsMismatch) {
					return false, nil
				}
				return false, err
			}
			if keep {
				recs = append(recs, rec)
			}
		}
		i = j
	}
	for _, rec := range recs {
		fn(rec)
	}
	if ro.covered >= ro.logSize {
		return true, nil
	}
	if matchedByKey != nil && ro.logSize-ro.covered > maxWindowedTailWalkBytes {
		return true, nil
	}
	if _, err := f.Seek(ro.covered, io.SeekStart); err != nil {
		return true, err
	}
	return true, walkOffsetRecordsForKeysFile(f, ro.logSize, bufio.NewReaderSize(f, 256*1024), ro.covered, t, want, roles, func(_ int64, rec Record) {
		fn(rec)
	})
}

func windowedKeyOffsets(all, matched []int64) []int64 {
	if len(all) <= maxWindowedSessionRecords {
		return all
	}
	keep := make([]bool, len(all))
	selected := 0
	mark := func(idx int) {
		if idx >= 0 && idx < len(all) && !keep[idx] && selected < maxWindowedSessionRecords {
			keep[idx] = true
			selected++
		}
	}
	for i := range min(4, len(all)) {
		mark(i)
	}
	for i := max(0, len(all)-8); i < len(all); i++ {
		mark(i)
	}
	// Prioritize the most recent matching records first if a session matched
	// hundreds of times, then expand +/- recordMatchWindow around each match.
	for i := len(matched) - 1; i >= 0 && selected < maxWindowedSessionRecords; i-- {
		idx, ok := slices.BinarySearch(all, matched[i])
		if !ok {
			continue
		}
		mark(idx)
		for d := 1; d <= recordMatchWindow && selected < maxWindowedSessionRecords; d++ {
			mark(idx - d)
			mark(idx + d)
		}
	}
	out := make([]int64, 0, selected)
	for i, off := range all {
		if keep[i] {
			out = append(out, off)
		}
	}
	return out
}

// recordInSpan is readRecordAtInRoles over a span already read: whole is false
// when the span ends before the record does, and the caller reads it alone.
func recordInSpan(b []byte, rel int, t *recordTables, want, roles map[string]bool) (rec Record, keep, whole bool, err error) {
	if rel < 0 || rel+4 > len(b) {
		return Record{}, false, false, nil
	}
	size := int(binary.LittleEndian.Uint32(b[rel : rel+4]))
	if size > maxRecordSize {
		return Record{}, false, true, errOffsetsMismatch
	}
	if roles != nil && rel+4 < len(b) {
		end := min(len(b), rel+4+size)
		if key, role, ok := recordRoleIn(b[rel+4:end], t); ok {
			if !want[key] {
				return Record{}, false, true, errOffsetsMismatch
			}
			if !roleWanted(roles, role) {
				if roles[RoleStubOthers] {
					return Record{Key: key, Role: role}, true, true, nil
				}
				return Record{}, false, true, nil
			}
			if roles[RoleStubToolOutput] && (role == roleToolOutput || role == "tool") {
				if stubRec, derr := decodeRecordStubRole(b[rel+4:end], t); derr == nil {
					return stubRec, true, true, nil
				}
			}
		}
	}
	if rel+4+size > len(b) {
		return Record{}, false, false, nil
	}
	payload := b[rel+4 : rel+4+size]
	key, role, ok := recordRoleIn(payload, t)
	if !ok || !want[key] {
		return Record{}, false, true, errOffsetsMismatch
	}
	if !roleWanted(roles, role) {
		if roles[RoleStubOthers] {
			return Record{Key: key, Role: role}, true, true, nil
		}
		return Record{}, false, true, nil
	}
	var derr error
	if roles != nil && roles[RoleStubToolOutput] && (role == roleToolOutput || role == "tool") {
		rec, derr = decodeRecordStubRole(payload, t)
	} else {
		rec, derr = decodeRecord(payload, t)
	}
	if derr != nil {
		return Record{}, false, true, fmt.Errorf("%w: %w", errCorruptIndex, derr)
	}
	return rec, true, true, nil
}

// readRecordAtInRoles reads the record at off, checking it belongs to a wanted
// key, and decodes it when its role is wanted.
func readRecordAtInRoles(f *os.File, off int64, t *recordTables, want, roles map[string]bool) (Record, bool, error) {
	if err := t.ensureCipherForFile(f.Name()); err != nil {
		return Record{}, false, err
	}
	buf := readAheadPool.Get().(*[]byte) //nolint:forcetypeassert // the pool holds only *[]byte
	defer readAheadPool.Put(buf)
	b := *buf
	n, err := f.ReadAt(b, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return Record{}, false, err
	}
	if n < 4 {
		return Record{}, false, errOffsetsMismatch
	}
	size := int(binary.LittleEndian.Uint32(b[:4]))
	if size > maxRecordSize {
		return Record{}, false, errOffsetsMismatch
	}
	head := b[4:n]
	key, role, ok := recordRoleIn(head, t)
	if !ok || !want[key] {
		return Record{}, false, errOffsetsMismatch
	}
	if !roleWanted(roles, role) {
		if roles[RoleStubOthers] {
			return Record{Key: key, Role: role}, true, nil
		}
		return Record{}, false, nil
	}
	if roles != nil && roles[RoleStubToolOutput] && (role == roleToolOutput || role == "tool") {
		if rec, derr := decodeRecordStubRole(head[:min(size, len(head))], t); derr == nil {
			return rec, true, nil
		}
	}
	var payload []byte
	if size <= len(head) {
		payload = head[:size]
	} else {
		payload = make([]byte, size)
		m, readErr := f.ReadAt(payload, off+4)
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return Record{}, false, readErr
		}
		if m < size {
			return Record{}, false, errOffsetsMismatch
		}
	}
	var rec Record
	if roles != nil && roles[RoleStubToolOutput] && (role == roleToolOutput || role == "tool") {
		rec, err = decodeRecordStubRole(payload, t)
	} else {
		rec, err = decodeRecord(payload, t)
	}
	if err != nil {
		return Record{}, false, fmt.Errorf("%w: %w", errCorruptIndex, err)
	}
	return rec, true, nil
}

// writeFileAtomic writes b beside p and renames it over p. No fsync: the
// table is a cache checked against the log, and a torn one is refused.
func writeFileAtomic(p string, b []byte) error {
	return writeSealedFileAtomic(p, b)
}

// passOffsets is the offset table of a log a pass writes from scratch,
// gathered as each record is written.
type passOffsets struct {
	byKey   map[string][]int64
	records int64
}

func (p *passOffsets) add(key string, off int64) {
	p.byKey[key] = append(p.byKey[key], off)
	p.records++
}

// write commits the table for the log in dir, which holds exactly the
// records gathered.
func (p *passOffsets) write(dir string) error {
	size, fp, err := logFingerprint(filepath.Join(dir, "records.bin"))
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(dir, recordOffsetsFile), encodeRecordOffsets(size, p.records, fp, p.byKey))
}
