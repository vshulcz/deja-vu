package index

import (
	"math/bits"
	"runtime"
	"sort"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/cjkfold"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/nfcfold"
	"github.com/vshulcz/deja-vu/internal/query"
)

// doubtRerankGap is how crowded the top of the ranking has to be before the
// per-message reading below is paid for on a store too small for it otherwise.
//
// The ranking's own score says when its first place is in question. Measured on
// LoCoMo's relevance tier, 1,317 questions: where the answer ended at rank 1 the
// median relative distance between the first two scores is 0.523, where it
// ended at rank 2-5 it is 0.114, and a distance under 0.05 covers 165 questions
// of which only 27% were answered right, against 94% for 0.60 or more.
//
// Swept on both public benchmarks (hit@1, and the same runs the records in
// docs/benchmarks hold):
//
//	gap   LongMemEval   LoCoMo
//	off   85.3%         69.7%
//	0.10  85.3%         70.1%
//	0.20  85.7%         70.0%
//	0.30  86.6%         69.9%
//	0.40  86.8%         69.7%
//	0.60  86.6%         69.5%
//	1.00  86.4%         69.0%
//
// Both have an interior optimum, which is what says the gate is selecting and
// not standing in for "fuse everywhere": at 1.00 — the fusion applied to every
// question — LongMemEval is 0.4 points below its best and LoCoMo 1.1 below.
// 0.30 is the middle of the plateau where neither is under its baseline, rather
// than the peak of either.
const doubtRerankGap = 0.30

// rankingIsDoubtful reports whether the ranking's top place is crowded enough
// to be worth a second reading.
func rankingIsDoubtful(rank relevanceRanking) bool {
	if len(rank.scores) < 2 {
		return false
	}
	first, second := rank.scores[0], rank.scores[1]
	if first <= 0 {
		return false
	}
	return (first-second)/first < doubtRerankGap
}

// bestMessageStore is the store size from which the relevance pool is fused
// with a per-message reading. On a haystack of a few hundred sessions the
// session-level overlap already ranks well and the fusion costs it points
// (LoCoMo 70.3 -> 69.7 hit@1 when applied everywhere); on a pile of nineteen
// thousand the answer is one turn in one session among fifty that spread the
// same words thin, and the fusion is worth hit@1 15 -> 18, hit@5 32 -> 35
// (day0bench, -corpus 1000; #3016).
const bestMessageStore = 2000

// bestMessageTurns bounds how many turns of one session are read for the
// fusion: the pool is fifty sessions, a marathon can hold thousands of turns,
// and the fact this is looking for sits in one of them, not in the tail.
const bestMessageTurns = 4000

// rerankByBestMessage fuses the relevance pool's own order with the single
// message in each session that covers the most query weight, on the reading
// that a fact lives in one turn — usually the user's — while a lookalike
// session spreads the same words over many. Reciprocal rank fusion keeps both
// votes; stable on ties, so the pool's order survives where messages cannot
// separate sessions.

// parallelForRanked runs fn over 0..n-1 on one goroutine per core, once there is
// enough work to pay for handing it out.
func parallelForRanked(n int, fn func(i int)) {
	workers := min(rerankWorkers(), n)
	if workers < 2 || n < 4 {
		for i := range n {
			fn(i)
		}
		return
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= n {
					return
				}
				fn(i)
			}
		}()
	}
	wg.Wait()
}

// dayInsideRange says whether the resolved day falls inside the span the pool
// itself covers. Outside it the hint separates nothing — every candidate is
// equally far away, so the order becomes "newest first", which is not what the
// question asked.
func dayInsideRange(ss []model.Session, day time.Time) bool {
	var oldest, newest time.Time
	for _, s := range ss {
		t := s.Started
		if t.IsZero() {
			t = s.Updated
		}
		if t.IsZero() {
			continue
		}
		if oldest.IsZero() || t.Before(oldest) {
			oldest = t
		}
		if newest.IsZero() || t.After(newest) {
			newest = t
		}
	}
	if oldest.IsZero() {
		return false
	}
	return !day.Before(oldest.AddDate(0, 0, -1)) && !day.After(newest.AddDate(0, 0, 1))
}

// rerankByDayProximity fuses the pool's order with how close each session sits
// to the day the question named. Fusion rather than a sort: the nearest session
// is a hint, and the words are still the evidence.
func rerankByDayProximity(ss []model.Session, day time.Time) []model.Session {
	if len(ss) < 2 || !dayInsideRange(ss, day) {
		return ss
	}
	near := make([]int, len(ss))
	for i := range near {
		near[i] = i
	}
	dist := func(s model.Session) time.Duration {
		t := s.Started
		if t.IsZero() {
			t = s.Updated
		}
		if t.IsZero() {
			return time.Duration(1 << 62)
		}
		d := t.Sub(day)
		if d < 0 {
			d = -d
		}
		return d
	}
	sort.SliceStable(near, func(a, b int) bool { return dist(ss[near[a]]) < dist(ss[near[b]]) })
	nearRank := make([]int, len(ss))
	for r, i := range near {
		nearRank[i] = r
	}
	const k = 5.0
	idx := make([]int, len(ss))
	for i := range idx {
		idx[i] = i
	}
	fused := make([]float64, len(ss))
	for i := range ss {
		fused[i] = 1/(k+float64(i)) + 1/(k+float64(nearRank[i]))
	}
	sort.SliceStable(idx, func(a, b int) bool { return fused[idx[a]] > fused[idx[b]] })
	out := make([]model.Session, len(ss))
	for i, j := range idx {
		out[i] = ss[j]
	}
	return out
}

// rerankWorkers is a variable so a test can force the single-core path and
// compare the two orders.
var rerankWorkers = defaultRerankWorkers

func defaultRerankWorkers() int { return runtime.NumCPU() }

// messageTerms is each term with the forms a message may hold it in, every
// one of those forms, and the term each form stands for.
type messageTerms struct {
	terms        []string
	forms        [][]string
	wanted       map[string]bool
	of           map[string]int
	idf          map[string]float64
	weights      []float64
	formMask     map[string]uint64
	firstLenMask *[256]uint64
	unspaced     bool
}

// newMessageTerms takes each term in its word forms, or with exact as asked.
func newMessageTerms(terms []string, idf map[string]float64, exact bool) messageTerms {
	mt := messageTerms{
		terms:   terms,
		forms:   make([][]string, len(terms)),
		wanted:  map[string]bool{},
		of:      map[string]int{},
		idf:     idf,
		weights: make([]float64, len(terms)),
	}
	if len(terms) <= 64 {
		mt.formMask = make(map[string]uint64, len(terms)*2)
		mt.firstLenMask = new([256]uint64)
	}
	for i, t := range terms {
		t = query.Lower(t)
		w := idf[t]
		if w <= 0 {
			w = 1
		}
		mt.weights[i] = w
		for _, r := range t {
			if cjkfold.Unspaced(r) {
				mt.unspaced = true
				break
			}
		}
		mt.forms[i] = []string{t}
		if ft := cjkfold.String(t); ft != t {
			mt.forms[i] = append(mt.forms[i], ft)
		}
		if !exact {
			mt.forms[i] = append(mt.forms[i], stemMatchForms(t)...)
		}
		for _, f := range mt.forms[i] {
			mt.wanted[f] = true
			if mt.formMask != nil {
				mt.formMask[f] |= uint64(1) << i
				if len(f) >= 2 {
					mt.firstLenMask[f[0]] |= uint64(1) << min(len(f), 63)
				}
			}
			if _, ok := mt.of[f]; !ok {
				mt.of[f] = i
			}
		}
	}
	return mt
}

func (mt messageTerms) hitMask(s string) uint64 {
	if len(mt.formMask) == 0 {
		return 0
	}
	var mask uint64
	var buf [tokenHitCap]byte
	n := 0
	firstLen := mt.firstLenMask
	flush := func() {
		if n >= 2 {
			if firstLen == nil || (firstLen[buf[0]]&(uint64(1)<<min(n, 63))) != 0 {
				if m := mt.formMask[string(buf[:n])]; m != 0 {
					mask |= m
				}
			}
		}
		n = 0
	}
	if isASCIIString(s) {
		for i := range len(s) {
			c := s[i]
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			if ('a' <= c && c <= 'z') || ('0' <= c && c <= '9') || c == '_' || c == '-' {
				buf[n] = c
				n++
				if n > 64 {
					flush()
				}
			} else {
				flush()
			}
		}
		flush()
		return mask
	}
	s = nfcfold.Compose(s)
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		i += w
		r = query.LowerRune(r)
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' ||
			(n > 0 && isMark(r)) {
			n += utf8.EncodeRune(buf[n:], r)
			if n > 64 {
				flush()
			}
		} else {
			flush()
		}
	}
	flush()
	return mask
}

// unspacedTokenHits adds any wanted CJK/Thai bigrams (raw or Traditional-folded)
// present in s to hit.
func unspacedTokenHits(s string, want map[string]bool, hit map[string]bool) map[string]bool {
	if len(want) == 0 {
		return hit
	}
	ascii := true
	for i := range len(s) {
		if s[i] >= utf8.RuneSelf {
			ascii = false
			break
		}
	}
	if ascii {
		return hit
	}
	var spanBuf [4 * utf8.UTFMax]byte
	checkSpan := func(rs ...rune) {
		n := 0
		for _, r := range rs {
			if r != 0 {
				n += utf8.EncodeRune(spanBuf[n:], r)
			}
		}
		if n > 0 && want[string(spanBuf[:n])] {
			if hit == nil {
				hit = make(map[string]bool, len(want))
			}
			hit[string(spanBuf[:n])] = true
		}
	}
	var rawRing, foldRing [4]rune
	runLen := 0
	flush := func() {
		if runLen == 1 {
			checkSpan(rawRing[3])
			if foldRing[3] != rawRing[3] {
				checkSpan(foldRing[3])
			}
		}
		runLen = 0
	}
	for _, r := range s {
		if !cjkfold.Unspaced(r) {
			flush()
			continue
		}
		f := cjkfold.Rune(r)
		rawRing[0], rawRing[1], rawRing[2], rawRing[3] = rawRing[1], rawRing[2], rawRing[3], r
		foldRing[0], foldRing[1], foldRing[2], foldRing[3] = foldRing[1], foldRing[2], foldRing[3], f
		if runLen == 0 {
			runLen = 1
			continue
		}
		runLen++
		checkSpan(rawRing[2], rawRing[3])
		if foldRing[2] != rawRing[2] || foldRing[3] != rawRing[3] {
			checkSpan(foldRing[2], foldRing[3])
		}
		if runLen >= 3 {
			checkSpan(rawRing[1], rawRing[2], rawRing[3])
			if foldRing[1] != rawRing[1] || foldRing[2] != rawRing[2] || foldRing[3] != rawRing[3] {
				checkSpan(foldRing[1], foldRing[2], foldRing[3])
			}
		}
		if runLen >= 4 {
			checkSpan(rawRing[0], rawRing[1], rawRing[2], rawRing[3])
			if foldRing[0] != rawRing[0] || foldRing[1] != rawRing[1] || foldRing[2] != rawRing[2] || foldRing[3] != rawRing[3] {
				checkSpan(foldRing[0], foldRing[1], foldRing[2], foldRing[3])
			}
		}
	}
	flush()
	return hit
}

// proximityWeight is what a message gains for holding every term close
// together: up to this much more when they sit side by side, less as the
// words between them spread them apart. On a 3,000-session store where every
// word is common it took a query's target from 10th to 5th, and from the second
// page to the first for one worded as the target said it (#5369).
const proximityWeight = 1.0

// best is the score of s's best message: the idf of each term it holds, half
// again in a user turn, more when the terms sit together, and a tool record
// at toolMatchWeight.
func (mt messageTerms) best(s model.Session) float64 {
	msgs := s.Messages
	if len(msgs) > bestMessageTurns {
		msgs = msgs[:bestMessageTurns]
	}
	best := 0.0
	for _, msg := range msgs {
		text := msg.Text
		if isToolRole(msg.Role) && len(text) > 32<<10 {
			text = text[:16<<10] + "\n" + text[len(text)-(16<<10):]
		}
		score := 0.0
		held := 0
		if mt.formMask != nil && !mt.unspaced {
			mask := mt.hitMask(text)
			held = bits.OnesCount64(mask)
			for rem := mask; rem != 0; {
				ti := bits.TrailingZeros64(rem)
				rem &= rem - 1
				w := mt.weights[ti]
				score += w
				if msg.Role == "user" {
					score += 0.5 * w
				}
			}
		} else {
			toks := tokenHits(text, mt.wanted)
			if mt.unspaced {
				toks = unspacedTokenHits(text, mt.wanted, toks)
			}
			for ti := range mt.terms {
				hit := false
				for _, f := range mt.forms[ti] {
					if toks[f] {
						hit = true
						break
					}
				}
				if hit {
					held++
					w := mt.weights[ti]
					score += w
					if msg.Role == "user" {
						score += 0.5 * w
					}
				}
			}
		}
		if held > 1 && held == len(mt.terms) {
			if w := mt.window(text); w > 0 {
				score *= 1 + proximityWeight*float64(held)/float64(w)
			}
		} else if held >= 3 {
			if w := mt.windowFor(text, held); w > 0 {
				cov := float64(held) / float64(len(mt.terms))
				score *= 1 + proximityWeight*cov*float64(held)/float64(w)
			}
		}
		if isToolRole(msg.Role) {
			score *= toolMatchWeight
		}
		if score > best {
			best = score
		}
	}
	return best
}

// window is the fewest words of text that hold a form of every term, or 0
// when one is missing. Words are cut as tokenHits cuts them.
func (mt messageTerms) window(text string) int {
	return mt.windowFor(text, len(mt.forms))
}

// windowFor is the fewest words of text that hold at least want distinct
// query terms, or 0 when fewer than want appear.
func (mt messageTerms) windowFor(text string, want int) int {
	if want <= 0 || want > len(mt.forms) {
		return 0
	}
	if isASCIIString(text) {
		return mt.minTermSlotWindow(mt.windowTokenSlotsASCII(text), want)
	}
	return mt.minTermSlotWindow(mt.windowTokenSlotsUnicode(text), want)
}

func isWindowWordByte(c byte) bool {
	return ('a' <= c && c <= 'z') || ('0' <= c && c <= '9') || c == '_' || c == '-'
}

func isWindowWordRune(r rune, allowMark bool) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || (allowMark && isMark(r))
}

func (mt messageTerms) appendWindowTokenSlot(at []int, tok []byte) []int {
	if len(tok) < 2 {
		return at
	}
	i, ok := mt.of[string(tok)]
	if !ok {
		i = -1
	}
	return append(at, i)
}

func (mt messageTerms) windowTokenSlotsASCII(text string) []int {
	var at []int
	var buf [tokenHitCap]byte
	n := 0
	for i := range len(text) {
		c := text[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if !isWindowWordByte(c) {
			at = mt.appendWindowTokenSlot(at, buf[:n])
			n = 0
			continue
		}
		buf[n] = c
		n++
		if n > 64 {
			at = mt.appendWindowTokenSlot(at, buf[:n])
			n = 0
		}
	}
	return mt.appendWindowTokenSlot(at, buf[:n])
}

func (mt messageTerms) lookupWindowSpan(rs ...rune) int {
	var spanBuf [4 * utf8.UTFMax]byte
	m := 0
	for _, r := range rs {
		if r != 0 {
			m += utf8.EncodeRune(spanBuf[m:], r)
		}
	}
	if m > 0 {
		if i, ok := mt.of[string(spanBuf[:m])]; ok {
			return i
		}
	}
	m = 0
	changed := false
	for _, r := range rs {
		if r == 0 {
			continue
		}
		f := cjkfold.Rune(r)
		if f != r {
			changed = true
		}
		m += utf8.EncodeRune(spanBuf[m:], f)
	}
	if changed && m > 0 {
		if i, ok := mt.of[string(spanBuf[:m])]; ok {
			return i
		}
	}
	return -1
}

func (mt messageTerms) appendUnspacedRunSlots(at []int, ring [4]rune, run int) []int {
	if run <= 1 {
		return at
	}
	idx := mt.lookupWindowSpan(ring[2], ring[3])
	if run >= 4 {
		if c4 := mt.lookupWindowSpan(ring[0], ring[1], ring[2], ring[3]); c4 >= 0 {
			at = append(at, c4)
		}
	}
	if run >= 3 {
		if c3 := mt.lookupWindowSpan(ring[1], ring[2], ring[3]); c3 >= 0 {
			at = append(at, c3)
		}
	}
	return append(at, idx)
}

func (mt messageTerms) windowTokenSlotsUnicode(text string) []int {
	text = nfcfold.Compose(text)
	var at []int
	var buf [tokenHitCap]byte
	var unspacedRing [4]rune
	n, unspacedRun := 0, 0
	flushUnspaced := func() {
		if unspacedRun == 1 {
			at = append(at, mt.lookupWindowSpan(unspacedRing[3]))
		}
		unspacedRun = 0
	}
	for i := 0; i < len(text); {
		r, w := utf8.DecodeRuneInString(text[i:])
		i += w
		r = query.LowerRune(r)
		if mt.unspaced && cjkfold.Unspaced(r) {
			at = mt.appendWindowTokenSlot(at, buf[:n])
			n = 0
			unspacedRing[0], unspacedRing[1], unspacedRing[2], unspacedRing[3] = unspacedRing[1], unspacedRing[2], unspacedRing[3], r
			unspacedRun++
			at = mt.appendUnspacedRunSlots(at, unspacedRing, unspacedRun)
			continue
		}
		flushUnspaced()
		if !isWindowWordRune(r, n > 0) {
			at = mt.appendWindowTokenSlot(at, buf[:n])
			n = 0
			continue
		}
		n += utf8.EncodeRune(buf[n:], r)
		if n > 64 {
			at = mt.appendWindowTokenSlot(at, buf[:n])
			n = 0
		}
	}
	flushUnspaced()
	return mt.appendWindowTokenSlot(at, buf[:n])
}

func (mt messageTerms) minTermSlotWindow(at []int, want int) int {
	count := make([]int, len(mt.forms))
	have, best, lo := 0, 0, 0
	for hi, t := range at {
		if t < 0 {
			continue
		}
		if count[t] == 0 {
			have++
		}
		count[t]++
		for have >= want {
			if w := hi - lo + 1; best == 0 || w < best {
				best = w
			}
			if l := at[lo]; l >= 0 {
				count[l]--
				if count[l] == 0 {
					have--
				}
			}
			lo++
		}
	}
	return best
}

func rerankByBestMessage(ss []model.Session, terms []string, idf map[string]float64) []model.Session {
	mt := newMessageTerms(terms, idf, false)
	best := make([]float64, len(ss))
	// Per session and independent, and lowercasing every message of every
	// ranked session is where a recall answer spends its time: 1.6 s of 2.4 s
	// on a real store, profiled. Spread across cores; each session's score is
	// computed exactly as before, so the ranking is unchanged.
	parallelForRanked(len(ss), func(i int) { best[i] = mt.best(ss[i]) })
	// Fuse rather than replace: the pool's own order is session-level IDF
	// overlap, which wins on a small haystack; the best-message score wins on
	// a large pile. Reciprocal rank fusion keeps both votes.
	byMsg := make([]int, len(ss))
	for i := range byMsg {
		byMsg[i] = i
	}
	sort.SliceStable(byMsg, func(a, b int) bool { return best[byMsg[a]] > best[byMsg[b]] })
	msgRank := make([]int, len(ss))
	for r, i := range byMsg {
		msgRank[i] = r
	}
	const k = 5.0
	fused := make([]float64, len(ss))
	for i := range ss {
		fused[i] = 1/(k+float64(i)) + 1/(k+float64(msgRank[i]))
	}
	idx := make([]int, len(ss))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool { return fused[idx[a]] > fused[idx[b]] })
	out := make([]model.Session, len(ss))
	for i, j := range idx {
		out[i] = ss[j]
	}
	return out
}
