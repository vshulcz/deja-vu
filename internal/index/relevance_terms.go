package index

import (
	"cmp"
	"math"
	"slices"

	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
)

// relevanceAcc is what relevantMetasCounts collects term by term before it
// ranks the sessions.
//
// Sessions are counted by their place in metas and records in one table, not
// in maps keyed by ordinal and offset: a common word holds postings in most of
// a 19,000-session store, and the maps of maps they went into were the larger
// part of what a recall spent ranking.
type relevanceAcc struct {
	m  Manifest
	br *bucketReader
	// all is the manifest's session slice, metaIdx is each ranked session's
	// index in all (nil when every session is ranked), and place is each
	// ordinal's index in the ranked pool, -1 for a session that is not.
	all     []SessionMeta
	metaIdx []int32
	place   []int32
	// A real bucket read error (a corrupt or unreadable postings file) must not
	// pass as "the term is absent": that silently drops the term from the
	// ranking. Remember the first one and hand it back so the caller triggers
	// the same self-heal the exact tier already does.
	readErr    error
	totalDocs  float64
	idfOf      map[string]float64
	sessionIDF map[string]float64
	// sess is what each session collected, by place, and credited the places
	// that collected anything, in the order they first did.
	sess     []sessionCredit
	credited []int32
	// Coverage counted over the terms that identify something on their own,
	// kept alongside so the choice between the two can be made once the whole
	// query has been read rather than term by term.
	identifyingTerms int
	informativeTerms []string
	// The rarest term the question holds; see sessionCredit.bestMatched.
	queryBest       float64
	queryBestUnseen int
	queryBestSeen   int
	unseenASCIIBest float64
	queryTerms      int
	// termPlans records accepted terms and their posting slice headers so Pass 2
	// can compute best-message stats, s.messages, and matched offsets only for
	// candidate sessions without populating a corpus-wide offset map.
	termPlans  []termPlan
	rescueOffs []compoundRescueOff
	docWeights map[string]float64
	titleTerms map[string]bool
	// Counted over the whole store, not the sessions being ranked: the guard
	// that reads it is telling a typo from a real word, and a word another
	// project uses is a real word. Counted over the project, a question with
	// one word this project shares and two it never said read as one known
	// word among typos, and the project-scoped recall answered nothing (#4789).
	termsKnown int

	// Scratch for one term at a time, left zeroed between terms.
	dfCount      []int32 // by slot in all: the term's capped message count there
	dfTouched    []int32
	dfSlot       []int32          // by ordinal when dense, -1 for missing ordinals
	dfSlotMap    map[uint32]int32 // by ordinal when sparse
	termTF       []int32          // by place: the term's postings there
	termMsgCount []int32          // by place: distinct matched records for the current term
	termLastOff  []int64          // by place: last matched record offset for the current term
	keyTF        []int32          // by place: one sub-token's postings there
	inHit        []bool           // by place
	spoken       []bool           // by place
	hits         []int32
	keyHits      []int32
	termOffs     []placeOff
	keyOffs      []placeOff
	unionA       []posting
	unionB       []posting
	// Per-credited-session Pass 1 bounds (indexed by sessionCredit.boundIdx-1).
	bounds []sessionBounds
	// Scratch for Pass 2 multi-key intersection over candidate sessions only.
	candSeen     []int32
	candHitCount []int32
	candGen      int32
}

// sessionCredit is what one session collected over the query's terms.
type sessionCredit struct {
	score float64
	// focus is the same scoring restricted to the words that distinguish. A
	// question asked in plain speech carries filler that is a content word to
	// the index — "how many bikes do I own" ranks on many, bikes and own — and
	// the session that answers it often holds only the rare one. Scored on the
	// whole query it loses to sessions carrying more of the filler; scored on
	// the rare part alone it wins. Neither view is right on its own, so both are
	// kept and the better place of the two is used, at a price.
	focus float64
	// The rarest term this session matched, against the rarest the question
	// holds. A short question skips the store check entirely — "a short
	// question is all subject" — so `decide saltmarsh` asked where saltmarsh
	// has never been said fired on `decide`, and nothing downstream could tell
	// the subject from the verb beside it (#3351).
	bestMatched float64
	// The terms it matched: informative ones, identifying ones, any, strong.
	matched, identifying, any, strong int32
	// messages is how many of its records matched a term. bestTerms and
	// bestIDF are, over those records, the most distinct terms one of them
	// holds and the most idf mass one of them collects (scoreSession).
	// Populated in Pass 2 only for candidate sessions.
	messages       int32
	bestTerms      float64
	bestIDF        float64
	bestFocusTerms float64
	bestFocusIDF   float64
	credited       bool
	// boundIdx is 1-based into relevanceAcc.bounds (0 when unallocated),
	// tucked into the trailing padding so sessionCredit stays 88 bytes on amd64.
	boundIdx int32
}

// sessionBounds holds Pass 1 bounds for one credited session, used to narrow
// candidates without losing any top-n winner under score/focus RRF fusion or
// marathonShare. When offState == 1 and tool bits agree, every matched posting
// hit the exact same record offset so the bounds collapse to exact values.
type sessionBounds struct {
	minMsgs            int32
	maxMsgs            int32
	totalMsgTerms      int32
	spokenMsgTerms     int32
	totalFocusTerms    int32
	spokenFocusTerms   int32
	bufStart           int32 // Pass 2 direct-bucket slice range in candHit buffer
	bufPos             int32
	offState           uint8 // 0 = none, 1 = single offset, 2 = multiple offsets
	hasZone            bool
	zoneMult           float64
	singleOff          int64
	sumAllRank         float64
	sumSpokenRank      float64
	loBestIDF          float64
	sumAllFocusRank    float64
	sumSpokenFocusRank float64
	loBestFocusIDF     float64
}

func (b *sessionBounds) isExactSingle() bool {
	return b.offState == 1 && (b.spokenMsgTerms == 0 || b.spokenMsgTerms == b.totalMsgTerms)
}

func (b *sessionBounds) noteOffset(mc int32, off int64) {
	switch {
	case mc == 1 && b.offState == 0:
		b.offState = 1
		b.singleOff = off
	case mc == 1 && b.offState == 1 && off != b.singleOff:
		b.offState = 2
	case mc > 1:
		b.offState = 2
	}
}

func (b *sessionBounds) exactSingleStats() (bestTerms, bestIDF, bestFocusTerms, bestFocusIDF float64) {
	if b.spokenMsgTerms == 0 {
		bestTerms = 1 + float64(b.totalMsgTerms-1)*toolMatchWeight
		bestIDF = b.sumAllRank * toolMatchWeight
		bestFocusTerms = float64(b.totalFocusTerms)
		if b.totalFocusTerms > 1 {
			bestFocusTerms = 1 + float64(b.totalFocusTerms-1)*toolMatchWeight
		}
		bestFocusIDF = b.sumAllFocusRank * toolMatchWeight
		return bestTerms, bestIDF, bestFocusTerms, bestFocusIDF
	}
	return float64(b.totalMsgTerms), b.sumAllRank, float64(b.totalFocusTerms), b.sumAllFocusRank
}

const (
	focusNone  uint8 = 0
	focusTitle uint8 = 1
	focusInfo  uint8 = 2
)

// termPlan holds one accepted term's posting slice headers for Pass 2 replay.
type termPlan struct {
	union     bool
	lists     [][]posting // OR lists when union=true; non-nil intersect lists when !union && len>1
	rarest    []posting   // rarest sub-token postings when union=false
	rank      float64
	focusKind uint8
}

// candHit is one matched record occurrence for a Pass 2 candidate session.
type candHit struct {
	off       int64
	place     int32
	tool      bool
	focusKind uint8
	rank      float64
}

// placeOff is one record of a session being ranked.
type placeOff struct {
	place int32
	tool  bool
	off   int64
}

func newRelevanceAcc(m Manifest, all []SessionMeta, metaIdx, place []int32, br *bucketReader) *relevanceAcc {
	n := len(all)
	if metaIdx != nil {
		n = len(metaIdx)
	}
	var maxAllOrd uint64
	for i := range all {
		if uint64(all[i].Ord) > maxAllOrd {
			maxAllOrd = uint64(all[i].Ord)
		}
	}
	var dfSlot []int32
	var dfSlotMap map[uint32]int32
	if len(all) > 0 {
		denseLimit := uint64(max(len(all)*4+64, 1024))
		if maxAllOrd < denseLimit {
			dfSlot = make([]int32, int(maxAllOrd)+1)
			for i := range dfSlot {
				dfSlot[i] = -1
			}
			for i := range all {
				dfSlot[all[i].Ord] = int32(i)
			}
		} else {
			dfSlotMap = make(map[uint32]int32, len(all))
			for i := range all {
				dfSlotMap[all[i].Ord] = int32(i)
			}
		}
	}
	return &relevanceAcc{
		m:            m,
		br:           br,
		all:          all,
		metaIdx:      metaIdx,
		place:        place,
		totalDocs:    float64(countedDocs(m)) + 1,
		idfOf:        map[string]float64{},
		sessionIDF:   map[string]float64{},
		sess:         make([]sessionCredit, n),
		dfCount:      make([]int32, len(all)),
		dfSlot:       dfSlot,
		dfSlotMap:    dfSlotMap,
		termTF:       make([]int32, n),
		termMsgCount: make([]int32, n),
		termLastOff:  make([]int64, n),
		keyTF:        make([]int32, n),
		inHit:        make([]bool, n),
		spoken:       make([]bool, n),
	}
}

func (a *relevanceAcc) ensureBound(p int32) *sessionBounds {
	idx := a.sess[p].boundIdx
	if idx == 0 {
		a.bounds = append(a.bounds, sessionBounds{})
		idx = int32(len(a.bounds)) //nolint:gosec // bounded by ranked session count
		a.sess[p].boundIdx = idx
	}
	return &a.bounds[idx-1]
}

func (a *relevanceAcc) boundOf(p int32) *sessionBounds {
	idx := a.sess[p].boundIdx
	if idx == 0 {
		return nil
	}
	return &a.bounds[idx-1]
}

// meta returns the SessionMeta for ranked place p.
func (a *relevanceAcc) meta(p int32) *SessionMeta {
	if a.metaIdx != nil {
		return &a.all[a.metaIdx[p]]
	}
	return &a.all[p]
}

// placeOf is where the session with ordinal sid is among those being ranked,
// -1 when it is not one of them.
func (a *relevanceAcc) placeOf(sid uint32) int32 {
	if int(sid) < len(a.place) {
		return a.place[sid]
	}
	return -1
}

// termHits is where one query term matched among the sessions being ranked:
// the places it hit, each once, with its postings there in termTF.
type termHits struct {
	hits []int32
	// offs is the records that give the term's message credit, in the
	// sessions being ranked. Places outside hits are skipped.
	offs []placeOff
	// Replay metadata for Pass 2 candidate message scoring.
	union     bool
	lists     [][]posting
	rarest    []posting
	intersect [][]posting
	// minDF is in capped messages, minSess in whole sessions. Neither
	// unit is right alone: sessions call a subject word common because
	// the marathons everything lives in all mention it, and capped
	// messages call a word that saturates one long session filler —
	// which is exactly what the name of the thing you have been working
	// on all month looks like. The rarer of the two verdicts wins, so a
	// term has to read as ordinary under BOTH before it is treated as
	// filler.
	minDF   int
	minSess int
}

func hasASCIILetterOrDigit(s string) bool {
	for i := range len(s) {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			return true
		}
	}
	return false
}

// noteQuerySubject raises that mark for a word that names something. df is
// counted over the whole store, before the project scope drops the term, so
// a subject that lives somewhere else still counts as the subject — which
// is the case this exists for.
func (a *relevanceAcc) noteQuerySubject(term string, sessions int, inProject bool) {
	// A word this store has never seen says nothing about what the
	// question is about here: counting it set a mark no session could
	// reach, and the recall went silent whenever a question carried one
	// unseen word — which is most questions.
	if sessions <= 0 || !search.HasIdentifierTerm([]string{term}) {
		return
	}
	r := rankIDF(len(a.m.Sessions), sessions)
	if !inProject && hasASCIILetterOrDigit(term) && r > a.unseenASCIIBest {
		a.unseenASCIIBest = r
	}
	if r > a.queryBest {
		a.queryBest = r
		if inProject {
			a.queryBestSeen, a.queryBestUnseen = 1, 0
		} else {
			a.queryBestSeen, a.queryBestUnseen = 0, 1
		}
	} else if r == a.queryBest {
		if inProject {
			a.queryBestSeen++
		} else {
			a.queryBestUnseen++
		}
	}
}

// addTerm matches one query term and adds its credit to the sessions holding it.
func (a *relevanceAcc) addTerm(term string) {
	keys := queryKeys(term)
	if len(keys) == 0 {
		return
	}
	a.queryTerms++
	orKeys := a.stemKeys(term, keys)
	// A dotted or slashed term ("203.0.113.51", "pkg/index") tokenizes
	// into several index keys. Matching only the first key made an IP
	// degrade to its first octet — a bare small number that lives in
	// half the corpus — so déjà vu fired on unrelated sessions. The
	// term counts only where every sub-token is present; idf comes from
	// the rarest sub-token, which is the one that actually identifies.
	var th termHits
	var ok bool
	if len(orKeys) > 1 {
		th, ok = a.unionForms(term, orKeys)
		// fallthrough to idf/scoring below
	} else {
		th, ok = a.everyKey(term, keys)
	}
	if ok {
		a.scoreTerm(term, th)
	}
	for _, p := range th.hits {
		a.termTF[p] = 0
	}
	a.hits = th.hits[:0]
}

const (
	// rm3AssocLambda is the Dirichlet interpolation weight for 1-hop NPMI
	// associative query expansion (RM3 / Personalized PageRank damping).
	// Kept small so associative neighbors disambiguate and boost sessions that
	// already matched at least one direct query term without overriding direct
	// lexical matches or precision gates.
	rm3AssocLambda = 0.18
	// cooccurAssocTopK caps how many top NPMI neighbors per query term are
	// activated during relevance scoring.
	cooccurAssocTopK = 3
)

// addAssociativeTerms performs 1-hop associative activation over the corpus's
// NPMI co-occurrence graph (RM3 / Personalized PageRank). Sessions that already
// matched at least one query term receive damped credit when they also contain
// the top corpus-learned collocations of the query's informative terms.
func (a *relevanceAcc) addAssociativeTerms(dir string, terms []string) {
	if len(a.credited) <= 1 || len(terms) == 0 {
		return
	}
	inQuery := map[string]bool{}
	var lookup []string
	seenLookup := map[string]bool{}
	for _, t := range terms {
		inQuery[t] = true
		for _, tok := range tokens(t) {
			inQuery[tok] = true
			if len(tok) >= 4 && !query.IsStopWord(tok) && !seenLookup[tok] {
				seenLookup[tok] = true
				lookup = append(lookup, tok)
			}
		}
	}
	if len(lookup) == 0 {
		return
	}
	neighbors, ok := lookupCooccurMany(dir, lookup)
	if !ok || len(neighbors) == 0 {
		return
	}
	expand := map[string]float64{}
	for _, t := range terms {
		for _, tok := range tokens(t) {
			if len(tok) < 4 || query.IsStopWord(tok) {
				continue
			}
			ns := neighbors[tok]
			limit := min(len(ns), cooccurAssocTopK)
			for rankIdx := range limit {
				nb := ns[rankIdx]
				if inQuery[nb] {
					continue
				}
				w := rm3AssocLambda / float64(rankIdx+1)
				if w > expand[nb] {
					expand[nb] = w
				}
			}
		}
	}
	if len(expand) == 0 {
		return
	}
	for nb, w := range expand {
		posts, err := a.br.postings("t" + nb)
		if err != nil || len(posts) == 0 {
			continue
		}
		_, sessions := a.countDF(posts)
		rank := rankIDF(len(a.m.Sessions), sessions)
		if rank <= 0 && sessions <= 2 {
			rank = 0.1
		}
		if rank <= 0 {
			continue
		}
		bonus := w * rank
		for _, pp := range posts {
			place := a.placeOf(pp.Sid)
			if place < 0 || a.inHit[place] {
				continue
			}
			// Only boost sessions already anchored by at least one direct query
			// term; unanchored rescue belongs to cooccurSearch.
			if a.sess[place].any <= 0 {
				continue
			}
			a.inHit[place] = true
			a.sess[place].score += bonus
			a.sess[place].focus += bonus
		}
		for _, pp := range posts {
			if place := a.placeOf(pp.Sid); place >= 0 {
				a.inHit[place] = false
			}
		}
	}
}

// stemKeys is a single-token term's key with its stem forms as OR-variants,
// cut back to the exact key when the sessions being ranked hold it.
func (a *relevanceAcc) stemKeys(term string, keys []string) []string {
	// A single-token term folds its stem forms in as OR-variants:
	// "camped" must score sessions that say "camping". Multi-token
	// terms keep strict AND semantics below.
	var orKeys []string
	if len(keys) == 1 {
		seenForm := map[string]bool{keys[0]: true}
		orKeys = []string{keys[0]}
		for _, form := range stemMatchForms(term) {
			k := "t" + form
			if !seenForm[k] {
				seenForm[k] = true
				orKeys = append(orKeys, k)
			}
		}
	}
	if len(orKeys) > 1 && !isCyrToken(term) {
		// Fold stem forms in ONLY when the exact token is absent from the
		// sessions being ranked: "camped" with no postings tries "camping",
		// but an exact hit is never diluted by its variants. Russian
		// inflects too heavily for that gate — a Cyrillic term keeps its
		// whole form union, matching сеть against сетью and сети alike.
		//
		// Absent from *these* sessions, not from the whole store. Asking
		// the store meant that unrelated work decided it: with "write"
		// somewhere in the index the fold switched off, and "how often do
		// we write parquet?" stopped matching the session that says
		// "parquet writes are batched per hour". Measured on the benchmark,
		// that lost the haystack arm a case — a question missing the one
		// session that answers it because of sessions in other projects.
		if exact, err := a.br.postings(orKeys[0]); err == nil && len(exact) > 0 {
			for _, pp := range exact {
				if a.placeOf(pp.Sid) >= 0 {
					orKeys = orKeys[:1]
					break
				}
			}
		}
	}
	return orKeys
}

// postings reads one key's postings and keeps the first read error.
func (a *relevanceAcc) postings(key string) ([]posting, error) {
	posts, err := a.br.postings(key)
	if err != nil && a.readErr == nil {
		a.readErr = err
	}
	return posts, err
}

func (a *relevanceAcc) dfSlotOf(sid uint32) (int32, bool) {
	if a.dfSlot != nil {
		if uint64(sid) >= uint64(len(a.dfSlot)) {
			return 0, false
		}
		slot := a.dfSlot[sid]
		if slot < 0 {
			return 0, false
		}
		return slot, true
	}
	if a.dfSlotMap != nil {
		slot, ok := a.dfSlotMap[sid]
		return slot, ok
	}
	return 0, false
}

// countDF is the document frequency of posts over the whole store, in the unit
// the corpus size uses (messages, at most dfMessageCap a session) and in
// sessions. Document frequency in sessions, not postings: one
// marathon session repeating a term 300 times must not make it common. posts
// hold each record once.
func (a *relevanceAcc) countDF(posts []posting) (df, sessions int) {
	for _, p := range posts {
		slot, ok := a.dfSlotOf(p.Sid)
		if !ok {
			continue
		}
		c := a.dfCount[slot]
		if c == 0 {
			sessions++
			a.dfTouched = append(a.dfTouched, slot)
		}
		if c < dfMessageCap {
			a.dfCount[slot] = c + 1
			df++
		}
	}
	for _, slot := range a.dfTouched {
		a.dfCount[slot] = 0
	}
	a.dfTouched = a.dfTouched[:0]
	return df, sessions
}

// unionForms matches a term on any of its stem forms.
func (a *relevanceAcc) unionForms(term string, orKeys []string) (termHits, bool) {
	// OR path: union postings across the term's stem forms.
	th := termHits{hits: a.hits[:0], minDF: -1, minSess: -1, union: true}
	var lists [][]posting
	for _, key := range orKeys {
		posts, err := a.postings(key)
		if err != nil || len(posts) == 0 {
			continue
		}
		lists = append(lists, posts)
		for _, pp := range posts {
			place := a.placeOf(pp.Sid)
			if place < 0 {
				continue
			}
			if a.termTF[place] == 0 {
				th.hits = append(th.hits, place)
			}
			a.termTF[place]++
		}
	}
	// Two forms can share a record; it counts once.
	union := a.unionPostings(lists)
	df, sessions := a.countDF(union)
	offs := a.termOffs[:0]
	for _, pp := range union {
		if place := a.placeOf(pp.Sid); place >= 0 {
			offs = append(offs, placeOff{place: place, tool: pp.Tool, off: pp.Off})
		}
	}
	a.termOffs, th.offs = offs, offs
	th.lists = lists
	if sessions > 0 {
		a.termsKnown++
	}
	if len(th.hits) == 0 {
		a.noteQuerySubject(term, sessions, false)
		return th, false
	}
	th.minDF, th.minSess = df, sessions
	return th, true
}

// unionPostings is the postings of every list, each sorted by offset, in one
// list sorted by offset with each record once.
func (a *relevanceAcc) unionPostings(lists [][]posting) []posting {
	switch len(lists) {
	case 0:
		return nil
	case 1:
		return lists[0]
	}
	total := 0
	for _, l := range lists {
		total += len(l)
	}
	if cap(a.unionA) < total {
		a.unionA = make([]posting, 0, total)
	}
	if cap(a.unionB) < total {
		a.unionB = make([]posting, 0, total)
	}
	src := lists[0]
	dst, next := a.unionA, a.unionB
	for _, l := range lists[1:] {
		merged := dst[:0]
		i, j := 0, 0
		for i < len(src) && j < len(l) {
			switch {
			case src[i].Off < l[j].Off:
				merged = append(merged, src[i])
				i++
			case src[i].Off > l[j].Off:
				merged = append(merged, l[j])
				j++
			default:
				merged = append(merged, src[i])
				i++
				j++
			}
		}
		merged = append(merged, src[i:]...)
		merged = append(merged, l[j:]...)
		src = merged
		dst, next = next, dst
	}
	return src
}

// everyKey matches a term only where every one of its sub-tokens is present.
func (a *relevanceAcc) everyKey(term string, keys []string) (termHits, bool) {
	th := termHits{hits: a.hits[:0], minDF: -1, minSess: -1}
	missed := false
	// Every sub-token of the term is somewhere in the store.
	inStore := true
	first := true
	var allLists [][]posting
	if len(keys) > 1 {
		allLists = make([][]posting, 0, len(keys))
	}
	for _, key := range keys {
		posts, err := a.postings(key)
		if err != nil || len(posts) == 0 {
			missed, inStore = true, false
			break
		}
		if len(keys) > 1 {
			allLists = append(allLists, posts)
		}
		df, sessions := a.countDF(posts)
		keyHits, keyOffs := a.keyHits[:0], a.keyOffs[:0]
		for _, pp := range posts {
			place := a.placeOf(pp.Sid)
			if place < 0 {
				continue
			}
			if a.keyTF[place] == 0 {
				keyHits = append(keyHits, place)
			}
			a.keyTF[place]++
			keyOffs = append(keyOffs, placeOff{place: place, tool: pp.Tool, off: pp.Off})
		}
		if first {
			first = false
			for _, p := range keyHits {
				a.termTF[p] = a.keyTF[p]
			}
			th.hits = append(th.hits, keyHits...)
		} else {
			kept := th.hits[:0]
			for _, p := range th.hits {
				switch {
				case a.keyTF[p] == 0:
					a.termTF[p] = 0
					continue
				case a.keyTF[p] < a.termTF[p]:
					a.termTF[p] = a.keyTF[p]
				}
				kept = append(kept, p)
			}
			th.hits = kept
		}
		for _, p := range keyHits {
			a.keyTF[p] = 0
		}
		a.keyHits = keyHits[:0]
		// Message credit follows the rarest sub-token — the one whose df
		// sets the term's idf. A union would let a message containing
		// only a common sub-token ("index" of "pkg/index") collect the
		// full term mass, and best-message ranking amplifies that.
		if th.minDF == -1 || df < th.minDF {
			th.minDF, th.minSess = df, sessions
			th.rarest = posts
			a.termOffs, a.keyOffs = keyOffs, a.termOffs[:0]
			th.offs = a.termOffs
		} else {
			a.keyOffs = keyOffs[:0]
		}
		if len(th.hits) == 0 {
			a.noteQuerySubject(term, sessions, false)
			missed = true
			break
		}
	}
	if len(keys) > 1 {
		th.intersect = allLists
	}
	if inStore {
		a.termsKnown++
	}
	if missed || len(th.hits) == 0 {
		return th, false
	}
	return th, true
}

// scoreTerm weighs a matched term and credits it to every session it hit.
func (a *relevanceAcc) scoreTerm(term string, th termHits) {
	minDF, minSess := th.minDF, th.minSess
	// Two verdicts on how rare the term is, and they answer two different
	// questions. Whether the term is worth speaking up about is the rarer
	// of the two: sessions alone call a subject word common because the
	// marathons that hold most of a store all mention it, and capped
	// messages alone call the topic of one long session filler.
	//
	// What a term is WORTH once it matched is a different question, and
	// the capped-message view is the wrong answer to it: it lifts every
	// term that a few long sessions happen to concentrate, which reorders
	// the top of the ranking. Measured on LongMemEval-S, weighting by the
	// rarer verdict cost 1.7 points of hit@1 — preference questions fell
	// from 36.7% to 26.7% — while the gate it was introduced for kept its
	// gain. So the score keeps counting documents in sessions.
	rank := rankIDF(len(a.m.Sessions), minSess)
	idf := gateIDF(a.totalDocs, minDF, rank)
	a.idfOf[term] = idf
	norm := normDocTerm(term)
	if a.sessionIDF != nil {
		a.sessionIDF[term] = rank
		if norm != "" && norm != term {
			if _, ok := a.sessionIDF[norm]; !ok {
				a.sessionIDF[norm] = rank
			}
		}
	}
	if idf <= 0 {
		// In a tiny corpus every ratio collapses to zero; a term living
		// in only a couple of sessions still identifies them.
		if minSess > 2 {
			return
		}
		idf = 0.1
	}
	if rank <= 0 {
		rank = 0.1
	}
	qMult := a.docWeights[term]
	if qMult == 0 && norm != "" && norm != term {
		qMult = a.docWeights[norm]
	}
	inTitle := a.titleTerms[term] || (norm != "" && norm != term && a.titleTerms[norm])
	informative := idf >= dejaVuIDFFloor || minSess <= 2
	if informative {
		a.informativeTerms = append(a.informativeTerms, term)
	} else if inTitle && rank >= 0.45 {
		cand := norm
		if cand == "" {
			cand = term
		}
		if len(cand) >= 5 && !isGenericTouchedToken(cand) {
			a.informativeTerms = append(a.informativeTerms, cand)
		}
	}
	// Identifying is the same bar read against the number the score itself
	// uses: rare counted in whole sessions. gateIDF deliberately takes the
	// more generous of its two verdicts so that a subject word is never
	// called filler, which is what a term has to clear to be spoken about
	// at all. Coverage is a different question — it multiplies a session's
	// score by how much of the query it covers — and answering it
	// generously pays a session for the ordinary words a question is
	// phrased with. "Can you suggest a hotel for my trip" is four such
	// words and one that matters.
	identifying := rank >= dejaVuIDFFloor || minSess <= 2
	if identifying {
		a.identifyingTerms++
	}
	// Rare enough to identify something on its own: either well past the
	// ordinary bar, or living in a single session of the whole corpus.
	strong := idf >= dejaVuStrongIDFFloor || minSess <= 1
	// The question's own high-water mark: its rarest word is what it is
	// about, whether or not any session here holds it (#3351).
	a.noteQuerySubject(term, minSess, true)
	// Record term plan for Pass 2 replay on multi-offset candidate sessions.
	// Pre-size bounds once from the first accepted term's hit count to avoid
	// repeated slice doubling when a common term matches thousands of sessions.
	if cap(a.bounds) == 0 && len(th.hits) > 0 {
		a.bounds = make([]sessionBounds, 0, len(th.hits))
	}
	focusKind := classifyFocusKind(informative, inTitle, rank)
	a.recordTermPlan(th, rank, focusKind)
	a.markTermOffsets(th)
	for _, p := range th.hits {
		a.creditTermSession(p, rank, qMult, informative, inTitle, identifying, strong, focusKind)
	}
}

func classifyFocusKind(informative, inTitle bool, rank float64) uint8 {
	if informative {
		return focusInfo
	}
	if inTitle && rank >= 0.45 {
		return focusTitle
	}
	return focusNone
}

func (a *relevanceAcc) recordTermPlan(th termHits, rank float64, focusKind uint8) {
	plan := termPlan{
		union:     th.union,
		rarest:    th.rarest,
		rank:      rank,
		focusKind: focusKind,
	}
	if th.union {
		plan.lists = th.lists
	} else if len(th.intersect) > 1 {
		plan.lists = th.intersect
	}
	a.termPlans = append(a.termPlans, plan)
}

func (a *relevanceAcc) markTermOffsets(th termHits) {
	for _, p := range th.hits {
		a.inHit[p] = true
	}
	for _, po := range th.offs {
		if !a.inHit[po.place] {
			continue
		}
		// A term the session only ever held in tool records was not said
		// by anyone there; it sat in a file it read or a command's output.
		if !po.tool {
			a.spoken[po.place] = true
		}
		a.termMsgCount[po.place]++
		a.termLastOff[po.place] = po.off
	}
}

func (a *relevanceAcc) creditTermSession(p int32, rank, qMult float64, informative, inTitle, identifying, strong bool, focusKind uint8) {
	s := &a.sess[p]
	spoken := a.spoken[p]
	mc := a.termMsgCount[p]
	lastOff := a.termLastOff[p]
	// Saturated term frequency: repeated mentions add confidence
	// with quickly diminishing returns, so a marathon session cannot
	// bury a focused one through sheer repetition.
	weighted := rank * (1 + 0.25*math.Log2(float64(a.termTF[p])))
	if qMult > 0 && (identifying || rank >= 0.45) {
		weighted *= qMult
	}
	if !spoken {
		weighted *= toolMatchWeight
	}
	a.inHit[p], a.spoken[p], a.termMsgCount[p] = false, false, 0
	if !s.credited {
		s.credited = true
		a.credited = append(a.credited, p)
	}
	s.score += weighted
	if informative {
		s.focus += weighted
		s.matched++
	} else if inTitle && rank >= 0.45 {
		s.focus += 0.5 * weighted
	}
	s.any++
	if identifying {
		s.identifying++
	}
	if rank > s.bestMatched {
		s.bestMatched = rank
	}
	if strong {
		s.strong++
	}
	if mc > 0 {
		a.recordTermBound(p, mc, lastOff, spoken, rank, focusKind)
	}
}

func (a *relevanceAcc) recordTermBound(p, mc int32, lastOff int64, spoken bool, rank float64, focusKind uint8) {
	b := a.ensureBound(p)
	if mc > b.minMsgs {
		b.minMsgs = mc
	}
	b.maxMsgs += mc
	b.noteOffset(mc, lastOff)
	b.totalMsgTerms++
	b.sumAllRank += rank
	msgRank := rank
	if spoken {
		b.spokenMsgTerms++
		b.sumSpokenRank += rank
	} else {
		msgRank *= toolMatchWeight
	}
	if msgRank > b.loBestIDF {
		b.loBestIDF = msgRank
	}
	switch focusKind {
	case focusInfo:
		b.totalFocusTerms++
		b.sumAllFocusRank += rank
		if spoken {
			b.spokenFocusTerms++
			b.sumSpokenFocusRank += rank
		}
		if msgRank > b.loBestFocusIDF {
			b.loBestFocusIDF = msgRank
		}
	case focusTitle:
		fRank := 0.5 * rank
		b.sumAllFocusRank += fRank
		fMsgRank := fRank
		if spoken {
			b.sumSpokenFocusRank += fRank
		} else {
			fMsgRank *= toolMatchWeight
		}
		if fMsgRank > b.loBestFocusIDF {
			b.loBestFocusIDF = fMsgRank
		}
	}
}

// candidateBounds returns sound [lo, hi] intervals for session p's final
// whole-query score and focus score before Pass 2 fills exact s.messages and
// best-message statistics.
func (a *relevanceAcc) candidateBounds(p int32, long bool, sumWords, nWords float64) (scoreLo, scoreHi, focusLo, focusHi float64) {
	s := &a.sess[p]
	meta := a.meta(p)
	b := a.boundOf(p)
	scLo, scHi := s.score, s.score
	fLo, fHi := s.focus, s.focus
	exactSingle := b != nil && b.isExactSingle()
	if !long && b != nil {
		scLo, scHi, fLo, fHi = a.candidateMessageBounds(s, b, meta, exactSingle)
	}
	covered := coverageCount(s.matched, s.identifying, a.identifyingTerms)
	if covered > 1 {
		cm := 1 + 0.15*float64(covered-1)
		scLo *= cm
		scHi *= cm
	}
	if counted := meta.Counted; counted > 0 && b != nil {
		loMsgs, hiMsgs := b.minMsgs, b.maxMsgs
		if exactSingle {
			loMsgs, hiMsgs = 1, 1
		}
		loShare := min(1.0, float64(loMsgs)/float64(counted))
		hiShare := min(1.0, float64(hiMsgs)/float64(counted))
		loM := 1 + marathonShare*loShare
		hiM := 1 + marathonShare*hiShare
		scLo *= loM
		scHi *= hiM
		fLo *= loM
		fHi *= hiM
	}
	if zoneMult := a.cachedZoneFieldMultiplier(p, meta); zoneMult != 1.0 {
		scLo *= zoneMult
		scHi *= zoneMult
		fLo *= zoneMult
		fHi *= zoneMult
	}
	if long && sumWords > 0 {
		w := float64(meta.Words)
		if w == 0 {
			w = sumWords / nWords
		}
		norm := 1 - longQueryLengthB + longQueryLengthB*w/(sumWords/nWords)
		scLo /= norm
		scHi /= norm
		fLo /= norm
		fHi /= norm
	}
	return scLo, scHi, fLo, fHi
}

func (a *relevanceAcc) candidateMessageBounds(s *sessionCredit, b *sessionBounds, meta *SessionMeta, exactSingle bool) (scLo, scHi, fLo, fHi float64) {
	scLo, scHi = s.score, s.score
	fLo, fHi = s.focus, s.focus
	tailWeight := 0.25
	if a.queryTerms >= 4 && meta.Counted > 64 {
		tailWeight = 0.25 / math.Sqrt(float64(meta.Counted)/64.0)
	}
	if exactSingle {
		bt, bi, bft, bfi := b.exactSingleStats()
		best := max(1.0, bt)
		coocc := 1 + 0.2*(best-1)
		sc := bi*coocc + tailWeight*(s.score-bi)
		scLo, scHi = sc, sc
		if s.focus > 0 {
			fBest := max(1.0, bft)
			fCoocc := 1 + 0.2*(fBest-1)
			fMsg := min(s.focus, bfi)
			f := fMsg*fCoocc + tailWeight*max(0, s.focus-fMsg)
			fLo, fHi = f, f
		}
		return scLo, scHi, fLo, fHi
	}
	hiBestTerms := 1.0
	if b.totalMsgTerms > 0 {
		hiBestTerms = max(float64(b.spokenMsgTerms), 1+0.5*float64(b.totalMsgTerms-1))
	}
	loBestMsg := b.loBestIDF
	hiBestMsg := min(s.score, max(b.sumSpokenRank, toolMatchWeight*b.sumAllRank))
	if loBestMsg > hiBestMsg {
		loBestMsg = hiBestMsg
	}
	hiCoocc := 1 + 0.2*(hiBestTerms-1)
	scLo = loBestMsg*(1-tailWeight) + tailWeight*s.score
	scHi = hiBestMsg*(hiCoocc-tailWeight) + tailWeight*s.score
	if s.focus > 0 {
		hiFB := 1.0
		if b.totalFocusTerms > 0 {
			hiFB = max(float64(b.spokenFocusTerms), 1+0.5*float64(b.totalFocusTerms-1))
		}
		hiFCoocc := 1 + 0.2*(hiFB-1)
		loFMsg := min(s.focus, b.loBestFocusIDF)
		hiFMsg := min(s.focus, max(b.sumSpokenFocusRank, toolMatchWeight*b.sumAllFocusRank))
		if loFMsg > hiFMsg {
			loFMsg = hiFMsg
		}
		fLo = loFMsg*(1-tailWeight) + tailWeight*s.focus
		fHi = hiFMsg*(hiFCoocc-tailWeight) + tailWeight*s.focus
	}
	return scLo, scHi, fLo, fHi
}

// computeCandidateMessages runs Pass 2 for candidate sessions only: exact
// single-offset candidates are resolved in O(1) directly from their Pass 1
// bounds, and multi-offset candidates are bucketed in O(N) directly into a
// pre-sized slice by place (no map, no global sort), sorted per candidate in
// L1 cache by offset, and compacted in place into unique (place, off) hits.
func (a *relevanceAcc) computeCandidateMessages(candPlaces []int32, long bool) []candHit {
	totalCap := 0
	var multiPlaces []int32
	for _, p := range candPlaces {
		b := a.boundOf(p)
		if b == nil {
			continue
		}
		if b.isExactSingle() {
			s := &a.sess[p]
			s.messages = 1
			if !long {
				s.bestTerms, s.bestIDF, s.bestFocusTerms, s.bestFocusIDF = b.exactSingleStats()
			}
			continue
		}
		b.bufStart = int32(totalCap)
		b.bufPos = b.bufStart
		totalCap += int(b.maxMsgs)
		multiPlaces = append(multiPlaces, p)
	}
	if totalCap == 0 {
		return nil
	}
	isCand := make([]bool, len(a.sess))
	for _, p := range multiPlaces {
		isCand[p] = true
	}
	hits := make([]candHit, totalCap)
	for _, plan := range a.termPlans {
		a.collectCandidatePlanHits(plan, isCand, multiPlaces, hits)
	}
	for _, ro := range a.rescueOffs {
		if !isCand[ro.place] {
			continue
		}
		b := a.boundOf(ro.place)
		hits[b.bufPos] = candHit{off: ro.off, place: ro.place, tool: ro.tool, focusKind: focusNone, rank: ro.idf}
		b.bufPos++
	}
	uniq := 0
	for _, place := range multiPlaces {
		b := a.boundOf(place)
		bucket := hits[b.bufStart:b.bufPos]
		if len(bucket) == 0 {
			continue
		}
		sortCandBucket(bucket)
		uniq = a.reduceCandBucket(place, bucket, long, hits, uniq)
	}
	return hits[:uniq]
}

func (a *relevanceAcc) collectCandidatePlanHits(plan termPlan, isCand []bool, multiPlaces []int32, hits []candHit) {
	switch {
	case plan.union:
		union := a.unionPostings(plan.lists)
		for _, pp := range union {
			place := a.placeOf(pp.Sid)
			if place < 0 || !isCand[place] {
				continue
			}
			b := a.boundOf(place)
			hits[b.bufPos] = candHit{off: pp.Off, place: place, tool: pp.Tool, focusKind: plan.focusKind, rank: plan.rank}
			b.bufPos++
		}
	case len(plan.lists) > 1:
		if len(a.candSeen) < len(a.sess) {
			a.candSeen = make([]int32, len(a.sess))
			a.candHitCount = make([]int32, len(a.sess))
		}
		need := int32(len(plan.lists)) //nolint:gosec // query term sub-tokens are tiny
		for _, list := range plan.lists {
			if a.candGen == math.MaxInt32 {
				clear(a.candSeen)
				a.candGen = 0
			}
			a.candGen++
			gen := a.candGen
			for _, pp := range list {
				place := a.placeOf(pp.Sid)
				if place < 0 || !isCand[place] || a.candSeen[place] == gen {
					continue
				}
				a.candSeen[place] = gen
				a.candHitCount[place]++
			}
		}
		for _, pp := range plan.rarest {
			place := a.placeOf(pp.Sid)
			if place < 0 || !isCand[place] || a.candHitCount[place] != need {
				continue
			}
			b := a.boundOf(place)
			hits[b.bufPos] = candHit{off: pp.Off, place: place, tool: pp.Tool, focusKind: plan.focusKind, rank: plan.rank}
			b.bufPos++
		}
		for _, p := range multiPlaces {
			a.candHitCount[p] = 0
		}
	default:
		for _, pp := range plan.rarest {
			place := a.placeOf(pp.Sid)
			if place < 0 || !isCand[place] {
				continue
			}
			b := a.boundOf(place)
			hits[b.bufPos] = candHit{off: pp.Off, place: place, tool: pp.Tool, focusKind: plan.focusKind, rank: plan.rank}
			b.bufPos++
		}
	}
}

func sortCandBucket(bucket []candHit) {
	if len(bucket) <= 32 {
		for i := 1; i < len(bucket); i++ {
			cur := bucket[i]
			j := i - 1
			for j >= 0 && bucket[j].off > cur.off {
				bucket[j+1] = bucket[j]
				j--
			}
			bucket[j+1] = cur
		}
		return
	}
	slices.SortFunc(bucket, func(x, y candHit) int {
		return cmp.Compare(x.off, y.off)
	})
}

func (a *relevanceAcc) reduceCandBucket(place int32, bucket []candHit, long bool, hits []candHit, uniq int) int {
	s := &a.sess[place]
	for i := 0; i < len(bucket); {
		off := bucket[i].off
		tool := bucket[i].tool
		var terms, focusTerms int32
		var idf, focusIDF float64
		for ; i < len(bucket) && bucket[i].off == off; i++ {
			h := bucket[i]
			if h.tool {
				tool = true
			}
			if !long {
				terms++
				idf += h.rank
				switch h.focusKind {
				case focusInfo:
					focusTerms++
					focusIDF += h.rank
				case focusTitle:
					focusIDF += 0.5 * h.rank
				}
			}
		}
		hits[uniq] = candHit{place: place, off: off}
		uniq++
		s.messages++
		if !long {
			updateBestMessage(s, terms, focusTerms, idf, focusIDF, tool)
		}
	}
	return uniq
}

func updateBestMessage(s *sessionCredit, terms, focusTerms int32, idf, focusIDF float64, tool bool) {
	// A tool record co-occurs at toolMatchWeight: a 50 KB file read or
	// JSON dump holds most words of any question (#4780). Speech is
	// weighed exactly as before.
	kk, v := float64(terms), idf
	fk, fv := float64(focusTerms), focusIDF
	if tool {
		kk = 1 + (kk-1)*toolMatchWeight
		v *= toolMatchWeight
		if fk > 1 {
			fk = 1 + (fk-1)*toolMatchWeight
		}
		fv *= toolMatchWeight
	}
	if kk > s.bestTerms {
		s.bestTerms = kk
	}
	if v > s.bestIDF {
		s.bestIDF = v
	}
	if fk > s.bestFocusTerms {
		s.bestFocusTerms = fk
	}
	if fv > s.bestFocusIDF {
		s.bestFocusIDF = fv
	}
}

// scoreSession turns one session's collected credit into its final score.
func (a *relevanceAcc) scoreSession(p int32, long bool, sumWords, nWords float64) relevanceScored {
	s := &a.sess[p]
	meta := a.meta(p)
	sc := s.score
	// Same-message co-occurrence bonus: the best single message covering
	// k distinct query terms scales the session's score. A session where
	// one message answers the whole question outranks one that merely
	// mentions every word somewhere.
	best := max(1.0, s.bestTerms)
	// A focused message beats diffuse mentions: the session's score is
	// its best message's idf mass (scaled by same-message co-occurrence),
	// with the session-wide total only as a dampened tail. Without this,
	// one marathon session that brushes every query word somewhere
	// outranks the short session that actually answers.
	bestMsg := s.bestIDF
	coocc := 1 + 0.2*(best-1)
	tailWeight := 0.25
	if a.queryTerms >= 4 && meta.Counted > 64 {
		tailWeight = 0.25 / math.Sqrt(float64(meta.Counted)/64.0)
	}
	if !long {
		sc = bestMsg*coocc + tailWeight*(sc-bestMsg)
		if s.focus > 0 {
			fBest := max(1.0, s.bestFocusTerms)
			fCoocc := 1 + 0.2*(fBest-1)
			fMsg := min(s.focus, s.bestFocusIDF)
			s.focus = fMsg*fCoocc + tailWeight*max(0, s.focus-fMsg)
		}
	}
	// Coverage: distinct informative terms beat repetition.
	covered := coverageCount(s.matched, s.identifying, a.identifyingTerms)
	if covered > 1 {
		sc *= 1 + 0.15*float64(covered-1)
	}
	// How much of the session the match is. A marathon that brushes the
	// question across hundreds of turns and a short session where the
	// matching turns are most of what it holds scored alike, and on ten
	// questions phrased from real PR titles the marathon took the top
	// place twice (#3214). Counted in messages, which is the unit the
	// match is already measured in.
	if counted := meta.Counted; counted > 0 {
		share := float64(s.messages) / float64(counted)
		if share > 1 {
			share = 1
		}
		sc *= 1 + marathonShare*share
		s.focus *= 1 + marathonShare*share
	}
	zoneMult := a.cachedZoneFieldMultiplier(p, meta)
	if zoneMult != 1.0 {
		sc *= zoneMult
		s.focus *= zoneMult
	}
	// Did this session match what the question is about, rather than the
	// working word beside it. The subject is the question's rarest naming
	// word, read over the whole store so one that lives in another project
	// still counts; a session that matched only commoner words matched
	// around it. Half the mark, not all of it: a rephrasing reaches the
	// subject through a neighbouring word, and demanding the exact one cost
	// the reworded arm nine of twenty (#3351).
	named := int32(0)
	if a.queryBest <= 0 || s.bestMatched >= a.queryBest*subjectShare {
		named = 1
	}
	if (a.queryBest >= dejaVuIDFFloor && a.queryBestUnseen > 0 && a.queryBestSeen == 0 && s.matched < 3) ||
		(a.unseenASCIIBest >= search.IdentifierIDFFloor && a.unseenASCIIBest >= s.bestMatched*0.75 && s.matched < 2 &&
			(a.queryTerms <= 3 || s.bestMatched < dejaVuStrongIDFFloor || (a.unseenASCIIBest > s.bestMatched && zoneMult <= 1.0))) {
		named = 0
	}
	if long && sumWords > 0 {
		// A session indexed before lengths were counted is taken as
		// average: neither paid nor charged for a length nobody knows.
		w := float64(meta.Words)
		if w == 0 {
			w = sumWords / nWords
		}
		norm := 1 - longQueryLengthB + longQueryLengthB*w/(sumWords/nWords)
		sc /= norm
		s.focus /= norm
	}
	return relevanceScored{p, covered, s.any, s.strong, named, sc, s.focus}
}

// cachedZoneFieldMultiplier computes zoneFieldMultiplier at most once per
// credited session across Pass 1 bounds and Pass 2 final scoring.
func (a *relevanceAcc) cachedZoneFieldMultiplier(p int32, meta *SessionMeta) float64 {
	if b := a.boundOf(p); b != nil {
		if b.hasZone {
			return b.zoneMult
		}
		z := a.zoneFieldMultiplier(meta)
		b.hasZone = true
		b.zoneMult = z
		return z
	}
	return a.zoneFieldMultiplier(meta)
}

// zoneFieldMultiplier applies BM25F structural zone weights from the session's
// precomputed metadata fields without additional disk reads:
//   - Zone 1a (Settled conclusion): +15% when it carries an informative query term.
//   - Zone 1b (Touched files, container/repo-root stripped): +15% when a non-generic
//     touched path segment carries an informative query term.
//   - Zone 2 (Opening user task Title): +10% when a user-authored title carries
//     an informative query term.
//   - Negative trajectory (GaveUp): -10% when the session backed out/reverted.
func (a *relevanceAcc) zoneFieldMultiplier(meta *SessionMeta) float64 {
	if meta == nil || len(a.informativeTerms) == 0 {
		return 1.0
	}
	boost := 0.0
	if meta.Settled != "" && search.TextCarriesAnyTerm(meta.Settled, a.informativeTerms) {
		boost += 0.15
	}
	if len(meta.Touched) > 0 {
		if n := touchedPathsMatchCount(meta.Touched, a.informativeTerms, meta.Project); n > 0 {
			boost += 0.15
			if n >= 2 {
				boost += 0.07
			}
		}
	}
	if meta.Title != "" && !meta.AgentTitle && search.TextCarriesAnyTerm(meta.Title, a.informativeTerms) {
		boost += 0.10
	}
	if meta.GaveUp {
		boost -= 0.10
	}
	return 1.0 + boost
}
