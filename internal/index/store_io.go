package index

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vshulcz/deja-vu/internal/policy"
)

// recordLogScans counts keyed passes over the record log. The offset table
// (record_offsets.go) turns most of them into a few reads, but a pass without
// one still walks the whole of records.bin, so a caller asking for sessions
// one at a time is still a cost bug (#1069). Exported through RecordLogScans
// for tests that assert a batch path stayed one pass.
var recordLogScans int64

// RecordLogScans reports how many times this process walked the record log.
func RecordLogScans() int64 { return atomic.LoadInt64(&recordLogScans) }

// ReadRecords reads every visible record in the log with its offset.
func ReadRecords(dir string) ([]OffsetRecord, error) {
	f, t, err := openRecordLog(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	vis, err := readVisibleManifest(dir)
	if err != nil {
		return nil, err
	}
	keepKey, empty := keyVisibilityFilter(dir, vis)
	if empty {
		return nil, nil
	}
	atomic.AddInt64(&recordLogScans, 1)
	var out []OffsetRecord
	w := newLogWalk(f, t, 0)
	for {
		off, payload, err := w.next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		r, err := decodeRecord(payload, t)
		if err != nil {
			return nil, err
		}
		if r.Key == "" {
			continue
		}
		if keepKey != nil && !keepKey(r.Key) {
			continue
		}
		out = append(out, OffsetRecord{Offset: off, Record: r})
	}
}

// VisibleRecordCount counts visible records in the log without decoding record
// payloads when recoffsets.bin is available.
func VisibleRecordCount(dir string) (int, error) {
	f, t, err := openRecordLog(dir)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	vis, err := readVisibleManifest(dir)
	if err != nil {
		return 0, err
	}
	keepKey, empty := keyVisibilityFilter(dir, vis)
	if empty {
		return 0, nil
	}
	if ro, oerr := readRecordOffsetsWithTailFor(dir, f, t, nil); oerr == nil {
		total := 0
		hasDead := len(t.dead) > 0
		for key, offs := range ro.byKey {
			if key == "" || (keepKey != nil && !keepKey(key)) {
				continue
			}
			if !hasDead {
				total += len(offs)
				continue
			}
			for _, off := range offs {
				if !t.isDead(off) {
					total++
				}
			}
		}
		return total, nil
	}
	atomic.AddInt64(&recordLogScans, 1)
	total := 0
	w := newLogWalk(f, t, 0)
	for {
		_, payload, werr := w.next()
		if errors.Is(werr, io.EOF) {
			return total, nil
		}
		if werr != nil {
			return 0, werr
		}
		r, derr := decodeRecord(payload, t)
		if derr != nil {
			return 0, derr
		}
		if r.Key != "" && (keepKey == nil || keepKey(r.Key)) {
			total++
		}
	}
}

// keyVisibilityFilter returns a session-key predicate for vis and whether the
// entire manifest is tombstoned. A nil keep with empty=false accepts all keys.
func keyVisibilityFilter(dir string, vis Manifest) (keep func(string) bool, empty bool) {
	switch {
	case len(vis.Sessions) > 0:
		return func(key string) bool {
			_, ok := vis.Sessions[key]
			return ok
		}, false
	case len(IndexedSessionKeys(dir)) > 0:
		// Every session in the manifest is tombstoned.
		return nil, true
	case hasTombstones(dir):
		// Synthetic manifest with an empty Sessions map: still drop directly tombstoned keys.
		dead := readTombstonesAt(dir)
		return func(key string) bool {
			return !dead[key]
		}, false
	default:
		return nil, false
	}
}

// ReadRecordsAt reads the visible records at the given byte offsets in the log.
func ReadRecordsAt(dir string, offsets []int64) ([]OffsetRecord, error) {
	f, t, err := openRecordLog(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	vis, err := readVisibleManifest(dir)
	if err != nil {
		return nil, err
	}
	keepKey, empty := keyVisibilityFilter(dir, vis)
	if empty {
		return nil, nil
	}
	sorted := slices.Clone(offsets)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	out := make([]OffsetRecord, 0, len(sorted))
	err = eachOffsetRecordAtInRoles(f, sorted, t, nil, func(off int64, r Record) {
		if r.Key != "" && (keepKey == nil || keepKey(r.Key)) {
			out = append(out, OffsetRecord{Offset: off, Record: r})
		}
	})
	return out, err
}

// KeyRecordReader reads visible records for selected session keys while keeping
// the log handle, manifest visibility filter, and recoffsets.bin table open
// across multiple batches.
type KeyRecordReader struct {
	f       *os.File
	t       *recordTables
	keepKey func(string) bool
	empty   bool
	ro      recordOffsets
	indexed bool
}

// OpenKeyRecordReader opens dir's record log once for repeated keyed reads.
func OpenKeyRecordReader(dir string) (*KeyRecordReader, error) {
	f, t, err := openRecordLog(dir)
	if err != nil {
		return nil, err
	}
	vis, err := readVisibleManifest(dir)
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	keepKey, empty := keyVisibilityFilter(dir, vis)
	r := &KeyRecordReader{f: f, t: t, keepKey: keepKey, empty: empty}
	if !empty {
		if ro, roErr := readRecordOffsetsWithTailFor(dir, f, t, nil); roErr == nil {
			r.ro = ro
			r.indexed = true
		}
	}
	return r, nil
}

// Indexed reports whether recoffsets.bin (plus any bounded tail) is available
// for addressed reads without scanning the full record log.
func (r *KeyRecordReader) Indexed() bool {
	return r != nil && r.indexed
}

// Close closes the underlying record log file.
func (r *KeyRecordReader) Close() error {
	if r == nil || r.f == nil {
		return nil
	}
	return r.f.Close()
}

// Read returns all visible records belonging to keys with their byte offsets.
func (r *KeyRecordReader) Read(keys map[string]bool) ([]OffsetRecord, error) {
	if r == nil || r.empty || len(keys) == 0 {
		return nil, nil
	}
	want := filterKeys(keys, r.keepKey)
	if len(want) == 0 {
		return nil, nil
	}
	return readWant(r.f, r.t, want, r.ro, r.indexed)
}

// ReadRecordsForKeys reads all visible records belonging to keys with their
// byte offsets, using recoffsets.bin scoped to keys when available and falling
// back to a streaming log scan.
func ReadRecordsForKeys(dir string, keys map[string]bool) ([]OffsetRecord, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	f, t, err := openRecordLog(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	vis, err := readVisibleManifest(dir)
	if err != nil {
		return nil, err
	}
	keepKey, empty := keyVisibilityFilter(dir, vis)
	if empty {
		return nil, nil
	}
	want := filterKeys(keys, keepKey)
	if len(want) == 0 {
		return nil, nil
	}
	ro, oerr := readRecordOffsetsWithTailFor(dir, f, t, want)
	return readWant(f, t, want, ro, oerr == nil)
}

func filterKeys(keys map[string]bool, keepKey func(string) bool) map[string]bool {
	want := make(map[string]bool, len(keys))
	for k, ok := range keys {
		if ok && k != "" && (keepKey == nil || keepKey(k)) {
			want[k] = true
		}
	}
	return want
}

func readWant(f *os.File, t *recordTables, want map[string]bool, ro recordOffsets, indexed bool) ([]OffsetRecord, error) {
	if indexed {
		var offs []int64
		for k := range want {
			offs = append(offs, ro.byKey[k]...)
		}
		if len(offs) == 0 {
			return nil, nil
		}
		slices.Sort(offs)
		offs = slices.DeleteFunc(offs, t.isDead)
		offs = slices.Compact(offs)
		if len(offs) == 0 {
			return nil, nil
		}
		atomic.AddInt64(&recordOffsetReads, 1)
		out := make([]OffsetRecord, 0, len(offs))
		err := eachOffsetRecordAtInRoles(f, offs, t, nil, func(off int64, rec Record) {
			if want[rec.Key] {
				out = append(out, OffsetRecord{Offset: off, Record: rec})
			}
		})
		return out, err
	}
	if cErr := t.ensureCipherForFile(f.Name()); cErr != nil {
		return nil, cErr
	}
	if _, sErr := f.Seek(0, io.SeekStart); sErr != nil {
		return nil, sErr
	}
	atomic.AddInt64(&recordLogScans, 1)
	var out []OffsetRecord
	err := walkOffsetRecordsForKeys(bufio.NewReaderSize(f, 1024*1024), 0, t, want, nil, func(off int64, rec Record) {
		if want[rec.Key] {
			out = append(out, OffsetRecord{Offset: off, Record: rec})
		}
	})
	return out, err
}

func openRecordLog(dir string) (*os.File, *recordTables, error) {
	if err := ensureVaultUnlocked(dir); err != nil {
		return nil, nil, err
	}
	t, err := loadRecordTables(dir)
	if err != nil {
		return nil, nil, err
	}
	f, err := openIndexFile(filepath.Join(dir, "records.bin"))
	if err != nil {
		return nil, nil, err
	}
	return f, t, nil
}

// logWalk reads the record log in order, handing back each live record's
// offset and payload and passing over the dead ones unread. The payload is
// reused by the next call.
type logWalk struct {
	r    *bufio.Reader
	off  int64
	dead deadCursor
	buf  []byte
	err  error
}

func newLogWalk(r io.Reader, t *recordTables, from int64) *logWalk {
	w := &logWalk{r: bufio.NewReaderSize(r, 1024*1024), off: from, dead: t.deadFrom(from)}
	if named, ok := r.(interface{ Name() string }); ok {
		w.err = t.ensureCipherForFile(named.Name())
	} else if _, dir, checked := t.cipherState(); dir != "" && !checked {
		w.err = t.ensureCipher(dir)
	}
	return w
}

// next is the next live record. A clean or torn end of the log is io.EOF or
// io.ErrUnexpectedEOF.
func (w *logWalk) next() (int64, []byte, error) {
	return w.nextInRoles(nil, nil, nil)
}

func (w *logWalk) nextInRoles(t *recordTables, want map[string]bool, keepKey func(string) bool) (int64, []byte, error) {
	if w.err != nil {
		return 0, nil, w.err
	}
	var hdr [4]byte
	for {
		if _, err := io.ReadFull(w.r, hdr[:]); err != nil {
			return 0, nil, err
		}
		n := binary.LittleEndian.Uint32(hdr[:])
		if n > maxRecordSize {
			return 0, nil, fmt.Errorf("%w: record length %d exceeds cap", errCorruptIndex, n)
		}
		at := w.off
		w.off += 4 + int64(n)
		if w.dead.at(at) {
			if _, err := w.r.Discard(int(n)); err != nil {
				return 0, nil, err
			}
			continue
		}
		if want != nil {
			peek := min(int(n), 3*binary.MaxVarintLen64)
			head, perr := w.r.Peek(peek)
			if len(head) < peek && perr != nil {
				return 0, nil, perr
			}
			key, role, ok := recordRoleIn(head, t)
			if !ok {
				return 0, nil, errShortRecord
			}
			if !roleWanted(want, role) || (keepKey != nil && !keepKey(key)) {
				if _, err := w.r.Discard(int(n)); err != nil {
					return 0, nil, err
				}
				continue
			}
		}
		if cap(w.buf) < int(n) {
			w.buf = make([]byte, n)
		}
		payload := w.buf[:n]
		if _, err := io.ReadFull(w.r, payload); err != nil {
			return 0, nil, err
		}
		return at, payload, nil
	}
}

// Generation names the index's current build, or its build time for an
// index written before builds were named.
func Generation(dir string) (string, error) {
	m, err := readManifest(dir)
	if err != nil {
		return "", err
	}
	gen := m.Generation
	if gen == "" {
		gen = m.BuiltAt.UTC().Format(time.RFC3339Nano)
	}
	// The stamp alone is a moment, and two rebuilds inside one tick of a coarse
	// clock share it — a forget straight after an embed did, on Linux CI. What a
	// caller actually asks this is whether record offsets still mean what they
	// meant, so records.bin's length goes in the answer: same length and same
	// stamp is the one case where a sidecar built earlier is still correct
	// (#1355).
	return gen + "+" + strconv.FormatInt(m.RecordsSize, 10), nil
}

func newRecordWriter(f *os.File, t *recordTables) (*recordWriter, error) {
	if err := t.ensureCipherForFile(f.Name()); err != nil {
		return nil, err
	}
	off, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, err
	}
	return &recordWriter{f: f, w: bufio.NewWriterSize(f, 1<<20), off: off, tables: t}, nil
}

func (rw *recordWriter) write(r Record) (int64, error) {
	b, err := encodeRecordChecked(r, rw.tables)
	if err != nil {
		return 0, err
	}
	if len(b) > 1<<31 {
		return 0, errors.New("record too large")
	}
	var hdr [4]byte
	binary.LittleEndian.PutUint32(hdr[:], uint32(len(b))) //nolint:gosec // a record is far below 4 GiB
	if _, err := rw.w.Write(hdr[:]); err != nil {
		return 0, err
	}
	if _, err := rw.w.Write(b); err != nil {
		return 0, err
	}
	off := rw.off
	rw.off += int64(len(hdr)) + int64(len(b))
	return off, nil
}

func (rw *recordWriter) Close() error {
	ferr := rw.w.Flush()
	// The manifest stamps the record-log size on commit; sync data first so a
	// crash cannot leave a manifest that promises records the disk never got.
	serr := syncCommitFile(rw.f)
	cerr := rw.f.Close()
	if ferr != nil {
		return ferr
	}
	if serr != nil {
		return serr
	}
	return cerr
}

// readRecordAt reads one record without moving the file position.
//
// It used to Seek and then read the header and the payload, three syscalls per
// record. A search over a common term resolves thousands of records, and
// profiling put 70% of such a search inside this function — almost all of it in
// the kernel rather than in any decoding.
//
// The speculative read covers header and payload in one pread for anything
// under readAheadSize, which is nearly everything: the median indexed message
// is a few hundred bytes. A larger record costs a second read, which is the
// same work the old path did anyway.
func readRecordAt(f *os.File, off int64, t *recordTables) (Record, error) {
	if err := t.ensureCipherForFile(f.Name()); err != nil {
		return Record{}, err
	}
	buf := readAheadPool.Get().(*[]byte) //nolint:forcetypeassert // the pool holds only *[]byte
	defer readAheadPool.Put(buf)
	b := *buf

	n, err := f.ReadAt(b, off)
	// A record at the end of the file returns a short read with io.EOF, which
	// is not an error here — the record may still be entirely inside it.
	if err != nil && !errors.Is(err, io.EOF) {
		return Record{}, err
	}
	// Match what ReadFull did before: nothing at all is io.EOF, a partial
	// header is an unexpected one. A caller past the end of the file relies on
	// telling those apart.
	if n == 0 {
		return Record{}, io.EOF
	}
	if n < 4 {
		return Record{}, io.ErrUnexpectedEOF
	}
	size := binary.LittleEndian.Uint32(b[:4])
	if size > maxRecordSize {
		return Record{}, fmt.Errorf("%w: record length %d exceeds cap", errCorruptIndex, size)
	}
	if int(size)+4 <= n {
		return decodeRecord(b[4:4+size], t)
	}
	// Too big for the read-ahead: take the payload on its own.
	payload := make([]byte, size)
	m, err := f.ReadAt(payload, off+4)
	if err != nil && !errors.Is(err, io.EOF) {
		return Record{}, err
	}
	if m < int(size) {
		return Record{}, io.ErrUnexpectedEOF
	}
	return decodeRecord(payload, t)
}

// readAheadSize covers header plus payload for the overwhelming majority of
// records in one read; the p99 indexed message is about 8 KB.
const readAheadSize = 8 * 1024

var readAheadPool = sync.Pool{New: func() any { b := make([]byte, readAheadSize); return &b }}

// eachRecordUntil is eachRecord with a stop: fn returns false when it has seen
// enough, which is how an existence question avoids reading a log it has already
// answered.
func eachRecordUntil(path string, t *recordTables, fn func(Record) bool) error {
	f, err := openRecordFile(path, t)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	w := newLogWalk(f, t, 0)
	for {
		_, payload, err := w.next()
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil
		}
		if err != nil {
			return err
		}
		rec, err := decodeRecord(payload, t)
		if err != nil {
			return err
		}
		if !fn(rec) {
			return nil
		}
	}
}

// eachRecordInRoles streams the records whose role is wanted, reading the
// prefix of every record and the body of only those. Same order and same
// records as filtering after a full decode, at a fraction of the work.
func eachRecordInRoles(path string, t *recordTables, want map[string]bool, fn func(Record)) error {
	return eachRecordInRolesWhere(path, t, want, nil, fn)
}

func eachRecordInRolesWhere(path string, t *recordTables, want map[string]bool, keepKey func(string) bool, fn func(Record)) error {
	f, err := openRecordFile(path, t)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	w := newLogWalk(f, t, 0)
	for {
		_, payload, err := w.nextInRoles(t, want, keepKey)
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil
		}
		if err != nil {
			return err
		}
		rec, err := decodeRecord(payload, t)
		if err != nil {
			return err
		}
		fn(rec)
	}
}

func eachRecord(path string, t *recordTables, fn func(Record)) error {
	return eachRecordUntil(path, t, func(r Record) bool {
		fn(r)
		return true
	})
}

func eachRecordStrict(path string, minSize int64, t *recordTables, fn func(Record) error) error {
	f, err := openRecordFile(path, t)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if minSize > 0 {
		fi, sErr := f.Stat()
		if sErr != nil {
			return sErr
		}
		if fi.Size() < minSize {
			return fmt.Errorf("%w: record log size %d below manifest size %d", errCorruptIndex, fi.Size(), minSize)
		}
	}
	w := newLogWalk(f, t, 0)
	for {
		_, payload, wErr := w.next()
		if errors.Is(wErr, io.EOF) {
			if minSize > 0 && w.off < minSize {
				return io.ErrUnexpectedEOF
			}
			return nil
		}
		if wErr != nil {
			return wErr
		}
		rec, decErr := decodeRecord(payload, t)
		if decErr != nil {
			return decErr
		}
		if cbErr := fn(rec); cbErr != nil {
			return cbErr
		}
	}
}

// eachRecordForKeys walks the log decoding only records whose Key is in
// want; other bodies are skipped after peeking the key field. On a large log
// this trades a full decode of every record for a few length reads.
func eachRecordForKeys(path string, t *recordTables, want map[string]bool, fn func(Record)) error {
	return eachRecordForKeysInRoles(path, t, want, nil, fn)
}

// eachRecordForKeysInRoles is eachRecordForKeys that also skips, by the
// record's prefix, the bodies of wanted sessions whose role is not in roles.
// A nil roles keeps every role.
func eachRecordForKeysInRoles(path string, t *recordTables, want, roles map[string]bool, fn func(Record)) error {
	return eachRecordForKeysInRolesWindowed(path, t, want, roles, nil, fn)
}

func eachRecordForKeysInRolesWindowed(path string, t *recordTables, want, roles map[string]bool, matchedByKey map[string][]int64, fn func(Record)) error {
	return eachRecordForKeysInRolesWindowedTail(path, t, want, roles, matchedByKey, 0, fn)
}

func eachRecordForKeysInRolesWindowedTail(path string, t *recordTables, want, roles map[string]bool, matchedByKey map[string][]int64, tail int, fn func(Record)) error {
	return eachRecordForKeysInRolesWindowedHeadTail(path, t, want, roles, matchedByKey, 0, tail, fn)
}

func eachRecordForKeysInRolesWindowedHeadTail(path string, t *recordTables, want, roles map[string]bool, matchedByKey map[string][]int64, head, tail int, fn func(Record)) error {
	atomic.AddInt64(&recordLogScans, 1)
	f, err := openRecordFile(path, t)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if ok, err := eachRecordForKeysByOffsetsHeadTail(f, filepath.Dir(path), t, want, roles, matchedByKey, head, tail, fn); ok || err != nil {
		return err
	}
	return walkRecordsForKeys(bufio.NewReaderSize(f, 1024*1024), 0, t, want, roles, fn)
}

// walkRecordsForKeys is the walk eachRecordForKeysInRoles does without a
// table, from wherever r stands, which is offset from, to the end of the log.
func walkRecordsForKeys(r *bufio.Reader, from int64, t *recordTables, want, roles map[string]bool, fn func(Record)) error {
	return walkOffsetRecordsForKeys(r, from, t, want, roles, func(_ int64, rec Record) {
		fn(rec)
	})
}

func walkOffsetRecordsForKeys(r *bufio.Reader, from int64, t *recordTables, want, roles map[string]bool, fn func(int64, Record)) error {
	var hdr [4]byte
	var buf []byte
	dead := t.deadFrom(from)
	off := from
	stubTool := roles != nil && roles[RoleStubToolOutput]
	for {
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return nil
			}
			return err
		}
		n := binary.LittleEndian.Uint32(hdr[:])
		if n > maxRecordSize {
			return fmt.Errorf("%w: record length %d exceeds cap", errCorruptIndex, n)
		}
		// The key id is the first varint of the payload, so peek it and skip
		// the rest of the record without touching it. Materializing every
		// record just to read two bytes copied the whole log per query.
		peek := min(int(n), binary.MaxVarintLen64)
		head, perr := r.Peek(peek)
		if perr != nil && len(head) == 0 {
			if perr == io.EOF || errors.Is(perr, io.ErrUnexpectedEOF) {
				return nil
			}
			return perr
		}
		kid, un := binary.Uvarint(head)
		if un <= 0 {
			return errShortRecord
		}
		at := off
		off += 4 + int64(n)
		skip := !want[t.lookup(kid)] || dead.at(at)
		var stubRole string
		var recRole string
		if !skip && (roles != nil || stubTool) {
			// Key, source and role lead the payload; the body after them is
			// only read for a role the caller wants.
			if head, _ := r.Peek(min(int(n), 3*binary.MaxVarintLen64)); len(head) > 0 {
				if _, role, ok := recordRoleIn(head, t); ok {
					recRole = role
					if !roleWanted(roles, role) {
						skip = true
						if roles[RoleStubOthers] {
							stubRole = role
						}
					}
				}
			}
		}
		if skip {
			if _, derr := r.Discard(int(n)); derr != nil {
				if derr == io.EOF || errors.Is(derr, io.ErrUnexpectedEOF) {
					return nil
				}
				return derr
			}
			if stubRole != "" {
				fn(at, Record{Key: t.lookup(kid), Role: stubRole})
			}
			continue
		}
		if cap(buf) < int(n) {
			buf = make([]byte, n)
		}
		b := buf[:n]
		if _, err := io.ReadFull(r, b); err != nil {
			if err == io.EOF || err == io.ErrUnexpectedEOF {
				return nil
			}
			return err
		}
		var rec Record
		var derr error
		if stubTool && (recRole == roleToolOutput || recRole == "tool") {
			rec, derr = decodeRecordStubRole(b, t)
		} else {
			rec, derr = decodeRecord(b, t)
		}
		if derr != nil {
			// The record was fully framed (a valid length prefix, n bytes read),
			// so a payload that will not decode is real corruption in the middle
			// of the log, not the tolerated in-flight tail that the EOF branches
			// above return nil for. Surface it like the length-cap check does so
			// the read path rebuilds instead of silently dropping the message.
			return fmt.Errorf("%w: %w", errCorruptIndex, derr)
		}
		fn(at, rec)
	}
}

func openRecordFile(path string, t *recordTables) (*os.File, error) {
	f, err := openIndexFile(path)
	if err != nil {
		return nil, err
	}
	if cErr := t.ensureCipherForFile(path); cErr != nil {
		_ = f.Close()
		return nil, cErr
	}
	return f, nil
}

// isDead reports whether the record at off was replaced by a later pass.
func (t *recordTables) isDead(off int64) bool {
	if t == nil || len(t.dead) == 0 {
		return false
	}
	_, ok := slices.BinarySearch(t.dead, off)
	return ok
}

// deadFrom is a cursor over the dead records at or past off, for a walk that
// visits the log in order.
func (t *recordTables) deadFrom(off int64) deadCursor {
	if t == nil || len(t.dead) == 0 {
		return deadCursor{}
	}
	i, _ := slices.BinarySearch(t.dead, off)
	return deadCursor{d: t.dead[i:]}
}

// swapIndexDir replaces dir with tmp without a destructive window: the old
// dir is parked as dir.old until the new one is in place, so a crash between
func eachRecordAt(f *os.File, offsets []int64, t *recordTables, fn func(Record)) error {
	return eachRecordAtInRoles(f, offsets, t, nil, fn)
}

func eachRecordAtInRoles(f *os.File, offsets []int64, t *recordTables, roles map[string]bool, fn func(Record)) error {
	return eachOffsetRecordAtInRoles(f, offsets, t, roles, func(_ int64, r Record) {
		fn(r)
	})
}

type offsetSpan struct {
	i, j int
}

func eachOffsetRecordAtInRoles(f *os.File, offsets []int64, t *recordTables, roles map[string]bool, fn func(int64, Record)) error {
	if err := t.ensureCipherForFile(f.Name()); err != nil {
		return err
	}
	spans := make([]offsetSpan, 0, 16)
	for i := 0; i < len(offsets); {
		if offsets[i] < 0 {
			return fmt.Errorf("%w: negative record offset %d", errCorruptIndex, offsets[i])
		}
		j := i + 1
		for j < len(offsets) {
			if offsets[j] < 0 {
				return fmt.Errorf("%w: negative record offset %d", errCorruptIndex, offsets[j])
			}
			if offsets[j] < offsets[j-1] ||
				offsets[j]-offsets[j-1] > spanGapMax ||
				offsets[j]-offsets[i] >= spanSizeMax {
				break
			}
			j++
		}
		spans = append(spans, offsetSpan{i, j})
		i = j
	}
	workers := min(rerankWorkers(), len(spans), 6)
	if len(spans) < 4 || len(offsets) < 32 || workers < 2 {
		buf := make([]byte, 0, 64*1024)
		var err error
		for _, sp := range spans {
			buf, err = decodeOffsetSpan(f, offsets[sp.i:sp.j], t, roles, buf, fn)
			if err != nil {
				return err
			}
		}
		return nil
	}
	type decodedRec struct {
		off int64
		rec Record
	}
	type spanResult struct {
		recs []decodedRec
		err  error
	}
	results := make([]spanResult, len(spans))
	var next atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			buf := make([]byte, 0, 64*1024)
			for {
				idx := int(next.Add(1) - 1)
				if idx >= len(spans) {
					return
				}
				sp := spans[idx]
				spanOffs := offsets[sp.i:sp.j]
				recs := make([]decodedRec, 0, len(spanOffs))
				var err error
				buf, err = decodeOffsetSpan(f, spanOffs, t, roles, buf, func(off int64, r Record) {
					recs = append(recs, decodedRec{off: off, rec: r})
				})
				results[idx] = spanResult{recs: recs, err: err}
			}
		}()
	}
	wg.Wait()
	for _, res := range results {
		for _, rec := range res.recs {
			fn(rec.off, rec.rec)
		}
		if res.err != nil {
			return res.err
		}
	}
	return nil
}

func decodeOffsetSpan(f *os.File, spanOffs []int64, t *recordTables, roles map[string]bool, buf []byte, fn func(int64, Record)) ([]byte, error) {
	start := spanOffs[0]
	endOff := spanOffs[len(spanOffs)-1]
	if start < 0 || endOff < start || endOff-start > spanSizeMax {
		return buf, fmt.Errorf("%w: invalid offset span [%d, %d]", errCorruptIndex, start, endOff)
	}
	want := int(endOff-start) + readAheadSize
	if cap(buf) < want {
		buf = make([]byte, want)
	}
	b := buf[:want]
	// A failed span is not fatal: every record in it falls back to its own
	// read below, which is exactly what the caller used to do for all of
	// them. Aborting here would silently drop the rest of the results.
	n, err := f.ReadAt(b, start)
	if err != nil && !errors.Is(err, io.EOF) {
		n = 0
	}
	b = b[:n]
	for _, off := range spanOffs {
		if off < start || off > endOff {
			return buf, fmt.Errorf("%w: offset %d outside span [%d, %d]", errCorruptIndex, off, start, endOff)
		}
		if t.isDead(off) {
			continue
		}
		rel := int(off - start)
		if roles != nil && rel >= 0 && rel+4 < len(b) {
			size := binary.LittleEndian.Uint32(b[rel : rel+4])
			if size <= maxRecordSize {
				end := min(len(b), rel+4+int(size))
				if _, role, ok := recordRoleIn(b[rel+4:end], t); ok && !roleWanted(roles, role) {
					continue
				}
			}
		}
		if r, ok := decodeRecordIn(b, rel, t); ok {
			fn(off, r)
			continue
		}
		// decodeRecordIn only failed because the span did not hold the whole
		// record, so re-read it on its own. This offset came from a committed
		// posting, so it must resolve: a torn tail (EOF) is tolerated like the
		// scan paths. Anything else is surfaced rather than dropping the
		// message — readRecordAt already tags a corrupt record with
		// errCorruptIndex and leaves a real IO error (a closed file, a denied
		// read) as itself, so it is returned unwrapped and each keeps its kind.
		r, rerr := readRecordAt(f, off, t)
		if rerr != nil {
			if errors.Is(rerr, io.EOF) || errors.Is(rerr, io.ErrUnexpectedEOF) {
				continue
			}
			return buf, rerr
		}
		if !roleWanted(roles, r.Role) {
			continue
		}
		fn(off, r)
	}
	return buf, nil
}

// EachToolOutput streams every tool-output record in the store together with
// the session it came from.
//
// The alternative is loading each session by identity and reading its
// messages, which is what `deja friction` did first: 600 sessions took 2m46s,
// because every lookup walks the whole log. One pass over records.bin, keyed
// by the manifest, is the same data in a single scan.
func EachToolOutput(dir string, fn func(SessionMeta, Record)) error {
	return EachRecordOfRole(dir, roleToolOutput, fn)
}

// HasRecordOfRole reports whether the store holds any record of one role.
//
// An empty result under `--role tool` reads as "your query missed" when the
// truth can be "nothing here records that": a harness that writes only the talk
// gives a transcript that looks complete, and the reader has no way to tell the
// two apart (#1321). Called only when a role-filtered search came back empty, so
// it walks the records once on a path that has already returned nothing.
func HasRecordOfRole(dir, role string) bool {
	if dir == "" {
		dir = DefaultDir()
	}
	m, err := readVisibleManifest(dir)
	if err != nil {
		return true // unknown is not the same as absent; say nothing extra
	}
	found := false
	// Stops at the first one. The note this feeds only prints when the answer is
	// no, and that case has to read the whole log either way — but the case that
	// prints nothing is the common one, and paying a full scan of a multi-gigabyte
	// log to stay silent is not a cost an empty search should carry.
	_ = eachRecordUntil(filepath.Join(dir, "records.bin"), tablesFromManifest(m), func(r Record) bool {
		if r.Role != role {
			return true
		}
		if _, ok := m.Sessions[r.Key]; ok {
			found = true
		}
		return !found
	})
	return found
}

// betweenManifestAndRecords is the swap window, exposed so it can be entered
// on purpose. Racing a rebuild to reach it took 27,531 reads and hit it zero
// times; the window is real either way, and a test that cannot enter it pins
// nothing (#2627). nil outside tests.
var betweenManifestAndRecords func()

// manifestStamp identifies the generation of the store on disk. mtime and size
// rather than Manifest.Generation: it is the pair readManifestCached already
// keys its cache on and it needs no decode. It changes on almost any rewrite —
// a rewrite that keeps the size and lands inside one tick of the filesystem's
// timestamp resolution does not move it, which is why the writer drops the
// manifest cache rather than trusting this to notice.
func manifestStamp(dir string) string {
	fi, err := os.Stat(filepath.Join(dir, "manifest.gob"))
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d/%d", fi.ModTime().UnixNano(), fi.Size())
}

// walkRecordsStable runs a record walk and reports whether it read one
// generation of the store.
//
// A reader takes the manifest, then opens records.bin by path and resolves
// every record's key through the manifest it read. swapIndexDir can land
// between those two steps; swap_window.go covers the ENOENT that produces, but
// not this — a manifest from one generation against records from the next
// resolves only the sessions both hold. Measured on a 20-session store rebuilt
// to 60, the walk returned 20 records, no error, and nothing to tell the
// caller. This walk feeds `deja how`, restore's inventory and the "no record of
// that role" note, where a short answer reads as "this machine never did that"
// (#2627).
//
// Reported rather than retried: the caller has already been handed the records
// of the first pass, so walking again would hand it the store twice. Saying the
// read straddled a rebuild lets the caller ask again, which is the only safe
// version of the same idea.
//
// An incremental append is not that. It continues the interning table it found
// (appendIncremental takes tablesFromManifest(old)) and carries the manifest
// forward unchanged but for the new files, so the old manifest stays true of
// the log it was written against and a record for a session it does not know
// is skipped. That rewrites manifest.gob without being a straddle, which is why
// the generation decides rather than the stamp: a full build stamps a new one,
// an append keeps the old.
func walkRecordsStable(dir string, walk func(m Manifest) error) error {
	m, err := readVisibleManifest(dir)
	if err != nil {
		return err
	}
	before := manifestStamp(dir)
	if betweenManifestAndRecords != nil {
		betweenManifestAndRecords()
	}
	if walkErr := walk(m); walkErr != nil {
		return walkErr
	}
	if manifestStamp(dir) == before {
		return nil
	}
	after, err := readManifestCached(dir)
	if err != nil || after.Generation == m.Generation {
		return nil //nolint:nilerr // an unreadable manifest proves no rebuild
	}
	return errors.New("the index was rebuilt while this read was in flight — run it again")
}

// EachRecordOfRole streams every record of one role with the session it came
// from. Ranked retrieval is the wrong instrument when the caller has an exact
// key and needs every match rather than the best ones — restore is that case
// (#647), and so is any inventory of what the store holds.
func EachRecordOfRole(dir, role string, fn func(SessionMeta, Record)) error {
	return EachRecordOfRoleWhere(dir, role, nil, fn)
}

// EachRecordOfRoleWhere is EachRecordOfRole filtered to sessions matching
// keepSession before record bodies are read or inflated.
func EachRecordOfRoleWhere(dir, role string, keepSession func(SessionMeta) bool, fn func(SessionMeta, Record)) error {
	return EachRecordInRolesWhere(dir, []string{role}, keepSession, fn)
}

// EachRecordInRolesWhere is EachRecordInRoles filtered to sessions matching
// keepSession before record bodies are read or inflated.
func EachRecordInRolesWhere(dir string, roles []string, keepSession func(SessionMeta) bool, fn func(SessionMeta, Record)) error {
	if len(roles) == 0 {
		return nil
	}
	wantRoles := make(map[string]bool, len(roles))
	for _, r := range roles {
		wantRoles[r] = true
	}
	if dir == "" {
		dir = DefaultDir()
	}
	return walkRecordsStable(dir, func(m Manifest) error {
		var keep map[string]SessionMeta
		var keepKey func(string) bool
		if keepSession != nil {
			keep = make(map[string]SessionMeta)
			for k, meta := range m.Sessions {
				if keepSession(meta) {
					keep[k] = meta
				}
			}
			if len(keep) == 0 {
				return nil
			}
			keepKey = func(k string) bool {
				_, ok := keep[k]
				return ok
			}
			if len(m.Sessions) > 0 && int64(len(keep))*offsetsWalkShare <= int64(len(m.Sessions)) {
				want := make(map[string]bool, len(keep))
				for k := range keep {
					want[k] = true
				}
				return eachRecordForKeysInRoles(filepath.Join(dir, "records.bin"), tablesFromManifest(m), want, wantRoles, func(r Record) {
					if meta, ok := keep[r.Key]; ok {
						fn(meta, r)
					}
				})
			}
		}
		return eachRecordInRolesWhere(filepath.Join(dir, "records.bin"), tablesFromManifest(m),
			wantRoles, keepKey, func(r Record) {
				if keep != nil {
					if meta, ok := keep[r.Key]; ok {
						fn(meta, r)
					}
					return
				}
				if meta, ok := m.Sessions[r.Key]; ok {
					fn(meta, r)
				}
			})
	})
}

// EachRecordForKeysInRoles iterates records in roles whose session matches keys.
func EachRecordForKeysInRoles(dir string, keys map[string]bool, roles []string, fn func(SessionMeta, Record)) error {
	if len(keys) == 0 || len(roles) == 0 {
		return nil
	}
	return EachRecordInRolesWhere(dir, roles, func(meta SessionMeta) bool {
		return keys[meta.Key()]
	}, fn)
}

// EachRecordInRoles is EachRecordInRolesWhere without session filtering: a
// session's turns of several kinds, in the order they alternated.
func EachRecordInRoles(dir string, roles []string, fn func(SessionMeta, Record)) error {
	return EachRecordInRolesWhere(dir, roles, nil, fn)
}

// RoleEdit is the record kind holding the exact bytes an agent replaced.
const RoleEdit = roleEdit

// SpanInventoryWhere counts the replaced spans the store holds and the files
// they belong to over the sessions keep accepts, for a report narrowed to a
// project, a harness or a window. A nil keep takes all.
func SpanInventoryWhere(dir string, keep func(SessionMeta) bool) (spans, files int, err error) {
	seen := map[string]bool{}
	pol := policy.Load()
	excluded := excludedHarnesses()
	keepSession := func(meta SessionMeta) bool {
		// What this machine could hand back, not what the log happens to hold:
		// `restore` refuses a span from a tree the ignore rule covers (#2630),
		// so counting it here promised something the command would decline
		// (#2650).
		if metaIgnoredOrExcluded(pol, excluded, meta) {
			return false
		}
		return keep == nil || keep(meta)
	}
	err = EachRecordOfRoleWhere(dir, roleEdit, keepSession, func(_ SessionMeta, r Record) {
		spans++
		// The path is the first line of a span; one without a path still
		// counts as something recoverable.
		if i := strings.IndexByte(r.Text, '\n'); i > 0 {
			seen[r.Text[:i]] = true
		}
	})
	if err != nil {
		return 0, 0, err
	}
	return spans, len(seen), nil
}

// SessionSpans holds the edit-span count and deduplicated file paths for one session.
type SessionSpans struct {
	Spans int
	Files []string
}

// SpanInventoryForKeys returns per-session edit-span counts and deduplicated file paths
// for the requested session keys without applying live ignore or exclusion policy.
func SpanInventoryForKeys(dir string, keys []string) (map[string]SessionSpans, error) {
	out := make(map[string]SessionSpans, len(keys))
	if len(keys) == 0 {
		return out, nil
	}
	if dir == "" {
		dir = DefaultDir()
	}
	unlock, ok, err := tryLockDir(dir)
	if err != nil {
		return nil, err
	}
	if ok {
		defer unlock()
	}
	m, err := readVisibleManifest(dir)
	if err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	if !recordsReadable(dir, m) {
		return nil, fmt.Errorf("%w: records.bin size does not match the manifest (crash-truncated or uncommitted tail)", errCorruptIndex)
	}
	seenKeys := make(map[string]bool, len(keys))
	metas := make([]SessionMeta, 0, len(keys))
	for _, k := range keys {
		if seenKeys[k] {
			continue
		}
		seenKeys[k] = true
		if meta, exists := m.Sessions[k]; exists {
			metas = append(metas, meta)
		}
	}
	if len(metas) == 0 {
		return out, nil
	}
	roles := map[string]bool{roleEdit: true}
	sessions, err := sessionsForMetasInWindowedTail(dir, m, metas, roles, nil, 0)
	for range sessionRereads {
		if err != nil && !IsCorrupt(err) {
			break
		}
		cur, changed := liveManifest(dir, m)
		if !changed {
			break
		}
		m = cur
		metas = slices.DeleteFunc(slices.Clone(metas), func(meta SessionMeta) bool {
			_, exists := m.Sessions[meta.Key()]
			return !exists
		})
		if len(metas) == 0 {
			return out, nil
		}
		if sessionReread != nil {
			sessionReread()
		}
		sessions, err = sessionsForMetasInWindowedTail(dir, m, metas, roles, nil, 0)
	}
	if err != nil {
		return nil, err
	}
	for _, s := range sessions {
		var spans int
		var filesSet map[string]bool
		for _, msg := range s.Messages {
			if msg.Role != roleEdit {
				continue
			}
			spans++
			if i := strings.IndexByte(msg.Text, '\n'); i > 0 {
				if filesSet == nil {
					filesSet = map[string]bool{}
				}
				filesSet[msg.Text[:i]] = true
			}
		}
		if spans == 0 {
			continue
		}
		files := make([]string, 0, len(filesSet))
		for f := range filesSet {
			files = append(files, f)
		}
		slices.Sort(files)
		out[s.Key()] = SessionSpans{
			Spans: spans,
			Files: files,
		}
	}
	return out, nil
}
