package main

import (
	"crypto/sha256"
	"encoding/binary"
	"hash"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// copySourcesAmong is copySources that asks only the positions in
// buckets[bucketOf(c)], ascending, whether they are c's source. A bucket must
// hold every src maybe(src, c, _) can hold for; a negative bucket asks none,
// and nil buckets ask every position.
func copySourcesAmong(dir string, ss []model.Session, maybe func(src, c int, sameShape bool) bool, buckets [][]int, bucketOf func(c int) int) map[int]int {
	return copySourcesAmongWithShapes(dir, ss, copyMessageShapes(ss), maybe, buckets, bucketOf)
}

func copySourcesAmongWithShapes(dir string, ss []model.Session, shapes []int, maybe func(src, c int, sameShape bool) bool, buckets [][]int, bucketOf func(c int) int) map[int]int {
	out := map[int]int{}
	peers, classOf, identities := forkPeerClasses(ss, shapes)
	eligible := func(i, j int) bool {
		return i != j && ss[i].Harness == ss[j].Harness && maybe(j, i, shapes[i] == shapes[j])
	}
	// A bucket split by peer class, so an equal class is passed over whole
	// rather than walked by each of its members.
	split := map[int][]forkPeerClass{}
	bucketPeers := func(b int) []forkPeerClass {
		if got, ok := split[b]; ok {
			return got
		}
		var got []forkPeerClass
		at := map[int]int{}
		for _, j := range buckets[b] {
			k := classOf[j]
			g, ok := at[k]
			if !ok {
				g = len(got)
				at[k] = g
				got = append(got, forkPeerClass{equal: peers[k].equal, class: k})
			}
			got[g].at = append(got[g].at, j)
		}
		split[b] = got
		return got
	}
	needed := make([]bool, len(ss))
	for i, c := range ss {
		first := len(ss)
		groups := peers
		if buckets != nil {
			groups = nil
			if b := bucketOf(i); b >= 0 {
				groups = bucketPeers(b)
			}
		}
		for _, group := range groups {
			// Equal ordinary peers have neither ancestry nor an earlier start.
			// Keep the class pending without materializing its directed pairs.
			if group.class == classOf[i] && group.equal {
				continue
			}
			for _, j := range group.at {
				if j >= first {
					break
				}
				if !eligible(i, j) {
					continue
				}
				src := ss[j]
				if search.SourceOf(ss, src, c, src.Started) && !search.SourceOf(ss, c, src, c.Started) {
					first = j
				} else {
					needed[i], needed[j] = true, true
				}
			}
		}
		if first < len(ss) {
			out[i] = first
		}
	}
	if dir == "" {
		return out
	}
	forkWitnessEqualPeers(peers, out, needed, eligible)
	forkCopiesFromFull(dir, ss, identities, needed, out, eligible)
	return out
}

// forkClassKey groups sessions that look alike before they are read whole.
type forkClassKey struct {
	harness string
	shape   int
	fork    bool
	started time.Time
}

// forkPeerClass is the positions of one class; equal says they all started at
// the same instant and none is a marked fork.
type forkPeerClass struct {
	at    []int
	equal bool
	class int
}

// forkPeerClasses sorts ss into peer classes and names each session's
// identity.
func forkPeerClasses(ss []model.Session, shapes []int) ([]forkPeerClass, []int, []index.Identity) {
	classes := map[forkClassKey]int{}
	var peers []forkPeerClass
	classOf := make([]int, len(ss))
	identities := make([]index.Identity, len(ss))
	for i, s := range ss {
		identities[i] = index.Identity{Harness: s.Harness, ID: s.ID}
		key := forkClassKey{s.Harness, shapes[i], s.Kind == "fork", s.Started.Round(0).UTC()}
		k, ok := classes[key]
		if !ok {
			k = len(peers)
			classes[key] = k
			peers = append(peers, forkPeerClass{equal: s.Kind != "fork", class: k})
		} else if !ss[peers[k].at[0]].Started.Equal(s.Started) {
			peers[k].equal = false
		}
		peers[k].at = append(peers[k].at, i)
		classOf[i] = k
	}
	return peers, classOf, identities
}

// forkWitnessEqualPeers marks as needed the members of an equal class that
// may be a copy of, or the source of, another member.
func forkWitnessEqualPeers(peers []forkPeerClass, out map[int]int, needed []bool, eligible func(i, j int) bool) {
	for _, group := range peers {
		if !group.equal {
			continue
		}
		// A pure maybe predicate may differ between members. Find one outgoing
		// or incoming witness for each identity instead of storing every edge.
		for _, i := range group.at {
			if _, done := out[i]; done || needed[i] {
				continue
			}
			for _, j := range group.at {
				if eligible(i, j) {
					needed[i], needed[j] = true, true
					break
				}
			}
		}
		for _, j := range group.at {
			if needed[j] {
				continue
			}
			for _, i := range group.at {
				if _, done := out[i]; !done && eligible(i, j) {
					needed[i], needed[j] = true, true
					break
				}
			}
		}
	}
}

// forkCopiesFromFull reads the needed sessions whole and adds to out the ones
// that are copies of another by what they hold.
func forkCopiesFromFull(dir string, ss []model.Session, identities []index.Identity, needed []bool, out map[int]int, eligible func(i, j int) bool) {
	var ids []index.Identity
	seen := map[index.Identity]bool{}
	for i, id := range identities {
		if needed[i] && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	full, err := index.FindManyForCopyCheck(dir, ids)
	if err != nil {
		return
	}
	whole := map[index.Identity]int{}
	fullShapes := copyMessageShapes(full)
	for i, s := range full {
		whole[index.Identity{Harness: s.Harness, ID: s.ID}] = i
	}
	// Partial peers can have different full records: regroup only after each
	// needed identity has been read. CopyOf depends on the message shape alone.
	classes := map[forkClassKey]int{}
	var complete [][]int
	var representatives []int
	fixed := make([]bool, len(ss))
	for i, id := range identities {
		_, fixed[i] = out[i]
		f, ok := whole[id]
		if !ok {
			continue
		}
		key := forkClassKey{harness: ss[i].Harness, shape: fullShapes[f]}
		k, ok := classes[key]
		if !ok {
			k = len(complete)
			classes[key] = k
			complete = append(complete, nil)
			representatives = append(representatives, f)
		}
		complete[k] = append(complete[k], i)
	}
	forkMatchByLastTurn(full, complete, representatives, fixed, out, eligible)
}

// forkTurnKey is one message as a copy and its source both hold it.
type forkTurnKey struct {
	harness, role, text string
	at                  int64
}

// forkMatchByLastTurn compares each class of whole sessions with the classes
// whose last turn it holds, and records the earliest source of each copy.
func forkMatchByLastTurn(full []model.Session, complete [][]int, representatives []int, fixed []bool, out map[int]int, eligible func(i, j int) bool) {
	// A copy holds its source's last turn, so a class is only compared with
	// the classes whose last turn it holds: a map hit per message instead of
	// every pair of classes (#5523). A source with the copy's own last turn
	// holds that turn too, so it is never one.
	keyOf := func(harness string, m model.Message) forkTurnKey {
		return forkTurnKey{harness, m.Role, m.Text, m.Time.UnixNano()}
	}
	lasts := make([]forkTurnKey, len(complete))
	hasLast := make([]bool, len(complete))
	byLast := map[forkTurnKey][]int{}
	for k, f := range representatives {
		if m, ok := search.LastTurn(full[f]); ok {
			lasts[k], hasLast[k] = keyOf(full[f].Harness, m), true
			byLast[lasts[k]] = append(byLast[lasts[k]], k)
		}
	}
	visited := make([]int, len(complete))
	for c, candidates := range complete {
		rep := full[representatives[c]]
		for _, m := range rep.Messages {
			key := keyOf(rep.Harness, m)
			if hasLast[c] && key == lasts[c] {
				continue
			}
			for _, src := range byLast[key] {
				if c == src || visited[src] == c+1 {
					continue
				}
				visited[src] = c + 1
				if !copyOf(rep, full[representatives[src]]) {
					continue
				}
				forkAssignSource(candidates, complete[src], fixed, out, eligible)
			}
		}
	}
}

// forkAssignSource gives each candidate not already fixed the earliest
// eligible position in its source class.
func forkAssignSource(candidates, srcs []int, fixed []bool, out map[int]int, eligible func(i, j int) bool) {
	for _, i := range candidates {
		if fixed[i] {
			continue
		}
		for _, j := range srcs {
			if previous, done := out[i]; done && previous <= j {
				break
			}
			if eligible(i, j) {
				out[i] = j
				break
			}
		}
	}
}

// copyOf is search.CopyOf; a test counts the comparisons through it.
var copyOf = search.CopyOf

func hashWriteString(h hash.Hash, buf *[4096]byte, s string) {
	n := binary.PutVarint(buf[:], int64(len(s)))
	_, _ = h.Write(buf[:n])
	for off := 0; off < len(s); {
		m := copy(buf[:], s[off:])
		_, _ = h.Write(buf[:m])
		off += m
	}
}

func hashWriteTupleField(h hash.Hash, buf *[4096]byte, role string, unixNano int64, isZero bool, text string) {
	hashWriteString(h, buf, role)
	n := binary.PutVarint(buf[:], unixNano)
	buf[n] = 0
	if isZero {
		buf[n] = 1
	}
	_, _ = h.Write(buf[:n+1])
	hashWriteString(h, buf, text)
}

func messageDigest(h hash.Hash, buf *[4096]byte, sum *[sha256.Size]byte, harness string, includeHarness bool, m model.Message) [sha256.Size]byte {
	h.Reset()
	if includeHarness {
		hashWriteString(h, buf, harness)
	}
	hashWriteTupleField(h, buf, m.Role, m.Time.UnixNano(), m.Time.IsZero(), m.Text)
	h.Sum(sum[:0])
	return *sum
}

// copyMessageShapes preserves every field used by CopyOf, including zero-time eligibility.
func copyMessageShapes(ss []model.Session) []int {
	if len(ss) == 0 {
		return nil
	}
	shapes := make([]int, len(ss))
	classes := make(map[[sha256.Size]byte]int, len(ss))
	h := sha256.New()
	var buf [4096]byte
	var sum [sha256.Size]byte
	for i, s := range ss {
		h.Reset()
		for _, m := range s.Messages {
			hashWriteTupleField(h, &buf, m.Role, m.Time.UnixNano(), m.Time.IsZero(), m.Text)
		}
		h.Sum(sum[:0])
		if _, ok := classes[sum]; !ok {
			classes[sum] = len(classes) + 1
		}
		shapes[i] = classes[sum]
	}
	return shapes
}

// dropCopiedHits leaves out a hit whose every matched turn sits, at the same
// time and in the same words, in the hit of the session it was copied from:
// the fork quoted its source back, and the answer said everything twice. A
// fork that matched on a turn of its own keeps its hit.
func dropCopiedHits(dir string, hits []search.Hit) []search.Hit {
	if len(hits) < 2 {
		return hits
	}
	// A copy's matched turns are a subset of its source's, so both hold the
	// copy's first matched turn: only hits that open alike are compared, which
	// keeps a broad answer of many hits from comparing every pair.
	groups := make(map[[sha256.Size]byte][]int, len(hits))
	hasher := sha256.New()
	var buf [4096]byte
	var sum [sha256.Size]byte
	for i, h := range hits {
		for _, m := range h.Session.Messages {
			if !m.Time.IsZero() {
				k := messageDigest(hasher, &buf, &sum, h.Session.Harness, true, m)
				groups[k] = append(groups[k], i)
				break
			}
		}
	}
	drop := map[int]bool{}
	dropIdenticalImportedTwins(hits, drop)
	var shapeHasher hash.Hash
	var shapeSum [sha256.Size]byte
	for _, at := range groups {
		if len(at) < 2 {
			continue
		}
		if shapeHasher == nil {
			shapeHasher = sha256.New()
		}
		ss := make([]model.Session, len(at))
		shapes := make([]int, len(at))
		classes := make(map[[sha256.Size]byte]int, len(at))
		turns := make([]map[string]bool, len(at))
		for j, i := range at {
			ss[j] = hits[i].Session
			turns[j] = make(map[string]bool, len(ss[j].Messages))
			shapeHasher.Reset()
			for _, m := range ss[j].Messages {
				d := messageDigest(hasher, &buf, &sum, "", false, m)
				_, _ = shapeHasher.Write(d[:])
				if !m.Time.IsZero() {
					turns[j][string(d[:])] = true
				}
			}
			shapeHasher.Sum(shapeSum[:0])
			cls, ok := classes[shapeSum]
			if !ok {
				cls = len(classes) + 1
				classes[shapeSum] = cls
			}
			shapes[j] = cls
		}
		buckets, rarest := holdersOfRarest(turns)
		for j := range copySourcesAmongWithShapes(dir, ss, shapes, func(src, c int, sameShape bool) bool {
			return (sameShape && len(turns[c]) > 0) || heldTurnsOf(turns[src], turns[c])
		}, buckets, rarest) {
			drop[at[j]] = true
		}
	}
	if len(drop) == 0 {
		return hits
	}
	kept := make([]search.Hit, 0, len(hits)-len(drop))
	for i, h := range hits {
		if !drop[i] {
			kept = append(kept, h)
		}
	}
	return kept
}

const minImplicitDedupRunes = 24

var truncationSuffixes = []string{
	"[... truncated]",
	"[...truncated]",
	"... [truncated]",
	"[truncated]",
}

func hasASCIIFoldSuffix(s, lowerSuffix string) bool {
	if len(s) < len(lowerSuffix) {
		return false
	}
	tail := s[len(s)-len(lowerSuffix):]
	for i := range len(lowerSuffix) {
		c := tail[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lowerSuffix[i] {
			return false
		}
	}
	return true
}

func cutTruncationSuffix(s string) (string, bool) {
	trimmed := strings.TrimSpace(s)
	for _, suf := range truncationSuffixes {
		if hasASCIIFoldSuffix(trimmed, suf) {
			return strings.TrimSpace(trimmed[:len(trimmed)-len(suf)]), true
		}
	}
	return trimmed, false
}

func collapseNormDedupRunes(raw string, i int, prevSpace bool, runes int) (string, int) {
	flushEnd := i
	if prevSpace && flushEnd > 0 {
		flushEnd--
		runes--
	}
	var b strings.Builder
	b.Grow(len(raw))
	b.WriteString(raw[:flushEnd])
	wroteWord := flushEnd > 0
	inWord := false
	segStart := 0
	wordRunes := 0
	for i < len(raw) {
		var isSpace bool
		var w int
		if c := raw[i]; c < utf8.RuneSelf {
			w = 1
			isSpace = c == ' ' || ('\t' <= c && c <= '\r')
		} else {
			var r rune
			r, w = utf8.DecodeRuneInString(raw[i:])
			isSpace = unicode.IsSpace(r)
		}
		switch {
		case isSpace:
			if inWord {
				if wroteWord {
					b.WriteByte(' ')
					runes++
				}
				b.WriteString(raw[segStart:i])
				runes += wordRunes
				wroteWord = true
				inWord = false
				wordRunes = 0
			}
		case !inWord:
			segStart = i
			inWord = true
			wordRunes = 1
		default:
			wordRunes++
		}
		i += w
	}
	if inWord {
		if wroteWord {
			b.WriteByte(' ')
			runes++
		}
		b.WriteString(raw[segStart:])
		runes += wordRunes
	}
	return b.String(), runes
}

func normDedupTextRunes(s string) (string, int, bool) {
	raw, truncated := cutTruncationSuffix(s)
	if raw == "" {
		return "", 0, truncated
	}
	prevSpace := false
	runes := 0
	for i := 0; i < len(raw); {
		b := raw[i]
		if b < utf8.RuneSelf {
			switch {
			case b == ' ':
				if prevSpace {
					norm, n := collapseNormDedupRunes(raw, i, true, runes)
					return norm, n, truncated
				}
				prevSpace = true
			case '\t' <= b && b <= '\r':
				norm, n := collapseNormDedupRunes(raw, i, prevSpace, runes)
				return norm, n, truncated
			default:
				prevSpace = false
			}
			i++
			runes++
			continue
		}
		r, w := utf8.DecodeRuneInString(raw[i:])
		if unicode.IsSpace(r) {
			norm, n := collapseNormDedupRunes(raw, i, prevSpace, runes)
			return norm, n, truncated
		}
		prevSpace = false
		i += w
		runes++
	}
	return raw, runes, truncated
}

func normDedupText(s string) (string, bool) {
	norm, _, truncated := normDedupTextRunes(s)
	return norm, truncated
}

func migratedIDMatches(a, b model.Session) bool {
	return matchMigratedIDPair(a.ID, b.ID) || matchMigratedIDPair(b.ID, a.ID)
}

func migratedOriginSeg(id string) string {
	ml := strings.ToLower(strings.TrimSpace(id))
	if ml == "" || !strings.Contains(ml, "_mig_") {
		return ""
	}
	idx := strings.LastIndexByte(ml, '_')
	if idx < 0 || idx+1 >= len(ml) {
		return ""
	}
	seg := ml[idx+1:]
	if len(seg) < 8 {
		return ""
	}
	return seg
}

func matchMigratedIDPair(migID, origID string) bool {
	seg := migratedOriginSeg(migID)
	ol := strings.ToLower(strings.TrimSpace(origID))
	return seg != "" && ol != "" && strings.HasPrefix(ol, seg)
}

func distinctMigratedOrigins(aID, bID string) bool {
	segA := migratedOriginSeg(aID)
	segB := migratedOriginSeg(bID)
	if segA == "" || segB == "" {
		return false
	}
	return !strings.HasPrefix(segA, segB) && !strings.HasPrefix(segB, segA)
}

func hasExplicitLineageLink(a, b model.Session) bool {
	if migratedIDMatches(a, b) {
		return true
	}
	if a.OrigID != "" && (a.OrigID == b.ID || a.OrigID == b.OrigID) {
		return true
	}
	if b.OrigID != "" && b.OrigID == a.ID {
		return true
	}
	if a.Parent != "" && (a.Parent == b.ID || a.Parent == b.Parent) {
		return true
	}
	if b.Parent != "" && b.Parent == a.ID {
		return true
	}
	return false
}

func sameSessionLineage(a, b model.Session) bool {
	if a.Harness == b.Harness && a.ID == b.ID {
		return false
	}
	if hasExplicitLineageLink(a, b) || search.CopyOf(a, b) || search.CopyOf(b, a) {
		return true
	}
	if distinctMigratedOrigins(a.ID, b.ID) {
		return false
	}
	sameProject := a.Project == b.Project ||
		query.ProjectMatches(a.Project, a.From, b.Project) ||
		query.ProjectMatches(b.Project, b.From, a.Project)
	return sameProject && !a.Started.IsZero() && !b.Started.IsZero() &&
		a.Started.Truncate(time.Second).Equal(b.Started.Truncate(time.Second))
}

const maxLineageFullReads = 32

var lineageSubstantiveRoles = map[string]bool{
	"*":                    true,
	"summary":              false,
	sources.RoleEdit:       false,
	sources.RoleWrote:      false,
	sources.RoleFiles:      false,
	sources.RoleToolOutput: false,
}

func isCompactionSummaryText(t string) bool {
	if !strings.HasPrefix(strings.ToLower(t), "summary:") {
		return false
	}
	head := t
	if len(head) > 600 {
		head = head[:600]
	}
	for _, heading := range []string{
		"Primary Request", "Key Technical Concepts", "Files and Code Sections",
		"Pending Tasks", "Current Work",
	} {
		if strings.Contains(head, heading) {
			return true
		}
	}
	return false
}

func isHarnessPreambleText(text string) bool {
	t := strings.TrimSpace(text)
	for _, p := range []string{
		"<local-command", "<command-", "<task-notification", "<teammate-message",
		"<bash-", "<system-reminder", "<deja-recall", "Caveat:",
		"[Request interrupted", "The following tool was executed",
		"This session is being continued", "Continue from where you left off",
		"You are picking up work handed off from a ",
	} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return isCompactionSummaryText(t)
}

func lastSubstantiveTurn(s model.Session) (model.Message, bool) {
	for _, m := range slices.Backward(s.Messages) {
		if m.Time.IsZero() {
			continue
		}
		t := strings.TrimSpace(m.Text)
		if t == "" {
			continue
		}
		switch m.Role {
		case "summary", sources.RoleEdit, sources.RoleWrote, sources.RoleFiles, sources.RoleToolOutput:
			continue
		case "assistant":
			if t == "No response requested." {
				continue
			}
		case "user":
			if isHarnessPreambleText(t) {
				continue
			}
		}
		return m, true
	}
	return model.Message{}, false
}

func holdsSubstantiveLastTurn(holder, other model.Session) bool {
	m, ok := lastSubstantiveTurn(other)
	if !ok {
		return false
	}
	for _, h := range holder.Messages {
		if h.Role == m.Role && h.Time.UnixNano() == m.Time.UnixNano() && h.Text == m.Text {
			return true
		}
	}
	return false
}

func substantiveCopyOf(c, src model.Session) bool {
	return holdsSubstantiveLastTurn(c, src) && !holdsSubstantiveLastTurn(src, c)
}

func newLineagePairResolver(dir string) func(a, b model.Session) (model.Session, model.Session) {
	if dir == "" {
		return func(a, b model.Session) (model.Session, model.Session) { return a, b }
	}
	cache := make(map[index.Identity]model.Session)
	return func(a, b model.Session) (model.Session, model.Session) {
		ka := index.Identity{Harness: a.Harness, ID: a.ID}
		kb := index.Identity{Harness: b.Harness, ID: b.ID}
		missing := make([]index.Identity, 0, 2)
		if _, ok := cache[ka]; !ok && len(cache)+len(missing) < maxLineageFullReads {
			missing = append(missing, ka)
		}
		if kb != ka {
			if _, ok := cache[kb]; !ok && len(cache)+len(missing) < maxLineageFullReads {
				missing = append(missing, kb)
			}
		}
		if len(missing) > 0 {
			for _, id := range missing {
				cache[id] = model.Session{}
			}
			if full, err := index.FindManyByIdentityInRoles(dir, missing, lineageSubstantiveRoles); err == nil {
				for _, s := range full {
					cache[index.Identity{Harness: s.Harness, ID: s.ID}] = s
				}
			}
		}
		fa, fb := a, b
		if s := cache[ka]; s.ID != "" {
			fa = s
		}
		if s := cache[kb]; s.ID != "" {
			fb = s
		}
		return fa, fb
	}
}

func preferLineageSource(cand, cur model.Session, resolvePair func(a, b model.Session) (model.Session, model.Session)) bool {
	if cOrig, kOrig := matchMigratedIDPair(cur.ID, cand.ID), matchMigratedIDPair(cand.ID, cur.ID); cOrig != kOrig {
		return cOrig
	}
	if candParent, curParent := cur.Parent == cand.ID, cand.Parent == cur.ID; candParent != curParent {
		return candParent
	}
	if candNonFork, curNonFork := cand.Kind != model.KindFork, cur.Kind != model.KindFork; candNonFork != curNonFork {
		return candNonFork
	}
	if candLocal, curLocal := cand.OrigID == "", cur.OrigID == ""; candLocal != curLocal {
		return candLocal
	}
	if !cand.Started.IsZero() && !cur.Started.IsZero() && !cand.Started.Equal(cur.Started) {
		return cand.Started.Before(cur.Started)
	}
	candFull, curFull := resolvePair(cand, cur)
	return substantiveCopyOf(curFull, candFull)
}

func collapseLineageHits[T any](dir string, hits []T, sessionOf func(T) model.Session, getLineage func(idx int) *prepLineageSession, prewarm func([]int), msgSetOf func(idx int) *prepMsgSet, subsumedBy func(candIdx, srcIdx int) bool) []T {
	if len(hits) < 2 {
		return hits
	}
	ss := make([]model.Session, len(hits))
	for i, h := range hits {
		ss[i] = sessionOf(h)
	}
	comps := lineageComponents(ss)
	if len(comps) == len(hits) {
		return hits
	}
	outSlot := make([]int, len(hits))
	for i := range outSlot {
		outSlot[i] = -1
	}
	var workComps [][]int
	var toWarm []int
	for _, comp := range comps {
		if len(comp) == 1 {
			outSlot[comp[0]] = comp[0]
			continue
		}
		hasPeer := make([]bool, len(comp))
		for a := range comp {
			lu := getLineage(comp[a])
			for b := a + 1; b < len(comp); b++ {
				if hasPeer[a] && hasPeer[b] {
					continue
				}
				lv := getLineage(comp[b])
				if prepSameSessionLineage(lu, lv, prepExplicitLineageLink(lu, lv)) {
					hasPeer[a] = true
					hasPeer[b] = true
				}
			}
		}
		interacting := make([]int, 0, len(comp))
		for k, u := range comp {
			if hasPeer[k] {
				interacting = append(interacting, u)
			} else {
				outSlot[u] = u
			}
		}
		if len(interacting) >= 2 {
			workComps = append(workComps, interacting)
			toWarm = append(toWarm, interacting...)
		}
	}
	if len(workComps) > 0 {
		if prewarm != nil && len(toWarm) >= 2 {
			prewarm(toWarm)
		}
		resolvePair := newLineagePairResolver(dir)
		dominates := func(winIdx, loseIdx int, winIfTied bool) bool {
			if !subsumedBy(loseIdx, winIdx) {
				return false
			}
			if !subsumedBy(winIdx, loseIdx) {
				return true
			}
			if winIfTied {
				return !preferLineageSource(ss[loseIdx], ss[winIdx], resolvePair)
			}
			return preferLineageSource(ss[winIdx], ss[loseIdx], resolvePair)
		}
		active := make([]bool, len(hits))
		for _, comp := range workComps {
			tracker := newCompKeptTracker(len(comp), active)
			for pos, idx := range comp {
				tracker.insert(idx, msgSetOf(idx), dominates, pos+1 < len(comp))
			}
			for _, k := range tracker.kept {
				outSlot[k.slot] = k.idx
				active[k.idx] = false
			}
		}
	}
	kept := make([]T, 0, len(hits))
	for _, idx := range outSlot {
		if idx >= 0 {
			kept = append(kept, hits[idx])
		}
	}
	return kept
}

// collapseRedundantAgentHits collapses diverged sibling forks and cross-harness
// migration copies whose matched turns are wholly subsumed by another hit.
func collapseRedundantAgentHits(dir string, hits []search.Hit) []search.Hit {
	var lineage []*prepLineageSession
	var prep []*prepAgentHit
	var cache normCache
	getLineage := func(i int) *prepLineageSession {
		if lineage == nil {
			lineage = make([]*prepLineageSession, len(hits))
		}
		if lineage[i] == nil {
			lineage[i] = prepareLineageSession(hits[i].Session)
		}
		return lineage[i]
	}
	prewarm := func(indices []int) {
		if len(indices) == 0 {
			return
		}
		if prep == nil {
			prep = make([]*prepAgentHit, len(hits))
		}
		totalMsgs := 0
		for _, idx := range indices {
			totalMsgs += len(hits[idx].Session.Messages)
		}
		if len(indices) < 2 || totalMsgs < 64 {
			if cache == nil {
				cache = make(normCache, min(max(totalMsgs*2, 16), 4096))
			}
			for _, idx := range indices {
				if prep[idx] == nil {
					prep[idx] = newPrepAgentHitWithSession(getLineage(idx), cache)
				}
			}
			return
		}
		workers := min(len(indices), 6)
		var next atomic.Int64
		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				wCache := make(normCache, min(max(totalMsgs/workers*2, 16), 4096))
				for {
					p := int(next.Add(1) - 1)
					if p >= len(indices) {
						return
					}
					idx := indices[p]
					if prep[idx] == nil {
						prep[idx] = newPrepAgentHitWithSession(lineage[idx], wCache)
					}
				}
			}()
		}
		wg.Wait()
	}
	getPrep := func(i int) *prepAgentHit {
		if prep == nil {
			prep = make([]*prepAgentHit, len(hits))
		}
		if prep[i] == nil {
			if cache == nil {
				cache = make(normCache, min(len(hits)*4, 4096))
			}
			prep[i] = newPrepAgentHitWithSession(getLineage(i), cache)
		}
		return prep[i]
	}
	return collapseLineageHits(
		dir,
		hits,
		func(h search.Hit) model.Session { return h.Session },
		getLineage,
		prewarm,
		func(idx int) *prepMsgSet { return getPrep(idx).msgs },
		func(candIdx, srcIdx int) bool {
			return prepAgentHitSubsumedBy(getPrep(candIdx), getPrep(srcIdx))
		},
	)
}

func sessionWroteBlameTarget(s model.Session, target search.BlameTarget) bool {
	for _, m := range s.Messages {
		if (m.Role == sources.RoleEdit || m.Role == sources.RoleWrote) && search.RecordNamesFile(m.Text, target) {
			return true
		}
	}
	return false
}

func targetRelatedMessages(s model.Session, target search.BlameTarget) []model.Message {
	baseLower := strings.ToLower(target.Base)
	var rel []model.Message
	for _, m := range s.Messages {
		if (baseLower != "" && strings.Contains(strings.ToLower(m.Text), baseLower)) || search.RecordNamesFile(m.Text, target) {
			rel = append(rel, m)
		}
	}
	return rel
}

// collapseRedundantBlameHits collapses diverged sibling forks and cross-harness
// migration copies whose file-related turns are subsumed by another blame hit.
func collapseRedundantBlameHits(dir string, hits []search.BlameHit, target search.BlameTarget) []search.BlameHit {
	var lineage []*prepLineageSession
	var prep []*prepBlameHit
	var cache normCache
	getLineage := func(i int) *prepLineageSession {
		if lineage == nil {
			lineage = make([]*prepLineageSession, len(hits))
		}
		if lineage[i] == nil {
			lineage[i] = prepareLineageSession(hits[i].Session)
		}
		return lineage[i]
	}
	getPrep := func(i int) *prepBlameHit {
		if prep == nil {
			prep = make([]*prepBlameHit, len(hits))
		}
		if prep[i] == nil {
			if cache == nil {
				cache = make(normCache, min(len(hits)*4, 4096))
			}
			prep[i] = newPrepBlameHitWithSession(getLineage(i), target, cache)
		}
		return prep[i]
	}
	return collapseLineageHits(
		dir,
		hits,
		func(h search.BlameHit) model.Session { return h.Session },
		getLineage,
		nil,
		func(idx int) *prepMsgSet { return getPrep(idx).relSet },
		func(candIdx, srcIdx int) bool {
			return prepBlameHitSubsumedBy(getPrep(candIdx), getPrep(srcIdx))
		},
	)
}

// dropIdenticalImportedTwins removes an imported sync copy (OrigID != "") when
// its local twin is already in hits with every normalized non-empty message text.
// Divergent twins are retained so both sides stay visible.
func dropIdenticalImportedTwins(hits []search.Hit, drop map[int]bool) {
	hasImported := false
	for _, h := range hits {
		if h.Session.OrigID != "" {
			hasImported = true
			break
		}
	}
	if !hasImported {
		return
	}
	localIdx := make(map[string]int, len(hits))
	for i, h := range hits {
		if h.Session.OrigID == "" {
			localIdx[h.Session.Harness+"\x00"+h.Session.ID] = i
		}
	}
	localTexts := make(map[int]map[string]bool)
	for i, h := range hits {
		if h.Session.OrigID == "" {
			continue
		}
		li, ok := localIdx[h.Session.Harness+"\x00"+h.Session.OrigID]
		if !ok {
			continue
		}
		srcSet, cached := localTexts[li]
		if !cached {
			srcSet = normalizedMessageTexts(hits[li].Session.Messages)
			localTexts[li] = srcSet
		}
		impSet := normalizedMessageTexts(h.Session.Messages)
		if len(impSet) > 0 && heldTurns(srcSet, impSet) {
			drop[i] = true
		}
	}
}

func normalizedMessageTexts(msgs []model.Message) map[string]bool {
	out := make(map[string]bool, len(msgs))
	for _, m := range msgs {
		if norm := strings.Join(strings.Fields(m.Text), " "); norm != "" {
			out[norm] = true
		}
	}
	return out
}

// heldTurns reports whether every timed message of c is in src, the same role,
// time and text, and c has at least one.
func heldTurns(src, c map[string]bool) bool {
	for key := range c {
		if !src[key] {
			return false
		}
	}
	return len(c) > 0
}

// holdersOfRarest buckets the positions by the timed turns they hold, and
// picks for c the bucket of its rarest turn. A source holds every turn of its
// copy, so only that bucket is asked: hits that each matched a turn of their
// own are not compared in pairs (#5549).
func holdersOfRarest(turns []map[string]bool) ([][]int, func(c int) int) {
	var buckets [][]int
	of := map[string]int{}
	for j := range turns {
		for k := range turns[j] {
			b, ok := of[k]
			if !ok {
				b = len(buckets)
				of[k] = b
				buckets = append(buckets, nil)
			}
			buckets[b] = append(buckets[b], j)
		}
	}
	return buckets, func(c int) int {
		fewest := -1
		for k := range turns[c] {
			if b := of[k]; fewest < 0 || len(buckets[b]) < len(buckets[fewest]) {
				fewest = b
			}
		}
		return fewest
	}
}

// heldTurnsOf is heldTurns; a test counts the comparisons through it.
var heldTurnsOf = heldTurns

// markForkTitles prefixes the title of a session listed beside the session it
// was forked or copied from: both open on the same turn, so `last` showed two
// rows under one title.
func markForkTitles(dir string, ss []model.Session) {
	titles := make([]int, len(ss))
	var byTitle [][]int
	of := map[string]int{}
	for i, s := range ss {
		t := lastTitle(s)
		b, ok := of[t]
		if !ok {
			b = len(byTitle)
			of[t] = b
			byTitle = append(byTitle, nil)
		}
		titles[i] = b
		byTitle[b] = append(byTitle[b], i)
	}
	copies := copySourcesAmong(dir, ss, func(i, j int, _ bool) bool {
		src, c := ss[i], ss[j]
		if titles[i] != titles[j] {
			return false
		}
		return c.Parent == src.ID || (!c.Started.IsZero() && c.Started.Equal(src.Started))
	}, byTitle, func(c int) int { return titles[c] })
	for i, j := range copies {
		ss[i].Title = "fork of " + search.ShortID(ss[j].ID) + ": " + lastTitle(ss[i])
	}
}

func lastTitle(s model.Session) string {
	if s.Title != "" {
		return s.Title
	}
	return firstUserTitle(s)
}

// cutSession leaves out the records o.ExcludeUpTo keeps out of a session read
// whole: a fork asking gets its source from the fork point on (#5335).
func cutSession(s model.Session, o search.Options) model.Session {
	return cutSessionAt(s, o.ExcludeUpTo)
}

// cutSessionAt is cutSession with the cuts by session id.
func cutSessionAt(s model.Session, cut map[string]time.Time) model.Session {
	at, ok := cut[s.ID]
	if !ok {
		return s
	}
	kept := make([]model.Message, 0, len(s.Messages))
	for _, m := range s.Messages {
		if m.Time.After(at) {
			kept = append(kept, m)
		}
	}
	s.Messages = kept
	return s
}
