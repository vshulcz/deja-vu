package main

import (
	"slices"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
)

type lineageUF struct {
	parent []int
}

func newLineageUF(n int) *lineageUF {
	p := make([]int, n)
	for i := range p {
		p[i] = i
	}
	return &lineageUF{parent: p}
}

func (u *lineageUF) find(x int) int {
	for u.parent[x] != x {
		u.parent[x] = u.parent[u.parent[x]]
		x = u.parent[x]
	}
	return x
}

func (u *lineageUF) union(a, b int) {
	ra, rb := u.find(a), u.find(b)
	if ra != rb {
		u.parent[rb] = ra
	}
}

func (u *lineageUF) unionGroup(idxs []int) {
	if len(idxs) < 2 {
		return
	}
	head := idxs[0]
	for _, idx := range idxs[1:] {
		u.union(head, idx)
	}
}

type roleNanoKey struct {
	role     string
	unixNano int64
}

type exactTurnKey struct {
	role     string
	unixNano int64
	text     string
}

type roleNormKey struct {
	role string
	norm string
}

type roleSecNormKey struct {
	role string
	sec  time.Time
	norm string
}

type lineageSlot struct {
	slot int
	idx  int
}

func unionExplicitRefs(byID, refs map[string][]int, uf *lineageUF) {
	for id, grp := range refs {
		uf.unionGroup(grp)
		if ids := byID[id]; len(ids) > 0 {
			uf.unionGroup(ids)
			uf.union(grp[0], ids[0])
		}
	}
}

func unionMigratedIDLinks(ss []model.Session, uf *lineageUF) {
	byPrefix8 := make(map[string][]int, len(ss))
	for i, s := range ss {
		if ol := strings.ToLower(strings.TrimSpace(s.ID)); len(ol) >= 8 {
			byPrefix8[ol[:8]] = append(byPrefix8[ol[:8]], i)
		}
	}
	for i, s := range ss {
		seg := migratedOriginSeg(s.ID)
		if seg == "" {
			continue
		}
		for _, j := range byPrefix8[seg[:8]] {
			if i != j && uf.find(i) != uf.find(j) && matchMigratedIDPair(s.ID, ss[j].ID) {
				uf.union(i, j)
			}
		}
	}
}

func unionLastTurnCopies(ss []model.Session, uf *lineageUF) {
	srcs := make(map[exactTurnKey][]int)
	wantNano := make(map[roleNanoKey]struct{})
	for j, s := range ss {
		lt, ok := search.LastTurn(s)
		if !ok {
			continue
		}
		k := exactTurnKey{role: lt.Role, unixNano: lt.Time.UnixNano(), text: lt.Text}
		srcs[k] = append(srcs[k], j)
		wantNano[roleNanoKey{role: lt.Role, unixNano: lt.Time.UnixNano()}] = struct{}{}
	}
	if len(srcs) == 0 {
		return
	}
	for _, grp := range srcs {
		uf.unionGroup(grp)
	}
	for i, s := range ss {
		for _, m := range s.Messages {
			if m.Time.IsZero() {
				continue
			}
			if _, ok := wantNano[roleNanoKey{role: m.Role, unixNano: m.Time.UnixNano()}]; !ok {
				continue
			}
			if grp := srcs[exactTurnKey{role: m.Role, unixNano: m.Time.UnixNano(), text: m.Text}]; len(grp) > 0 {
				uf.union(i, grp[0])
			}
		}
	}
}

func unionStartedBucket(ss []model.Session, grp []int, uf *lineageUF) {
	var nonMig []int
	var migGroups map[string][]int
	for _, idx := range grp {
		seg := migratedOriginSeg(ss[idx].ID)
		if seg == "" {
			nonMig = append(nonMig, idx)
			continue
		}
		if migGroups == nil {
			migGroups = make(map[string][]int)
		}
		p := seg[:8]
		migGroups[p] = append(migGroups[p], idx)
	}
	uf.unionGroup(nonMig)
	for _, mgrp := range migGroups {
		uf.unionGroup(mgrp)
		if len(nonMig) > 0 {
			uf.union(nonMig[0], mgrp[0])
		}
	}
}

func unionSameSecondStarted(ss []model.Session, uf *lineageUF) {
	buckets := make(map[time.Time][]int)
	for i, s := range ss {
		if s.Started.IsZero() {
			continue
		}
		sec := s.Started.Truncate(time.Second).UTC()
		buckets[sec] = append(buckets[sec], i)
	}
	for _, grp := range buckets {
		if len(grp) >= 2 {
			unionStartedBucket(ss, grp, uf)
		}
	}
}

func lineageComponents(ss []model.Session) [][]int {
	uf := newLineageUF(len(ss))
	byID := make(map[string][]int, len(ss))
	byOrig := make(map[string][]int)
	byParent := make(map[string][]int)
	for i, s := range ss {
		if s.ID != "" {
			byID[s.ID] = append(byID[s.ID], i)
		}
		if s.OrigID != "" {
			byOrig[s.OrigID] = append(byOrig[s.OrigID], i)
		}
		if s.Parent != "" {
			byParent[s.Parent] = append(byParent[s.Parent], i)
		}
	}
	unionExplicitRefs(byID, byOrig, uf)
	unionExplicitRefs(byID, byParent, uf)
	unionMigratedIDLinks(ss, uf)
	unionLastTurnCopies(ss, uf)
	unionSameSecondStarted(ss, uf)

	var comps [][]int
	byRoot := make(map[int]int, len(ss))
	for i := range ss {
		root := uf.find(i)
		pos, ok := byRoot[root]
		if !ok {
			pos = len(comps)
			byRoot[root] = pos
			comps = append(comps, nil)
		}
		comps[pos] = append(comps[pos], i)
	}
	return comps
}

type normEntry struct {
	norm      string
	runeLen   int
	truncated bool
}

type normCache map[string]normEntry

func (c normCache) lookup(raw string) normEntry {
	if len(raw) > 4096 {
		norm, runeLen, trunc := normDedupTextRunes(raw)
		return normEntry{
			norm:      norm,
			runeLen:   runeLen,
			truncated: trunc,
		}
	}
	if e, ok := c[raw]; ok {
		return e
	}
	norm, runeLen, trunc := normDedupTextRunes(raw)
	e := normEntry{
		norm:      norm,
		runeLen:   runeLen,
		truncated: trunc,
	}
	c[raw] = e
	return e
}

type prepLineageSession struct {
	s          model.Session
	lowerID    string
	migSeg     string
	startedSec time.Time
	hasStarted bool
	lastTurn   exactTurnKey
	hasLast    bool
	turnsBuilt bool
	exactTurns map[exactTurnKey]struct{}
}

func prepareLineageSession(s model.Session) *prepLineageSession {
	p := &prepLineageSession{
		s:       s,
		lowerID: strings.ToLower(strings.TrimSpace(s.ID)),
		migSeg:  migratedOriginSeg(s.ID),
	}
	if !s.Started.IsZero() {
		p.startedSec = s.Started.Truncate(time.Second).UTC()
		p.hasStarted = true
	}
	if lt, ok := search.LastTurn(s); ok {
		p.lastTurn = exactTurnKey{role: lt.Role, unixNano: lt.Time.UnixNano(), text: lt.Text}
		p.hasLast = true
	}
	return p
}

func (p *prepLineageSession) holdsExact(k exactTurnKey) bool {
	if len(p.s.Messages) == 0 {
		return false
	}
	if !p.turnsBuilt {
		p.turnsBuilt = true
		p.exactTurns = make(map[exactTurnKey]struct{}, len(p.s.Messages))
		for _, m := range p.s.Messages {
			if !m.Time.IsZero() {
				p.exactTurns[exactTurnKey{role: m.Role, unixNano: m.Time.UnixNano(), text: m.Text}] = struct{}{}
			}
		}
	}
	_, ok := p.exactTurns[k]
	return ok
}

func prepCopyOf(c, src *prepLineageSession) bool {
	if !src.hasLast || !c.holdsExact(src.lastTurn) {
		return false
	}
	return !c.hasLast || !src.holdsExact(c.lastTurn)
}

func prepExplicitLineageLink(a, b *prepLineageSession) bool {
	if a.migSeg != "" && b.lowerID != "" && strings.HasPrefix(b.lowerID, a.migSeg) {
		return true
	}
	if b.migSeg != "" && a.lowerID != "" && strings.HasPrefix(a.lowerID, b.migSeg) {
		return true
	}
	if a.s.OrigID != "" && (a.s.OrigID == b.s.ID || a.s.OrigID == b.s.OrigID) {
		return true
	}
	if b.s.OrigID != "" && b.s.OrigID == a.s.ID {
		return true
	}
	if a.s.Parent != "" && (a.s.Parent == b.s.ID || a.s.Parent == b.s.Parent) {
		return true
	}
	return b.s.Parent != "" && b.s.Parent == a.s.ID
}

func prepDistinctMigratedOrigins(segA, segB string) bool {
	if segA == "" || segB == "" {
		return false
	}
	return !strings.HasPrefix(segA, segB) && !strings.HasPrefix(segB, segA)
}

func prepSameStartedProject(a, b *prepLineageSession) bool {
	if prepDistinctMigratedOrigins(a.migSeg, b.migSeg) {
		return false
	}
	if !a.hasStarted || !b.hasStarted || !a.startedSec.Equal(b.startedSec) {
		return false
	}
	return a.s.Project == b.s.Project ||
		query.ProjectMatches(a.s.Project, a.s.From, b.s.Project) ||
		query.ProjectMatches(b.s.Project, b.s.From, a.s.Project)
}

func prepSameSessionLineage(a, b *prepLineageSession, explicitLink bool) bool {
	if a.s.Harness == b.s.Harness && a.s.ID == b.s.ID {
		return false
	}
	if explicitLink || prepSameStartedProject(a, b) {
		return true
	}
	return prepCopyOf(a, b) || prepCopyOf(b, a)
}

type prepMsg struct {
	role      string
	norm      string
	runeLen   int
	sec       time.Time
	hasTime   bool
	truncated bool
}

type prepMsgSet struct {
	msgs        []prepMsg
	maxRunes    int
	uniqueKeys  []roleNormKey
	anchor      roleNormKey
	hasAnchor   bool
	anyRole     map[roleNormKey]struct{}
	timedRole   map[roleSecNormKey]struct{}
	untimedRole map[roleNormKey]struct{}
	byRole      map[string][]prepMsg
}

func newPrepMsgSet(raw []model.Message, cache normCache) *prepMsgSet {
	set := &prepMsgSet{
		msgs: make([]prepMsg, len(raw)),
	}
	if len(raw) == 0 {
		return set
	}
	set.uniqueKeys = make([]roleNormKey, 0, len(raw))
	set.anyRole = make(map[roleNormKey]struct{}, len(raw))
	set.timedRole = make(map[roleSecNormKey]struct{}, len(raw))
	set.untimedRole = make(map[roleNormKey]struct{})
	set.byRole = make(map[string][]prepMsg)
	for i, m := range raw {
		e := cache.lookup(m.Text)
		if e.runeLen > set.maxRunes {
			set.maxRunes = e.runeLen
		}
		pm := prepMsg{
			role:      m.Role,
			norm:      e.norm,
			runeLen:   e.runeLen,
			truncated: e.truncated,
		}
		if !m.Time.IsZero() {
			pm.sec = m.Time.Truncate(time.Second).UTC()
			pm.hasTime = true
			set.timedRole[roleSecNormKey{role: m.Role, sec: pm.sec, norm: e.norm}] = struct{}{}
		} else {
			set.untimedRole[roleNormKey{role: m.Role, norm: e.norm}] = struct{}{}
		}
		rk := roleNormKey{role: m.Role, norm: e.norm}
		if _, seen := set.anyRole[rk]; !seen {
			set.anyRole[rk] = struct{}{}
			set.uniqueKeys = append(set.uniqueKeys, rk)
		}
		if !e.truncated {
			set.anchor = rk
			set.hasAnchor = true
		}
		set.byRole[m.Role] = append(set.byRole[m.Role], pm)
		set.msgs[i] = pm
	}
	return set
}

func prepTimeCompatible(mc, ms prepMsg, explicitLink, requireBothTimed bool) bool {
	if explicitLink {
		return true
	}
	if requireBothTimed {
		return mc.hasTime && ms.hasTime && mc.sec.Equal(ms.sec)
	}
	return !mc.hasTime || !ms.hasTime || mc.sec.Equal(ms.sec)
}

func prepExactMsgMatched(mc prepMsg, srcSet *prepMsgSet, explicitLink, requireBothTimed bool) bool {
	if explicitLink {
		_, ok := srcSet.anyRole[roleNormKey{role: mc.role, norm: mc.norm}]
		return ok
	}
	if requireBothTimed {
		if !mc.hasTime {
			return false
		}
		_, ok := srcSet.timedRole[roleSecNormKey{role: mc.role, sec: mc.sec, norm: mc.norm}]
		return ok
	}
	if !mc.hasTime {
		_, ok := srcSet.anyRole[roleNormKey{role: mc.role, norm: mc.norm}]
		return ok
	}
	if _, ok := srcSet.timedRole[roleSecNormKey{role: mc.role, sec: mc.sec, norm: mc.norm}]; ok {
		return true
	}
	_, ok := srcSet.untimedRole[roleNormKey{role: mc.role, norm: mc.norm}]
	return ok
}

func prepTruncMsgMatched(mc prepMsg, srcSet *prepMsgSet, explicitLink, requireBothTimed bool) bool {
	if mc.runeLen < minImplicitDedupRunes {
		return false
	}
	for _, ms := range srcSet.byRole[mc.role] {
		if strings.HasPrefix(ms.norm, mc.norm) && prepTimeCompatible(mc, ms, explicitLink, requireBothTimed) {
			return true
		}
	}
	return false
}

func prepSetSubsumedBy(candSet, srcSet *prepMsgSet, explicitLink, requireBothTimed bool) bool {
	if len(candSet.msgs) == 0 || len(srcSet.msgs) == 0 {
		return false
	}
	if !explicitLink && candSet.maxRunes < minImplicitDedupRunes {
		return false
	}
	for _, mc := range slices.Backward(candSet.msgs) {
		if mc.truncated {
			if !prepTruncMsgMatched(mc, srcSet, explicitLink, requireBothTimed) {
				return false
			}
			continue
		}
		if !prepExactMsgMatched(mc, srcSet, explicitLink, requireBothTimed) {
			return false
		}
	}
	return true
}

func prepMsgSubsumed(cand, src prepMsg) bool {
	if !cand.truncated {
		return cand.norm == src.norm
	}
	return cand.runeLen >= minImplicitDedupRunes && strings.HasPrefix(src.norm, cand.norm)
}

func prepFirstSubstantiveTurn(s model.Session, cache normCache) (prepMsg, bool) {
	for _, m := range s.Messages {
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		e := cache.lookup(m.Text)
		if e.runeLen >= minImplicitDedupRunes {
			return prepMsg{role: m.Role, norm: e.norm, runeLen: e.runeLen, truncated: e.truncated}, true
		}
	}
	return prepMsg{}, false
}

type prepAgentHit struct {
	sess *prepLineageSession
	msgs *prepMsgSet
}

func newPrepAgentHit(s model.Session, cache normCache) *prepAgentHit {
	return newPrepAgentHitWithSession(prepareLineageSession(s), cache)
}

func newPrepAgentHitWithSession(ls *prepLineageSession, cache normCache) *prepAgentHit {
	return &prepAgentHit{
		sess: ls,
		msgs: newPrepMsgSet(ls.s.Messages, cache),
	}
}

func prepAgentHitSubsumedBy(cand, src *prepAgentHit) bool {
	if len(cand.msgs.msgs) == 0 || len(src.msgs.msgs) == 0 {
		return false
	}
	explicitLink := prepExplicitLineageLink(cand.sess, src.sess)
	if !prepSameSessionLineage(cand.sess, src.sess, explicitLink) {
		return false
	}
	return prepSetSubsumedBy(cand.msgs, src.msgs, explicitLink, true)
}

type prepBlameHit struct {
	sess         *prepLineageSession
	wroteTarget  bool
	firstTurn    prepMsg
	hasFirstTurn bool
	relSet       *prepMsgSet
}

func newPrepBlameHit(s model.Session, target search.BlameTarget, cache normCache) *prepBlameHit {
	return newPrepBlameHitWithSession(prepareLineageSession(s), target, cache)
}

func newPrepBlameHitWithSession(ls *prepLineageSession, target search.BlameTarget, cache normCache) *prepBlameHit {
	ft, ok := prepFirstSubstantiveTurn(ls.s, cache)
	return &prepBlameHit{
		sess:         ls,
		wroteTarget:  sessionWroteBlameTarget(ls.s, target),
		firstTurn:    ft,
		hasFirstTurn: ok,
		relSet:       newPrepMsgSet(targetRelatedMessages(ls.s, target), cache),
	}
}

func prepBlameHitSubsumedBy(cand, src *prepBlameHit) bool {
	if len(cand.relSet.msgs) == 0 || len(src.relSet.msgs) == 0 {
		return false
	}
	if cand.wroteTarget && !src.wroteTarget {
		return false
	}
	explicitLink := prepExplicitLineageLink(cand.sess, src.sess)
	if !prepSameSessionLineage(cand.sess, src.sess, explicitLink) {
		return false
	}
	if !explicitLink {
		if !cand.hasFirstTurn || !src.hasFirstTurn {
			return false
		}
		if !prepMsgSubsumed(cand.firstTurn, src.firstTurn) && !prepMsgSubsumed(src.firstTurn, cand.firstTurn) {
			return false
		}
	}
	return prepSetSubsumedBy(cand.relSet, src.relSet, explicitLink, false)
}

type compKeptTracker struct {
	kept     []lineageSlot
	active   []bool
	holders  map[roleNormKey][]int
	byAnchor map[roleNormKey][]int
	noAnchor []int
}

func newCompKeptTracker(compLen int, active []bool) *compKeptTracker {
	return &compKeptTracker{
		kept:     make([]lineageSlot, 0, compLen),
		active:   active,
		holders:  make(map[roleNormKey][]int, compLen*4),
		byAnchor: make(map[roleNormKey][]int, compLen),
	}
}

func (t *compKeptTracker) isDominated(idx int, set *prepMsgSet, dominates func(winIdx, loseIdx int, winIfTied bool) bool) bool {
	if set.hasAnchor {
		for _, kIdx := range t.holders[set.anchor] {
			if t.active[kIdx] && dominates(kIdx, idx, true) {
				return true
			}
		}
		return false
	}
	for _, k := range t.kept {
		if dominates(k.idx, idx, true) {
			return true
		}
	}
	return false
}

func (t *compKeptTracker) findVictims(idx int, set *prepMsgSet, dominates func(winIdx, loseIdx int, winIfTied bool) bool) []int {
	var victims []int
	for _, kIdx := range t.noAnchor {
		if t.active[kIdx] && dominates(idx, kIdx, false) {
			victims = append(victims, kIdx)
		}
	}
	for _, rk := range set.uniqueKeys {
		for _, kIdx := range t.byAnchor[rk] {
			if t.active[kIdx] && dominates(idx, kIdx, false) {
				victims = append(victims, kIdx)
			}
		}
	}
	return victims
}

func (t *compKeptTracker) register(idx int, set *prepMsgSet) {
	t.active[idx] = true
	for _, rk := range set.uniqueKeys {
		t.holders[rk] = append(t.holders[rk], idx)
	}
	if set.hasAnchor {
		t.byAnchor[set.anchor] = append(t.byAnchor[set.anchor], idx)
	} else {
		t.noAnchor = append(t.noAnchor, idx)
	}
}

func (t *compKeptTracker) evictAndReplace(idx int, victims []int) {
	for _, v := range victims {
		t.active[v] = false
	}
	replaced := false
	out := t.kept[:0]
	for _, k := range t.kept {
		if !t.active[k.idx] {
			if !replaced {
				out = append(out, lineageSlot{slot: k.slot, idx: idx})
				replaced = true
			}
			continue
		}
		out = append(out, k)
	}
	t.kept = out
}

func (t *compKeptTracker) insert(idx int, set *prepMsgSet, dominates func(winIdx, loseIdx int, winIfTied bool) bool, registerForMore bool) {
	if len(set.msgs) == 0 {
		t.active[idx] = true
		t.kept = append(t.kept, lineageSlot{slot: idx, idx: idx})
		return
	}
	if t.isDominated(idx, set, dominates) {
		return
	}
	victims := t.findVictims(idx, set, dominates)
	if len(victims) == 0 {
		t.kept = append(t.kept, lineageSlot{slot: idx, idx: idx})
	} else {
		t.evictAndReplace(idx, victims)
	}
	if registerForMore {
		t.register(idx, set)
	} else {
		t.active[idx] = true
	}
}
