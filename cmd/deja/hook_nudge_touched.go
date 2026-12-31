package main

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func extractTargetQueryWords(cwd, asked string) map[string]bool {
	if strings.TrimSpace(asked) == "" {
		return nil
	}
	projSelf := selfProjectWordSet(cwd)
	qWords := map[string]bool{}
	addWord := func(w string) {
		if len(w) < 4 || localizeStopWords[w] || workflowMetaWords[w] || projSelf[w] || search.IsAllDigitsWord(w) || search.IsHexHashLike(w) {
			return
		}
		qWords[w] = true
		for _, sub := range splitIdentifierWords(w) {
			if len(sub) >= 4 && !localizeStopWords[sub] && !workflowMetaWords[sub] && !projSelf[sub] && !search.IsAllDigitsWord(sub) && !search.IsHexHashLike(sub) {
				qWords[sub] = true
			}
		}
	}
	for _, w := range extractPromptASCIIWords(asked) {
		addWord(w)
	}
	for _, w := range extractPromptCrossScriptASCIIWords(asked) {
		addWord(w)
	}
	return qWords
}

func hasNonASCIIHistoricalTerms(cwd, asked string) bool {
	if strings.TrimSpace(asked) == "" {
		return false
	}
	count := 0
	for _, t := range extractHistoricalQueryTerms(asked, selfProjectWordSet(cwd)) {
		for i := range len(t) {
			if t[i] >= 128 {
				count++
				break
			}
		}
		if count >= 2 {
			return true
		}
	}
	return false
}

func buildRepoFileByRel(idx repoSymbolMap) map[string]repoFileEntry {
	if idx.numFiles == 0 {
		return nil
	}
	byRel := make(map[string]repoFileEntry, len(idx.files))
	for _, f := range idx.files {
		byRel[f.rel] = f
	}
	return byRel
}

func projectFileSessionDFWithOrienter(dir, cwd string, skip map[string]bool, orienter *pathOrienter) map[string]int {
	if dir == "" || cwd == "" || !planIndexReady(dir) {
		return nil
	}
	metas, err := index.AllMetaShared(dir)
	if err != nil || len(metas) == 0 {
		return nil
	}
	pol := policy.Load()
	projNames := hookProjectCandidates(dir, cwd)
	projKey := strings.Join(projNames, "\x00")
	cacheKey := dir + "\x00" + cwd
	var rows []cachedSessionRelFiles
	if v, ok := fileSessionDFCache.Load(cacheKey); ok {
		if cached, ok := v.(fileSessionDFCacheEntry); ok && cached.metaCount == len(metas) && cached.projKey == projKey && time.Since(cached.at) < 2*time.Second {
			rows = cached.rows
		}
	}
	if rows == nil {
		if orienter == nil {
			orienter = newPathOrienter(cwd, nil, func() repoFileTree { return hookRepoTree(dir, cwd) })
		}
		rows = make([]cachedSessionRelFiles, 0, len(metas))
		for _, m := range metas {
			if len(m.Touched) == 0 {
				continue
			}
			if len(projNames) > 0 && !slices.Contains(projNames, m.Project) {
				continue
			}
			seenRel := make(map[string]bool, len(m.Touched))
			var rels []string
			for _, raw := range m.Touched {
				rel := filepath.ToSlash(orienter.orient(raw))
				if rel != "" && !seenRel[rel] {
					seenRel[rel] = true
					rels = append(rels, rel)
				}
			}
			if len(rels) > 0 {
				rows = append(rows, cachedSessionRelFiles{id: m.ID, project: m.Project, rels: rels})
			}
		}
		storeBoundedSyncMap(&fileSessionDFCache, cacheKey, fileSessionDFCacheEntry{
			at:        time.Now(),
			metaCount: len(metas),
			projKey:   projKey,
			rows:      rows,
		}, maxFileSessionDFEntries)
	}
	fileSessionDF := map[string]int{}
	for _, row := range rows {
		if skip != nil && skip[row.id] {
			continue
		}
		if !pol.Allows(policy.ActivationAuto, row.project) {
			continue
		}
		for _, rel := range row.rels {
			fileSessionDF[rel]++
		}
	}
	return fileSessionDF
}

func scoreRepoFileEntryWords(f repoFileEntry, qWords map[string]bool) float64 {
	var sc float64
	for qw := range qWords {
		switch {
		case f.stemWords[qw] || f.stem == qw:
			sc += 3.0
		case f.declExact[qw] || f.declWords[qw]:
			sc += 2.0
		case f.pkg == qw:
			sc += 1.0
		case f.bodyWords[qw] > 0 && (len(qw) >= 5 || (len(qw) == 4 && !commonFourLetterBodyStop[qw])):
			sc += 0.5
		default:
			if r := asciiMorphRoot(qw); r != qw && len(r) >= 5 {
				switch {
				case f.stemWords[r]:
					sc += 3.0
				case f.declWords[r]:
					sc += 2.0
				case f.bodyWords[r] > 0:
					sc += 0.5
				}
			}
		}
	}
	return sc
}

func fileMatchesQueryWords(byRel map[string]repoFileEntry, rel string, qWords map[string]bool) bool {
	if len(qWords) == 0 || len(byRel) == 0 {
		return false
	}
	f, ok := byRel[rel]
	if !ok {
		return false
	}
	return scoreRepoFileEntryWords(f, qWords) > 0
}

func projectHubFileCap(dir, cwd string, skip map[string]bool) int {
	if dir == "" || cwd == "" {
		return 6
	}
	metas, err := index.AllMetaShared(dir)
	if err != nil || len(metas) == 0 {
		return 6
	}
	pol := policy.Load()
	projNames := hookProjectCandidates(dir, cwd)
	totalProj := 0
	for _, m := range metas {
		if (skip != nil && skip[m.ID]) || !pol.Allows(policy.ActivationAuto, m.Project) {
			continue
		}
		if len(projNames) > 0 && !slices.Contains(projNames, m.Project) {
			continue
		}
		totalProj++
	}
	return max(6, totalProj/14)
}

func preferNonHubTargets(targets []string, byRel map[string]repoFileEntry, qWords map[string]bool, fileSessionDF map[string]int, hubFileCap int) []string {
	if len(targets) <= 1 || len(fileSessionDF) == 0 || hubFileCap <= 0 {
		return targets
	}
	var preferred, hubs []string
	for _, rel := range targets {
		if fileSessionDF[rel] > hubFileCap && !fileMatchesQueryWords(byRel, rel, qWords) {
			hubs = append(hubs, rel)
			continue
		}
		preferred = append(preferred, rel)
	}
	if len(preferred) == 0 || len(hubs) == 0 {
		return targets
	}
	out := make([]string, 0, len(targets))
	out = append(out, preferred...)
	out = append(out, hubs...)
	return out
}

func rankTouchedWithSymbolMapAndDF(idx *repoSymbolMap, byRel map[string]repoFileEntry, qWords map[string]bool, fileSessionDF map[string]int, resolved []string) (ranked []string, topScore float64, matchedCount int) {
	if len(resolved) == 0 {
		return resolved, 0, 0
	}
	hasScoreSignals := len(qWords) > 0 && len(byRel) > 0
	if !hasScoreSignals && (len(fileSessionDF) == 0 || len(resolved) <= 1) {
		return resolved, 0, 0
	}
	_ = idx
	if len(resolved) == 1 {
		if hasScoreSignals {
			if f, ok := byRel[resolved[0]]; ok {
				sc := scoreRepoFileEntryWords(f, qWords)
				if sc > 0 {
					return resolved, sc, 1
				}
			}
		}
		return resolved, 0, 0
	}
	type scoredRel struct {
		rel   string
		pos   int
		df    int
		score float64
	}
	scored := make([]scoredRel, len(resolved))
	for pos, rel := range resolved {
		var sc float64
		if hasScoreSignals {
			if f, ok := byRel[rel]; ok {
				sc = scoreRepoFileEntryWords(f, qWords)
			}
		}
		scored[pos] = scoredRel{rel: rel, pos: pos, df: fileSessionDF[rel], score: sc}
	}
	slices.SortFunc(scored, func(a, b scoredRel) int {
		if a.score != b.score {
			if a.score > b.score {
				return -1
			}
			return 1
		}
		if a.df != b.df {
			if a.df == 0 {
				return 1
			}
			if b.df == 0 {
				return -1
			}
			if a.df < b.df {
				return -1
			}
			return 1
		}
		return a.pos - b.pos
	})
	out := make([]string, len(resolved))
	for i, sr := range scored {
		out[i] = sr.rel
		if sr.score > 0 {
			matchedCount++
		}
	}
	return out, scored[0].score, matchedCount
}

func sessionMetaForTouched(dir string, s model.Session) (index.SessionMeta, bool) {
	return index.MetaForKey(dir, s.Key())
}

func selectLowDFTouchedTargets(ranked []string, fileSessionDF map[string]int, limit int) []string {
	if len(fileSessionDF) == 0 {
		return nil
	}
	var lowDF []string
	hubCount := 0
	for _, rel := range ranked {
		df := fileSessionDF[rel]
		if df > 5 {
			hubCount++
		} else if df > 0 {
			lowDF = append(lowDF, rel)
		}
	}
	if hubCount == 0 || len(lowDF) == 0 || len(lowDF) > limit {
		return nil
	}
	return lowDF
}

type touchedPathMemo struct {
	orienter *pathOrienter
	orient   map[string]string
	exists   map[string]bool
}

func newTouchedPathMemo(dir, cwd string) *touchedPathMemo {
	return &touchedPathMemo{
		orienter: newPathOrienter(cwd, nil, func() repoFileTree { return hookRepoTree(dir, cwd) }),
	}
}

const maxUnrankedTouchedTargets = 8

func filterAndRankTouchedTargetsWithDFMemo(
	cwd string,
	symIdx *repoSymbolMap,
	byRel *map[string]repoFileEntry,
	qWords map[string]bool,
	fileSessionDF map[string]int,
	rawTouched []string,
	maxRanked int,
	memo *touchedPathMemo,
) ([]string, bool) {
	resolved := resolveRepoTouchedTargetsMemo(cwd, rawTouched, memo)
	if len(resolved) == 0 || len(resolved) > maxRanked {
		return nil, false
	}
	if len(qWords) == 0 && len(fileSessionDF) == 0 {
		if len(resolved) > maxUnrankedTouchedTargets {
			return nil, false
		}
		return resolved, true
	}
	if len(resolved) <= 1 {
		return resolved, true
	}
	if !policy.SourceHintsOff() && len(qWords) > 0 && *byRel == nil && symIdx.numFiles == 0 {
		*symIdx = hookRepoSymbolMap("", cwd)
		*byRel = buildRepoFileByRel(*symIdx)
	}
	ranked, topScore, matchedCount := rankTouchedWithSymbolMapAndDF(symIdx, *byRel, qWords, fileSessionDF, resolved)
	if len(resolved) <= maxUnrankedTouchedTargets {
		return ranked, true
	}
	if topScore >= 2.0 && matchedCount > 0 {
		return ranked[:min(matchedCount, 6)], true
	}
	if lowDF := selectLowDFTouchedTargets(ranked, fileSessionDF, 4); len(lowDF) > 0 {
		return lowDF, true
	}
	return nil, false
}

type histMatchedDoc struct {
	touched   []string
	matched   []string
	titleHits map[string]bool
}

type scoredHistDoc struct {
	targets  []string
	docScore float64
}

func collectHistoricalMatchedDocs(dir, cwd string, qTerms []string, skip map[string]bool) ([]histMatchedDoc, map[string]int, int) {
	metas, err := index.AllMetaShared(dir)
	if err != nil || len(metas) == 0 {
		return nil, nil, 0
	}
	pol := policy.Load()
	projNames := hookProjectCandidates(dir, cwd)
	var projDocs []histMatchedDoc
	df := map[string]int{}
	totalProj := 0
	for _, m := range metas {
		if (skip != nil && skip[m.ID]) || len(m.Touched) == 0 || !pol.Allows(policy.ActivationAuto, m.Project) {
			continue
		}
		if len(projNames) > 0 && !slices.Contains(projNames, m.Project) {
			continue
		}
		totalProj++
		titleLow := strings.ToLower(m.Title)
		hay := titleLow + " " + strings.ToLower(m.Settled)
		var hits []string
		var tHits map[string]bool
		for _, qt := range qTerms {
			if !hayMatchesHistTerm(hay, qt) {
				continue
			}
			hits = append(hits, qt)
			df[qt]++
			if titleLow != "" && hayMatchesHistTerm(titleLow, qt) {
				if tHits == nil {
					tHits = map[string]bool{}
				}
				tHits[qt] = true
			}
		}
		if len(hits) > 0 {
			projDocs = append(projDocs, histMatchedDoc{touched: m.Touched, matched: hits, titleHits: tHits})
		}
	}
	return projDocs, df, totalProj
}

func aggregateQualifiedHistBoosts(qualifiedDocs []scoredHistDoc, fileSessionDF map[string]int, hubFileCap int) (map[string]float64, map[string]int) {
	boost := map[string]float64{}
	sessCount := map[string]int{}
	qualifyingDocs := len(qualifiedDocs)
	for _, qd := range qualifiedDocs {
		for pos, rel := range qd.targets {
			if pos >= 6 {
				break
			}
			w := qd.docScore * 0.85
			switch pos {
			case 0:
				w *= 1.45
			case 1:
				if fdf := fileSessionDF[rel]; fdf == 0 || fdf <= hubFileCap {
					w *= 1.12
				}
			case 2:
				w *= 0.75
			case 3:
				w *= 0.55
			case 4:
				w *= 0.42
			case 5:
				w *= 0.35
			}
			w /= math.Pow(float64(max(1, len(qd.targets))), 0.25)
			if fdf := fileSessionDF[rel]; fdf > hubFileCap {
				w *= float64(hubFileCap) / float64(fdf)
			}
			boost[rel] += w
			sessCount[rel]++
		}
	}
	if qualifyingDocs >= 4 {
		var maxBoost float64
		for _, b := range boost {
			if b > maxBoost {
				maxBoost = b
			}
		}
		for rel, count := range sessCount {
			if float64(count)/float64(qualifyingDocs) < 0.20 && boost[rel] < maxBoost*0.45 {
				delete(boost, rel)
				delete(sessCount, rel)
			}
		}
	}
	return boost, sessCount
}

func historicalTitleTouchedBoostWithIdx(dir, cwd, asked string, idx *repoSymbolMap, skip map[string]bool) (map[string]float64, map[string]int) {
	if dir == "" || cwd == "" || !planIndexReady(dir) {
		return nil, nil
	}
	projSelf := selfProjectWordSet(cwd)
	qTerms := extractHistoricalQueryTermsWithIdx(asked, projSelf, idx)
	if len(qTerms) == 0 || (len(qTerms) == 1 && len([]rune(qTerms[0])) < 5) {
		return nil, nil
	}
	projDocs, df, totalProj := collectHistoricalMatchedDocs(dir, cwd, qTerms, skip)
	if totalProj < 3 || len(projDocs) == 0 {
		return nil, nil
	}
	rareSessionCap := max(6, totalProj/10)
	veryRareCap := max(4, totalProj/25)
	ultraRareCap := max(2, totalProj/35)
	pathMemo := newTouchedPathMemo(dir, cwd)
	fileSessionDF := projectFileSessionDFWithOrienter(dir, cwd, skip, pathMemo.orienter)
	hubFileCap := max(6, totalProj/14)
	qWords := extractTargetQueryWords(cwd, asked)
	var symIdx repoSymbolMap
	var byRel map[string]repoFileEntry
	var qualifiedDocs []scoredHistDoc
	for _, d := range projDocs {
		rareHits := 0
		veryRareHits := 0
		ultraRareHits := 0
		rareTitleHits := 0
		var docScore float64
		for _, qt := range d.matched {
			if df[qt] <= rareSessionCap {
				rareHits++
				if d.titleHits[qt] {
					rareTitleHits++
				}
				if df[qt] <= veryRareCap {
					veryRareHits++
				}
				if df[qt] <= ultraRareCap && len([]rune(qt)) >= 5 {
					ultraRareHits++
				}
				docScore += math.Log(1.0 + float64(totalProj)/float64(df[qt]))
			}
		}
		if (veryRareHits < 1 || rareHits < 2) && rareHits < 3 && veryRareHits < 2 && ultraRareHits < 1 {
			continue
		}
		if ultraRareHits >= 1 && docScore < 4.2 {
			docScore = 4.2
		}
		if rareTitleHits >= 1 {
			docScore *= 1.35
		}
		if docScore > 6.5 {
			docScore = 6.5
		}
		targets, okT := filterAndRankTouchedTargetsWithDFMemo(cwd, &symIdx, &byRel, qWords, fileSessionDF, d.touched, 28, pathMemo)
		if !okT {
			continue
		}
		qualifiedDocs = append(qualifiedDocs, scoredHistDoc{targets: targets, docScore: docScore})
	}
	slices.SortStableFunc(qualifiedDocs, func(a, b scoredHistDoc) int {
		if b.docScore > a.docScore {
			return 1
		}
		if a.docScore > b.docScore {
			return -1
		}
		return 0
	})
	if len(qualifiedDocs) > 12 {
		qualifiedDocs = qualifiedDocs[:12]
	}
	return aggregateQualifiedHistBoosts(qualifiedDocs, fileSessionDF, hubFileCap)
}

func sessionActionMapLineForPrompt(dir, cwd, asked string, ss []model.Session, skip map[string]bool) string {
	if dir == "" || cwd == "" || len(ss) == 0 {
		return ""
	}
	qWords := extractTargetQueryWords(cwd, asked)
	var idx repoSymbolMap
	var byRel map[string]repoFileEntry
	if !policy.SourceHintsOff() && len(qWords) > 0 {
		idx = hookRepoSymbolMap(dir, cwd)
		byRel = buildRepoFileByRel(idx)
	}
	pathMemo := newTouchedPathMemo(dir, cwd)
	fileSessionDF := projectFileSessionDFWithOrienter(dir, cwd, skip, pathMemo.orienter)
	hubFileCap := projectHubFileCap(dir, cwd, skip)
	var targets []string
	for _, s := range ss {
		meta, ok := sessionMetaForTouched(dir, s)
		if !ok || len(meta.Touched) == 0 {
			continue
		}
		resolved, okT := filterAndRankTouchedTargetsWithDFMemo(cwd, &idx, &byRel, qWords, fileSessionDF, meta.Touched, 36, pathMemo)
		if !okT {
			continue
		}
		resolved = preferNonHubTargets(resolved, byRel, qWords, fileSessionDF, hubFileCap)
		for _, rel := range resolved {
			targets = appendUniqueRel(targets, rel)
			if len(targets) >= 3 {
				break
			}
		}
		if len(targets) >= 2 {
			break
		}
	}
	if len(targets) == 0 {
		return ""
	}
	targets = preferNonHubTargets(targets, byRel, qWords, fileSessionDF, hubFileCap)
	if len(targets) > 3 {
		targets = targets[:3]
	}
	return formatLocalizedTargetsLine(dir, cwd, "files edited there: ", targets, skip)
}

// rankedTouchedConsensusLine checks whether >=2 strongly matching past sessions
// of the project independently converged on editing the same live repository
// source file, recovering localization even when conversational prose was too
// terse to quote or written in another human language.
func rankedTouchedConsensusLine(dir, cwd string, ranked []model.Session, matched, strong []int, seen, skip map[string]bool) (string, string) {
	return rankedTouchedConsensusLineForPrompt(dir, cwd, "", ranked, matched, strong, seen, skip)
}

func rankedTouchedConsensusLineForPrompt(dir, cwd, asked string, ranked []model.Session, matched, strong []int, seen, skip map[string]bool) (string, string) {
	if dir == "" || cwd == "" || len(ranked) == 0 || safeScanRoot(cwd) == "" || sources.RepoRoot(cwd) == "" {
		return "", ""
	}
	fi, err := os.Stat(cwd)
	if err != nil || !fi.IsDir() {
		return "", ""
	}
	pol := policy.Load()
	projNames := hookProjectCandidates(dir, cwd)
	qWords := extractTargetQueryWords(cwd, asked)
	if asked != "" && len(qWords) == 0 && !hasNonASCIIHistoricalTerms(cwd, asked) {
		return "", ""
	}
	pathMemo := newTouchedPathMemo(dir, cwd)
	fileSessionDF := projectFileSessionDFWithOrienter(dir, cwd, skip, pathMemo.orienter)
	hubFileCap := projectHubFileCap(dir, cwd, skip)
	var symIdx repoSymbolMap
	var byRel map[string]repoFileEntry
	counts := map[string]*touchedTally{}
	contributingSessions := 0
	for i := 0; i < len(ranked) && contributingSessions < 12; i++ {
		s := ranked[i]
		if skip != nil && skip[s.ID] {
			continue
		}
		if s.Kind == "cron" || !pol.Allows(policy.ActivationAuto, s.Project) {
			continue
		}
		if len(projNames) > 0 && !slices.Contains(projNames, s.Project) {
			continue
		}
		mCount, sCount := 0, 0
		if i < len(matched) {
			mCount = matched[i]
		}
		if i < len(strong) {
			sCount = strong[i]
		}
		if mCount < 2 && sCount < 1 {
			continue
		}
		meta, ok := sessionMetaForTouched(dir, s)
		if !ok || len(meta.Touched) == 0 {
			continue
		}
		touched, okT := filterAndRankTouchedTargetsWithDFMemo(cwd, &symIdx, &byRel, qWords, fileSessionDF, meta.Touched, 36, pathMemo)
		if !okT {
			continue
		}
		contributingSessions++
		addTouchedTally(counts, touched, i, mCount, sCount, fileSessionDF)
	}
	type cand struct {
		rel      string
		sessions int
		weight   float64
	}
	var cands []cand
	if contributingSessions >= 2 {
		hookEnsureRepoFileByRel("", cwd, qWords, &symIdx, &byRel)
		for rel, t := range counts {
			if fileSessionDF[rel] > hubFileCap && !fileMatchesQueryWords(byRel, rel, qWords) {
				continue
			}
			if t.sessions < 2 {
				continue
			}
			if t.sessions < 3 && float64(t.sessions)/float64(contributingSessions) < 0.20 && fileSessionDF[rel] > 8 {
				continue
			}
			cands = append(cands, cand{rel: rel, sessions: t.sessions, weight: t.weight})
		}
	}
	if len(cands) == 0 {
		return singleStrongSessionTouchedLineWithDF(dir, cwd, asked, ranked, matched, strong, seen, skip, pol, fileSessionDF, hubFileCap)
	}
	slices.SortFunc(cands, func(a, b cand) int {
		if a.weight != b.weight {
			if a.weight > b.weight {
				return -1
			}
			return 1
		}
		return strings.Compare(a.rel, b.rel)
	})
	targets := []string{cands[0].rel}
	if len(cands) > 1 && cands[1].weight >= cands[0].weight*0.58 {
		targets = append(targets, cands[1].rel)
	}
	if len(cands) > 2 && cands[2].weight >= cands[0].weight*0.68 {
		targets = append(targets, cands[2].rel)
	}
	line, extraToks := formatLocalizedTargetsLineForSeen(dir, cwd, "files edited in related sessions: ", targets, seen, skip)
	if line == "" {
		return "", ""
	}
	tok := "prompt:rc:" + shortHash(line)
	if seen != nil && (seen[tok] || hasAnySeen(seen, extraToks, "prompt:lt:")) {
		return "", ""
	}
	return line, tok
}

type touchedTally struct {
	sessions int
	weight   float64
}

func addTouchedTally(counts map[string]*touchedTally, touched []string, rank, mCount, sCount int, fileSessionDF map[string]int) {
	baseW := float64(mCount + 2*sCount)
	if rank < 3 {
		baseW *= 1.25
	}
	for pos, rel := range touched {
		if pos >= 6 {
			break
		}
		t := counts[rel]
		if t == nil {
			t = &touchedTally{}
			counts[rel] = t
		}
		t.sessions++
		w := baseW
		if pos == 0 {
			w *= 1.4
		} else if pos >= 4 {
			w *= 0.7
		}
		if fdf := fileSessionDF[rel]; fdf > 10 {
			w *= 10.0 / float64(fdf)
		}
		t.weight += w
	}
}

func hasAnySeen(seen map[string]bool, toks []string, prefix string) bool {
	for _, t := range toks {
		if strings.HasPrefix(t, prefix) && seen[t] {
			return true
		}
	}
	return false
}

func hasNonHubTarget(touched []string, fileSessionDF map[string]int, hubFileCap int) bool {
	for _, rel := range touched {
		if fileSessionDF[rel] <= hubFileCap {
			return true
		}
	}
	return false
}

func allowTwoTermLeafMatch(qWords map[string]bool, touched []string, fileSessionDF map[string]int, byRel map[string]repoFileEntry, hubFileCap int) bool {
	if len(qWords) == 0 || len(touched) == 0 || len(touched) > 4 || len(fileSessionDF) == 0 {
		return false
	}
	df := fileSessionDF[touched[0]]
	if df <= 0 || df > hubFileCap {
		return false
	}
	return fileMatchesQueryWords(byRel, touched[0], qWords)
}

func singleStrongSessionTouchedLineWithDF(dir, cwd, asked string, ranked []model.Session, matched, strong []int, seen, skip map[string]bool, pol policy.Policy, fileSessionDF map[string]int, hubFileCap int) (string, string) {
	if safeScanRoot(cwd) == "" || sources.RepoRoot(cwd) == "" {
		return "", ""
	}
	projNames := hookProjectCandidates(dir, cwd)
	qWords := extractTargetQueryWords(cwd, asked)
	if asked != "" && len(qWords) == 0 && !hasNonASCIIHistoricalTerms(cwd, asked) {
		return "", ""
	}
	var symIdx repoSymbolMap
	var byRel map[string]repoFileEntry
	pathMemo := newTouchedPathMemo(dir, cwd)
	checkedTouched := 0
	for i := 0; i < len(ranked) && i < 20 && checkedTouched < 5; i++ {
		s0 := ranked[i]
		if (skip != nil && skip[s0.ID]) || s0.Kind == "cron" || !pol.Allows(policy.ActivationAuto, s0.Project) {
			continue
		}
		if len(projNames) > 0 && !slices.Contains(projNames, s0.Project) {
			continue
		}
		m0, s0Count := 0, 0
		if i < len(matched) {
			m0 = matched[i]
		}
		if i < len(strong) {
			s0Count = strong[i]
		}
		if asked != "" && len(qWords) == 0 && (i >= 2 || (s0Count < 2 && m0 < 3)) {
			continue
		}
		allowTwoTermLeaf := i == 0 && m0 >= 2 && s0Count == 0 && len(qWords) > 0
		if m0 < 2 || (!allowTwoTermLeaf && s0Count < 1 && m0 < 3) {
			continue
		}
		softBM25 := s0Count < 2 && m0 < 3
		if softBM25 && i >= 3 {
			continue
		}
		meta0, ok0 := sessionMetaForTouched(dir, s0)
		if !ok0 || len(meta0.Touched) == 0 {
			continue
		}
		touched0, okT := filterAndRankTouchedTargetsWithDFMemo(cwd, &symIdx, &byRel, qWords, fileSessionDF, meta0.Touched, 36, pathMemo)
		if !okT || (softBM25 && (len(meta0.Touched) > 6 || len(touched0) > 4)) {
			continue
		}
		if allowTwoTermLeaf {
			hookEnsureRepoFileByRel(dir, cwd, qWords, &symIdx, &byRel)
			if !allowTwoTermLeafMatch(qWords, touched0, fileSessionDF, byRel, hubFileCap) {
				continue
			}
		}
		if softBM25 && len(fileSessionDF) > 0 {
			if !hasNonHubTarget(touched0, fileSessionDF, hubFileCap) {
				continue
			}
			hookEnsureRepoFileByRel(dir, cwd, qWords, &symIdx, &byRel)
			if fileSessionDF[touched0[0]] < 2 && !fileMatchesQueryWords(byRel, touched0[0], qWords) {
				continue
			}
		}
		checkedTouched++
		touched0 = preferNonHubTargets(touched0, byRel, qWords, fileSessionDF, hubFileCap)
		line, extraToks := formatLocalizedTargetsLineForSeen(dir, cwd, "files edited in related session: ", touched0[:min(3, len(touched0))], seen, skip)
		if line == "" {
			continue
		}
		tok := "prompt:rc:" + shortHash(line)
		if seen == nil || (!seen[tok] && !hasAnySeen(seen, extraToks, "prompt:lt:")) {
			return line, tok
		}
	}
	return "", ""
}

func resolveRepoTouchedTargetsMemo(cwd string, touched []string, memo *touchedPathMemo) []string {
	cwdRepo := sources.RepoRoot(cwd)
	if safeScanRoot(cwd) == "" || cwdRepo == "" {
		return nil
	}
	cleanCWDRepo := filepath.Clean(cwdRepo)
	var primary, tests []string
	seen := map[string]bool{}
	for _, raw := range touched {
		var rel string
		if memo != nil {
			if cached, ok := memo.orient[raw]; ok {
				rel = cached
			} else {
				if memo.orienter != nil {
					rel = memo.orienter.orient(raw)
				} else {
					rel = orientPath(raw, cwd)
				}
				if memo.orient == nil {
					memo.orient = make(map[string]string, 32)
				}
				memo.orient[raw] = rel
			}
		} else {
			rel = orientPath(raw, cwd)
		}
		if rel == "" || filepath.IsAbs(rel) || strings.HasPrefix(rel, "..") {
			continue
		}
		rel = filepath.ToSlash(rel)
		if seen[rel] {
			continue
		}
		base := filepath.Base(rel)
		if strings.HasPrefix(base, ".") {
			continue
		}
		abs := filepath.Join(cwd, filepath.FromSlash(rel))
		if fileRepo := sources.RepoRoot(filepath.Dir(abs)); fileRepo != "" && filepath.Clean(fileRepo) != cleanCWDRepo {
			continue
		}
		var exists bool
		if memo != nil {
			if cached, ok := memo.exists[abs]; ok {
				exists = cached
			} else {
				exists = fileThere(abs)
				if memo.exists == nil {
					memo.exists = make(map[string]bool, 32)
				}
				memo.exists[abs] = exists
			}
		} else {
			exists = fileThere(abs)
		}
		if !exists {
			continue
		}
		seen[rel] = true
		if isLocalizableSourcePath(abs, base) {
			primary = append(primary, rel)
		} else if isTestFilePath(abs) {
			tests = append(tests, rel)
		}
	}
	if len(primary) > 0 {
		return primary
	}
	return tests
}

func localizedLineTokens(cwd, line string) []string {
	line = strings.TrimSpace(line)
	if line == "" {
		return nil
	}
	var toks []string
	head := line
	if i := strings.Index(line, " — "); i >= 0 {
		head = line[:i]
	}
	toks = append(toks, "prompt:lt:"+shortHash(head))
	if fact := dedupeFact(line); fact != line {
		toks = append(toks, "tool:"+shortHash(fact))
		if toolHasSubstantiveLabel(line) {
			if _, targets, ok := strings.Cut(head, ": "); ok {
				first := strings.TrimSpace(strings.Split(targets, ",")[0])
				if first != "" {
					toks = append(toks, fileDecisionSeenToken(normalizeFileGateKey(cwd, first), line))
				}
			}
		}
	}
	return toks
}

func formatLocalizedTargetsLine(dir, cwd, prefix string, targets []string, skip map[string]bool) string {
	line, _ := formatLocalizedTargetsLineForSeen(dir, cwd, prefix, targets, nil, skip)
	return line
}

func formatLocalizedTargetsLineForSeen(dir, cwd, prefix string, targets []string, seen, skip map[string]bool) (string, []string) {
	if len(targets) == 0 {
		return "", nil
	}
	safePaths := make([]string, 0, len(targets))
	for _, rel := range targets {
		safePaths = append(safePaths, search.SafePath(rel))
	}
	head := prefix + strings.Join(safePaths, ", ")
	ltTok := "prompt:lt:" + shortHash(head)
	primary := targets[0]
	inScope := scopedFileSessionsForPrompt(dir, cwd, primary, skip)
	dec := turn0FileGuardrail(dir, cwd, primary, inScope, skip)
	var toks []string
	toks = append(toks, ltTok)
	if dec != "" {
		fileDecTok := fileDecisionSeenToken(normalizeFileGateKey(cwd, primary), dec)
		toolTok := "tool:" + shortHash(dedupeFact(dec))
		if seen != nil && (seen[fileDecTok] || seen[toolTok]) {
			dec = ""
		} else {
			toks = append(toks, fileDecTok, toolTok)
		}
	}
	var co string
	if len(targets) == 1 {
		co = fileHookCoChangeLineIn(cwd, primary, inScope)
	}
	ran := fileHookRanLineFor(dir, primary, inScope)
	if ran == "" {
		_, fileSyms := fileHookSymbols(cwd, primary, "")
		ran = siblingTestLineFor(cwd, primary, fileSyms)
	}
	if dec == "" && co == "" && ran == "" {
		return head, toks
	}
	if assembled := assembleFileHookLine(head, dec, co, ran); assembled != "" {
		return assembled, toks
	}
	return head, toks
}

func scopedFileSessionsForPrompt(dir, cwd, rel string, skip map[string]bool) []index.SessionMeta {
	if dir == "" || !planIndexReady(dir) {
		return nil
	}
	pol := policy.Load()
	projects := hookProjectCandidates(dir, cwd)
	var inScope []index.SessionMeta
	for _, meta := range index.FileSessions(dir, rel) {
		if skip != nil && skip[meta.ID] {
			continue
		}
		if !pol.Allows(policy.ActivationAuto, meta.Project) {
			continue
		}
		if !fileMetaInScope(meta, rel, nil) && !fileMetaInScope(meta, rel, projects) {
			continue
		}
		inScope = append(inScope, meta)
	}
	return inScope
}

func appendUniqueRel(list []string, items ...string) []string {
	for _, it := range items {
		if it != "" && !slices.Contains(list, it) {
			list = append(list, it)
		}
	}
	return list
}
