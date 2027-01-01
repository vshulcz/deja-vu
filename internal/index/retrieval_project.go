package index

import (
	"cmp"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/query"
)

// ProjectRelevant ranks the current project's sessions by how well they match
// the prompt terms — without reconstructing an AND query, which poisons on
// filler words. Each session scores the IDF-weighted sum of prompt terms it
// contains (rare topical terms dominate; common filler barely moves it), from
// bucket postings only. The best sessions are materialized with transcripts.

// ProjectRelevant ranks the project's sessions by IDF-weighted overlap with
// the prompt terms. matched reports, per returned session, how many distinct
// INFORMATIVE terms hit (idf >= dejaVuIDFFloor) — callers gate on it so
// generic words cannot manufacture a confident "you have been here".
func ProjectRelevant(dir string, projects, terms []string, n int) ([]model.Session, []int, []int, map[string]float64, error) {
	return ProjectRelevantSkipping(dir, projects, terms, n, nil)
}

// ProjectRelevantSkipping is ProjectRelevant without the sessions the caller
// has already dealt with. The per-prompt hook discards a candidate it injected
// earlier in the same agent session, and In real-world stores, that is 15 of
// the 26 it ranks — every one read from disk in full first, only to be dropped
// on its id.
func ProjectRelevantSkipping(dir string, projects, terms []string, n int, skip map[string]bool) ([]model.Session, []int, []int, map[string]float64, error) {
	out, matched, strong, _, idf, err := ProjectRelevantNaming(dir, projects, terms, n, skip)
	return out, matched, strong, idf, err
}

// ProjectRelevantNaming is ProjectRelevantSkipping plus, per session, how many
// of the question's naming words it matched. The gate needs that to tell a
// session that matched the subject from one that matched the verb beside it,
// which rarity cannot answer in a small store (#3351). It is nil when the
// bridged retry answered instead: that path ranks on neighbouring terms, so a
// count of the question's own words would be a claim about the wrong query.
func ProjectRelevantNaming(dir string, projects, terms []string, n int, skip map[string]bool) ([]model.Session, []int, []int, []int, map[string]float64, error) {
	return ProjectRelevantNamingCut(dir, projects, terms, n, skip, nil)
}

// ProjectRelevantNamingCut is ProjectRelevantNaming with the records cut keeps
// out, by session id, left out of what is served: a fork asking gets its
// source from the fork point on, and a source whose only match was in the
// turns the fork copied is not served at all (#5335).
func ProjectRelevantNamingCut(dir string, projects, terms []string, n int, skip map[string]bool, cut map[string]time.Time) ([]model.Session, []int, []int, []int, map[string]float64, error) {
	var r projectRelevantRead
	err := withLockedProjectRelevantDir(dir, func(d string) error {
		var rerr error
		r, rerr = projectRelevantIn(d, projects, terms, n, skip, cut)
		return rerr
	})
	return r.out, r.matched, r.strong, r.naming, r.idf, err
}

// ProjectRelevantMetas ranks project sessions for terms from the manifest and
// posting buckets without hydrating session transcripts from records.bin.
func ProjectRelevantMetas(dir string, projects, terms []string, n int, skip map[string]bool) ([]SessionMeta, []int, []int, error) {
	var r projectRelevantMetasRead
	err := withLockedProjectRelevantDir(dir, func(d string) error {
		var rerr error
		r, rerr = projectRelevantMetasIn(d, projects, terms, n, skip)
		return rerr
	})
	return r.metas, r.matched, r.strong, err
}

// withLockedProjectRelevantDir runs fn under the non-blocking read lock and
// a single generation pinned to dir.
func withLockedProjectRelevantDir(dir string, fn func(string) error) error {
	if dir == "" {
		dir = DefaultDir()
	}
	// Non-blocking, for the same reason searchDetailedOnce is: this runs on
	// the session-start hook, and waiting here stalls the agent for the whole
	// rebuild — which every user hits on an index-format upgrade.
	unlock, ok, err := tryLockDir(dir)
	if err != nil {
		return err
	}
	if ok {
		defer unlock()
	}
	// From one generation, as a search is. A pass that swapped in between a
	// bucket and its overlays left the ranking the old bucket, where the
	// session's postings were the dead ones, and no overlay with its live
	// ones: the session the question named fell out (#5459).
	_, err = inOneGeneration(dir, func() (struct{}, error) {
		return struct{}{}, fn(dir)
	})
	return err
}

// projectRelevantRead is what ProjectRelevantNamingCut hands back.
type projectRelevantRead struct {
	out                     []model.Session
	matched, strong, naming []int
	idf                     map[string]float64
}

// projectRelevantMetasRead is what ProjectRelevantMetas hands back.
type projectRelevantMetasRead struct {
	metas           []SessionMeta
	matched, strong []int
}

// rankProjectRelevant ranks project sessions from manifest and posting buckets.
func rankProjectRelevant(dir string, projects, terms []string, n int, skip map[string]bool) (
	metas []SessionMeta, matched, strong, naming []int, idf map[string]float64, offsets map[uint32][]int64, err error,
) {
	m, err := readVisibleManifest(dir)
	if err != nil {
		return nil, nil, nil, nil, nil, nil, err
	}
	var keep func(SessionMeta) bool
	if len(skip) > 0 {
		keep = func(meta SessionMeta) bool { return !skip[meta.ID] }
	}
	rank, rerr := relevantMetasCounts(dir, m, projects, terms, n, keep)
	if rerr != nil {
		// A corrupt or unreadable bucket. The hook never rebuilds, so surface
		// it rather than inject a silently short-ranked déjà vu; the caller
		// stays quiet on an error.
		return nil, nil, nil, nil, nil, nil, rerr
	}
	metas, matched, strong, naming, idf, offsets = rank.metas, rank.informative, rank.strong, rank.naming, rank.idf, rank.offsets
	if bm, bmatched, bstrong, _, bidf, boffsets, ok := bridgedRetry(dir, m, projects, terms, n, skip, strong, idf); ok {
		metas, matched, strong, naming, idf, offsets = bm, bmatched, bstrong, nil, bidf, boffsets
	}
	return metas, matched, strong, naming, idf, offsets, nil
}

// projectRelevantMetasIn is the read ProjectRelevantMetas makes, without the
// lock.
func projectRelevantMetasIn(dir string, projects, terms []string, n int, skip map[string]bool) (projectRelevantMetasRead, error) {
	metas, matched, strong, _, _, _, err := rankProjectRelevant(dir, projects, terms, n, skip)
	if err != nil || len(metas) == 0 {
		return projectRelevantMetasRead{}, err
	}
	pol, excluded := metaIgnoredOrExcludedLoad()
	keptMetas := make([]SessionMeta, 0, len(metas))
	keptMatched := make([]int, 0, len(matched))
	keptStrong := make([]int, 0, len(strong))
	for i, meta := range metas {
		if metaIgnoredOrExcluded(pol, excluded, meta) {
			continue
		}
		keptMetas = append(keptMetas, meta)
		if i < len(matched) {
			keptMatched = append(keptMatched, matched[i])
		}
		if i < len(strong) {
			keptStrong = append(keptStrong, strong[i])
		}
	}
	return projectRelevantMetasRead{keptMetas, keptMatched, keptStrong}, nil
}

// projectRelevantIn is the read ProjectRelevantNamingCut makes, without the
// lock.
func projectRelevantIn(dir string, projects, terms []string, n int, skip map[string]bool, cut map[string]time.Time) (projectRelevantRead, error) {
	metas, matched, strong, naming, idf, offsets, err := rankProjectRelevant(dir, projects, terms, n, skip)
	if err != nil || len(metas) == 0 {
		return projectRelevantRead{}, err
	}
	out, err := sessionsServableWindowed(dir, metas, offsets, query.Options{ExcludeUpTo: cut})
	if err != nil {
		return projectRelevantRead{}, err
	}
	if len(cut) > 0 {
		out = stillMatching(out, terms, cut)
	}
	// Paired by identity, not by position. The counts belong to the ranking,
	// which works on metas; the sessions come back from sessionsServable, which
	// drops what the policy ignores and what the query may not be served. Every
	// caller reads the three positionally, so a single drop had the per-prompt
	// hook judging each session by its neighbour's terms (#2546).
	matched, strong = countsFor(out, metas, matched, strong)
	if naming != nil {
		naming, _ = countsFor(out, metas, naming, naming)
	}
	return projectRelevantRead{out, matched, strong, naming, idf}, nil
}

// stillMatching drops a cut session none of whose served messages holds a
// query term: it ranked on the turns the cut left out.
func stillMatching(ss []model.Session, terms []string, cut map[string]time.Time) []model.Session {
	out := ss[:0]
	for _, s := range ss {
		if _, ok := cut[s.ID]; !ok || holdsAnyTerm(s, terms) {
			out = append(out, s)
		}
	}
	return out
}

func holdsAnyTerm(s model.Session, terms []string) bool {
	for _, m := range s.Messages {
		text := strings.ToLower(m.Text)
		for _, t := range terms {
			if t != "" && strings.Contains(text, strings.ToLower(t)) {
				return true
			}
		}
	}
	return false
}

// countsFor re-pairs the per-session counts with the sessions that survived
// loading, keeping their order.
func countsFor(out []model.Session, metas []SessionMeta, matched, strong []int) ([]int, []int) {
	if len(out) == len(metas) {
		return matched, strong
	}
	at := make(map[string]int, len(metas))
	for i, meta := range metas {
		at[meta.Key()] = i
	}
	m := make([]int, len(out))
	st := make([]int, len(out))
	for j, s := range out {
		i, ok := at[s.Key()]
		if !ok {
			continue
		}
		if i < len(matched) {
			m[j] = matched[i]
		}
		if i < len(strong) {
			st[j] = strong[i]
		}
	}
	return m, st
}

// relevanceRanking is what one ranking pass produced. It was seven return
// values and a naked error, which is how the idf it computes came to be thrown
// away at both call sites — there was nowhere to put it that did not make the
// signature worse.
type relevanceRanking struct {
	metas []SessionMeta
	// informative, any and strong count, per session, the query terms it holds
	// that clear the idf floor, that it holds at all, and that are rare enough
	// to identify something on their own.
	informative, any, strong []int
	// naming counts the question's naming words a session actually matched,
	// judged by shape. Rarity cannot answer that in a small store, so the gate
	// had nothing to distinguish the subject from the verb beside it (#3351).
	naming []int
	// termsKnown is how many of the query's terms the corpus contains at all,
	// and total how many sessions the ranking scored before n truncated it.
	termsKnown, total int
	// idf is what each query term was worth, so a caller choosing which message
	// to show can weigh it the same way the ranking weighed the session rather
	// than approximating it.
	idf        map[string]float64
	sessionIDF map[string]float64
	// scores is the whole-query score the ranking gave each kept session, in
	// the order of metas. The focused view is not here: what reads this is the
	// doubt gate, and the two views already meet in fuseFocus.
	scores []float64
	// offsets are the records that matched, per session ordinal. The ranking
	// collects them anyway — the per-message signals are keyed by offset — and
	// they are what lets the tier read and fold the messages that matched
	// instead of every message of every candidate (#3491).
	offsets map[uint32][]int64
}

// relevanceScored is one session's standing after the ranking pass: its score
// over the whole query, and its score over only the words that distinguish.
type relevanceScored struct {
	place   int32
	matched int32
	any     int32
	strong  int32
	// naming is how many of the question's naming words this session matched,
	// judged by shape. The gate needs it to tell a match on the subject from a
	// match on the verb beside it (#3351).
	naming int32
	score  float64
	focus  float64
}

// rrfK damps how much a top place is worth against the ranking's tail. Sixty is
// the constant the fusion paper used and what search engines ship with.
const rrfK = 60

// fuseFocus reorders a ranking by the better of two views of the same query.
//
// A question asked in plain speech carries words that are filler to a reader
// and content to the index: "how many bikes do I own" ranks on many, bikes and
// own, and the session that answers it holds only the rare one while sessions
// about how many people own things hold two of them. Scored on the whole query
// the answer loses. Scored on the rare part alone it wins — and that view is
// wrong on other queries, where the common words are the question.
//
// So both are kept and each session takes its better place, the focused one at
// a price. Ordering by the fused place rather than by a blended score keeps the
// two views from having to be on the same scale, which they are not.
func fuseFocus(scored []relevanceScored, order []int32) []int32 {
	if len(order) < 2 {
		return order
	}
	// The rows stay where they are; places are kept by index.
	byFocusOrder := slices.Clone(order)
	slices.SortStableFunc(byFocusOrder, func(a, b int32) int { return cmp.Compare(scored[b].focus, scored[a].focus) })
	// Reciprocal rank fusion instead of "the better of the two places, with the
	// focused view paying three of them". RRF sums 1/(k+rank) over the
	// rankings and needs no common scale between them (Cormack, Clarke &
	// Buettcher, SIGIR 2009); measured against a convex combination of
	// normalised scores it is both more accurate and steadier (Bruch et al.,
	// "An Analysis of Fusion Functions for Hybrid Retrieval", 2022). What it
	// replaces was two numbers picked by hand.
	fused := make([]float64, len(scored))
	for i, idx := range order {
		fused[idx] = 1 / float64(rrfK+i+1)
	}
	for place, idx := range byFocusOrder {
		fused[idx] += 1 / float64(rrfK+place+1)
	}
	slices.SortStableFunc(order, func(a, b int32) int { return cmp.Compare(fused[b], fused[a]) })
	return order
}

// projectInScope says whether a session belongs to the project a caller is
// working in, given one of the name forms that project is known by.
//
// Harnesses record the same project under different forms — on the machine this
// was written on, the same repository appears as "deja-vu" in 69 sessions and
// "goprojects/deja-vu" in 25 — so the caller supplies several and any of them
// matching is the project. What decides is whole path segments.
//
// It used to be any substring, which joined 41 pairs of names on that machine
// and was wrong about a third of them: "deja" pulled in both deja-push and
// deja-vu, two different repositories, and a session whose project had parsed
// as "-" matched every hyphenated project on the disk — deja-vu, pin-manifests,
// node-autoscaler, webhook-event-forwarder. Recall in one project then ranks
// against another's history, which is the one thing project scoping exists to
// prevent.
//
// The explicit --project filter matches on segment boundaries via
// query.ProjectMatches so `--project atlas` selects `team-a/atlas` and
// `team-b/atlas` without matching `team-a/atlas-demo`.
func projectInScope(project, want string) bool {
	if want == "" {
		return false
	}
	return lowerInScope(strings.ToLower(project), strings.ToLower(want))
}

// projectScope is projectInScope for a walk over the whole manifest: the
// candidates are lowered once, and the answer is kept per project name, since
// a store holds tens of thousands of sessions under a few hundred names. The
// per-call lowering and concatenation was a third of the per-prompt hook's
// ranking time on a 19k-session store.
type projectScope struct {
	wants []string
	memo  map[string]bool
}

func newProjectScope(wants ...string) *projectScope {
	s := &projectScope{memo: map[string]bool{}}
	for _, w := range wants {
		if w != "" {
			s.wants = append(s.wants, strings.ToLower(w))
		}
	}
	return s
}

// has reports whether project is in scope for any of the candidates.
func (s *projectScope) has(project string) bool {
	if v, ok := s.memo[project]; ok {
		return v
	}
	p := strings.ToLower(project)
	v := false
	for _, w := range s.wants {
		if lowerInScope(p, w) {
			v = true
			break
		}
	}
	s.memo[project] = v
	return v
}

// lowerInScope is the rule of projectInScope on names already lowered.
func lowerInScope(p, w string) bool {
	return query.LowerProjectInScope(p, w)
}

func endsWithSegment(p, w string) bool {
	return query.EndsWithSegment(p, w)
}

// ProjectEndsWithSegment reports whether project's path ends with the given
// segment (case-insensitive), e.g. "goprojects/netgateway" ends with "netgateway".
func ProjectEndsWithSegment(project, segment string) bool {
	if project == "" || segment == "" {
		return false
	}
	return endsWithSegment(strings.ToLower(project), strings.ToLower(segment))
}

// ProjectsMatchingTerms returns the distinct recorded project names in dir
// whose path ends with any term in terms (length >= 4). Used when an unscoped
// prompt names a repository by its basename ("edgeproxy", "netgateway").
func ProjectsMatchingTerms(dir string, terms []string) []string {
	if len(terms) == 0 {
		return nil
	}
	if dir == "" {
		dir = DefaultDir()
	}
	m, err := readVisibleManifest(dir)
	if err != nil {
		return nil
	}
	var lwants []string
	for _, t := range terms {
		if len(t) >= 4 {
			lwants = append(lwants, strings.ToLower(t))
		}
	}
	if len(lwants) == 0 {
		return nil
	}
	seen := make(map[string]bool)
	var out []string
	for _, meta := range viewsFor(m).allMeta() {
		if meta.Project == "" || seen[meta.Project] {
			continue
		}
		lp := strings.ToLower(meta.Project)
		for _, w := range lwants {
			if endsWithSegment(lp, w) {
				seen[meta.Project] = true
				out = append(out, meta.Project)
				break
			}
		}
	}
	return out
}

// ProjectInScopeStrict is ProjectInScope without the allowance synced work
// gets. The loose rule is right for recall — a peer's parent path is not this
// machine's, so `imported:goprojects/svc` has to answer to a local `svc` — and
// wrong for a command that packages one session's content for another agent:
// `deja handoff`, run from a directory named api, picked a teammate's
// `clients/acme/api` because it was the newest thing ending in /api (#2347).
func ProjectInScopeStrict(project, want string) bool {
	return query.ProjectInScopeStrict(project, want)
}

// ProjectInScope reports whether a session's project is the one a caller is
// standing in. Exported so the automatic surfaces share one rule: the same
// question answered three different ways is how a client's project reached a
// session start (#2333), a handoff (#2336) and a tool-time line (#2339).
func ProjectInScope(project, want string) bool { return query.ProjectInScope(project, want) }

// relevantMetasCounts additionally reports how many terms of ANY frequency
// each session matched — the noise gate for full-index relevance search,
// where demanding two rare terms also rejects real answers that pair one
// rare word with one ordinary one.
// keep, when non-nil, restricts the candidate pool before ranking. The
// search tier used to rank the whole index, take the top n and only then
// apply the scope, so a --harness or --project search came back empty
// whenever the unfiltered head was full of other sessions.
// The last return value is how many sessions the ranking scored in total,
// counted before n truncated the slice. Everything above it is already
// computed and sorted by then, so the count is free — and it is the only
// place it exists: after the return, the pool the top n came out of is gone.
// Returns, in order: the ranked metas, their informative-term counts, their
// any-frequency term counts, how many query terms the corpus knows at all,
// and that pre-truncation total.
func relevantMetasCounts(dir string, m Manifest, projects, terms []string, n int, keep func(SessionMeta) bool) (relevanceRanking, error) {
	return relevantMetasCountsForQuery(dir, m, projects, "", terms, n, false, keep)
}

func relevantMetasCountsForQuery(dir string, m Manifest, projects []string, rawQuery string, terms []string, n int, allowRescue bool, keep func(SessionMeta) bool) (relevanceRanking, error) {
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
			// An empty scope is the whole index.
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
	a := newRelevanceAcc(m, all, metaIdx, place, br)
	long := isLongQuery(terms)
	if rawQuery != "" && (long || strings.Count(rawQuery, "\n") >= 2) {
		a.docWeights, a.titleTerms = docQueryTermWeights(rawQuery, terms)
	}
	for _, term := range terms {
		a.addTerm(term)
	}
	rescue := allowRescue && (len(terms) <= 14 || len(a.credited) == 0)
	a.addCompoundParts(queryCompoundParts(rawQuery, terms), rescue)
	a.addAssociativeTerms(dir, terms)
	// A query this long is a pasted document — an issue, a log, a spec — and
	// ranking it is finding the documents most like it, so a session's score
	// pays for its length the way BM25 does and is summed over the session
	// rather than read off its best message.
	var sumWords, nWords float64
	if long {
		for p := range nMetas {
			if w := a.meta(int32(p)).Words; w > 0 {
				sumWords += float64(w)
				nWords++
			}
		}
	}
	active := make([]int32, 0, len(a.credited))
	for _, p := range a.credited {
		if a.sess[p].score > 0 {
			active = append(active, p)
		}
	}
	if len(active) == 0 {
		return relevanceRanking{termsKnown: a.termsKnown}, a.readErr
	}
	// Counted before narrowing because this is the last moment the full pool
	// exists.
	matchedTotal := len(active)
	// Pass 1 narrowing: keep every session whose sound [lo, hi] RRF bounds can
	// reach the top n (with a small slack against float rounding). When n <= 0,
	// the active pool already fits within n, or every active session is an
	// exact single-offset match (no Pass 2 replay needed), score all active.
	candPlaces, pruned := narrowRelevanceCandidates(a, active, long, sumWords, nWords, n)
	// Pass 2: compute exact s.messages, (when !long) best-message statistics,
	// and deduplicated candidate offsets without any corpus-wide offset map.
	candOffs := a.computeCandidateMessages(candPlaces, long)
	scored := make([]relevanceScored, 0, len(candPlaces))
	for _, p := range candPlaces {
		scored = append(scored, a.scoreSession(p, long, sumWords, nWords))
	}
	var scoreOffsets, focusOffsets []int
	if pruned != nil {
		// Fuse using true full-pool RRF ranks so pruned sessions never distort
		// relative rank spacing between surviving candidates. Any pruned session
		// whose [lo, hi] interval overlaps a candidate's exact score or focus is
		// scored in Pass 2 before fusing (it cannot enter top n by construction).
		var extra []int32
		extra, scoreOffsets, focusOffsets = resolvePrunedRanks(scored, pruned)
		if len(extra) > 0 {
			_ = a.computeCandidateMessages(extra, long)
			scored = slices.Grow(scored, len(extra))
			for _, p := range extra {
				scored = append(scored, a.scoreSession(p, long, sumWords, nWords))
			}
			// Recompute exact offsets for all sessions in C U extra against the
			// remaining non-overlapping pruned sessions.
			scoreOffsets = make([]int, len(scored))
			focusOffsets = make([]int, len(scored))
			for i := range scored {
				scoreOffsets[i] = countStrictGT(pruned.aboveSLo, scored[i].score)
				focusOffsets[i] = countStrictGT(pruned.aboveFLo, scored[i].focus)
			}
		}
	}
	// Sorted by index: a row is a whole SessionMeta, and moving rows was most
	// of what the sort cost.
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
		// Total order even on full ties: the order sessions were collected
		// in must never decide what the user sees first.
		if xm.Harness != ym.Harness {
			return strings.Compare(xm.Harness, ym.Harness)
		}
		return strings.Compare(xm.ID, ym.ID)
	})
	var ranked []int32
	if pruned == nil {
		ranked = fuseFocus(scored, order)
	} else {
		ranked = fuseFocusWithOffsets(scored, order, scoreOffsets, focusOffsets, len(candPlaces))
	}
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
	// The records that matched, for the sessions that survived the window.
	// The per-message signals need them by offset; handing them on is what
	// lets the caller read those records instead of every record of every
	// candidate (#3491).
	offsets := make(map[uint32][]int64, len(ranked))
	for _, idx := range ranked {
		p := scored[idx].place
		if b := a.boundOf(p); b != nil && b.isExactSingle() {
			ord := a.meta(p).Ord
			offsets[ord] = append(offsets[ord], b.singleOff)
		}
	}
	var prevPlace int32 = -1
	var prevOff int64 = -1
	for _, h := range candOffs {
		if !kept[h.place] || (h.place == prevPlace && h.off == prevOff) {
			continue
		}
		prevPlace, prevOff = h.place, h.off
		ord := a.meta(h.place).Ord
		offsets[ord] = append(offsets[ord], h.off)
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

type prunedPool struct {
	places   []int32
	sLo, sHi []float64
	fLo, fHi []float64
	aboveSLo []float64
	aboveFLo []float64
}

func countStrictGT(sorted []float64, x float64) int {
	idx := sort.Search(len(sorted), func(i int) bool { return sorted[i] > x })
	return len(sorted) - idx
}

func countGE(sorted []float64, x float64) int {
	idx := sort.Search(len(sorted), func(i int) bool { return sorted[i] >= x })
	return len(sorted) - idx
}

func intervalOverlapsSorted(sorted []float64, lo, hi float64) bool {
	if len(sorted) == 0 {
		return false
	}
	idx := sort.SearchFloat64s(sorted, lo)
	return idx < len(sorted) && sorted[idx] <= hi
}

// resolvePrunedRanks partitions pruned sessions into those whose [lo, hi]
// bounds overlap any candidate's exact score or focus (returned as extra so
// Pass 2 scores them for exact rank ordering) and those strictly separated
// from every candidate (counted into sorted aboveSLo/aboveFLo slices).
func resolvePrunedRanks(candScored []relevanceScored, pruned *prunedPool) (extra []int32, scoreOff, focusOff []int) {
	cScores := make([]float64, len(candScored))
	cFocuses := make([]float64, len(candScored))
	for i := range candScored {
		cScores[i] = candScored[i].score
		cFocuses[i] = candScored[i].focus
	}
	slices.Sort(cScores)
	slices.Sort(cFocuses)
	minS := cScores[0]
	minF := cFocuses[0]
	for i, p := range pruned.places {
		if intervalOverlapsSorted(cScores, pruned.sLo[i], pruned.sHi[i]) ||
			intervalOverlapsSorted(cFocuses, pruned.fLo[i], pruned.fHi[i]) {
			extra = append(extra, p)
			continue
		}
		if pruned.sLo[i] > minS {
			pruned.aboveSLo = append(pruned.aboveSLo, pruned.sLo[i])
		}
		if pruned.fLo[i] > minF {
			pruned.aboveFLo = append(pruned.aboveFLo, pruned.fLo[i])
		}
	}
	slices.Sort(pruned.aboveSLo)
	slices.Sort(pruned.aboveFLo)
	if len(extra) > 0 {
		return extra, nil, nil
	}
	scoreOff = make([]int, len(candScored))
	focusOff = make([]int, len(candScored))
	for i := range candScored {
		scoreOff[i] = countStrictGT(pruned.aboveSLo, candScored[i].score)
		focusOff[i] = countStrictGT(pruned.aboveFLo, candScored[i].focus)
	}
	return nil, scoreOff, focusOff
}

// fuseFocusWithOffsets computes the exact same RRF fusion as fuseFocus over
// the full active pool by adding each session's exact rank offset from the
// strictly separated pruned sessions, then returns only true candidates.
func fuseFocusWithOffsets(scored []relevanceScored, order []int32, scoreOff, focusOff []int, nCand int) []int32 {
	if len(order) == 0 {
		return order
	}
	byFocusOrder := slices.Clone(order)
	slices.SortStableFunc(byFocusOrder, func(a, b int32) int { return cmp.Compare(scored[b].focus, scored[a].focus) })
	fused := make([]float64, len(scored))
	for i, idx := range order {
		fused[idx] = 1 / float64(rrfK+i+scoreOff[idx]+1)
	}
	for place, idx := range byFocusOrder {
		fused[idx] += 1 / float64(rrfK+place+focusOff[idx]+1)
	}
	slices.SortStableFunc(order, func(a, b int32) int { return cmp.Compare(fused[b], fused[a]) })
	if len(order) == nCand {
		return order
	}
	out := make([]int32, 0, nCand)
	for _, idx := range order {
		if int(idx) < nCand {
			out = append(out, idx)
		}
	}
	return out
}

// narrowRelevanceCandidates keeps every active session whose sound [lo, hi]
// score and focus RRF bounds can still reach the top n after fuseFocus.
// When any sessions are pruned, the returned prunedPool lets the caller keep
// full-pool RRF ranks bit-for-bit identical.
func narrowRelevanceCandidates(a *relevanceAcc, active []int32, long bool, sumWords, nWords float64, n int) ([]int32, *prunedPool) {
	m := len(active)
	if n <= 0 || m <= n {
		return active, nil
	}
	allExact := true
	for _, p := range active {
		b := a.boundOf(p)
		if b != nil && !b.isExactSingle() {
			allExact = false
			break
		}
	}
	if allExact {
		return active, nil
	}
	const boundSlack = 1e-9
	boundsSlab := make([]float64, 4*m)
	sLo := boundsSlab[:m]
	sHi := boundsSlab[m : 2*m]
	fLo := boundsSlab[2*m : 3*m]
	fHi := boundsSlab[3*m : 4*m]
	for i, p := range active {
		lo, hi, flo, fhi := a.candidateBounds(p, long, sumWords, nWords)
		sLo[i] = lo * (1 - boundSlack)
		sHi[i] = hi * (1 + boundSlack)
		fLo[i] = flo * (1 - boundSlack)
		fHi[i] = fhi * (1 + boundSlack)
	}
	sortedSlab := slices.Clone(boundsSlab)
	sLoSorted := sortedSlab[:m]
	sHiSorted := sortedSlab[m : 2*m]
	fLoSorted := sortedSlab[2*m : 3*m]
	fHiSorted := sortedSlab[3*m : 4*m]
	slices.Sort(sLoSorted)
	slices.Sort(sHiSorted)
	slices.Sort(fLoSorted)
	slices.Sort(fHiSorted)
	fusedSlab := make([]float64, 2*m)
	fusedLo := fusedSlab[:m]
	fusedHi := fusedSlab[m : 2*m]
	for i := range m {
		minSR := countStrictGT(sLoSorted, sHi[i])
		maxSR := max(0, countGE(sHiSorted, sLo[i])-1)
		minFR := countStrictGT(fLoSorted, fHi[i])
		maxFR := max(0, countGE(fHiSorted, fLo[i])-1)
		fusedHi[i] = 1/float64(rrfK+minSR+1) + 1/float64(rrfK+minFR+1)
		fusedLo[i] = 1/float64(rrfK+maxSR+1) + 1/float64(rrfK+maxFR+1)
	}
	fusedLoSorted := slices.Clone(fusedLo)
	slices.Sort(fusedLoSorted)
	thresh := fusedLoSorted[m-n] * (1 - boundSlack)
	out := make([]int32, 0, min(m, n*2))
	var pruned prunedPool
	for i, p := range active {
		if fusedHi[i] >= thresh {
			out = append(out, p)
			continue
		}
		pruned.places = append(pruned.places, p)
		pruned.sLo = append(pruned.sLo, sLo[i])
		pruned.sHi = append(pruned.sHi, sHi[i])
		pruned.fLo = append(pruned.fLo, fLo[i])
		pruned.fHi = append(pruned.fHi, fHi[i])
	}
	if len(pruned.places) == 0 {
		return out, nil
	}
	return out, &pruned
}

// sessionsAtOffsets loads the records at the given offsets and groups them by
// session, in the order the metas are given.
//
// It is scanRecordsWithVariants without the record matcher: that one re-checks
// the query against every record it reads, which is right for the exact tier
// and wrong here — a relevance match is a stem or a rare-word hit the raw query
// does not appear in. The withholding rules are the same, and so is the ignore
// rule, because this is the other place a tier turns manifest entries into
// sessions (#3491).
func sessionsAtOffsets(dir string, m Manifest, o query.Options, metas []SessionMeta, offsets map[uint32][]int64) ([]model.Session, error) {
	var flat []int64
	rank := make(map[string]int, len(metas))
	for i, meta := range metas {
		rank[meta.Key()] = i
		offs := offsets[meta.Ord]
		if len(offs) > 256 {
			sorted := slices.Clone(offs)
			slices.Sort(sorted)
			flat = append(flat, sorted[:64]...)
			flat = append(flat, sorted[len(sorted)-192:]...)
			continue
		}
		flat = append(flat, offs...)
	}
	if len(flat) == 0 {
		return nil, nil
	}
	f, err := openIndexFile(filepath.Join(dir, "records.bin"))
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	by := map[string]*model.Session{}
	if err := eachRecordAtInRoles(f, sortedUniqueOffsets(flat), tablesFromManifest(m), servableRoles(o), func(r Record) {
		meta, ok := m.Sessions[r.Key]
		if !ok {
			return
		}
		if _, wanted := rank[r.Key]; !wanted {
			return
		}
		if !recordServable(r.Role, o) || o.CutRecord(meta.ID, r.Time) {
			return
		}
		sess := by[r.Key]
		if sess == nil {
			cp := sessionFromMeta(meta)
			sess = &cp
			by[r.Key] = sess
		}
		sess.Messages = append(sess.Messages, model.Message{Role: r.Role, Text: r.Text, Time: r.Time, Branch: r.Branch})
	}); err != nil {
		return nil, err
	}
	out := make([]model.Session, 0, len(by))
	for _, sess := range by {
		out = append(out, *sess)
	}
	// Back into the ranked order: the records came off disk in log order, and
	// the order the ranking chose is what the caller serves.
	sort.SliceStable(out, func(i, j int) bool {
		return rank[out[i].Key()] < rank[out[j].Key()]
	})
	return ignoredByPolicy(out), nil
}
