package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/cjkfold"
	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/utf8cut"
)

const (
	untouchedGaveUpMemoMax = 16
	reversalCandMemoMax    = 4096
	tailDecisionMemoMax    = 2048
)

type reversalCandidate struct {
	clean   string
	low     string
	clipped string
}

type untouchedGiveUpTurnEntry struct {
	meta       index.SessionMeta
	key        string
	at         time.Time
	candidates []reversalCandidate
}

type tailDecisionEntry struct {
	ok      bool
	session model.Session
	lines   []string
}

var (
	untouchedGaveUpMemoMu sync.Mutex
	untouchedGaveUpMemo   = map[string][]index.SessionMeta{}

	untouchedGiveUpTurnsMemoMu sync.Mutex
	untouchedGiveUpTurnsMemo   = map[string][]untouchedGiveUpTurnEntry{}

	reversalCandMemoMu sync.Mutex
	reversalCandMemo   = map[[32]byte][]reversalCandidate{}

	tailDecisionMemoMu sync.Mutex
	tailDecisionMemo   = map[string]tailDecisionEntry{}
)

func clearUntouchedGiveUpMemos() {
	untouchedGaveUpMemoMu.Lock()
	clear(untouchedGaveUpMemo)
	untouchedGaveUpMemoMu.Unlock()
	untouchedGiveUpTurnsMemoMu.Lock()
	clear(untouchedGiveUpTurnsMemo)
	untouchedGiveUpTurnsMemoMu.Unlock()
}

func untouchedGaveUpMetas(dir string) []index.SessionMeta {
	if dir == "" {
		return nil
	}
	storeStamp := index.ExperienceStoreStamp(dir)
	if storeStamp == "" {
		storeStamp = fileStatStamp(filepath.Join(dir, "manifest.gob"))
	}
	key := dir + "\x00" + storeStamp
	untouchedGaveUpMemoMu.Lock()
	if cached, ok := untouchedGaveUpMemo[key]; ok {
		untouchedGaveUpMemoMu.Unlock()
		return cached
	}
	untouchedGaveUpMemoMu.Unlock()

	allMetas, err := index.AllMetaShared(dir)
	if err != nil {
		return nil
	}
	var untouched []index.SessionMeta
	for _, meta := range allMetas {
		if meta.GaveUp && len(meta.Touched) == 0 {
			untouched = append(untouched, meta)
		}
	}

	untouchedGaveUpMemoMu.Lock()
	if len(untouchedGaveUpMemo) >= untouchedGaveUpMemoMax {
		clear(untouchedGaveUpMemo)
	}
	untouchedGaveUpMemo[key] = untouched
	untouchedGaveUpMemoMu.Unlock()
	return untouched
}

func reversalCandidatesForText(text string) []reversalCandidate {
	sum := sha256.Sum256([]byte(text))
	reversalCandMemoMu.Lock()
	if cached, ok := reversalCandMemo[sum]; ok {
		reversalCandMemoMu.Unlock()
		return cached
	}
	reversalCandMemoMu.Unlock()

	var cands []reversalCandidate
	for _, l := range index.GiveUpExcerpts(text) {
		clean := cleanRepoCandidateLine(l)
		if clean == "" || len([]rune(clean)) < 35 || !usableReversalLine(clean) || isEphemeralCompletionReport(clean) || !hasReversalRationale(clean) {
			continue
		}
		clipped := clipReversalDecision(clean, toolHookDecisionBudget)
		if clipped == "" {
			continue
		}
		cands = append(cands, reversalCandidate{clean: clean, low: strings.ToLower(clean), clipped: clipped})
	}

	reversalCandMemoMu.Lock()
	if len(reversalCandMemo) >= reversalCandMemoMax {
		clear(reversalCandMemo)
	}
	reversalCandMemo[sum] = cands
	reversalCandMemoMu.Unlock()
	return cands
}

const giveUpCacheVersion = 1

type giveUpDiskCand struct {
	Clean   string `json:"c"`
	Low     string `json:"l"`
	Clipped string `json:"p"`
}

type giveUpDiskEntry struct {
	Meta       index.SessionMeta `json:"m"`
	Key        string            `json:"k"`
	At         time.Time         `json:"a"`
	Candidates []giveUpDiskCand  `json:"d"`
}

type giveUpDiskCache struct {
	Version int               `json:"v"`
	Stamp   string            `json:"s"`
	Entries []giveUpDiskEntry `json:"e,omitempty"`
}

func normalizeGiveUpProjects(projects []string) []string {
	if len(projects) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(projects))
	out := make([]string, 0, len(projects))
	for _, p := range projects {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

func giveUpCachePath(dir string, normProjects []string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.Join(normProjects, "\x00")))
	return fmt.Sprintf("%s.hookcache-giveup-%08x", dir, h.Sum32())
}

func encodeGiveUpDiskCache(stamp string, entries []untouchedGiveUpTurnEntry) ([]byte, error) {
	dc := giveUpDiskCache{
		Version: giveUpCacheVersion,
		Stamp:   stamp,
		Entries: make([]giveUpDiskEntry, 0, len(entries)),
	}
	for _, e := range entries {
		cands := make([]giveUpDiskCand, len(e.candidates))
		for i, c := range e.candidates {
			cands[i] = giveUpDiskCand{Clean: c.clean, Low: c.low, Clipped: c.clipped}
		}
		dc.Entries = append(dc.Entries, giveUpDiskEntry{
			Meta:       e.meta,
			Key:        e.key,
			At:         e.at,
			Candidates: cands,
		})
	}
	return json.Marshal(dc)
}

func decodeGiveUpDiskCache(raw []byte, stamp string) ([]untouchedGiveUpTurnEntry, bool) {
	var dc giveUpDiskCache
	if json.Unmarshal(raw, &dc) != nil || dc.Version != giveUpCacheVersion || dc.Stamp != stamp {
		return nil, false
	}
	if len(dc.Entries) == 0 {
		return nil, true
	}
	out := make([]untouchedGiveUpTurnEntry, len(dc.Entries))
	for i, e := range dc.Entries {
		cands := make([]reversalCandidate, len(e.Candidates))
		for j, c := range e.Candidates {
			cands[j] = reversalCandidate{clean: c.Clean, low: c.Low, clipped: c.Clipped}
		}
		out[i] = untouchedGiveUpTurnEntry{
			meta:       e.Meta,
			key:        e.Key,
			at:         e.At,
			candidates: cands,
		}
	}
	return out, true
}

func untouchedGiveUpTurns(dir, _ string, names []string, pol policy.Policy) []untouchedGiveUpTurnEntry {
	return untouchedGiveUpTurnsForProjects(dir, pol, names)
}

func untouchedGiveUpTurnsForProjects(dir string, pol policy.Policy, projects []string) []untouchedGiveUpTurnEntry {
	if dir == "" {
		return nil
	}
	normProjects := normalizeGiveUpProjects(projects)
	if len(normProjects) == 0 {
		return nil
	}
	preStoreStamp := index.ExperienceStoreStamp(dir)
	policyPath := policy.Path()
	stamp := dir + "\x00" +
		preStoreStamp + "\x00" +
		notesCacheStamp() + "\x00" +
		policyPath + "\x00" +
		fileStatStamp(policyPath) + "\x00" +
		pol.Describe(policy.ActivationAuto) + "\x00" +
		os.Getenv("DEJA_AUTORECALL_LOCAL_ONLY") + "\x00" +
		os.Getenv("DEJA_CLIENT_TOKEN") + "\x00" +
		activeClientForPolicy() + "\x00" +
		strings.Join(normProjects, "\x00")

	cachePath := giveUpCachePath(dir, normProjects)
	if preStoreStamp != "" {
		untouchedGiveUpTurnsMemoMu.Lock()
		if cached, ok := untouchedGiveUpTurnsMemo[stamp]; ok {
			untouchedGiveUpTurnsMemoMu.Unlock()
			return cached
		}
		untouchedGiveUpTurnsMemoMu.Unlock()

		if raw, err := os.ReadFile(cachePath); err == nil {
			if cached, ok := decodeGiveUpDiskCache(raw, stamp); ok {
				untouchedGiveUpTurnsMemoMu.Lock()
				if len(untouchedGiveUpTurnsMemo) >= untouchedGaveUpMemoMax {
					clear(untouchedGiveUpTurnsMemo)
				}
				untouchedGiveUpTurnsMemo[stamp] = cached
				untouchedGiveUpTurnsMemoMu.Unlock()
				return cached
			}
		}
	}

	entries := collectUntouchedGiveUpTurnEntries(dir, pol, normProjects, untouchedGaveUpMetas(dir))

	postStoreStamp := index.ExperienceStoreStamp(dir)
	if preStoreStamp != "" && postStoreStamp == preStoreStamp {
		untouchedGiveUpTurnsMemoMu.Lock()
		if len(untouchedGiveUpTurnsMemo) >= untouchedGaveUpMemoMax {
			clear(untouchedGiveUpTurnsMemo)
		}
		untouchedGiveUpTurnsMemo[stamp] = entries
		untouchedGiveUpTurnsMemoMu.Unlock()
		if !inReadOnlyEval() {
			if b, err := encodeGiveUpDiskCache(stamp, entries); err == nil {
				_ = atomicfile.Write(cachePath, b, 0o600)
			}
		}
	}
	return entries
}

func collectUntouchedGiveUpTurnEntries(dir string, pol policy.Policy, normProjects []string, untouched []index.SessionMeta) []untouchedGiveUpTurnEntry {
	if len(untouched) == 0 {
		return nil
	}
	r := newLifecycleResolver(dir)
	gaveKeys := make(map[string]bool, len(untouched))
	metaByKey := make(map[string]index.SessionMeta, len(untouched))
	metaAt := make(map[string]time.Time, len(untouched))
	for _, meta := range untouched {
		if !pol.Allows(policy.ActivationAuto, meta.Project) || !fileMetaInScope(meta, "", normProjects) {
			continue
		}
		if state, _, _, ok := r.resolve(metaSession(meta)); ok && state == model.LifecycleAccepted {
			continue
		}
		k := meta.Key()
		if !gaveKeys[k] {
			gaveKeys[k] = true
			metaByKey[k] = meta
			metaAt[k] = meta.Updated
		}
	}
	if len(gaveKeys) == 0 {
		return nil
	}
	turns, err := index.GiveUpRecordsForKeys(dir, gaveKeys)
	if err != nil || len(turns) == 0 {
		return nil
	}
	// Order records newest-session-first, and within a session newest-turn-first.
	slices.SortStableFunc(turns, func(a, b index.Record) int {
		at, bt := a.Time, b.Time
		if at.IsZero() {
			at = metaAt[a.Key]
		}
		if bt.IsZero() {
			bt = metaAt[b.Key]
		}
		return bt.Compare(at)
	})
	entries := make([]untouchedGiveUpTurnEntry, 0, len(turns))
	for _, turn := range turns {
		cands := reversalCandidatesForText(turn.Text)
		if len(cands) == 0 {
			continue
		}
		at := turn.Time
		if at.IsZero() {
			at = metaAt[turn.Key]
		}
		entries = append(entries, untouchedGiveUpTurnEntry{
			meta:       metaByKey[turn.Key],
			key:        turn.Key,
			at:         at,
			candidates: cands,
		})
	}
	return entries
}

func loadTailDecisionEntry(dir, tailStamp string, meta index.SessionMeta) (tailDecisionEntry, bool) {
	key := dir + "\x00" + tailStamp + "\x00" + meta.Key()
	tailDecisionMemoMu.Lock()
	if cached, ok := tailDecisionMemo[key]; ok {
		tailDecisionMemoMu.Unlock()
		return cached, true
	}
	tailDecisionMemoMu.Unlock()

	// Bound the work inside a hook the agent is blocked on: a marathon
	// session's whole history is not worth scanning for one line, and a
	// decision states itself near the end anyway.
	s, ok, err := index.FindTailByIdentity(dir, meta.Harness, meta.ID, toolHookMsgTail)
	if err != nil {
		return tailDecisionEntry{}, false
	}
	entry := tailDecisionEntry{ok: ok}
	if ok {
		for _, c := range digest.Conclusions(s, toolHookDecisionBudget*4, 6) {
			line := trimTrailingFragment(search.SafeText(strings.TrimSpace(c)))
			if line == "" || !digest.CarriesDecision(line) {
				continue
			}
			if len([]rune(line)) >= 45 && !usableRepoCandidateLine(line) {
				continue
			}
			if isEphemeralCompletionReport(line) {
				continue
			}
			entry.lines = append(entry.lines, line)
		}
		s.Messages = nil
		s.Touched = nil
		entry.session = s
	}

	tailDecisionMemoMu.Lock()
	if len(tailDecisionMemo) >= tailDecisionMemoMax {
		clear(tailDecisionMemo)
	}
	tailDecisionMemo[key] = entry
	tailDecisionMemoMu.Unlock()
	return entry, true
}

// fileDecisionLineWithSymbols returns the single most relevant prior decision recorded
// about this file, or "" if none can be extracted. It reads the newest in-scope
// sessions (bounded, newest first) and takes the first that yields a conclusion
// and was not later taken back — the same decision-carrying line the SessionStart
// digest surfaces, but delivered at the moment the file is about to change.
func fileDecisionLineWithSymbolsAndTime(
	dir, path string,
	editSymbols, fileSymbols []string,
	metas []index.SessionMeta,
) (string, time.Time) {
	sort.Slice(metas, func(i, j int) bool { return metas[i].Updated.After(metas[j].Updated) })
	r := newLifecycleResolver(dir)
	var tailStamp string
	if path != "" {
		tailStamp = fileStatStamp(filepath.Join(dir, "manifest.gob")) + "|" + fileStatStamp(filepath.Join(dir, "records.bin"))
	}
	var fallback string
	var fallbackAt time.Time
	for i, meta := range metas {
		if i >= toolHookDecisionScan {
			break
		}
		if !decisionUsable(metaSession(meta), r) {
			continue
		}
		if path == "" {
			s, ok, err := index.FindTailByIdentity(dir, meta.Harness, meta.ID, toolHookMsgTail)
			if err != nil || !ok || !decisionUsable(s, r) {
				continue
			}
			if cs := digest.Conclusions(s, toolHookDecisionBudget, 1); len(cs) > 0 {
				return trimTrailingFragment(search.SafeText(strings.TrimSpace(cs[0]))), meta.Updated
			}
			continue
		}
		entry, ok := loadTailDecisionEntry(dir, tailStamp, meta)
		if !ok || !entry.ok || !decisionUsable(entry.session, r) {
			continue
		}
		for _, line := range entry.lines {
			if len(editSymbols) > 0 && mentionsAnySymbol(editSymbols, line) {
				return line, meta.Updated
			}
			if fallback == "" && (mentionsFile(path, line) || mentionsAnySymbol(fileSymbols, line)) {
				fallback = line
				fallbackAt = meta.Updated
				if len(editSymbols) == 0 {
					return line, meta.Updated
				}
			}
		}
	}
	if fallback != "" || path == "" {
		return fallback, fallbackAt
	}
	return fileEpisodeDecisionLine(dir, path, editSymbols, fileSymbols, metas, r)
}

// fileEpisodeDecisionLine looks up recent spoken assistant turns that directly
// mention this file's stem or specific symbols via the bucket posting list.
// In long multi-file sessions, a decision about an edited file sits at the
// episode where the file was changed rather than in the session's final tail.
func fileEpisodeDecisionLine(dir, path string, editSymbols, fileSymbols []string, metas []index.SessionMeta, r *lifecycleResolver) (string, time.Time) {
	allowedKeys := make(map[string]bool, len(metas))
	metaByKey := make(map[string]time.Time, len(metas))
	for _, meta := range metas {
		if decisionUsable(metaSession(meta), r) {
			k := meta.Key()
			allowedKeys[k] = true
			metaByKey[k] = meta.Updated
		}
	}
	if len(allowedKeys) == 0 {
		return "", time.Time{}
	}
	var lookupTerms []string
	seenTerm := map[string]bool{}
	addTerm := func(s string) {
		low := strings.ToLower(strings.TrimSpace(s))
		if len(low) < 4 || seenTerm[low] || isGenericFileStemPart(low) || isCommonKeyword(low) {
			return
		}
		seenTerm[low] = true
		lookupTerms = append(lookupTerms, low)
	}
	stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	addTerm(stem)
	for _, part := range strings.FieldsFunc(stem, func(ch rune) bool { return ch == '_' || ch == '-' || ch == '.' }) {
		addTerm(part)
	}
	for _, sym := range editSymbols {
		if len(sym) >= 6 && hasMixedCaseOrUnderscore(sym) {
			addTerm(sym)
			if len(lookupTerms) >= 5 {
				break
			}
		}
	}
	for _, sym := range fileSymbols {
		if len(lookupTerms) >= 8 {
			break
		}
		if len(sym) >= 6 && hasMixedCaseOrUnderscore(sym) {
			addTerm(sym)
		}
	}
	if len(lookupTerms) == 0 {
		return "", time.Time{}
	}
	turns, err := index.RecentSpokenAssistantTurnsForTerms(dir, lookupTerms, allowedKeys, 32)
	if err != nil || len(turns) == 0 {
		return "", time.Time{}
	}
	var fallback string
	var fallbackAt time.Time
	for _, turn := range turns {
		if !mentionsFile(path, turn.Text) && !mentionsSpecificSymbol(fileSymbols, turn.Text) && !mentionsAnySymbol(editSymbols, turn.Text) {
			continue
		}
		if line := extractEpisodeDecisionFromTurn(turn.Text, path, editSymbols, fileSymbols); line != "" {
			at := turn.Time
			if at.IsZero() {
				at = metaByKey[turn.Key]
			}
			if len(editSymbols) > 0 && mentionsAnySymbol(editSymbols, line) {
				return line, at
			}
			if fallback == "" {
				fallback = line
				fallbackAt = at
				if len(editSymbols) == 0 {
					return fallback, fallbackAt
				}
			}
		}
	}
	return fallback, fallbackAt
}

func extractEpisodeDecisionFromTurn(turnText, path string, editSymbols, fileSymbols []string) string {
	var fallback string
	s := model.Session{Messages: []model.Message{{Role: "assistant", Text: turnText}}}
	candidates := digest.Conclusions(s, toolHookDecisionBudget*4, 6)
	for rawLine := range strings.SplitSeq(turnText, "\n") {
		candidates = append(candidates, rawLine)
	}
	for _, c := range candidates {
		line := cleanRepoCandidateLine(strings.TrimSpace(c))
		line = trimTrailingFragment(search.SafeText(strings.TrimSpace(line)))
		if line == "" || len([]rune(line)) < 35 || !digest.CarriesDecision(line) {
			continue
		}
		if len([]rune(line)) >= 45 && !usableRepoCandidateLine(line) {
			continue
		}
		if isEphemeralCompletionReport(line) {
			continue
		}
		if len(editSymbols) > 0 && mentionsAnySymbol(editSymbols, line) {
			return trimTrailingFragment(search.SafeText(clipDecision(line, toolHookDecisionBudget)))
		}
		if fallback == "" && (mentionsFile(path, line) || mentionsSpecificSymbol(fileSymbols, line)) {
			fallback = trimTrailingFragment(search.SafeText(clipDecision(line, toolHookDecisionBudget)))
		}
	}
	return fallback
}

func isEphemeralCompletionReport(s string) bool {
	trimmed := strings.TrimSpace(s)
	if isEphemeralStatusOrRolloutLine(trimmed) {
		return true
	}
	low := strings.ToLower(trimmed)
	for _, p := range []string{
		"i fixed the ", "i fixed all ", "i fixed every ", "i fixed ",
		"i added a ", "i updated ", "i removed ", "tests: ",
		"the first ci run failed", "current audit:", "task: ",
		"the fix is in:", "заодно поправил ", "я исправил ",
		"the command failed because gemini cli did not clone",
		"perfect! i've ", "perfect! i have ", "excellent! i've ", "excellent! i have ",
		"great! i've ", "great! i have ", "i've successfully ", "i have successfully ",
		"i successfully ", "here's what ", "here is what ",
		"let me create a summary", "let me summarize",
		"i have fixed ", "successfully fixed ", "all tests pass",
		"`#", "#",
	} {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	for _, sub := range []string{
		"ci checks pass", "non-windows checks pass", "pr is open",
		"in worktree `.claude/worktrees/", "in worktree .claude/worktrees/",
		"ci is green, not merged", "(merged)", "(closed)",
	} {
		if strings.Contains(low, sub) {
			return true
		}
	}
	return lacksProseWordsOutsideCode(trimmed)
}

func lacksProseWordsOutsideCode(s string) bool {
	var out strings.Builder
	inTick := false
	cjkContentRunes := 0
	for _, r := range s {
		if r == '`' {
			inTick = !inTick
			out.WriteByte(' ')
			continue
		}
		if !inTick {
			out.WriteRune(r)
			if cjkfold.Unspaced(r) && !unicode.In(r, unicode.Hiragana) {
				cjkContentRunes++
			}
		}
	}
	if cjkContentRunes >= 6 {
		return false
	}
	proseWords := 0
	for w := range strings.FieldsSeq(out.String()) {
		w = strings.Trim(w, ".,:;!?()[]{}\"'—-")
		if len([]rune(w)) >= 2 {
			hasLetter := false
			for _, r := range w {
				if unicode.IsLetter(r) {
					hasLetter = true
					break
				}
			}
			if hasLetter {
				proseWords++
			}
		}
	}
	return proseWords < 3
}

// fileReversalLineFor extracts a concrete reverted-approach warning for path
// from in-scope sessions marked GaveUp. Unlike positive decisions (which
// decisionUsable drops on GaveUp so a reverted choice is never presented as
// standing), a line that explicitly names this file or one of its specific
// symbols and states why an approach was backed out warns the agent against
// repeating the dead end.
func hasGaveUpMeta(metas []index.SessionMeta) bool {
	for _, meta := range metas {
		if meta.GaveUp {
			return true
		}
	}
	return false
}

type explicitFilePathMatcher struct {
	lowRel      string
	hasSlash    bool
	fullBase    string
	hasFullBase bool
}

func newExplicitFilePathMatcher(cwd, path string) explicitFilePathMatcher {
	slashPath := strings.TrimPrefix(filepath.ToSlash(path), "./")
	if cwd != "" && filepath.IsAbs(path) {
		if rel, err := filepath.Rel(cwd, path); err == nil && !strings.HasPrefix(rel, "..") {
			slashPath = filepath.ToSlash(rel)
		}
	}
	lowRel := strings.ToLower(slashPath)
	fullBase := strings.ToLower(filepath.Base(slashPath))
	return explicitFilePathMatcher{
		lowRel:      lowRel,
		hasSlash:    strings.ContainsRune(lowRel, '/'),
		fullBase:    fullBase,
		hasFullBase: len(fullBase) >= 10 && strings.ContainsRune(fullBase, '.') && !strings.HasSuffix(fullBase, "_test.go"),
	}
}

func (m explicitFilePathMatcher) canMatch() bool {
	return m.hasSlash || m.hasFullBase
}

func (m explicitFilePathMatcher) matchesLow(low string) bool {
	if m.hasSlash && strings.Contains(low, m.lowRel) {
		return true
	}
	if m.hasFullBase && strings.Contains(low, m.fullBase) && !strings.Contains(low, m.fullBase+":") {
		return true
	}
	return false
}

func distinctiveReversalSymbols(symbols []string) []string {
	if len(symbols) == 0 {
		return nil
	}
	var distinctive []string
	for _, sym := range symbols {
		s := strings.TrimSpace(sym)
		if len(s) >= 16 && hasMixedCaseOrUnderscore(s) {
			distinctive = append(distinctive, s)
		}
	}
	return distinctive
}

func fileReversalLineForWithTime(
	dir, cwd, path string,
	editSymbols, fileSymbols []string,
	metas []index.SessionMeta,
	projects func() []string,
	pol policy.Policy,
	self func(index.SessionMeta, string) bool,
) (string, time.Time) {
	if path == "" {
		return "", time.Time{}
	}
	if !hasGaveUpMeta(metas) {
		if projects == nil {
			return "", time.Time{}
		}
		names := projects()
		if len(names) == 0 {
			return "", time.Time{}
		}
		pathMatch := newExplicitFilePathMatcher(cwd, path)
		distinctiveFileSyms := distinctiveReversalSymbols(fileSymbols)
		distinctiveEditSyms := distinctiveReversalSymbols(editSymbols)
		if !pathMatch.canMatch() && len(distinctiveFileSyms) == 0 && len(distinctiveEditSyms) == 0 {
			return "", time.Time{}
		}
		entries := untouchedGiveUpTurnsForProjects(dir, pol, names)
		if len(entries) == 0 {
			return "", time.Time{}
		}
		sessionAllowed := map[string]bool{}
		var fallback string
		var fallbackAt time.Time
		for _, entry := range entries {
			allowed, seen := sessionAllowed[entry.key]
			if !seen {
				allowed = pol.Allows(policy.ActivationAuto, entry.meta.Project) &&
					fileMetaInScope(entry.meta, path, names) &&
					(self == nil || !self(entry.meta, path))
				sessionAllowed[entry.key] = allowed
			}
			if !allowed {
				continue
			}
			for _, cand := range entry.candidates {
				if !pathMatch.matchesLow(cand.low) &&
					!mentionsAnySymbol(distinctiveFileSyms, cand.clean) &&
					!mentionsAnySymbol(distinctiveEditSyms, cand.clean) {
					continue
				}
				if len(editSymbols) > 0 && mentionsAnySymbol(editSymbols, cand.clean) {
					return cand.clipped, entry.at
				}
				if fallback == "" {
					fallback = cand.clipped
					fallbackAt = entry.at
				}
			}
		}
		return fallback, fallbackAt
	}
	sorted := slices.Clone(metas)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Updated.After(sorted[j].Updated) })
	var r *lifecycleResolver
	resolver := func() *lifecycleResolver {
		if r == nil {
			r = newLifecycleResolver(dir)
		}
		return r
	}
	gaveKeys := map[string]bool{}
	touchedKey := map[string]bool{}
	metaAt := map[string]time.Time{}
	for _, meta := range sorted {
		if !meta.GaveUp {
			continue
		}
		if state, _, _, ok := resolver().resolve(metaSession(meta)); ok && state == model.LifecycleAccepted {
			continue
		}
		k := meta.Key()
		gaveKeys[k] = true
		touchedKey[k] = true
		metaAt[k] = meta.Updated
	}
	collectUntouchedProjectGiveUpKeys(dir, path, projects, pol, self, resolver, gaveKeys, metaAt)
	if len(gaveKeys) == 0 {
		return "", time.Time{}
	}
	turns, err := index.GiveUpRecordsForKeys(dir, gaveKeys)
	if err != nil || len(turns) == 0 {
		return "", time.Time{}
	}
	// Order records newest-session-first, and within a session newest-turn-first.
	slices.SortStableFunc(turns, func(a, b index.Record) int {
		at, bt := a.Time, b.Time
		if at.IsZero() {
			at = metaAt[a.Key]
		}
		if bt.IsZero() {
			bt = metaAt[b.Key]
		}
		return bt.Compare(at)
	})
	var fallback string
	var fallbackAt time.Time
	for _, turn := range turns {
		isTouched := touchedKey[turn.Key]
		for _, cand := range reversalCandidatesForText(turn.Text) {
			if isTouched {
				if !mentionsFileStrictForReversal(path, cand.clean) && !mentionsSpecificSymbol(fileSymbols, cand.clean) && !mentionsSpecificSymbol(editSymbols, cand.clean) {
					continue
				}
			} else if !mentionsExplicitFilePathForReversal(cwd, path, cand.clean) && !mentionsDistinctiveSymbolForReversal(fileSymbols, cand.clean) && !mentionsDistinctiveSymbolForReversal(editSymbols, cand.clean) {
				continue
			}
			at := turn.Time
			if at.IsZero() {
				at = metaAt[turn.Key]
			}
			if len(editSymbols) > 0 && mentionsAnySymbol(editSymbols, cand.clean) {
				return cand.clipped, at
			}
			if fallback == "" {
				fallback = cand.clipped
				fallbackAt = at
			}
		}
	}
	return fallback, fallbackAt
}

func mentionsExplicitFilePathForReversal(cwd, path, text string) bool {
	return newExplicitFilePathMatcher(cwd, path).matchesLow(strings.ToLower(text))
}

func collectUntouchedProjectGiveUpKeys(
	dir, path string,
	projects func() []string,
	pol policy.Policy,
	self func(index.SessionMeta, string) bool,
	resolver func() *lifecycleResolver,
	gaveKeys map[string]bool,
	metaAt map[string]time.Time,
) {
	if projects == nil {
		return
	}
	names := projects()
	if len(names) == 0 {
		return
	}
	for _, meta := range untouchedGaveUpMetas(dir) {
		if !pol.Allows(policy.ActivationAuto, meta.Project) || !fileMetaInScope(meta, path, names) {
			continue
		}
		if self != nil && self(meta, path) {
			continue
		}
		if state, _, _, ok := resolver().resolve(metaSession(meta)); ok && state == model.LifecycleAccepted {
			continue
		}
		k := meta.Key()
		if !gaveKeys[k] {
			gaveKeys[k] = true
			metaAt[k] = meta.Updated
		}
	}
}

func mentionsDistinctiveSymbolForReversal(symbols []string, text string) bool {
	if len(symbols) == 0 || text == "" {
		return false
	}
	return mentionsAnySymbol(distinctiveReversalSymbols(symbols), text)
}

func clipReversalDecision(clean string, budget int) string {
	trimmed := strings.TrimSpace(clean)
	for _, pfx := range []string{"Confirmed: ", "confirmed: "} {
		if strings.HasPrefix(trimmed, pfx) {
			trimmed = strings.TrimSpace(trimmed[len(pfx):])
			break
		}
	}
	clipped := trimTrailingFragment(search.SafeText(clipDecision(trimmed, budget)))
	if clipped == "" {
		return ""
	}
	if _, ok := index.GiveUpLine(clipped); ok {
		return clipped
	}
	// Right-side truncation cut off the reversal clause in the second sentence;
	// keep the tail up to budget starting at a clean word/clause boundary.
	if len(trimmed) > budget {
		tailWin := utf8cut.TailBytes(trimmed, budget)
		if sp := strings.IndexAny(tailWin, " ;—"); sp > 0 && sp+1 < len(tailWin) {
			tail := strings.TrimLeft(tailWin[sp+1:], " —;-")
			if cand := trimTrailingFragment(search.SafeText(tail)); cand != "" {
				if _, ok := index.GiveUpLine(cand); ok {
					return cand
				}
			}
		}
	}
	return clipped
}

// mentionsFileStrictForReversal matches explicit basename or non-generic file
// stem tokens (>=5 chars) without falling back to the parent directory name,
// so a rollback remark about a package ("search", "index") never fans out onto
// unrelated sibling files in that package.
func mentionsFileStrictForReversal(path, text string) bool {
	low := strings.ToLower(text)
	fullBase := strings.ToLower(filepath.Base(path))
	if len(fullBase) >= 5 && strings.ContainsRune(fullBase, '.') && strings.Contains(low, fullBase) {
		return true
	}
	if hasGenericBasename(path) {
		return false
	}
	base := fullBase
	if i := strings.LastIndex(base, "."); i > 0 {
		base = base[:i]
	}
	if len(base) >= 5 && !isGenericFileStemPart(base) && containsIdentifierWord(low, base) {
		return true
	}
	for _, w := range strings.FieldsFunc(base, func(r rune) bool { return r == '_' || r == '-' || r == '.' }) {
		if len(w) < 5 || isGenericFileStemPart(w) {
			continue
		}
		if containsIdentifierWord(low, w) {
			return true
		}
		if strings.HasSuffix(w, "s") && len(w) >= 6 && containsIdentifierWord(low, strings.TrimSuffix(w, "s")) {
			return true
		}
	}
	return false
}

func usableReversalLine(line string) bool {
	low := strings.ToLower(strings.TrimSpace(line))
	for _, metaNoise := range []string{
		"hunk reverted",
		"fix reverted",
		"fix is reverted",
		"reverting the fix",
		"reverting the line",
		"reverted copy",
		"reverted tree",
		"reverted to commit",
		"reverted probes",
		"scratch copy",
		"scratchpad",
		"verified: with ",
		"verified with ",
		"would still be",
		"telling the agent",
		"tell the agent",
		"test is sound",
		"fail-before confirmed",
		"necessity confirmed",
		"expected-accept",
		"expected-reject",
		"notreports",
		"reverted_approach",
		"revertedlabel",
		"giveupline",
		"gaveup",
		"giveup.go:",
		"in session ",
	} {
		if strings.Contains(low, metaNoise) {
			return false
		}
	}
	// usableRepoCandidateLine drops bare status lines starting with "откатил ",
	// "откатил:", "откатил." for repo-wide standing rule mining. For dead-end
	// warnings, a first-person Russian rollback ("Откатил X, потому что Y") is
	// valid when hasReversalRationale confirms causal substance; validate the
	// body past that leading verb with usableRepoCandidateLine.
	check := line
	for _, pfx := range []string{"откатил ", "откатил:"} {
		if strings.HasPrefix(low, pfx) {
			check = "Мы " + line
			break
		}
	}
	return usableRepoCandidateLine(check)
}

// hasReversalRationale requires explicit causal or empirical outcome substance
// explaining why the approach was backed out, blocking bare git/status chatter
// ("reverted foo.go to origin/main", "откатил изменения в файле").
func hasReversalRationale(line string) bool {
	low := strings.ToLower(line)
	for _, marker := range []string{
		"because ", "since ", "as it ", "which ", "broke", "break", "deadlock",
		"corrupt", "worse", "regress", "contract", "cycle", "cyclic", "slower",
		"latency", "timeout", "race", "panic", "leak", "shadow", "cut ", "cuts ",
		"instead", "rather than", "fail", "wrong", "noise", "bloat", "duplicate",
		"torn read", "data loss",
		"потому что", "так как", "из-за", "поскольку", "лома", "слома",
		"хуже", "падает", "уронил", "просел", "не изменился", "не помогло",
		"замолкает", "не отдаются", "цикл", "привязало", "не срабатыва",
		"дублир", "шум", "гонк", "дедлок", "зависа", "контракт", "таймаут",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

// fileBreakageLineForSkipping mines FixPair.Edit entries for path in in-scope
// sessions to surface named tests or panics that previously broke here and
// required editing this file to repair.
func fileBreakageLineForSkipping(dir, cwd, path string, editSymbols []string, metas []index.SessionMeta, pol policy.Policy, skip map[string]bool) string {
	if path == "" || len(metas) == 0 || isTestFilePath(path) {
		return ""
	}
	if dir == "" {
		dir = index.DefaultDir()
	}
	inScopeKeys := make(map[string]bool, len(metas))
	for _, meta := range metas {
		inScopeKeys[meta.Key()] = true
	}
	root := sources.RepoRoot(cwd)
	if root == "" {
		root = cwd
	}
	pairs := index.ReadFixes(dir)
	if len(pairs) == 0 {
		return ""
	}
	var brokenTests []string
	seenTest := map[string]bool{}
	var bestTest, bestSym, bestWhy string
	bestRank := 0
	var panicLine, panicSym, panicWhy string
	here := hookProjectMatcher(cwd)
	for _, p := range pairs {
		if p.Edit == "" || p.Error == "" {
			continue
		}
		if skip != nil {
			if _, sid, ok := strings.Cut(p.Key, ":"); ok && skip[sid] {
				continue
			}
			if skip[p.Key] {
				continue
			}
		}
		if !inScopeKeys[p.Key] {
			if p.Project == "" || !pol.Allows(policy.ActivationAuto, p.Project) || !here(p.Project) {
				continue
			}
		}
		if !repoEntryHasFile(root, path, []string{p.Edit}) {
			continue
		}
		if pol.Ignored(p.Edit, p.Project) {
			continue
		}
		if tn := extractBrokenTestName(p.Error); tn != "" {
			if !seenTest[tn] {
				seenTest[tn] = true
				brokenTests = append(brokenTests, tn)
			}
			rank := breakageContextRank(p, editSymbols)
			if rank > bestRank {
				bestRank = rank
				bestTest = tn
				bestSym = p.Symbol
				bestWhy = p.Why
			}
			continue
		}
		if isSpecificBreakageError(p.Error) {
			if panicLine == "" || (panicWhy == "" && p.Why != "") {
				panicLine = truncateToolLine(search.SafeLine(strings.TrimSpace(p.Error)), 120)
				panicSym = p.Symbol
				panicWhy = p.Why
			}
		}
	}
	if len(brokenTests) > 0 {
		if bestWhy != "" {
			label := bestTest
			if label == "" {
				label = brokenTests[0]
			}
			if len(brokenTests) > 1 {
				label += fmt.Sprintf(" (+%d more)", len(brokenTests)-1)
			}
			why := search.SafeLine(bestWhy)
			sym := search.SafeLine(bestSym)
			if sym != "" && !whyMentionsSymbol(why, sym) {
				return truncateToolLine(label+" broke in "+sym+" — "+why, toolHookDecisionBudget)
			}
			return truncateToolLine(label+" broke here — "+why, toolHookDecisionBudget)
		}
		limit := min(len(brokenTests), 3)
		shown := strings.Join(brokenTests[:limit], ", ")
		if len(brokenTests) > limit {
			shown += fmt.Sprintf(" (+%d more)", len(brokenTests)-limit)
		}
		if bestSym != "" {
			return trimClippedDecision(shown+" failed and required editing "+search.SafeLine(bestSym)+" in this file", toolHookDecisionBudget)
		}
		return shown + " failed and required editing this file"
	}
	if panicLine != "" {
		if panicWhy != "" {
			return truncateToolLine(truncateToolLine(panicLine, 80)+" — "+search.SafeLine(panicWhy), toolHookDecisionBudget)
		}
		if panicSym != "" {
			return truncateToolLine(panicLine+" (in "+search.SafeLine(panicSym)+")", toolHookDecisionBudget)
		}
	}
	return panicLine
}

func breakageContextRank(p index.FixPair, editSymbols []string) int {
	if p.Symbol == "" && p.Why == "" {
		return 0
	}
	rank := 1
	if p.Why != "" {
		rank = 3
		if !p.Candidate {
			rank = 4
		}
	} else if !p.Candidate {
		rank = 2
	}
	if p.Symbol != "" && len(editSymbols) > 0 && mentionsAnySymbol(editSymbols, p.Symbol) {
		rank += 4
	}
	return rank
}

func whyMentionsSymbol(why, sym string) bool {
	short := sym
	if _, m, ok := strings.Cut(sym, "."); ok {
		short = m
	}
	return short != "" && strings.Contains(strings.ToLower(why), strings.ToLower(short))
}

func decisionDuplicatesBreakageWhy(decision, brk string) bool {
	_, why, ok := strings.Cut(brk, " — ")
	if !ok || len(why) < 25 {
		return false
	}
	normDec := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(decision), "…"))
	normWhy := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(why), "…"))
	for _, prefix := range []string{"root cause:", "cause:", "why:", "bug:"} {
		normDec = strings.TrimSpace(strings.TrimPrefix(normDec, prefix))
	}
	return normWhy != "" && (strings.Contains(normDec, normWhy) || strings.Contains(normWhy, normDec))
}

func extractBrokenTestName(errLine string) string {
	s := strings.TrimSpace(errLine)
	for _, prefix := range []string{"--- FAIL: ", "FAIL: "} {
		if rest, ok := strings.CutPrefix(s, prefix); ok {
			rest = strings.TrimSpace(rest)
			name := leadingIdent(rest)
			if len(name) >= 6 && (strings.HasPrefix(name, "Test") || strings.HasPrefix(name, "test_")) {
				return name
			}
		}
	}
	return ""
}

func isSpecificBreakageError(errLine string) bool {
	s := strings.TrimSpace(errLine)
	low := strings.ToLower(s)
	if strings.HasPrefix(s, "- ") || strings.HasPrefix(s, "* ") || strings.Contains(low, "timed out") || strings.Contains(low, "[build failed]") {
		return false
	}
	return strings.HasPrefix(low, "panic: ") || strings.HasPrefix(low, "fatal error: ")
}
