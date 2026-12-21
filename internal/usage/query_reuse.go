package usage

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/nfcfold"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/vault"
)

const (
	maxQueryTags    = 8
	queryTagContext = "deja-usage-qtag:"
)

var genericFileStems = map[string]bool{
	"main": true, "index": true, "init": true,
	"test": true, "tests": true, "util": true, "utils": true,
	"helper": true, "helpers": true, "common": true,
	"config": true, "types": true, "model": true,
}

var framingQueryWords = map[string]bool{
	"fix": true, "fixed": true, "fixes": true,
	"bug": true, "bugs": true,
	"issue": true, "issues": true,
	"error": true, "errors": true,
	"fail": true, "failed": true, "failing": true, "failure": true,
	"test": true, "tests": true, "testing": true,
	"file": true, "files": true,
	"code": true, "check": true, "run": true, "build": true,
	"add": true, "update": true, "change": true,
	"refactor": true, "debug": true,
}

// RecordServedQueryFromInto writes a served usage event with hashed query
// subject tags and its matching snapshot record at one timestamp.
func RecordServedQueryFromInto(indexDir, kind, q, digest, into string, sessions int, raw int64, ids, projects []string, policyName string) {
	at := time.Now().UTC()
	var qtags []string
	if sessions > 0 && len(ids) > 0 && (kind == KindRecall || kind == KindContext || kind == KindBlame) {
		qtags = queryTags(indexDir, q)
	}
	recordEvent(indexDir, Event{
		Time:       at,
		Kind:       kind,
		Bytes:      len(digest),
		Sessions:   sessions,
		Empty:      sessions == 0,
		RawBytes:   raw,
		SessionIDs: ids,
		QueryTags:  qtags,
		Into:       into,
		Hash:       digestHash(indexDir, digest),
	})
	snapshotWriteIntoAt(indexDir, kind, digest, into, sessions, policyName, nil, projects, at)
}

// WornSessionsForQuery counts per-session recalls in the retention window
// whose subject tags overlap q, keeping unrelated topics from inheriting
// wornBoost. ID-resolved recall_context calls inherit the preceding recall's
// subject tags for that session.
func WornSessionsForQuery(indexDir, q string) map[string]int {
	return WornSessionsForQuerySince(indexDir, q, time.Time{})
}

// WornSessionsForQuerySince is WornSessionsForQuery for events after since.
var (
	kindRecallBytes = []byte(KindRecall)
	kindBlameBytes  = []byte(KindBlame)
	jsonEscapeBytes = []byte(`\u`)

	wornMu        sync.Mutex
	wornCache     = map[string]*wornState{}
	usageReadOnly atomic.Int32
)

const (
	wornDiskMagic      = "DJUSGW01"
	wornDiskMinSize    = 64 << 10
	wornDiskFlushDelta = 16 << 10
	wornHeadSample     = 512
)

// EnterReadOnly suppresses disk sidecar writes inside read-only evaluation
// scopes and returns an idempotent cleanup function.
func EnterReadOnly() func() {
	usageReadOnly.Add(1)
	var once sync.Once
	return func() {
		once.Do(func() {
			usageReadOnly.Add(-1)
		})
	}
}

// ReleaseCaches drops the in-memory worn-session query cache.
func ReleaseCaches() {
	wornMu.Lock()
	clear(wornCache)
	wornMu.Unlock()
}

type wornGroup struct {
	tags   []string
	counts map[string]int
}

type wornState struct {
	size            int64
	mtimeNano       int64
	offset          int64
	persistedOffset int64
	headLen         int
	headHash        [32]byte
	lastTags        map[string][]string
	groups          []wornGroup
	groupBySig      map[string]int
	byTag           map[string][]int
}

func newWornState(headLen int, headHash [32]byte) *wornState {
	return &wornState{
		headLen:    headLen,
		headHash:   headHash,
		lastTags:   map[string][]string{},
		groupBySig: map[string]int{},
		byTag:      map[string][]int{},
	}
}

func wornSidecarPath(usagePath string) string {
	return strings.TrimSuffix(usagePath, ".usage.jsonl") + ".usage.worn"
}

func canonTags(tags []string) ([]string, string) {
	cp := make([]string, len(tags))
	copy(cp, tags)
	sort.Strings(cp)
	out := cp[:0]
	for _, t := range cp {
		if len(out) == 0 || out[len(out)-1] != t {
			out = append(out, t)
		}
	}
	return out, strings.Join(out, "\x00")
}

func (s *wornState) addGroup(tags []string, sig string) int {
	if idx, ok := s.groupBySig[sig]; ok {
		return idx
	}
	idx := len(s.groups)
	s.groups = append(s.groups, wornGroup{tags: tags, counts: map[string]int{}})
	s.groupBySig[sig] = idx
	for _, t := range tags {
		s.byTag[t] = append(s.byTag[t], idx)
	}
	return idx
}

func (s *wornState) applyEvent(e Event) {
	if len(e.QueryTags) > 0 {
		tags, sig := canonTags(e.QueryTags)
		gi := s.addGroup(tags, sig)
		for _, id := range e.SessionIDs {
			s.lastTags[id] = tags
			s.groups[gi].counts[id]++
		}
		return
	}
	if e.Kind == KindContext {
		for _, id := range e.SessionIDs {
			lt := s.lastTags[id]
			if len(lt) == 0 {
				continue
			}
			sig := strings.Join(lt, "\x00")
			gi := s.addGroup(lt, sig)
			s.groups[gi].counts[id]++
		}
	}
}

func (s *wornState) query(want []string, wantSet map[string]struct{}, tail []Event) map[string]int {
	out := map[string]int{}
	seenGroup := map[int]struct{}{}
	for _, tag := range want {
		for _, gi := range s.byTag[tag] {
			if _, seen := seenGroup[gi]; seen {
				continue
			}
			seenGroup[gi] = struct{}{}
			for id, c := range s.groups[gi].counts {
				out[id] += c
			}
		}
	}
	if len(tail) > 0 {
		overlay := map[string][]string{}
		for _, e := range tail {
			if len(e.QueryTags) > 0 {
				for _, id := range e.SessionIDs {
					overlay[id] = e.QueryTags
				}
				if tagsOverlap(e.QueryTags, wantSet) {
					for _, id := range e.SessionIDs {
						out[id]++
					}
				}
				continue
			}
			if e.Kind == KindContext {
				for _, id := range e.SessionIDs {
					lt, ok := overlay[id]
					if !ok {
						lt = s.lastTags[id]
					}
					if tagsOverlap(lt, wantSet) {
						out[id]++
					}
				}
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func decodeWornCandidateLine(b []byte) (Event, bool) {
	b = bytes.TrimRight(b, "\r\n")
	if len(b) == 0 {
		return Event{}, false
	}
	if !bytes.Contains(b, jsonEscapeBytes) &&
		!bytes.Contains(b, kindRecallBytes) &&
		!bytes.Contains(b, kindBlameBytes) {
		return Event{}, false
	}
	var e Event
	if json.Unmarshal(b, &e) == nil && e.usable() &&
		(e.Kind == KindRecall || e.Kind == KindContext || e.Kind == KindBlame) {
		return e, true
	}
	return Event{}, false
}

func readFileHeadHash(f *os.File, size int64) (int, [32]byte, error) {
	n := int(min(size, wornHeadSample))
	var hash [32]byte
	if n <= 0 {
		return 0, hash, nil
	}
	buf := make([]byte, n)
	got, err := io.ReadFull(f, buf)
	if err != nil {
		return 0, hash, err
	}
	return got, sha256.Sum256(buf[:got]), nil
}

func saveWornSidecar(path string, st *wornState) {
	var buf []byte
	buf = append(buf, wornDiskMagic...)
	buf = binary.AppendUvarint(buf, uint64(st.offset))  //nolint:gosec // offsets are non-negative
	buf = binary.AppendUvarint(buf, uint64(st.headLen)) //nolint:gosec // headLen is non-negative
	buf = append(buf, st.headHash[:]...)
	writeStr := func(s string) {
		buf = binary.AppendUvarint(buf, uint64(len(s)))
		buf = append(buf, s...)
	}
	buf = binary.AppendUvarint(buf, uint64(len(st.lastTags)))
	for id, tags := range st.lastTags {
		writeStr(id)
		buf = binary.AppendUvarint(buf, uint64(len(tags)))
		for _, t := range tags {
			writeStr(t)
		}
	}
	buf = binary.AppendUvarint(buf, uint64(len(st.groups)))
	for _, g := range st.groups {
		buf = binary.AppendUvarint(buf, uint64(len(g.tags)))
		for _, t := range g.tags {
			writeStr(t)
		}
		buf = binary.AppendUvarint(buf, uint64(len(g.counts)))
		for id, c := range g.counts {
			writeStr(id)
			buf = binary.AppendUvarint(buf, uint64(c)) //nolint:gosec // counts are non-negative
		}
	}
	_ = atomicfile.Write(path, buf, 0o600)
}

func loadWornSidecar(path string, fileSize int64, headLen int, headHash [32]byte) *wornState {
	b, err := os.ReadFile(path)
	if err != nil || len(b) < len(wornDiskMagic) || string(b[:len(wornDiskMagic)]) != wornDiskMagic {
		return nil
	}
	b = b[len(wornDiskMagic):]
	arena := string(b)
	pos := 0
	bad := false
	num := func() uint64 {
		v, n := binary.Uvarint(b[pos:])
		if n <= 0 {
			bad = true
			return 0
		}
		pos += n
		return v
	}
	str := func() string {
		n := num()
		if bad || n > uint64(len(b[pos:])) {
			bad = true
			return ""
		}
		s := arena[pos : pos+int(n)] //nolint:gosec // n checked against len(b)-pos above
		pos += int(n)                //nolint:gosec // n checked against len(b)-pos above
		return s
	}
	offset := int64(num())      //nolint:gosec // written from non-negative file offset
	storedHeadLen := int(num()) //nolint:gosec // compared against headLen below
	if bad || len(b)-pos < 32 || offset < 0 || offset > fileSize || storedHeadLen != headLen || storedHeadLen < wornHeadSample {
		return nil
	}
	var storedHash [32]byte
	copy(storedHash[:], b[pos:pos+32])
	pos += 32
	if storedHash != headHash {
		return nil
	}
	st := newWornState(headLen, headHash)
	st.offset = offset
	st.persistedOffset = offset
	nLast := num()
	if bad || nLast > uint64(len(b[pos:])) {
		return nil
	}
	for range nLast {
		id := str()
		nt := num()
		if bad || nt > uint64(len(b[pos:])) {
			return nil
		}
		tags := make([]string, nt)
		for i := range tags {
			tags[i] = str()
		}
		if bad {
			return nil
		}
		st.lastTags[id] = tags
	}
	nGroups := num()
	if bad || nGroups > uint64(len(b[pos:])) {
		return nil
	}
	for range nGroups {
		nt := num()
		if bad || nt > uint64(len(b[pos:])) {
			return nil
		}
		tags := make([]string, nt)
		for i := range tags {
			tags[i] = str()
		}
		gi := st.addGroup(tags, strings.Join(tags, "\x00"))
		nc := num()
		if bad || nc > uint64(len(b[pos:])) {
			return nil
		}
		for range nc {
			id := str()
			c := int(num()) //nolint:gosec // written from non-negative count
			if bad {
				return nil
			}
			st.groups[gi].counts[id] = c
		}
	}
	if bad || pos != len(b) {
		return nil
	}
	return st
}

func queryWornAll(usagePath string, want []string, wantSet map[string]struct{}) map[string]int {
	fi, err := os.Stat(usagePath)
	if err != nil || fi.Size() == 0 {
		return nil
	}
	size := fi.Size()
	mtime := fi.ModTime().UnixNano()

	wornMu.Lock()
	defer wornMu.Unlock()

	if st := wornCache[usagePath]; st != nil && st.size == size && st.mtimeNano == mtime {
		return st.query(want, wantSet, nil)
	}

	f, err := os.Open(usagePath)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()

	headLen, headHash, err := readFileHeadHash(f, size)
	if err != nil {
		return nil
	}

	st := wornCache[usagePath]
	sidecarPath := wornSidecarPath(usagePath)
	if st == nil && size >= wornDiskMinSize {
		st = loadWornSidecar(sidecarPath, size, headLen, headHash)
	}
	if st == nil || size < st.offset || st.headLen < wornHeadSample || st.headLen != headLen || st.headHash != headHash {
		st = newWornState(headLen, headHash)
	}

	var tail []Event
	if size > st.offset {
		if _, err := f.Seek(st.offset, io.SeekStart); err != nil {
			return nil
		}
		rd := bufio.NewReaderSize(f, 32<<10)
		pos := st.offset
		for {
			line, readErr := rd.ReadBytes('\n')
			if len(line) > 0 {
				if line[len(line)-1] == '\n' {
					if e, ok := decodeWornCandidateLine(line); ok {
						st.applyEvent(e)
					}
					pos += int64(len(line))
				} else if e, ok := decodeWornCandidateLine(line); ok {
					tail = append(tail, e)
				}
			}
			if readErr != nil {
				break
			}
		}
		st.offset = pos
	}
	st.size = size
	if len(tail) == 0 {
		st.mtimeNano = mtime
	} else {
		st.mtimeNano = 0
	}
	wornCache[usagePath] = st

	if usageReadOnly.Load() == 0 && size >= wornDiskMinSize && st.offset-st.persistedOffset >= wornDiskFlushDelta {
		saveWornSidecar(sidecarPath, st)
		st.persistedOffset = st.offset
	}
	return st.query(want, wantSet, tail)
}

func eachWornCandidateEvent(p string, fn func(Event)) {
	f, err := os.Open(p)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()
	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 4096), 1<<20)
	for s.Scan() {
		if e, ok := decodeWornCandidateLine(s.Bytes()); ok {
			fn(e)
		}
	}
}

// WornSessionsForQuerySince returns the count of worn recall, context, and blame
// events matching q's query tags per session ID after since (or all events if since is zero).
func WornSessionsForQuerySince(indexDir, q string, since time.Time) map[string]int {
	want := queryTags(indexDir, q)
	if len(want) == 0 {
		return nil
	}
	wantSet := make(map[string]struct{}, len(want))
	for _, tag := range want {
		wantSet[tag] = struct{}{}
	}
	if since.IsZero() {
		return queryWornAll(Path(indexDir), want, wantSet)
	}

	out := map[string]int{}
	lastTags := map[string][]string{}
	eachWornCandidateEvent(Path(indexDir), func(e Event) {
		if len(e.QueryTags) > 0 {
			for _, id := range e.SessionIDs {
				lastTags[id] = e.QueryTags
			}
		}
		if !e.Time.After(since) {
			return
		}
		if len(e.QueryTags) > 0 {
			if tagsOverlap(e.QueryTags, wantSet) {
				for _, id := range e.SessionIDs {
					out[id]++
				}
			}
			return
		}
		if e.Kind == KindContext {
			for _, id := range e.SessionIDs {
				if tagsOverlap(lastTags[id], wantSet) {
					out[id]++
				}
			}
		}
	})
	if len(out) == 0 {
		return nil
	}
	return out
}

func tagsOverlap(tags []string, want map[string]struct{}) bool {
	for _, tag := range tags {
		if _, ok := want[tag]; ok {
			return true
		}
	}
	return false
}

func queryTags(indexDir, q string) []string {
	terms := reuseTerms(q)
	if len(terms) == 0 {
		return nil
	}
	var dek []byte
	useHMAC := vault.Enabled()
	if useHMAC {
		var err error
		dek, err = vault.CheckUnlocked(indexDir)
		if err != nil || len(dek) == 0 {
			return nil
		}
	}
	tags := make([]string, 0, len(terms))
	seen := make(map[string]struct{}, len(terms))
	for _, term := range terms {
		tag := queryTagHash(term, dek, useHMAC)
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		tags = append(tags, tag)
	}
	return tags
}

func queryTagHash(term string, dek []byte, useHMAC bool) string {
	if useHMAC {
		mac := hmac.New(sha256.New, dek)
		mac.Write([]byte(queryTagContext))
		mac.Write([]byte(term))
		return hex.EncodeToString(mac.Sum(nil)[:8])
	}
	h := sha256.New()
	h.Write([]byte(queryTagContext))
	h.Write([]byte(term))
	return hex.EncodeToString(h.Sum(nil)[:8])
}

func reuseTerms(q string) []string {
	composed := nfcfold.Compose(strings.TrimSpace(q))
	if composed == "" {
		return nil
	}
	cleaned := cleanQueryLineRefs(composed)
	base := query.RelevanceTerms(cleaned)
	if len(base) == 0 {
		for _, tok := range query.Tokens(composed) {
			if query.IsStopWord(tok) || len([]rune(tok)) < 2 {
				continue
			}
			base = append(base, tok)
		}
	}
	if len(base) == 0 {
		return nil
	}

	var expanded []string
	for _, tok := range base {
		expanded = append(expanded, tok)
		if strings.Contains(tok, "/") || hasFileExtension(tok) {
			b := path.Base(tok)
			if len([]rune(b)) >= 3 && !query.IsStopWord(b) {
				expanded = append(expanded, b)
			}
			if ext, ok := splitFileExt(b); ok {
				stem := strings.TrimSuffix(b, "."+ext)
				if len([]rune(stem)) >= 3 && !genericFileStems[stem] && !query.IsStopWord(stem) {
					expanded = append(expanded, stem)
				}
			}
		}
	}

	var specific []string
	for _, tok := range expanded {
		if !framingQueryWords[tok] {
			specific = append(specific, tok)
		}
	}
	if len(specific) > 0 {
		expanded = specific
	}

	seen := make(map[string]struct{}, len(expanded))
	out := make([]string, 0, min(len(expanded), maxQueryTags))
	for _, tok := range expanded {
		if _, ok := seen[tok]; ok {
			continue
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
		if len(out) == maxQueryTags {
			break
		}
	}
	return out
}

func cleanQueryLineRefs(q string) string {
	fields := strings.Fields(q)
	for i, f := range fields {
		fields[i] = stripPathLineRef(f)
	}
	return strings.Join(fields, " ")
}

func stripPathLineRef(field string) string {
	norm := strings.ReplaceAll(field, `\`, "/")
	if idx := strings.LastIndex(norm, "#L"); idx > 0 {
		prefix, suffix := norm[:idx], norm[idx+2:]
		if isLineRange(suffix) && looksPathOrFile(prefix) {
			return prefix
		}
	}
	if idx := strings.LastIndexByte(norm, ':'); idx > 0 {
		prefix, suffix := norm[:idx], norm[idx+1:]
		if isLineRange(suffix) && looksPathOrFile(prefix) {
			return prefix
		}
	}
	return norm
}

func isLineRange(s string) bool {
	if s == "" {
		return false
	}
	parts := strings.Split(s, "-")
	if len(parts) > 2 {
		return false
	}
	for _, p := range parts {
		p = strings.TrimPrefix(p, "L")
		if p == "" {
			return false
		}
		for i := range len(p) {
			if p[i] < '0' || p[i] > '9' {
				return false
			}
		}
	}
	return true
}

func looksPathOrFile(s string) bool {
	return strings.Contains(s, "/") || hasFileExtension(strings.ToLower(s))
}

func hasFileExtension(s string) bool {
	_, ok := splitFileExt(s)
	return ok
}

func splitFileExt(s string) (string, bool) {
	dot := strings.LastIndexByte(s, '.')
	if dot <= 0 || dot == len(s)-1 {
		return "", false
	}
	ext := s[dot+1:]
	if len(ext) > 6 {
		return "", false
	}
	for i := range len(ext) {
		c := ext[i]
		if c < 'a' || c > 'z' {
			return "", false
		}
	}
	return ext, true
}
