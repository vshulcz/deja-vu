package index

import (
	"cmp"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

// refMessageCredit mirrors the pre-#7027 single-pass message table for
// differential verification against the two-pass relevanceAcc implementation.
type refMessageCredit struct {
	off        int64
	place      int32
	terms      int32
	idf        float64
	focusTerms int32
	focusIDF   float64
	tool       bool
	matched    bool
}

type refRelevanceAcc struct {
	m                Manifest
	br               *bucketReader
	all              []SessionMeta
	metaIdx          []int32
	place            []int32
	readErr          error
	totalDocs        float64
	idfOf            map[string]float64
	sessionIDF       map[string]float64
	sess             []sessionCredit
	credited         []int32
	identifyingTerms int
	informativeTerms []string
	queryBest        float64
	queryBestUnseen  int
	queryBestSeen    int
	unseenASCIIBest  float64
	queryTerms       int
	msgs             []refMessageCredit
	msgAt            map[int64]int32
	docWeights       map[string]float64
	titleTerms       map[string]bool
	termsKnown       int
	dfCount          []int32
	dfTouched        []int32
	dfSlot           []int32
	dfSlotMap        map[uint32]int32
	termTF           []int32
	keyTF            []int32
	inHit            []bool
	spoken           []bool
	hits             []int32
	keyHits          []int32
	termOffs         []placeOff
	keyOffs          []placeOff
	unionA           []posting
	unionB           []posting
}

func newRefRelevanceAcc(m Manifest, all []SessionMeta, metaIdx, place []int32, br *bucketReader) *refRelevanceAcc {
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
	return &refRelevanceAcc{
		m:          m,
		br:         br,
		all:        all,
		metaIdx:    metaIdx,
		place:      place,
		totalDocs:  float64(countedDocs(m)) + 1,
		idfOf:      map[string]float64{},
		sessionIDF: map[string]float64{},
		sess:       make([]sessionCredit, n),
		msgAt:      map[int64]int32{},
		dfCount:    make([]int32, len(all)),
		dfSlot:     dfSlot,
		dfSlotMap:  dfSlotMap,
		termTF:     make([]int32, n),
		keyTF:      make([]int32, n),
		inHit:      make([]bool, n),
		spoken:     make([]bool, n),
	}
}

func (a *refRelevanceAcc) meta(p int32) *SessionMeta {
	if a.metaIdx != nil {
		return &a.all[a.metaIdx[p]]
	}
	return &a.all[p]
}

func (a *refRelevanceAcc) placeOf(sid uint32) int32 {
	if int(sid) < len(a.place) {
		return a.place[sid]
	}
	return -1
}

func (a *refRelevanceAcc) message(off int64, place int32) int32 {
	if i, ok := a.msgAt[off]; ok {
		return i
	}
	if len(a.msgs) > math.MaxInt32 {
		panic("refRelevanceAcc: message count overflows int32")
	}
	i := int32(len(a.msgs)) //nolint:gosec // bounds-checked against math.MaxInt32 above
	a.msgs = append(a.msgs, refMessageCredit{off: off, place: place})
	a.msgAt[off] = i
	return i
}

func (a *refRelevanceAcc) noteTool(p posting, place int32) {
	if p.Tool {
		a.msgs[a.message(p.Off, place)].tool = true
	}
}

func (a *refRelevanceAcc) postings(key string) ([]posting, error) {
	posts, err := a.br.postings(key)
	if err != nil && a.readErr == nil {
		a.readErr = err
	}
	return posts, err
}

func (a *refRelevanceAcc) dfSlotOf(sid uint32) (int32, bool) {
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

func (a *refRelevanceAcc) countDF(posts []posting) (df, sessions int) {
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

func (a *refRelevanceAcc) unionPostings(lists [][]posting) []posting {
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

func (a *refRelevanceAcc) stemKeys(term string, keys []string) []string {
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

func (a *refRelevanceAcc) noteQuerySubject(term string, sessions int, inProject bool) {
	if sessions <= 0 {
		return
	}
	tmp := &relevanceAcc{
		m:               a.m,
		queryBest:       a.queryBest,
		queryBestUnseen: a.queryBestUnseen,
		queryBestSeen:   a.queryBestSeen,
		unseenASCIIBest: a.unseenASCIIBest,
	}
	tmp.noteQuerySubject(term, sessions, inProject)
	a.queryBest = tmp.queryBest
	a.queryBestUnseen = tmp.queryBestUnseen
	a.queryBestSeen = tmp.queryBestSeen
	a.unseenASCIIBest = tmp.unseenASCIIBest
}

func (a *refRelevanceAcc) addTerm(term string) {
	keys := queryKeys(term)
	if len(keys) == 0 {
		return
	}
	a.queryTerms++
	orKeys := a.stemKeys(term, keys)
	var th termHits
	var ok bool
	if len(orKeys) > 1 {
		th, ok = a.unionForms(term, orKeys)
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

func (a *refRelevanceAcc) unionForms(term string, orKeys []string) (termHits, bool) {
	th := termHits{hits: a.hits[:0], minDF: -1, minSess: -1}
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
			a.noteTool(pp, place)
			if a.termTF[place] == 0 {
				th.hits = append(th.hits, place)
			}
			a.termTF[place]++
		}
	}
	union := a.unionPostings(lists)
	df, sessions := a.countDF(union)
	offs := a.termOffs[:0]
	for _, pp := range union {
		if place := a.placeOf(pp.Sid); place >= 0 {
			offs = append(offs, placeOff{place: place, off: pp.Off})
		}
	}
	a.termOffs, th.offs = offs, offs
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

func (a *refRelevanceAcc) everyKey(term string, keys []string) (termHits, bool) {
	th := termHits{hits: a.hits[:0], minDF: -1, minSess: -1}
	missed := false
	inStore := true
	first := true
	for _, key := range keys {
		posts, err := a.postings(key)
		if err != nil || len(posts) == 0 {
			missed, inStore = true, false
			break
		}
		df, sessions := a.countDF(posts)
		keyHits, keyOffs := a.keyHits[:0], a.keyOffs[:0]
		for _, pp := range posts {
			place := a.placeOf(pp.Sid)
			if place < 0 {
				continue
			}
			a.noteTool(pp, place)
			if a.keyTF[place] == 0 {
				keyHits = append(keyHits, place)
			}
			a.keyTF[place]++
			keyOffs = append(keyOffs, placeOff{place: place, off: pp.Off})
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
		if th.minDF == -1 || df < th.minDF {
			th.minDF, th.minSess = df, sessions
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
	if inStore {
		a.termsKnown++
	}
	if missed || len(th.hits) == 0 {
		return th, false
	}
	return th, true
}

func (a *refRelevanceAcc) scoreTerm(term string, th termHits) {
	minDF, minSess := th.minDF, th.minSess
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
	identifying := rank >= dejaVuIDFFloor || minSess <= 2
	if identifying {
		a.identifyingTerms++
	}
	strong := idf >= dejaVuStrongIDFFloor || minSess <= 1
	a.noteQuerySubject(term, minSess, true)
	for _, p := range th.hits {
		a.inHit[p] = true
	}
	for _, po := range th.offs {
		if !a.inHit[po.place] {
			continue
		}
		msg := &a.msgs[a.message(po.off, po.place)]
		if !msg.matched {
			msg.matched = true
			a.sess[po.place].messages++
		}
		msg.terms++
		msg.idf += rank
		if informative {
			msg.focusTerms++
			msg.focusIDF += rank
		} else if inTitle && rank >= 0.45 {
			msg.focusIDF += 0.5 * rank
		}
		if !msg.tool {
			a.spoken[po.place] = true
		}
	}
	for _, p := range th.hits {
		s := &a.sess[p]
		weighted := rank * (1 + 0.25*math.Log2(float64(a.termTF[p])))
		if qMult > 0 && (identifying || rank >= 0.45) {
			weighted *= qMult
		}
		if !a.spoken[p] {
			weighted *= toolMatchWeight
		}
		a.inHit[p], a.spoken[p] = false, false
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
	}
}

func (a *refRelevanceAcc) addCompoundParts(parts []string, allowRescue bool) {
	if len(parts) == 0 || a.readErr != nil {
		return
	}
	var rescueParts []int32
	var rescueScore []float64
	var rescued []int32
	var rescueOffs []compoundRescueOff
	if allowRescue {
		rescueParts = make([]int32, len(a.sess))
		rescueScore = make([]float64, len(a.sess))
	}
	for _, part := range parts {
		orKeys := a.stemKeys(part, []string{"t" + part})
		lists := make([][]posting, 0, 4)
		hits := a.hits[:0]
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
				a.noteTool(pp, place)
				if a.termTF[place] == 0 {
					hits = append(hits, place)
				}
				a.termTF[place]++
			}
		}
		if len(hits) == 0 {
			continue
		}
		union := a.unionPostings(lists)
		df, minSess := a.countDF(union)
		rank := rankIDF(len(a.m.Sessions), minSess)
		idf := gateIDF(a.totalDocs, df, rank)
		if idf <= 0 && minSess > 2 {
			for _, p := range hits {
				a.termTF[p] = 0
			}
			continue
		}
		if idf <= 0 {
			idf = 0.1
		}
		if rank <= 0 {
			rank = 0.1
		}
		if _, exists := a.idfOf[part]; !exists {
			a.idfOf[part] = idf
		}
		if a.sessionIDF != nil {
			if _, exists := a.sessionIDF[part]; !exists {
				a.sessionIDF[part] = rank
			}
		}
		if idf < dejaVuIDFFloor && minSess > 2 {
			for _, p := range hits {
				a.termTF[p] = 0
			}
			continue
		}
		if idf >= InformativeIDF && len(part) >= 4 && !isGenericTouchedToken(part) {
			a.informativeTerms = append(a.informativeTerms, part)
		}
		wPart := compoundPartWeight
		if len(part) >= 6 && rank >= 2.5 {
			wPart = 0.55
		}
		partRank := rank * wPart
		if qMult := a.docWeights[part]; qMult > 1.0 {
			partRank *= qMult
		}
		for _, p := range hits {
			a.inHit[p] = true
		}
		for _, pp := range union {
			place := a.placeOf(pp.Sid)
			if place < 0 || !a.inHit[place] {
				continue
			}
			if a.sess[place].any > 0 {
				if !pp.Tool && !a.msgs[a.message(pp.Off, place)].tool {
					a.spoken[place] = true
				}
			} else if allowRescue {
				if !pp.Tool && !a.msgs[a.message(pp.Off, place)].tool {
					a.spoken[place] = true
				}
				rescueOffs = append(rescueOffs, compoundRescueOff{place: place, off: pp.Off, idf: partRank})
			}
		}
		for _, p := range hits {
			s := &a.sess[p]
			weighted := partRank * (1 + 0.25*math.Log2(float64(a.termTF[p])))
			if !a.spoken[p] {
				weighted *= toolMatchWeight
			}
			if s.any > 0 {
				s.score += weighted
				s.focus += weighted
			} else if allowRescue {
				rescueParts[p]++
				rescueScore[p] += weighted
				if rescueParts[p] == 2 {
					rescued = append(rescued, p)
				}
			}
			a.inHit[p] = false
			a.spoken[p] = false
			a.termTF[p] = 0
		}
		if a.readErr != nil {
			break
		}
	}
	if !allowRescue || len(rescued) == 0 {
		return
	}
	for _, ro := range rescueOffs {
		if rescueParts[ro.place] < 2 {
			continue
		}
		msg := &a.msgs[a.message(ro.off, ro.place)]
		if !msg.matched {
			msg.matched = true
			a.sess[ro.place].messages++
		}
		msg.terms++
		msg.idf += ro.idf
	}
	for _, p := range rescued {
		s := &a.sess[p]
		if !s.credited {
			s.credited = true
			a.credited = append(a.credited, p)
		}
		s.score += rescueScore[p]
		s.focus += rescueScore[p]
		s.any = 2
		s.matched = 1
	}
}

func (a *refRelevanceAcc) bestMessages() {
	for i := range a.msgs {
		msg := &a.msgs[i]
		if !msg.matched {
			continue
		}
		s := &a.sess[msg.place]
		kk, v := float64(msg.terms), msg.idf
		fk, fv := float64(msg.focusTerms), msg.focusIDF
		if msg.tool {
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
}

func refRelevantMetasCountsForQuery(dir string, m Manifest, projects []string, rawQuery string, terms []string, n int, allowRescue bool, keep func(SessionMeta) bool) (relevanceRanking, error) {
	views := viewsFor(m)
	all := views.allMeta()
	if len(all) == 0 {
		return relevanceRanking{}, nil
	}
	var metaIdx []int32
	var place []int32
	nMetas := len(all)
	if len(projects) == 0 && keep == nil {
		place = make([]int32, views.maxOrd+1)
		for i := range place {
			place[i] = -1
		}
		for i := range all {
			place[all[i].Ord] = int32(i)
		}
	} else {
		scope := newProjectScope(projects...)
		metaIdx = make([]int32, 0, len(all))
		maxOrd := -1
		for i := range all {
			if keep != nil && !keep(all[i]) {
				continue
			}
			if len(projects) == 0 || scope.has(all[i].Project) {
				metaIdx = append(metaIdx, int32(i))
				maxOrd = max(maxOrd, int(all[i].Ord))
			}
		}
		if len(metaIdx) == 0 {
			return relevanceRanking{}, nil
		}
		nMetas = len(metaIdx)
		place = make([]int32, maxOrd+1)
		for i := range place {
			place[i] = -1
		}
		for p, idx := range metaIdx {
			place[all[idx].Ord] = int32(p)
		}
	}
	br := newBucketReaderFor(dir, m.DeadRecords)
	defer br.close()
	a := newRefRelevanceAcc(m, all, metaIdx, place, br)
	long := isLongQuery(terms)
	if rawQuery != "" && (long || strings.Count(rawQuery, "\n") >= 2) {
		a.docWeights, a.titleTerms = docQueryTermWeights(rawQuery, terms)
	}
	for _, term := range terms {
		a.addTerm(term)
	}
	rescue := allowRescue && (len(terms) <= 14 || len(a.credited) == 0)
	a.addCompoundParts(queryCompoundParts(rawQuery, terms), rescue)
	// Reuse production scoreSession and addAssociativeTerms via a thin relevanceAcc view.
	scorer := &relevanceAcc{
		m:                a.m,
		br:               a.br,
		all:              a.all,
		metaIdx:          a.metaIdx,
		place:            a.place,
		sess:             a.sess,
		credited:         a.credited,
		dfCount:          a.dfCount,
		dfTouched:        a.dfTouched,
		dfSlot:           a.dfSlot,
		dfSlotMap:        a.dfSlotMap,
		inHit:            a.inHit,
		identifyingTerms: a.identifyingTerms,
		informativeTerms: a.informativeTerms,
		queryBest:        a.queryBest,
		queryBestUnseen:  a.queryBestUnseen,
		queryBestSeen:    a.queryBestSeen,
		unseenASCIIBest:  a.unseenASCIIBest,
		queryTerms:       a.queryTerms,
	}
	scorer.addAssociativeTerms(dir, terms)
	a.bestMessages()
	var sumWords, nWords float64
	if long {
		for p := range nMetas {
			if w := a.meta(int32(p)).Words; w > 0 {
				sumWords += float64(w)
				nWords++
			}
		}
	}
	scored := make([]relevanceScored, 0, len(a.credited))
	for _, p := range a.credited {
		if a.sess[p].score <= 0 {
			continue
		}
		scored = append(scored, scorer.scoreSession(p, long, sumWords, nWords))
	}
	if len(scored) == 0 {
		return relevanceRanking{termsKnown: a.termsKnown}, a.readErr
	}
	order := make([]int32, len(scored))
	for i := range order {
		order[i] = int32(i)
	}
	slices.SortFunc(order, func(i, j int32) int {
		x, y := &scored[i], &scored[j]
		if x.score != y.score {
			return cmp.Compare(y.score, x.score)
		}
		xm, ym := a.meta(x.place), a.meta(y.place)
		if !xm.Updated.Equal(ym.Updated) {
			return ym.Updated.Compare(xm.Updated)
		}
		if xm.Harness != ym.Harness {
			return strings.Compare(xm.Harness, ym.Harness)
		}
		return strings.Compare(xm.ID, ym.ID)
	})
	ranked := fuseFocus(scored, order)
	matchedTotal := len(ranked)
	if n > 0 && len(ranked) > n {
		ranked = ranked[:n]
	}
	out := make([]SessionMeta, 0, len(ranked))
	matched := make([]int, 0, len(ranked))
	anyMatched := make([]int, 0, len(ranked))
	strong := make([]int, 0, len(ranked))
	naming := make([]int, 0, len(ranked))
	scores := make([]float64, 0, len(ranked))
	kept := make([]bool, nMetas)
	for _, idx := range ranked {
		r := &scored[idx]
		out = append(out, *a.meta(r.place))
		scores = append(scores, r.score)
		matched = append(matched, int(r.matched))
		anyMatched = append(anyMatched, int(r.any))
		strong = append(strong, int(r.strong))
		naming = append(naming, int(r.naming))
		kept[r.place] = true
	}
	offsets := make(map[uint32][]int64, len(ranked))
	for _, msg := range a.msgs {
		if msg.matched && kept[msg.place] {
			ord := a.meta(msg.place).Ord
			offsets[ord] = append(offsets[ord], msg.off)
		}
	}
	return relevanceRanking{
		metas:       out,
		informative: matched,
		any:         anyMatched,
		strong:      strong,
		naming:      naming,
		termsKnown:  a.termsKnown,
		total:       matchedTotal,
		idf:         a.idfOf,
		sessionIDF:  a.sessionIDF,
		offsets:     offsets,
		scores:      scores,
	}, a.readErr
}

func assertRankingsEqual(t *testing.T, label string, got, want relevanceRanking) {
	t.Helper()
	if got.total != want.total {
		t.Fatalf("%s: total = %d, want %d", label, got.total, want.total)
	}
	if got.termsKnown != want.termsKnown {
		t.Fatalf("%s: termsKnown = %d, want %d", label, got.termsKnown, want.termsKnown)
	}
	if len(got.metas) != len(want.metas) {
		t.Fatalf("%s: len(metas) = %d, want %d", label, len(got.metas), len(want.metas))
	}
	for i := range want.metas {
		if got.metas[i].ID != want.metas[i].ID || got.metas[i].Harness != want.metas[i].Harness {
			t.Fatalf("%s: rank %d meta = (%s,%s), want (%s,%s)", label, i, got.metas[i].Harness, got.metas[i].ID, want.metas[i].Harness, want.metas[i].ID)
		}
		if got.informative[i] != want.informative[i] || got.any[i] != want.any[i] || got.strong[i] != want.strong[i] || got.naming[i] != want.naming[i] {
			t.Fatalf("%s: rank %d (%s) counts = (%d,%d,%d,%d), want (%d,%d,%d,%d)",
				label, i, got.metas[i].ID,
				got.informative[i], got.any[i], got.strong[i], got.naming[i],
				want.informative[i], want.any[i], want.strong[i], want.naming[i])
		}
		if math.Abs(got.scores[i]-want.scores[i]) > 1e-12 {
			t.Fatalf("%s: rank %d (%s) score = %.15g, want %.15g", label, i, got.metas[i].ID, got.scores[i], want.scores[i])
		}
	}
	if len(got.idf) != len(want.idf) {
		t.Fatalf("%s: len(idf) = %d, want %d", label, len(got.idf), len(want.idf))
	}
	for k, wv := range want.idf {
		if gv, ok := got.idf[k]; !ok || math.Abs(gv-wv) > 1e-12 {
			t.Fatalf("%s: idf[%q] = (%v,%v), want %v", label, k, gv, ok, wv)
		}
	}
	if len(got.sessionIDF) != len(want.sessionIDF) {
		t.Fatalf("%s: len(sessionIDF) = %d, want %d", label, len(got.sessionIDF), len(want.sessionIDF))
	}
	for k, wv := range want.sessionIDF {
		if gv, ok := got.sessionIDF[k]; !ok || math.Abs(gv-wv) > 1e-12 {
			t.Fatalf("%s: sessionIDF[%q] = (%v,%v), want %v", label, k, gv, ok, wv)
		}
	}
	if len(got.offsets) != len(want.offsets) {
		t.Fatalf("%s: len(offsets) = %d, want %d", label, len(got.offsets), len(want.offsets))
	}
	for ord, wo := range want.offsets {
		goCopy := sortedUniqueOffsets(slices.Clone(got.offsets[ord]))
		woCopy := sortedUniqueOffsets(slices.Clone(wo))
		if !slices.Equal(goCopy, woCopy) {
			t.Fatalf("%s: offsets[%d] = %v, want %v", label, ord, goCopy, woCopy)
		}
	}
}

func buildSyntheticMultiSessionStore(t *testing.T, seed int64, nSessions int) (string, Manifest, []string) {
	t.Helper()
	tmp := hermeticIndexEnv(t)
	dir := filepath.Join(tmp, "idx")
	rng := rand.New(rand.NewSource(seed)) //nolint:gosec // deterministic test fixture
	base := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	common := []string{"server", "client", "request", "response", "config", "handler", "worker", "queue"}
	rare := []string{"pgbouncer", "keepalive", "backpressure", "walreceiver", "autovacuum", "logicalslot", "checkpoint", "deadlock", "kestrel", "saltmarsh", "ambergris", "frobnicator"}
	dotted := []string{"pkg/index", "203.0.113.51", "cmd/deja"}
	stems := []string{"camping", "camped", "writing", "writes", "миграция", "миграции", "репликация", "репликацией"}
	compounds := []string{"DiagonalMatrix", "is_diagonal", "MatrixSymbol", "cache_eviction", "RateLimiter"}
	vocab := slices.Concat(common, rare, dotted, stems, compounds)
	sessions := make([]model.Session, 0, nSessions)
	for i := range nSessions {
		// Non-uniform transcript lengths (1..25 messages) so pooling,
		// marathonShare, and tie-breaking are exercised realistically.
		nMsgs := 1
		switch rng.Intn(5) {
		case 1:
			nMsgs = 2 + rng.Intn(4)
		case 2:
			nMsgs = 6 + rng.Intn(10)
		case 3:
			nMsgs = 16 + rng.Intn(15)
		}
		msgs := make([]model.Message, 0, nMsgs)
		for j := range nMsgs {
			role := "user"
			if j%2 == 1 {
				role = "assistant"
			}
			if rng.Intn(3) == 0 {
				role = roleToolOutput
			}
			nWords := 3 + rng.Intn(10)
			var sb strings.Builder
			for w := range nWords {
				if w > 0 {
					sb.WriteByte(' ')
				}
				switch rng.Intn(10) {
				case 0, 1, 2, 3:
					sb.WriteString(common[rng.Intn(len(common))])
				case 4, 5:
					sb.WriteString(stems[rng.Intn(len(stems))])
				case 6:
					sb.WriteString(rare[rng.Intn(len(rare))])
				case 7:
					sb.WriteString(dotted[rng.Intn(len(dotted))])
				case 8:
					sb.WriteString(compounds[rng.Intn(len(compounds))])
				default:
					fmt.Fprintf(&sb, "tok%d", rng.Intn(40))
				}
			}
			msgs = append(msgs, model.Message{Role: role, Text: sb.String(), Time: base.Add(time.Duration(i*100+j) * time.Second)})
		}
		harness := "claude"
		if i%3 == 0 {
			harness = "codex"
		}
		// Deliberate timestamp ties on groups of 4 sessions.
		updated := base.Add(time.Duration(i/4) * time.Hour)
		sessions = append(sessions, model.Session{
			ID:       fmt.Sprintf("s%03d", i),
			Harness:  harness,
			Project:  "proj/alpha",
			Updated:  updated,
			Messages: msgs,
		})
	}
	// Inject a dedicated high-focus, low-score candidate vs marathon filler.
	sessions = append(sessions,
		model.Session{
			ID:      "focus-winner",
			Harness: "claude",
			Project: "proj/alpha",
			Updated: base,
			Messages: []model.Message{
				{Role: "user", Text: "saltmarsh", Time: base},
			},
		},
		model.Session{
			ID:      "exact-tie-a",
			Harness: "claude",
			Project: "proj/alpha",
			Updated: base,
			Messages: []model.Message{
				{Role: "user", Text: "server client pgbouncer keepalive", Time: base},
			},
		},
		model.Session{
			ID:      "exact-tie-b",
			Harness: "claude",
			Project: "proj/alpha",
			Updated: base,
			Messages: []model.Message{
				{Role: "user", Text: "server client pgbouncer keepalive", Time: base},
			},
		},
	)
	if err := os.MkdirAll(filepath.Join(dir+".tmp", "buckets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeSessions(dir+".tmp", dir, sessions, nil, ""); err != nil {
		t.Fatal(err)
	}
	m, err := readManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	return dir, m, vocab
}

func TestRelevanceTwoPassMatchesReference(t *testing.T) {
	dir, m, vocab := buildSyntheticMultiSessionStore(t, 42, 95)

	longTerms := make([]string, 0, 45)
	for i := range 45 {
		longTerms = append(longTerms, vocab[i%len(vocab)])
	}
	cases := []struct {
		name        string
		rawQuery    string
		terms       []string
		n           int
		allowRescue bool
	}{
		{
			name:  "multi-word top50 with focus crossover and ties",
			terms: []string{"server", "client", "pgbouncer", "keepalive", "saltmarsh"},
			n:     relevanceWindow,
		},
		{
			name:  "small window top5",
			terms: []string{"server", "client", "config", "pgbouncer", "backpressure"},
			n:     5,
		},
		{
			name:  "single winner top1",
			terms: []string{"server", "client", "config", "handler"},
			n:     1,
		},
		{
			name:  "unbounded window n=0",
			terms: []string{"server", "client", "walreceiver"},
			n:     0,
		},
		{
			name:  "dotted and slashed multi-token terms",
			terms: []string{"pkg/index", "203.0.113.51", "cmd/deja", "server"},
			n:     relevanceWindow,
		},
		{
			name:  "english and cyrillic stem unions",
			terms: []string{"camped", "writing", "миграция", "репликация"},
			n:     relevanceWindow,
		},
		{
			name:        "compound parts with rescue",
			rawQuery:    "DiagonalMatrix cache_eviction RateLimiter",
			terms:       []string{"diagonalmatrix", "cache_eviction", "ratelimiter"},
			n:           relevanceWindow,
			allowRescue: true,
		},
		{
			name:  "duplicate query terms",
			terms: []string{"server", "server", "pgbouncer", "pgbouncer"},
			n:     relevanceWindow,
		},
		{
			name:     "multiline title query weights",
			rawQuery: "pgbouncer keepalive server\n\nInvestigating config queue handler backpressure\nand saltmarsh timeouts under load.",
			terms:    []string{"pgbouncer", "keepalive", "server", "config", "queue", "handler", "backpressure", "saltmarsh"},
			n:        relevanceWindow,
		},
		{
			name:  "long pasted document query top50",
			terms: longTerms,
			n:     relevanceWindow,
		},
		{
			name:        "long pasted multiline query with rescue",
			rawQuery:    "DiagonalMatrix pgbouncer\n" + strings.Join(longTerms, " "),
			terms:       longTerms,
			n:           20,
			allowRescue: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want, werr := refRelevantMetasCountsForQuery(dir, m, nil, tc.rawQuery, tc.terms, tc.n, tc.allowRescue, nil)
			if werr != nil {
				t.Fatalf("ref: %v", werr)
			}
			got, gerr := relevantMetasCountsForQuery(dir, m, nil, tc.rawQuery, tc.terms, tc.n, tc.allowRescue, nil)
			if gerr != nil {
				t.Fatalf("got: %v", gerr)
			}
			assertRankingsEqual(t, tc.name, got, want)
		})
	}

	// Deterministic randomized differential checks over varied query shapes and windows.
	rng := rand.New(rand.NewSource(99)) //nolint:gosec // deterministic test fixture
	windows := []int{1, 5, 10, 25, relevanceWindow, 0}
	for trial := range 60 {
		qLen := 2 + rng.Intn(6)
		if trial%5 == 0 {
			qLen = 40 + rng.Intn(10)
		}
		terms := make([]string, qLen)
		for i := range qLen {
			terms[i] = vocab[rng.Intn(len(vocab))]
		}
		n := windows[rng.Intn(len(windows))]
		allowRescue := rng.Intn(2) == 0
		rawQuery := ""
		if allowRescue && rng.Intn(2) == 0 {
			rawQuery = strings.Join(terms[:min(3, len(terms))], " ") + "\n" + strings.Join(terms, " ")
		}
		want, werr := refRelevantMetasCountsForQuery(dir, m, nil, rawQuery, terms, n, allowRescue, nil)
		if werr != nil {
			t.Fatalf("trial %d ref: %v", trial, werr)
		}
		got, gerr := relevantMetasCountsForQuery(dir, m, nil, rawQuery, terms, n, allowRescue, nil)
		if gerr != nil {
			t.Fatalf("trial %d got: %v", trial, gerr)
		}
		assertRankingsEqual(t, fmt.Sprintf("trial-%d-qlen%d-n%d", trial, qLen, n), got, want)
	}
}

// TestRelevanceIDFZeroToolPostingsNoMsgAtAllocs verifies that tool postings on
// terms bailing out with idf <= 0 do not populate any per-offset map or credit
// table. The test compares identical posting counts that differ only in the
// Tool bit: pre-#7027 noteTool populated msgAt/msgs for every tool posting
// before scoreTerm checked idf <= 0, producing large extra allocations.
func TestRelevanceIDFZeroToolPostingsNoMsgAtAllocs(t *testing.T) {
	const (
		nSessions       = 200
		postsPerSession = 10
	)
	all := make([]SessionMeta, nSessions)
	sessions := make(map[string]SessionMeta, nSessions)
	place := make([]int32, nSessions)
	toolPosts := make([]posting, 0, nSessions*postsPerSession)
	speechPosts := make([]posting, 0, nSessions*postsPerSession)
	var off int64 = 1
	for i := range nSessions {
		id := fmt.Sprintf("s%d", i)
		meta := SessionMeta{ID: id, Harness: "claude", Project: "p", Ord: uint32(i), SessionWatermark: SessionWatermark{Counted: postsPerSession}}
		all[i] = meta
		sessions[id] = meta
		place[i] = int32(i)
		for range postsPerSession {
			toolPosts = append(toolPosts, posting{Off: off, Sid: uint32(i), Tool: true})
			speechPosts = append(speechPosts, posting{Off: off, Sid: uint32(i), Tool: false})
			off++
		}
	}
	m := Manifest{Sessions: sessions}
	br := newBucketReaderFor(t.TempDir(), nil)
	defer br.close()
	// Seed cached posting lists directly so allocations measure only relevanceAcc.
	br.posts["tcommonwithtools"] = toolPosts
	br.posts["tcommonwithspeech"] = speechPosts

	toolAllocs := testing.AllocsPerRun(50, func() {
		a := newRelevanceAcc(m, all, nil, place, br)
		a.addTerm("commonwithtools")
	})
	speechAllocs := testing.AllocsPerRun(50, func() {
		a := newRelevanceAcc(m, all, nil, place, br)
		a.addTerm("commonwithspeech")
	})
	if toolAllocs > speechAllocs {
		t.Fatalf("idf<=0 tool postings allocated %.1f vs %.1f for identical speech postings (noteTool populated msgAt/msgs)", toolAllocs, speechAllocs)
	}
}

func TestRelevanceExactSingleAndLongQueryBounds(t *testing.T) {
	dir, m, _ := buildSyntheticMultiSessionStore(t, 7, 120)
	// Exact single-offset pool: all matched postings live on one offset per session.
	views := viewsFor(m)
	all := views.allMeta()
	place := make([]int32, views.maxOrd+1)
	for i := range place {
		place[i] = -1
	}
	for i := range all {
		place[all[i].Ord] = int32(i)
	}
	br := newBucketReaderFor(dir, m.DeadRecords)
	defer br.close()
	br.posts["talpha"] = nil
	br.posts["tbeta"] = nil
	for i := range 60 {
		ord := all[i].Ord
		off := int64(i*100 + 1)
		br.posts["talpha"] = append(br.posts["talpha"], posting{Off: off, Sid: ord, Tool: i%2 == 0})
		br.posts["tbeta"] = append(br.posts["tbeta"], posting{Off: off, Sid: ord, Tool: i%2 == 0})
	}
	a := newRelevanceAcc(m, all, nil, place, br)
	a.addTerm("alpha")
	a.addTerm("beta")
	active := make([]int32, 0, len(a.credited))
	for _, p := range a.credited {
		if a.sess[p].score > 0 {
			active = append(active, p)
		}
	}
	cands, pruned := narrowRelevanceCandidates(a, active, false, 0, 0, 10)
	if len(cands) != len(active) || pruned != nil {
		t.Fatalf("allExact single-offset pool: got %d candidates (pruned=%v), want %d (nil)", len(cands), pruned != nil, len(active))
	}
	if offs := a.computeCandidateMessages(cands, false); offs != nil {
		t.Fatalf("allExact single-offset pool should skip Pass 2 replay, got %d hits", len(offs))
	}
	for _, p := range cands {
		if a.sess[p].messages != 1 {
			t.Fatalf("place %d messages = %d, want 1", p, a.sess[p].messages)
		}
		if a.sess[p].bestTerms != 2 && a.sess[p].bestTerms != 1.5 {
			t.Fatalf("place %d bestTerms = %v, want 2 or 1.5", p, a.sess[p].bestTerms)
		}
	}
}

func BenchmarkRelevanceMultiWordToolHeavy(b *testing.B) {
	tmp := b.TempDir()
	claudeRoot := filepath.Join(tmp, "claude")
	b.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	dir := filepath.Join(tmp, "index.db")
	b.Setenv("DEJA_INDEX_DIR", dir)
	proj := filepath.Join(claudeRoot, "-tmp-app")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		b.Fatal(err)
	}
	topics := []string{"pgbouncer", "keepalive", "backpressure", "walreceiver", "checkpoint", "autovacuum"}
	rng := rand.New(rand.NewSource(17)) //nolint:gosec // seeded benchmark fixture
	for i := range 500 {
		t1 := topics[rng.Intn(len(topics))]
		t2 := topics[rng.Intn(len(topics))]
		var sb strings.Builder
		fmt.Fprintf(&sb, `{"type":"user","sessionId":"m%d","timestamp":"2026-01-02T03:04:05Z","message":{"role":"user","content":"debug %s and %s latency commonword"}}`+"\n", i, t1, t2)
		for j := range 12 {
			fmt.Fprintf(&sb, `{"type":"user","sessionId":"m%d","timestamp":"2026-01-02T03:04:%02dZ","message":{"role":"user","content":[{"type":"tool_result","content":"commonword tooloutput %s %s line %d"}]}}`+"\n", i, 6+j, t1, t2, j)
		}
		if err := os.WriteFile(filepath.Join(proj, fmt.Sprintf("m%d.jsonl", i)), []byte(sb.String()), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	if err := Ensure(dir, "", true, nil); err != nil {
		b.Fatal(err)
	}
	m, err := readManifest(dir)
	if err != nil {
		b.Fatal(err)
	}
	terms := []string{"commonword", "tooloutput", "pgbouncer", "keepalive", "backpressure", "latency"}
	b.ResetTimer()
	b.ReportAllocs()
	for range b.N {
		if _, rerr := relevantMetasCountsForQuery(dir, m, nil, "", terms, relevanceWindow, false, nil); rerr != nil {
			b.Fatal(rerr)
		}
	}
}

func BenchmarkRelevanceLongQuery(b *testing.B) {
	tmp := b.TempDir()
	claudeRoot := filepath.Join(tmp, "claude")
	b.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)
	dir := filepath.Join(tmp, "index.db")
	b.Setenv("DEJA_INDEX_DIR", dir)
	proj := filepath.Join(claudeRoot, "-tmp-app")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		b.Fatal(err)
	}
	words := make([]string, 60)
	for i := range words {
		words[i] = fmt.Sprintf("kw%02d", i)
	}
	rng := rand.New(rand.NewSource(23)) //nolint:gosec // seeded benchmark fixture
	for i := range 300 {
		nMsgs := 2 + (i % 15)
		var sb strings.Builder
		for j := range nMsgs {
			fmt.Fprintf(&sb, `{"type":"user","sessionId":"l%d","timestamp":"2026-01-02T03:04:%02dZ","message":{"role":"user","content":"%s %s %s %s %s"}}`+"\n",
				i, j%60,
				words[rng.Intn(len(words))],
				words[rng.Intn(len(words))],
				words[rng.Intn(len(words))],
				words[rng.Intn(len(words))],
				words[rng.Intn(len(words))],
			)
		}
		if err := os.WriteFile(filepath.Join(proj, fmt.Sprintf("l%d.jsonl", i)), []byte(sb.String()), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	if err := Ensure(dir, "", true, nil); err != nil {
		b.Fatal(err)
	}
	m, err := readManifest(dir)
	if err != nil {
		b.Fatal(err)
	}
	terms := words[:45]
	b.ResetTimer()
	b.ReportAllocs()
	for range b.N {
		if _, rerr := relevantMetasCountsForQuery(dir, m, nil, "", terms, relevanceWindow, false, nil); rerr != nil {
			b.Fatal(rerr)
		}
	}
}
