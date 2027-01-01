package embed

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/vault"
)

func init() {
	vault.RegisterMigrator("embed", migrateVectorSidecar)
}

func hasPlainSidecarHeader(raw []byte) bool {
	if len(raw) < 6 || [4]byte(raw[:4]) != magic {
		return false
	}
	ver := binary.LittleEndian.Uint16(raw[4:6])
	return ver >= 1 && ver <= sidecarVersionV4
}

func migrateVectorSidecar(indexDir string, dek []byte) error {
	if len(dek) == 0 {
		return nil
	}
	path := Path(indexDir)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if sr, sErr := vault.NewStreamReader(bytes.NewReader(raw), dek, vault.DomainEmbed); sErr == nil {
		if _, cpErr := io.Copy(io.Discard, sr); cpErr == nil {
			return nil
		}
	}
	if !hasPlainSidecarHeader(raw) {
		return nil
	}
	if wErr := atomicfile.WriteStream(path, 0o600, func(w io.Writer) error {
		sw, swErr := vault.NewStreamWriter(w, dek, vault.DomainEmbed)
		if swErr != nil {
			return swErr
		}
		if _, wrErr := sw.Write(raw); wrErr != nil {
			return wrErr
		}
		return sw.Close()
	}); wErr != nil {
		return wErr
	}
	ReleaseMemo()
	return nil
}

// sidecarVersion 2 adds each vector's Ident; 3 drops the record's time from
// it. A version 1 file is still read, and its vectors are rekeyed on the next
// `deja embed` while the layout they were made for holds; a version 2 file is
// rekeyed by its own identity, wherever its records now sit.
//
// Version 4 adds a payload encoding byte after the version. It is written only
// when int8 quantization is opted into (embed.quantize = "int8"); float32
// remains the default layout in version 3.
const (
	sidecarVersion   uint16 = 3
	sidecarVersionV4 uint16 = 4
)

var magic = [4]byte{'D', 'J', 'V', '1'}

// Vector is one record's embedding and where to find the record.
type Vector struct {
	Offset int64
	// Ident is the record's identity (RecordIdent), what finds the record
	// again once a rewrite of records.bin has moved every offset. Zero in a
	// vector from a version 1 sidecar.
	Ident  uint64
	Key    string
	Values []float32
	// q, scale and qnorm hold a version 4 int8 payload read from or destined
	// for a sidecar. While q is non-nil, Values is nil and scoring reads the
	// compact payload directly instead of expanding it back to float32.
	q     []int8
	scale float32
	qnorm float64
}

// cosine scores the vector against query, using the compact int8 payload when
// the vector came from a version 4 int8 sidecar.
func (v *Vector) cosine(query []float32) float64 {
	if v.q != nil {
		return cosineInt8(query, v.q, v.qnorm)
	}
	return Cosine(query, v.Values)
}

// floats returns the float32 values of the vector, expanding a compact int8
// payload when needed (writing a v3 sidecar, for one).
func (v *Vector) floats() []float32 {
	if v.q != nil {
		return dequantizeInt8(v.q, v.scale)
	}
	return v.Values
}

// RecordIdent names a record by what it holds rather than where it sits: its
// session, role and text. Any pass that rewrites records.bin moves the
// offsets, and a sidecar keyed by offset alone was thrown away and embedded
// again from zero, 45 minutes on a 112k-record store, often within the hour
// it was built (#4976). The text is hashed by its length and its first and
// last 256 bytes, which with the session is enough to tell records apart and
// keeps a lookup over every record cheap.
//
// The time stays out: a vector is made from the text alone, and a harness that
// writes no time per turn (Cursor without its <timestamp> block, Continue,
// Cline's fallback) dates its turns from the file's modification time, so
// every pass that grew the session gave each of its records a new identity
// and the next embed sent the whole session again.
func RecordIdent(r index.Record) uint64 {
	h := identHash()
	h.str(r.Key)
	h.str(r.Role)
	h.num(uint64(len(r.Text)))
	head, tail := r.Text, ""
	if len(head) > 256 {
		head = r.Text[:256]
		tail = r.Text[max(256, len(r.Text)-256):]
	}
	h.str(head)
	h.str(tail)
	return h.sum()
}

// recordIdentV2 is the identity a version 2 sidecar holds: the time in place
// of the tail. It is how those vectors find their records once, to be rekeyed.
func recordIdentV2(r index.Record) uint64 {
	h := identHash()
	text := r.Text
	if len(text) > 256 {
		text = text[:256]
	}
	h.str(r.Key)
	h.str(r.Role)
	h.num(uint64(r.Time.UnixNano()))
	h.num(uint64(len(r.Text)))
	h.str(text)
	return h.sum()
}

// fnv is FNV-1a by hand, without the allocations of hash/fnv and fmt.
type fnv uint64

func identHash() *fnv { h := fnv(14695981039346656037); return &h }

const fnvPrime = 1099511628211

func (h *fnv) str(s string) {
	for i := range len(s) {
		*h = (*h ^ fnv(s[i])) * fnvPrime
	}
	*h *= fnvPrime
}

func (h *fnv) num(n uint64) {
	for range 8 {
		*h = (*h ^ fnv(n&0xff)) * fnvPrime
		n >>= 8
	}
}

func (h *fnv) sum() uint64 {
	if *h != 0 {
		return uint64(*h)
	}
	return 1
}

// identOf is the identity function the vectors of a sidecar written as version
// were keyed with.
func identOf(version uint16) func(index.Record) uint64 {
	if version == 2 {
		return recordIdentV2
	}
	return RecordIdent
}

// keyed reports whether every vector carries its record's identity, so none
// depends on the offsets staying put.
func keyed(s Sidecar) bool {
	for _, v := range s.Vectors {
		if v.Ident == 0 {
			return false
		}
	}
	return true
}

// recordLookup finds the record a vector was made from: at its offset when
// the record there is still the one it names, and by identity once a rewrite
// has moved it. A version 1 vector names nothing and is trusted at its offset
// only while the index keeps the layout the sidecar was written for. Hashing
// every record costs about 30 ms over 100k, so the identity map is built only
// when a vector has moved, once per search.
type recordLookup struct {
	records  []index.OffsetRecord
	byOffset map[int64]index.OffsetRecord
	byIdent  map[uint64]index.OffsetRecord
	ident    func(index.Record) uint64
	layout   bool
}

func newRecordLookup(records []index.OffsetRecord, layout bool, ident func(index.Record) uint64) *recordLookup {
	l := &recordLookup{records: records, byOffset: make(map[int64]index.OffsetRecord, len(records)), layout: layout, ident: ident}
	for _, r := range records {
		l.byOffset[r.Offset] = r
	}
	return l
}

func (l *recordLookup) find(v Vector) (index.OffsetRecord, bool) {
	if r, ok := l.byOffset[v.Offset]; ok && r.Record.Key == v.Key {
		if (v.Ident == 0 && l.layout) || (v.Ident != 0 && l.ident(r.Record) == v.Ident) {
			return r, true
		}
	}
	if v.Ident == 0 {
		return index.OffsetRecord{}, false
	}
	if l.byIdent == nil {
		l.byIdent = make(map[uint64]index.OffsetRecord, len(l.records))
		for _, x := range l.records {
			id := l.ident(x.Record)
			if _, dup := l.byIdent[id]; !dup {
				l.byIdent[id] = x
			}
		}
	}
	r, ok := l.byIdent[v.Ident]
	return r, ok && r.Record.Key == v.Key
}

// Sidecar is the vectors file kept beside an index.
type Sidecar struct {
	Model, Generation string
	Dim               int
	Vectors           []Vector
	Covered           int
	// Version is the format the file was read in, which names the identity
	// its vectors hold. Zero means current.
	Version uint16
	// encoding is the payload encoding read from a version 4 header; write
	// chooses version 4 int8 only when it is sidecarEncodingInt8, and version 3
	// float32 otherwise.
	encoding sidecarEncoding
}

// Stale reports whether a sidecar was built for a different index than the one
// in dir. Vectors point at records by byte offset, and a rebuild moves them: a
// `deja forget` that dropped one session left every later offset shifted, so a
// vector still keyed to a session that survived resolved to a record belonging
// to another one and semantic search quoted text the named session never said
// (#1355). The generation was recorded for exactly this and only checked when
// re-embedding.
//
// A sidecar whose vectors all carry their record's identity is never stale:
// each vector finds its record by what it holds, wherever it now sits.
func Stale(dir string, s Sidecar) bool {
	if len(s.Vectors) == 0 || keyed(s) {
		return false
	}
	gen, err := index.Generation(dir)
	if err != nil {
		return true
	}
	return !sameLayout(s.Generation, gen)
}

// sameLayout reports whether two generations describe an index where the
// offsets a vector holds still point at the same records.
//
// A generation is the build's stamp and the size records.bin had then. The
// stamp alone cannot answer this — the incremental path carries it forward on
// purpose, and two rebuilds inside one tick of a coarse clock share one — but
// the size alone is too strict: appending a session grows the file without
// moving a single existing record, and treating that as a new index threw away
// every vector and re-embedded the whole store on each `deja index` (#1357).
// So: same stamp and a file that only grew is the same layout.
func sameLayout(was, now string) bool {
	if was == now {
		return true
	}
	wasStamp, wasSize, ok := splitGeneration(was)
	nowStamp, nowSize, ok2 := splitGeneration(now)
	if !ok || !ok2 || wasStamp != nowStamp {
		return false
	}
	return nowSize >= wasSize
}

func splitGeneration(gen string) (stamp string, size int64, ok bool) {
	i := strings.LastIndexByte(gen, '+')
	if i < 0 {
		return "", 0, false
	}
	n, err := strconv.ParseInt(gen[i+1:], 10, 64)
	if err != nil || i == 0 || n < 0 {
		return "", 0, false
	}
	return gen[:i], n, true
}

// Path is where the sidecar for the index in dir lives.
func Path(dir string) string {
	return strings.TrimSuffix(dir, string(os.PathSeparator)) + ".vectors.bin"
}

// ErrIndexBusy is returned when another process is actively updating the vector sidecar.
var ErrIndexBusy = errors.New("embedding sidecar is already being updated by another process")

func acquireEmbedLock(dir string) (func(), error) {
	lockPath := Path(dir) + ".lock"
	if err := atomicfile.MkdirSharedAll(filepath.Dir(lockPath)); err != nil {
		return nil, err
	}
	release, ok, busy := atomicfile.TakeAdvisoryLock(lockPath, false)
	if !ok {
		if busy {
			return nil, ErrIndexBusy
		}
		return nil, fmt.Errorf("lock embed sidecar %s", lockPath)
	}
	return release, nil
}

// EmbedIndex embeds the index's records through client and writes the sidecar.
// keep decides which records are sent: it is how the caller keeps content the
// trust policy withholds off the wire to an external endpoint. A nil keep
// embeds every record.
func EmbedIndex(dir string, client *Client, keep func(index.Record) bool) (Sidecar, error) { //nolint:revive // the name is used from cmd/deja
	return IndexContext(context.Background(), dir, client, keep)
}

func embedIndexSync(ctx context.Context, dir string, client *Client, keep func(index.Record) bool) (Sidecar, error) {
	release, err := acquireEmbedLock(dir)
	if err != nil {
		return Sidecar{}, err
	}
	defer release()
	recs, gen, old, covered, err := prepareSidecar(dir, client, keep)
	if err != nil {
		return Sidecar{}, err
	}
	pending := toEmbed(recs, covered)
	batches := 0
	for len(pending) > 0 {
		n := min(len(pending), batchSize())
		texts := make([]string, n)
		for i := range pending[:n] {
			texts[i] = client.PassagePrefix + truncate(pending[i].Record.Text)
		}
		vectors, err := client.Embed(ctx, texts)
		if err != nil {
			// Keep what this run embedded since the last checkpoint: a run
			// that failed half an hour in lost all of it (#4975).
			if len(old.Vectors) > 0 {
				old.Model, old.Generation, old.Covered = client.storedModel(), gen, len(old.Vectors)
				_ = write(dir, old)
			}
			return Sidecar{}, err
		}
		for i, values := range vectors {
			if len(values) == 0 {
				return Sidecar{}, errors.New("embedding endpoint returned empty vector")
			}
			if hasNonFiniteFloat32(values) {
				return Sidecar{}, errors.New("embedding endpoint returned non-finite vector")
			}
			if old.Dim == 0 {
				old.Dim = len(values)
			}
			if len(values) != old.Dim {
				return Sidecar{}, fmt.Errorf("embedding dimension changed from %d to %d", old.Dim, len(values))
			}
			old.Vectors = append(old.Vectors, Vector{Offset: pending[i].Offset, Ident: RecordIdent(pending[i].Record), Key: pending[i].Record.Key, Values: values})
		}
		pending = pending[n:]
		batches++
		if batches%checkpointEvery == 0 {
			// Covered is what the sidecar holds so far: doctor reads it as
			// the share embedded, and the next run embeds only the rest.
			old.Model, old.Generation, old.Covered = client.storedModel(), gen, len(old.Vectors)
			if err := write(dir, old); err != nil {
				return Sidecar{}, err
			}
		}
	}
	old.Model, old.Generation, old.Covered = client.storedModel(), gen, len(recs)
	if err := write(dir, old); err != nil {
		return Sidecar{}, err
	}
	return old, nil
}

func prepareSidecar(dir string, client *Client, keep func(index.Record) bool) ([]index.OffsetRecord, string, Sidecar, map[uint64]bool, error) {
	enc, err := client.sidecarEncoding()
	if err != nil {
		return nil, "", Sidecar{}, nil, err
	}
	recs, err := index.ReadRecords(dir)
	if err != nil {
		return nil, "", Sidecar{}, nil, fmt.Errorf("read index records: %w", err)
	}
	if keep != nil {
		kept := recs[:0:0]
		for _, r := range recs {
			if keep(r.Record) {
				kept = append(kept, r)
			}
		}
		recs = kept
	}
	gen, err := index.Generation(dir)
	if err != nil {
		return nil, "", Sidecar{}, nil, err
	}
	old, err := readFile(Path(dir))
	if errors.Is(err, vault.ErrLocked) || errors.Is(err, vault.ErrKeyUnavailable) {
		return nil, "", Sidecar{}, nil, err
	}
	if err != nil || old.Model != client.storedModel() || old.Dim == 0 {
		old = Sidecar{}
	}
	// A vector is carried to the record it was made from, found by identity
	// and given that record's offset now. Only the records the caller allows
	// are looked in, so vectors the caller no longer allows go rather than
	// being carried forward: a policy that tightens has to reach the sidecar
	// too, since SemanticSearch reads this file directly and kept vectors bring
	// the withheld sessions back as answers (#1311). A version 1 vector has no
	// identity and is carried only while the layout it was made for holds; a
	// version 2 one is found by the identity it was written with.
	lookup := newRecordLookup(recs, sameLayout(old.Generation, gen), identOf(old.Version))
	covered := make(map[uint64]bool, len(old.Vectors))
	kept := old.Vectors[:0:0]
	for _, v := range old.Vectors {
		r, ok := lookup.find(v)
		if !ok {
			continue
		}
		id := RecordIdent(r.Record)
		if covered[id] {
			continue
		}
		covered[id] = true
		nv := v
		nv.Offset = r.Offset
		nv.Ident = id
		kept = append(kept, nv)
	}
	old.encoding = enc
	old.Version = sidecarVersion
	if old.encoding == sidecarEncodingInt8 {
		old.Version = sidecarVersionV4
	}
	old.Vectors = kept
	return recs, gen, old, covered, nil
}

// toEmbed is the records still to embed: not embedded yet, and with text to
// send. A record that cleaning left empty has nothing to embed, and Ollama
// refuses the whole batch over one empty input ("empty content"), as OpenAI's
// API does (#4975).
// A record with the same identity as one already covered or queued shares its
// vector, so it is sent once. covered is updated with what is queued.
func toEmbed(recs []index.OffsetRecord, covered map[uint64]bool) []index.OffsetRecord {
	var pending []index.OffsetRecord
	for _, r := range recs {
		if strings.TrimSpace(r.Record.Text) == "" {
			continue
		}
		id := RecordIdent(r.Record)
		if covered[id] {
			continue
		}
		covered[id] = true
		pending = append(pending, r)
	}
	return pending
}

// embedBatch is how many texts go in one request; checkpointEvery is how many
// requests pass between writes of the sidecar, so a run killed partway keeps
// what it embedded. DEJA_EMBED_BATCH overrides embedBatch for endpoints with
// stricter per-request concurrency limits (#5957).
var embedBatch, checkpointEvery = 32, 50

func batchSize() int {
	if s := strings.TrimSpace(os.Getenv("DEJA_EMBED_BATCH")); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			return n
		}
	}
	return embedBatch
}

func truncate(s string) string {
	const limit = 2000
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit-12]) + "\n[truncated]"
}

type sidecarLoadKey struct {
	path     string
	size     int64
	modSec   int64
	modNSec  int32
	enc      bool
	writeGen uint64
}

type sidecarLoad struct {
	done chan struct{}
	car  Sidecar
	err  error
}

var readFileHook = readFile

// readMemo keeps the last sidecar parsed by this process. One search reads the
// file for the rerank and again for the semantic tier, and parsing a few hundred
// megabytes twice is seconds the second time buys nothing for. It is valid for
// the same file only: path, size and modification time must all still match.
// A long-lived process (deja mcp) would otherwise hold the vectors, hundreds of
// megabytes, between questions asked minutes apart, so the memo is dropped after
// memoIdle without a read.
var readMemo struct {
	sync.Mutex
	path     string
	size     int64
	mod      time.Time
	enc      bool
	car      Sidecar
	timer    *time.Timer
	gen      uint64
	writeGen uint64
	loading  map[sidecarLoadKey]*sidecarLoad
}

var memoIdle = 2 * time.Minute

// ReleaseMemo drops the cached sidecar. Running readers keep their vectors,
// but a load started before the release cannot refill the memo.
func ReleaseMemo() {
	readMemo.Lock()
	readMemo.writeGen++
	clearMemoLocked()
	readMemo.Unlock()
}

// clearMemoLocked invalidates any cached sidecar and neutralizes pending idle
// timers; readMemo must be locked.
func clearMemoLocked() {
	readMemo.gen++
	if readMemo.timer != nil {
		readMemo.timer.Stop()
		readMemo.timer = nil
	}
	readMemo.path, readMemo.car, readMemo.enc = "", Sidecar{}, false
}

// touchMemo restarts the idle clock; readMemo must be locked.
func touchMemo() {
	readMemo.gen++
	gen := readMemo.gen
	if readMemo.timer != nil {
		readMemo.timer.Stop()
	}
	readMemo.timer = time.AfterFunc(memoIdle, func() {
		readMemo.Lock()
		if readMemo.gen == gen {
			readMemo.path, readMemo.car, readMemo.enc, readMemo.timer = "", Sidecar{}, false, nil
		}
		readMemo.Unlock()
	})
}

// Read parses the sidecar of dir. The result is shared between callers of one
// process and must not be modified; EmbedIndex, which does, uses readFile.
func Read(dir string) (Sidecar, error) {
	dek, err := vault.CheckUnlocked(dir)
	if err != nil {
		readMemo.Lock()
		clearMemoLocked()
		readMemo.Unlock()
		return Sidecar{}, err
	}
	wantEnc := len(dek) > 0
	if wantEnc {
		clear(dek)
	}
	path := Path(dir)
	st, err := os.Stat(path)
	if err != nil {
		return Sidecar{}, err
	}
	readMemo.Lock()
	if readMemo.path == path && readMemo.enc == wantEnc && readMemo.size == st.Size() && readMemo.mod.Equal(st.ModTime()) && readMemo.car.Vectors != nil {
		car := readMemo.car
		touchMemo()
		readMemo.Unlock()
		return car, nil
	}
	key := sidecarLoadKey{
		path:     path,
		size:     st.Size(),
		modSec:   st.ModTime().Unix(),
		modNSec:  int32(st.ModTime().Nanosecond()), //nolint:gosec // Nanosecond is always in [0, 999999999]
		enc:      wantEnc,
		writeGen: readMemo.writeGen,
	}
	if load, ok := readMemo.loading[key]; ok {
		readMemo.Unlock()
		<-load.done
		return load.car, load.err
	}
	load := &sidecarLoad{done: make(chan struct{})}
	if readMemo.loading == nil {
		readMemo.loading = make(map[sidecarLoadKey]*sidecarLoad)
	}
	readMemo.loading[key] = load
	startWriteGen := readMemo.writeGen
	readMemo.Unlock()

	defer func() {
		readMemo.Lock()
		if readMemo.loading[key] == load {
			delete(readMemo.loading, key)
		}
		readMemo.Unlock()
		close(load.done)
	}()

	car, err := readFileHook(path)
	load.car, load.err = car, err
	if err != nil {
		return car, err
	}
	readMemo.Lock()
	if readMemo.writeGen == startWriteGen {
		readMemo.path, readMemo.size, readMemo.mod, readMemo.enc, readMemo.car = path, st.Size(), st.ModTime(), wantEnc, car
		touchMemo()
	}
	readMemo.Unlock()
	return car, nil
}

const (
	maxSidecarVectors = 10_000_000
	maxSidecarDim     = 16_384
	maxSidecarString  = 1 << 20
)

// sidecarReader tracks the remaining byte budget of an open sidecar file.
// For plaintext sidecars rem is exact; for encrypted vault streams the
// ciphertext is strictly larger than the plaintext, so rem is a strict upper
// bound on remaining decoded bytes.
type sidecarReader struct {
	r   *bufio.Reader
	rem int64
}

func (s *sidecarReader) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	s.rem -= int64(n)
	return n, err
}

func sidecarMinEntryBytes(version uint16, enc sidecarEncoding, dim uint16) int64 {
	base := int64(8 + 4)
	if version >= 2 {
		base += 8
	}
	if version >= sidecarVersionV4 && enc == sidecarEncodingInt8 {
		// One float32 scale plus dim int8 payload bytes.
		return base + 4 + int64(dim)
	}
	return base + int64(dim)*4
}

func sidecarVectorCount(count uint64, version uint16, enc sidecarEncoding, dim uint16, rem int64) (int, error) {
	if count > uint64(math.MaxInt) {
		return 0, errors.New("invalid vector sidecar dimensions")
	}
	n := int(count)
	if n > maxSidecarVectors || dim > maxSidecarDim {
		return 0, errors.New("invalid vector sidecar dimensions")
	}
	if rem < 0 || int64(n) > rem/sidecarMinEntryBytes(version, enc, dim) {
		return 0, errors.New("vector sidecar count exceeds file size")
	}
	return n, nil
}

//nolint:gocritic // one err carries through the fixed field sequence
func readFile(path string) (Sidecar, error) {
	indexDir := strings.TrimSuffix(path, ".vectors.bin")
	dek, err := vault.CheckUnlocked(indexDir)
	if err != nil {
		return Sidecar{}, err
	}
	if len(dek) > 0 {
		defer clear(dek)
	}
	f, err := os.Open(path)
	if err != nil {
		return Sidecar{}, err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return Sidecar{}, err
	}
	var src io.Reader = f
	var sr io.Reader
	if len(dek) > 0 {
		sr, err = vault.NewStreamReader(f, dek, vault.DomainEmbed)
		if err != nil {
			return Sidecar{}, err
		}
		src = sr
	}
	// Buffered: decoding straight off the file was a few syscalls per vector,
	// and on windows the file stays open for all of it, which refuses the
	// publish of the next sidecar over it (#5412).
	r := &sidecarReader{r: bufio.NewReaderSize(src, 1<<16), rem: fi.Size()}
	h, err := readSidecarHeader(r)
	if err != nil {
		return Sidecar{}, err
	}
	out := Sidecar{Model: h.Model, Generation: h.Generation, Dim: h.Dim, Covered: h.Covered, Vectors: make([]Vector, h.Count), Version: h.Version, encoding: h.encoding}
	quantized := h.Version >= sidecarVersionV4 && h.encoding == sidecarEncodingInt8
	vecBytes := int64(out.Dim) * 4
	if quantized {
		vecBytes = int64(out.Dim)
	}
	for i := range out.Vectors {
		if err = binary.Read(r, binary.LittleEndian, &out.Vectors[i].Offset); err != nil {
			return Sidecar{}, err
		}
		if h.Version >= 2 {
			if err = binary.Read(r, binary.LittleEndian, &out.Vectors[i].Ident); err != nil {
				return Sidecar{}, err
			}
		}
		if out.Vectors[i].Key, err = readString(r); err != nil {
			return Sidecar{}, err
		}
		if quantized {
			var scale float32
			if err = binary.Read(r, binary.LittleEndian, &scale); err != nil {
				return Sidecar{}, err
			}
			if !validInt8Scale(scale) {
				return Sidecar{}, errors.New("vector sidecar contains invalid scale")
			}
			if vecBytes > r.rem {
				return Sidecar{}, io.ErrUnexpectedEOF
			}
			q := make([]int8, out.Dim)
			if err = binary.Read(r, binary.LittleEndian, q); err != nil {
				return Sidecar{}, err
			}
			if err := validateInt8Payload(q, scale); err != nil {
				return Sidecar{}, fmt.Errorf("vector sidecar contains %w", err)
			}
			qnorm := int8Norm(q)
			out.Vectors[i].q = q
			out.Vectors[i].scale = scale
			out.Vectors[i].qnorm = qnorm
			continue
		}
		if vecBytes > r.rem {
			return Sidecar{}, io.ErrUnexpectedEOF
		}
		out.Vectors[i].Values = make([]float32, out.Dim)
		if err = binary.Read(r, binary.LittleEndian, out.Vectors[i].Values); err != nil {
			return Sidecar{}, err
		}
		if hasNonFiniteFloat32(out.Vectors[i].Values) {
			return Sidecar{}, errors.New("vector sidecar contains non-finite value")
		}
	}
	if sr != nil {
		var extra [1]byte
		if _, tErr := r.Read(extra[:]); !errors.Is(tErr, io.EOF) {
			if tErr == nil {
				return Sidecar{}, errors.New("unexpected trailing data in encrypted vector sidecar")
			}
			return Sidecar{}, tErr
		}
	}
	return out, nil
}

// write publishes the sidecar in one step. The temp name used to be the
// destination plus ".tmp", and EmbedIndex takes no lock — two embeds at once
// shared that name, so one could rename a file the other was still writing and
// leave a sidecar that decodes as nothing (#1319).
func write(dir string, s Sidecar) error {
	dek, err := vault.CheckUnlocked(dir)
	if err != nil {
		return err
	}
	if len(dek) > 0 {
		defer clear(dek)
	}
	ReleaseMemo()
	return atomicfile.WriteStream(Path(dir), 0o600, func(w io.Writer) error {
		dst := w
		var sw io.WriteCloser
		if len(dek) > 0 {
			var err error
			sw, err = vault.NewStreamWriter(w, dek, vault.DomainEmbed)
			if err != nil {
				return err
			}
			dst = sw
		}
		// An error-remembering writer rather than a check after every field:
		// the fields are a fixed sequence, the first failure is the one worth
		// reporting, and the checks were branches nothing could reach.
		ew := &errWriter{w: dst}
		ew.write(magic[:])
		version := sidecarVersion
		if s.encoding == sidecarEncodingInt8 {
			version = sidecarVersionV4
		}
		ew.num(version)
		if version >= sidecarVersionV4 {
			ew.num(uint8(s.encoding))
		}
		ew.num(uint16(s.Dim)) //nolint:gosec // model dimensions are far below 65536, and readFile refuses above 16384
		ew.str(s.Model)
		ew.str(s.Generation)
		ew.num(uint64(len(s.Vectors)))
		ew.num(uint64(s.Covered)) //nolint:gosec // a count, never negative
		for _, v := range s.Vectors {
			ew.num(v.Offset)
			ew.num(v.Ident)
			ew.str(v.Key)
			if version >= sidecarVersionV4 {
				q, scale := v.q, v.scale
				if q == nil {
					var qErr error
					q, scale, qErr = quantizeInt8(v.Values)
					if qErr != nil {
						return fmt.Errorf("vector sidecar: %w", qErr)
					}
				} else if vErr := validateInt8Payload(q, scale); vErr != nil {
					return fmt.Errorf("vector sidecar: %w", vErr)
				}
				ew.num(scale)
				ew.num(q)
				continue
			}
			vals := v.floats()
			if hasNonFiniteFloat32(vals) {
				return errors.New("vector sidecar contains non-finite value")
			}
			ew.num(vals)
		}
		if ew.err != nil {
			return ew.err
		}
		if sw != nil {
			return sw.Close()
		}
		return nil
	})
}

// errWriter keeps the first error and ignores everything after it.
type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) write(b []byte) {
	if e.err == nil {
		_, e.err = e.w.Write(b)
	}
}

func (e *errWriter) num(v any) {
	if e.err == nil {
		e.err = binary.Write(e.w, binary.LittleEndian, v)
	}
}

func (e *errWriter) str(v string) {
	if e.err == nil {
		e.err = writeString(e.w, v)
	}
}

func writeString(w interface{ Write([]byte) (int, error) }, s string) error {
	if err := binary.Write(w, binary.LittleEndian, uint32(len(s))); err != nil { //nolint:gosec // model names and session keys are far below 4 GiB
		return err
	}
	_, err := w.Write([]byte(s))
	return err
}
func readString(r *sidecarReader) (string, error) {
	var n uint32
	if err := binary.Read(r, binary.LittleEndian, &n); err != nil {
		return "", err
	}
	if int64(n) > maxSidecarString || int64(n) > r.rem {
		return "", errors.New("vector sidecar string exceeds bounds")
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", err
	}
	return string(b), nil
}

func hasNonFiniteFloat32(vals []float32) bool {
	for _, v := range vals {
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return true
		}
	}
	return false
}

// Cosine is the cosine similarity of a and b, zero when they differ in length,
// contain non-finite values, or either is empty or all zeros.
func Cosine(a, b []float32) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, aa, bb float64
	for i := range a {
		x, y := float64(a[i]), float64(b[i])
		if math.IsNaN(x) || math.IsInf(x, 0) || math.IsNaN(y) || math.IsInf(y, 0) {
			return 0
		}
		dot += x * y
		aa += x * x
		bb += y * y
	}
	if aa <= 0 || bb <= 0 || math.IsNaN(dot) || math.IsInf(dot, 0) || math.IsNaN(aa) || math.IsInf(aa, 0) || math.IsNaN(bb) || math.IsInf(bb, 0) {
		return 0
	}
	denom := math.Sqrt(aa) * math.Sqrt(bb)
	if denom <= 0 || math.IsNaN(denom) || math.IsInf(denom, 0) {
		return 0
	}
	c := dot / denom
	if math.IsNaN(c) || math.IsInf(c, 0) {
		return 0
	}
	return c
}
