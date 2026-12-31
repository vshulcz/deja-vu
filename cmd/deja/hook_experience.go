package main

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/cjkfold"
	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/hookengine"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/prompt"
	"github.com/vshulcz/deja-vu/internal/sources"
)

const (
	experienceRadarMaxBytes        = 360
	hookExperienceMaxDirtySessions = 24
)

func hookExperienceMaxDirty(_ bool) int {
	if os.Getenv("DEJA_HOOK_REFRESH") != "" {
		return 0
	}
	return hookExperienceMaxDirtySessions
}

type hookExpCacheEntry struct {
	Stamp    string                 `json:"stamp"`
	Policy   string                 `json:"policy"`
	Projects []string               `json:"projects"`
	Capped   bool                   `json:"capped,omitempty"`
	Items    []index.ExperienceItem `json:"items,omitempty"`
}

func hookExpCachePath(dir string, allowedProjects []string) string {
	norm := make([]string, 0, len(allowedProjects))
	seen := make(map[string]bool, len(allowedProjects))
	for _, p := range allowedProjects {
		low := strings.ToLower(strings.TrimSpace(p))
		if low != "" && !seen[low] {
			seen[low] = true
			norm = append(norm, low)
		}
	}
	slices.Sort(norm)
	h := fnv.New32a()
	_, _ = h.Write([]byte(strings.Join(norm, "\x00")))
	return fmt.Sprintf("%s.hookcache-exp-%08x", dir, h.Sum32())
}

const hookExpMemoMax = 32

type hookExpMemoEntry struct {
	items  []index.ExperienceItem
	capped bool
}

var (
	hookExpMemoMu sync.Mutex
	hookExpMemo   = map[string]hookExpMemoEntry{}
)

func storeHookExpMemo(key string, items []index.ExperienceItem, capped bool) {
	if key == "" {
		return
	}
	hookExpMemoMu.Lock()
	defer hookExpMemoMu.Unlock()
	if len(hookExpMemo) >= hookExpMemoMax {
		clear(hookExpMemo)
	}
	hookExpMemo[key] = hookExpMemoEntry{
		items:  slices.Clone(items),
		capped: capped,
	}
}

func clearHookExpMemo() {
	hookExpMemoMu.Lock()
	clear(hookExpMemo)
	hookExpMemoMu.Unlock()
	clearPersonalNotesMemo()
	clearFileHookProjMemo()
}

func loadBoundedHookExperience(dir, cwd string, pol policy.Policy, allowedProjects []string, persist bool) []index.ExperienceItem {
	if dir == "" || len(allowedProjects) == 0 || !planIndexReady(dir) {
		return nil
	}
	if inReadOnlyEval() {
		persist = false
	}
	stamp := index.ExperienceHookStamp(dir)
	preStoreStamp := index.ExperienceStoreStamp(dir)
	polGate := pol.Describe(policy.ActivationAuto)
	cachePath := hookExpCachePath(dir, allowedProjects)
	maxDirty := hookExperienceMaxDirty(persist)
	expMemoKey := ""
	if stamp != "" && os.Getenv("DEJA_HOOK_REFRESH") == "" {
		expMemoKey = cachePath + "\x00" + stamp + "\x00" + polGate + "\x00" + strconv.Itoa(maxDirty)
		hookExpMemoMu.Lock()
		cached, ok := hookExpMemo[expMemoKey]
		hookExpMemoMu.Unlock()
		if ok {
			if cached.capped && persist && !inReadOnlyEval() && cwd != "" && repoCheckoutRefreshAllowed(dir) {
				requestHookRefresh(dir, cwd)
			}
			return slices.Clone(cached.items)
		}
		if b, readErr := os.ReadFile(cachePath); readErr == nil {
			var entry hookExpCacheEntry
			if json.Unmarshal(b, &entry) == nil && entry.Stamp == stamp && entry.Policy == polGate {
				storeHookExpMemo(expMemoKey, entry.Items, entry.Capped)
				if entry.Capped && persist && !inReadOnlyEval() && cwd != "" && repoCheckoutRefreshAllowed(dir) {
					requestHookRefresh(dir, cwd)
				}
				return slices.Clone(entry.Items)
			}
		}
	}
	items, capped, err := index.ProjectExperienceBounded(dir, allowedProjects, persist, maxDirty)
	if persist && !inReadOnlyEval() && capped && cwd != "" && repoCheckoutRefreshAllowed(dir) {
		requestHookRefresh(dir, cwd)
	}
	if err != nil {
		return nil
	}
	newStamp := index.ExperienceHookStamp(dir)
	postStoreStamp := index.ExperienceStoreStamp(dir)
	storeOld, storeNew := hookExpCacheDecision(preStoreStamp, postStoreStamp, stamp, newStamp, capped)
	if os.Getenv("DEJA_HOOK_REFRESH") == "" {
		if storeOld && expMemoKey != "" {
			storeHookExpMemo(expMemoKey, items, capped)
		}
		if storeNew && newStamp != stamp {
			newKey := cachePath + "\x00" + newStamp + "\x00" + polGate + "\x00" + strconv.Itoa(maxDirty)
			storeHookExpMemo(newKey, items, capped)
		}
	}
	if storeNew && !inReadOnlyEval() && (persist || os.Getenv("DEJA_HOOK_REFRESH") != "") {
		entry := hookExpCacheEntry{
			Stamp:    newStamp,
			Policy:   polGate,
			Projects: allowedProjects,
			Capped:   capped,
			Items:    items,
		}
		if b, marshalErr := json.Marshal(entry); marshalErr == nil {
			_ = atomicfile.Write(cachePath, b, 0o600)
		}
	}
	return items
}

func hookExpCacheDecision(preStoreStamp, postStoreStamp, oldStamp, newStamp string, capped bool) (storeOld, storeNew bool) {
	if preStoreStamp == "" || postStoreStamp != preStoreStamp {
		return false, false
	}
	if capped && newStamp != oldStamp {
		return false, false
	}
	return true, newStamp != ""
}

var (
	reExpPkgInstallSegment = regexp.MustCompile(`(?i)(?:^|\s)(?:npm\s+(?:install|i|add)|pnpm\s+(?:add|install|i)|yarn\s+add|bun\s+(?:add|install|i)|pip3?\s+install|uv\s+(?:add|pip\s+install)|poetry\s+add|cargo\s+add|go\s+get|gem\s+install|bundle\s+add|composer\s+require|brew\s+install|apt(?:-get)?\s+install|apk\s+add|dotnet\s+add\s+package)(?:\s|$)`)
	reExpPkgRejectSegment  = regexp.MustCompile(`(?i)(?:^|\s)(?:uninstall|remove|rm|del|delete|purge|why|list|ls|outdated|audit|search|info|show)(?:\s|$)`)
)

func experienceAllowedProjects(cwd string, pol policy.Policy) []string {
	return filterAllowedExperienceProjects(digest.ProjectNameCandidates(cwd), cwd, pol)
}

func experienceAllowedProjectsIn(dir, cwd string, pol policy.Policy) []string {
	return filterAllowedExperienceProjects(hookProjectCandidates(dir, cwd), cwd, pol)
}

func filterAllowedExperienceProjects(cands []string, cwd string, pol policy.Policy) []string {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return nil
	}
	if home := strings.TrimSpace(sources.Home()); home != "" && filepath.Clean(cwd) == filepath.Clean(home) {
		return nil
	}
	out := make([]string, 0, len(cands))
	seen := make(map[string]bool, len(cands))
	for _, p := range cands {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		if pol.Allows(policy.ActivationAuto, p) {
			out = append(out, p)
		}
	}
	return out
}

func experienceItemsForCWD(dir, cwd string, pol policy.Policy, persist bool) []index.ExperienceItem {
	if dir == "" || !planIndexReady(dir) {
		return nil
	}
	projs := experienceAllowedProjectsIn(dir, cwd, pol)
	if len(projs) == 0 {
		return nil
	}
	items := loadBoundedHookExperience(dir, cwd, pol, projs, persist)
	if len(items) == 0 {
		return nil
	}
	return items
}

func experienceRadarItems(dir, cwd string, allowedProjects []string) []index.ExperienceItem {
	items := loadBoundedHookExperience(dir, cwd, policy.Load(), allowedProjects, true)
	if len(items) == 0 {
		return nil
	}
	return items
}

func radarSeenLedgerKey(sessionID string) string {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return ""
	}
	return onceDigestKey("compaction-radar:" + sid)
}

func radarCardSeenToken(card string) string {
	clean := strings.TrimSpace(card)
	clean = strings.TrimPrefix(clean, "- ")
	clean = strings.TrimSpace(strings.TrimSuffix(clean, "</deja-recall>"))
	if clean == "" {
		return ""
	}
	return "compaction-radar:" + shortHash(dedupeFact(clean))
}

func findRadarHeader(text string) (headerStart, bodyStart int, ok bool) {
	const header = "recall radar:\n"
	if strings.HasPrefix(text, header) {
		return 0, len(header), true
	}
	if idx := strings.Index(text, "\n"+header); idx >= 0 {
		return idx + 1, idx + 1 + len(header), true
	}
	return 0, 0, false
}

func scanRadarBullets(text string) (headerStart, bodyStart, bodyEnd int, bullets []string, ok bool) {
	headerStart, bodyStart, ok = findRadarHeader(text)
	if !ok {
		return 0, 0, 0, nil, false
	}
	pos := bodyStart
	for pos < len(text) {
		nl := strings.IndexByte(text[pos:], '\n')
		lineEnd := len(text)
		nextPos := len(text)
		if nl >= 0 {
			lineEnd = pos + nl
			nextPos = lineEnd + 1
		}
		line := text[pos:lineEnd]
		if !strings.HasPrefix(strings.TrimSpace(line), "- ") {
			break
		}
		bullets = append(bullets, line)
		pos = nextPos
	}
	return headerStart, bodyStart, pos, bullets, true
}

func extractRadarTokensFromText(text string) []string {
	_, _, _, bullets, ok := scanRadarBullets(text)
	if !ok || len(bullets) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(bullets))
	out := make([]string, 0, len(bullets))
	for _, line := range bullets {
		tok := radarCardSeenToken(line)
		if tok == "" || seen[tok] {
			continue
		}
		seen[tok] = true
		out = append(out, tok)
	}
	return out
}

func claimUnseenRadarFromDigest(dir, sessionID, text string) string {
	if dir == "" || strings.TrimSpace(sessionID) == "" || inReadOnlyEval() || !strings.Contains(text, "recall radar:") {
		return text
	}
	tx, release, _ := hookengine.NewLedger(dir).Lock()
	defer release()
	return claimUnseenRadarFromDigestTx(tx, dir, sessionID, text)
}

func claimUnseenRadarFromDigestTx(tx *hookengine.SeenTx, dir, sessionID, text string) string {
	if dir == "" || strings.TrimSpace(sessionID) == "" || inReadOnlyEval() || !strings.Contains(text, "recall radar:") {
		return text
	}
	headerStart, bodyStart, bodyEnd, bullets, ok := scanRadarBullets(text)
	if !ok || len(bullets) == 0 {
		return text
	}
	key := radarSeenLedgerKey(sessionID)
	var seen map[string]bool
	if tx != nil {
		seen = tx.Load().Injected(key)
	} else {
		seen = loadSeen(dir).injected(key)
	}
	kept := make([]string, 0, len(bullets))
	newToks := make([]string, 0, len(bullets))
	addedTok := make(map[string]bool, len(bullets))
	for _, line := range bullets {
		tok := radarCardSeenToken(line)
		if tok != "" && seen[tok] {
			continue
		}
		kept = append(kept, line)
		if tok != "" && !addedTok[tok] {
			addedTok[tok] = true
			newToks = append(newToks, tok)
		}
	}
	if len(newToks) > 0 {
		if tx != nil {
			tx.RecordIDs(key, newToks...)
		} else {
			rememberInjectedIDs(dir, key, newToks...)
		}
	}
	if len(kept) == len(bullets) {
		return text
	}
	if len(kept) == 0 {
		cutStart := headerStart
		for cutStart > 0 && text[cutStart-1] == '\n' {
			cutStart--
		}
		prefix := text[:cutStart]
		suffix := text[bodyEnd:]
		if prefix == "" {
			return strings.TrimLeft(suffix, "\n")
		}
		if suffix == "" {
			return prefix
		}
		return prefix + "\n" + suffix
	}
	trailingNL := ""
	if bodyEnd > bodyStart && text[bodyEnd-1] == '\n' {
		trailingNL = "\n"
	}
	return text[:bodyStart] + strings.Join(kept, "\n") + trailingNL + text[bodyEnd:]
}

func formatExperienceRadarBlock(items []index.ExperienceItem, excludeIDs ...string) string {
	return formatExperienceRadarBlockFiltered(items, nil, false, excludeIDs...)
}

func formatExperienceRadarBlockFiltered(items []index.ExperienceItem, seen map[string]bool, allowAnchoredConcepts bool, excludeIDs ...string) string {
	if len(items) == 0 {
		return ""
	}
	const header = "recall radar:"
	var b strings.Builder
	b.WriteString(header)
	added := 0
	for _, it := range items {
		if experienceItemExcluded(it, excludeIDs) || isUnanchoredSingleSessionAbandoned(it) || (!allowAnchoredConcepts && isUnanchoredSingleSessionConcept(it)) {
			continue
		}
		if it.Kind != index.ExperienceConcept && it.Sessions < 2 && len(it.Files) == 0 && len(it.Symbols) == 0 && it.Replacement == "" {
			continue
		}
		card := index.FormatExperienceCard(it)
		if card == "" {
			continue
		}
		if seen != nil && seen[radarCardSeenToken(card)] {
			continue
		}
		line := "\n- " + card
		if b.Len()+len(line) <= experienceRadarMaxBytes {
			b.WriteString(line)
			added++
			if added >= 3 {
				break
			}
			continue
		}
		if added == 0 {
			budget := experienceRadarMaxBytes - len(header) - len("\n- ")
			if clipped := clipExperienceCardPreserveProv(card, budget); clipped != "" && (seen == nil || !seen[radarCardSeenToken(clipped)]) {
				b.WriteString("\n- ")
				b.WriteString(clipped)
				added++
			}
		}
		break
	}
	if added == 0 {
		return ""
	}
	return b.String()
}

// experienceRadarBlock formats a compact (<=360B) peripheral memory radar of
// settled project lessons and concepts.
func experienceRadarBlock(dir string, allowedProjects []string) string {
	return formatExperienceRadarBlock(experienceRadarItems(dir, "", allowedProjects))
}

func compactionExperienceRadarBlock(dir string, allowedProjects []string, data model.CompactionContext, excludeIDs ...string) string {
	return compactionExperienceRadarBlockWithSeen(dir, allowedProjects, data, nil, excludeIDs...)
}

func compactionExperienceRadarBlockWithSeen(dir string, allowedProjects []string, data model.CompactionContext, seen map[string]bool, excludeIDs ...string) string {
	items := experienceRadarItems(dir, "", allowedProjects)
	if len(items) == 0 {
		return ""
	}
	filtered := make([]index.ExperienceItem, 0, len(items))
	for _, it := range items {
		if isUnanchoredSingleSessionAbandoned(it) {
			continue
		}
		if isUnanchoredSingleSessionConcept(it) && !compactionModifiedTouchesExperienceFiles(it.Files, data.Modified) {
			continue
		}
		filtered = append(filtered, it)
	}
	return formatExperienceRadarBlockFiltered(filtered, seen, true, excludeIDs...)
}

func hasCodeExperienceFile(files []string) bool {
	for _, f := range files {
		switch strings.ToLower(filepath.Ext(strings.TrimSpace(f))) {
		case ".go", ".rs", ".py", ".ts", ".tsx", ".js", ".jsx", ".java", ".kt", ".c", ".cc", ".cpp", ".h", ".rb", ".sh", ".sql", ".toml", ".yaml", ".yml":
			return true
		}
	}
	return false
}

func isUnanchoredSingleSessionConcept(it index.ExperienceItem) bool {
	return it.Kind == index.ExperienceConcept && it.Sessions < 2 && len(it.Symbols) == 0 && len(it.Files) > 0 && !hasCodeExperienceFile(it.Files)
}

func experienceFilesTouchPaths(itemFiles, targetPaths []string) bool {
	if len(itemFiles) == 0 || len(targetPaths) == 0 {
		return false
	}
	modPaths := make(map[string]bool, len(targetPaths))
	modBases := make(map[string]bool, len(targetPaths))
	for _, raw := range targetPaths {
		p := strings.TrimPrefix(strings.ToLower(filepath.ToSlash(strings.TrimSpace(raw))), "./")
		if p == "" {
			continue
		}
		modPaths[p] = true
		if b := filepath.Base(p); len(b) >= 3 && b != "." && b != "/" {
			modBases[b] = true
		}
	}
	if len(modPaths) == 0 {
		return false
	}
	for _, f := range itemFiles {
		nf := strings.TrimPrefix(strings.ToLower(filepath.ToSlash(strings.TrimSpace(f))), "./")
		if nf == "" {
			continue
		}
		if modPaths[nf] {
			return true
		}
		for mp := range modPaths {
			if strings.HasSuffix(mp, "/"+nf) || strings.HasSuffix(nf, "/"+mp) {
				return true
			}
		}
		if b := filepath.Base(nf); len(b) >= 3 && modBases[b] {
			return true
		}
	}
	return false
}

func compactionModifiedTouchesExperienceFiles(itemFiles []string, modified []model.ContextFact) bool {
	if len(itemFiles) == 0 || len(modified) == 0 {
		return false
	}
	targets := make([]string, 0, len(modified))
	for _, m := range modified {
		targets = append(targets, m.Text)
		targets = append(targets, promptPathTokens(m.Text)...)
	}
	return experienceFilesTouchPaths(itemFiles, targets)
}

func compactionExperienceAnchored(it index.ExperienceItem, data model.CompactionContext) bool {
	if isUnanchoredSingleSessionConcept(it) {
		return compactionModifiedTouchesExperienceFiles(it.Files, data.Modified)
	}
	if compactionModifiedTouchesExperienceFiles(it.Files, data.Modified) {
		return true
	}
	anchorText := strings.TrimSpace(data.Objective.Text)
	for _, c := range data.Conclusions {
		if t := strings.TrimSpace(c.Text); t != "" {
			if anchorText == "" {
				anchorText = t
			} else {
				anchorText += " " + t
			}
		}
	}
	if anchorText != "" {
		terms := prompt.Terms(anchorText)
		if len(terms) > 0 {
			objSet := make(map[string]bool, len(terms))
			for _, t := range terms {
				objSet[strings.ToLower(t)] = true
			}
			for _, sym := range it.Symbols {
				if s := strings.ToLower(strings.TrimSpace(sym)); s != "" && objSet[s] {
					return true
				}
			}
			if subj := strings.ToLower(strings.TrimSpace(it.Subject)); len(subj) >= 3 && objSet[subj] {
				return true
			}
			for _, t := range prompt.Terms(it.Subject) {
				if len(t) >= 3 && objSet[strings.ToLower(t)] {
					return true
				}
			}
		}
	}
	return false
}

func clipExperienceCardPreserveProv(card string, maxBytes int) string {
	if len(card) <= maxBytes {
		return card
	}
	if maxBytes < 24 {
		return ""
	}
	provIdx := strings.LastIndex(card, " (deja:")
	if provIdx < 0 {
		return clipUTF8Bytes(card, maxBytes)
	}
	prov := card[provIdx:]
	headBudget := maxBytes - len(prov) - 3
	if headBudget < 12 {
		return clipUTF8Bytes(card, maxBytes)
	}
	return clipUTF8Bytes(card[:provIdx], headBudget) + "..." + prov
}

func clipUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	b := 0
	for i, r := range s {
		w := utf8.RuneLen(r)
		if b+w > maxBytes {
			return s[:i]
		}
		b += w
	}
	return s
}

func promptExperienceAdvisories(dir, cwd, sessionID, asked string, readOnly bool, seen, skip map[string]bool) []promptAdvisoryItem {
	if dir == "" || cwd == "" || strings.TrimSpace(asked) == "" {
		return nil
	}
	if !promptHasDomainSpecificity(asked, prompt.Terms(focusPromptForTaskRecall(asked))) {
		return nil
	}
	items := experienceItemsForCWD(dir, cwd, policy.Load(), !readOnly)
	if len(items) == 0 {
		return nil
	}
	queryFiles, _ := extractLiveRulePathsAndSymbols(cwd, asked)
	excludeIDs := activeExcludeIDs(dir, sessionID)
	filteredItems := make([]index.ExperienceItem, 0, len(items))
	for _, it := range items {
		if isUnanchoredSingleSessionAbandoned(it) || experienceItemExcluded(it, excludeIDs) {
			continue
		}
		if isUnanchoredSingleSessionConcept(it) && !experienceFilesTouchPaths(it.Files, queryFiles) {
			continue
		}
		filteredItems = append(filteredItems, it)
	}
	if len(filteredItems) == 0 {
		return nil
	}
	matches := index.MatchExperience(filteredItems, index.ExperienceQuery{
		Text:           asked,
		FilePaths:      queryFiles,
		AllowFileMatch: true,
		ExcludeID:      sessionID,
		Limit:          2,
	})
	if len(matches) == 0 {
		return nil
	}
	var out []promptAdvisoryItem
	for _, it := range matches {
		if it.SessionID != "" && skip[it.SessionID] {
			continue
		}
		card := index.FormatExperienceCard(it)
		if card == "" {
			continue
		}
		tok := "exp:" + string(it.Kind) + ":" + it.Subject
		toolTok := "tool:" + shortHash(dedupeFact(card))
		if seen[tok] || seen[toolTok] {
			continue
		}
		out = append(out, promptAdvisoryItem{line: card, tokens: []string{tok, toolTok}})
	}
	return out
}

func planExperienceFindings(dir, cwd, plan string, pol policy.Policy, projects []string, sessionID string, existing []planFinding, seen map[string]bool) []planFinding {
	if dir == "" || cwd == "" || strings.TrimSpace(plan) == "" || !planIndexReady(dir) {
		return nil
	}
	cands := projects
	if len(cands) == 0 {
		cands = hookProjectCandidates(dir, cwd)
	}
	allowed := make([]string, 0, len(cands))
	for _, p := range cands {
		p = strings.TrimSpace(p)
		if p != "" && pol.Allows(policy.ActivationAuto, p) {
			allowed = append(allowed, p)
		}
	}
	if len(allowed) == 0 {
		return nil
	}
	queryFiles, _ := extractLiveRulePathsAndSymbols(cwd, plan)
	items := filterExperienceItemsForQuery(filterExcludedExperience(loadBoundedHookExperience(dir, cwd, pol, allowed, true), activeExcludeIDs(dir, sessionID)), queryFiles)
	if len(items) == 0 {
		return nil
	}
	matches := index.MatchExperience(items, index.ExperienceQuery{
		Text:           plan,
		FilePaths:      queryFiles,
		AllowFileMatch: true,
		ExcludeID:      sessionID,
		Limit:          2,
	})
	var out []planFinding
	for _, it := range matches {
		tok := "plan:exp:" + string(it.Kind) + ":" + it.Subject
		if seen[tok] {
			continue
		}
		lowSub := strings.ToLower(cjkfold.String(it.Subject))
		dup := false
		for _, ex := range existing {
			if strings.Contains(strings.ToLower(cjkfold.String(ex.line)), lowSub) {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		card := index.FormatExperienceCard(it)
		if card == "" {
			continue
		}
		out = append(out, planFinding{line: card, token: tok})
	}
	return out
}

func spawnExperienceBlock(dir, sessionID, cwd, text string) string {
	if dir == "" || cwd == "" || strings.TrimSpace(text) == "" {
		return ""
	}
	queryFiles, _ := extractLiveRulePathsAndSymbols(cwd, text)
	items := filterExperienceItemsForQuery(filterExcludedExperience(experienceItemsForCWD(dir, cwd, policy.Load(), true), activeExcludeIDs(dir, sessionID)), queryFiles)
	if len(items) == 0 {
		return ""
	}
	matches := index.MatchExperience(items, index.ExperienceQuery{
		Text:           text,
		FilePaths:      queryFiles,
		AllowFileMatch: true,
		ExcludeID:      sessionID,
		Limit:          2,
	})
	if len(matches) == 0 {
		return ""
	}
	lines := make([]string, 0, len(matches))
	for _, it := range matches {
		if card := index.FormatExperienceCard(it); card != "" {
			lines = append(lines, card)
		}
	}
	return strings.Join(lines, "\n")
}

func webLookupExperienceLine(dir, cwd string, input toolHookInput, used func(string) bool) string {
	if postToolEvent(input.HookEventName) || dir == "" || cwd == "" {
		return ""
	}
	q := strings.TrimSpace(strings.Join([]string{
		input.ToolInput.Query,
		input.ToolInput.Q,
		input.ToolInput.URL,
		input.ToolInput.URI,
	}, " "))
	if q == "" {
		return ""
	}
	items := filterExperienceItemsForQuery(filterExcludedExperience(experienceItemsForCWD(dir, cwd, policy.Load(), true), activeExcludeIDs(dir, input.SessionID)), nil)
	if len(items) == 0 {
		return ""
	}
	matches := index.MatchExperience(items, index.ExperienceQuery{
		Text:      q,
		ExcludeID: input.SessionID,
		Limit:     3,
	})
	for _, it := range matches {
		card := index.FormatExperienceCard(it)
		if card != "" && (used == nil || !used(card)) {
			return card
		}
	}
	return ""
}

func commandExperienceLine(dir, cwd, cmd, self string, used func(string) bool) string {
	line, _ := commandExperienceLookup(dir, cwd, cmd, self, used)
	return line
}

func commandExperienceLookup(dir, cwd, cmd, self string, used func(string) bool) (string, bool) {
	if dir == "" || cwd == "" || !planIndexReady(dir) {
		return "", false
	}
	cmdText := extractActionableCommandText(cmd)
	if cmdText == "" {
		return "", false
	}
	items := experienceItemsForCWD(dir, cwd, policy.Load(), true)
	if len(items) == 0 {
		return "", false
	}
	actionable := filterExcludedExperience(filterStrongActionableExperience(items), activeExcludeIDs(dir, self))
	if len(actionable) > 0 {
		kept := actionable[:0:0]
		for _, it := range actionable {
			if isUnanchoredSingleSessionAbandoned(it) {
				continue
			}
			kept = append(kept, it)
		}
		actionable = kept
	}
	if len(actionable) == 0 {
		return "", false
	}
	matches := index.MatchExperience(actionable, index.ExperienceQuery{
		Text:      cmdText,
		ExcludeID: self,
		Limit:     3,
	})
	return claimActionableExperienceCardStatus(dir, self, matches, used, false)
}

func filterExcludedExperience(items []index.ExperienceItem, excludeIDs []string) []index.ExperienceItem {
	if len(items) == 0 || len(excludeIDs) == 0 {
		return items
	}
	out := make([]index.ExperienceItem, 0, len(items))
	for _, it := range items {
		if experienceItemExcluded(it, excludeIDs) {
			continue
		}
		out = append(out, it)
	}
	return out
}

func experienceItemExcluded(it index.ExperienceItem, excludeIDs []string) bool {
	if len(excludeIDs) == 0 {
		return false
	}
	if sessionKeyExcluded(it.SessionID, excludeIDs) || sessionKeyExcluded(it.ShortID, excludeIDs) {
		return true
	}
	if len(it.SessionKeys) > 0 {
		total := 0
		for _, k := range it.SessionKeys {
			if strings.TrimSpace(k) == "" {
				continue
			}
			total++
			if !sessionKeyExcluded(k, excludeIDs) {
				return false
			}
		}
		if total > 0 {
			return true
		}
	}
	return false
}

func extractActionableCommandText(cmd string) string {
	if installText := extractPackageInstallSegments(cmd); installText != "" {
		return strings.Join(nonFlagCommandTokens(dropCommandFilterArgs(splitShellTokens(installText))), " ")
	}
	clean := stripCommandHeredocs(cmd)
	if strings.TrimSpace(clean) == "" {
		return ""
	}
	var kept []string
	for _, seg := range splitCommandSegments(clean) {
		seg = strings.TrimSpace(seg)
		if seg == "" || reExpPkgRejectSegment.MatchString(seg) || isReadOnlyShellCommand(seg) || isSearchCommand(seg) || isReadOnlyGHSegment(seg) {
			continue
		}
		unwrapped := unwrapReadOnlyShellSegment(seg)
		if unwrapped == "" || reExpPkgRejectSegment.MatchString(unwrapped) || isReadOnlyShellCommand(unwrapped) || isSearchCommand(unwrapped) || isReadOnlyGHSegment(unwrapped) {
			continue
		}
		stripped := stripSegmentInlinePayload(unwrapped)
		if stripped == "" {
			continue
		}
		rest := stripShellSegmentPrefixes(dropCommandFilterArgs(splitShellTokens(stripped)))
		if len(rest) == 0 {
			continue
		}
		kept = append(kept, nonFlagCommandTokens(rest)...)
	}
	return strings.Join(kept, " ")
}

func isReadOnlyGHSegment(seg string) bool {
	rest := stripShellSegmentPrefixes(splitShellTokens(seg))
	if len(rest) < 2 {
		return false
	}
	if !strings.EqualFold(filepath.Base(strings.Trim(rest[0], "\"'")), "gh") {
		return false
	}
	i := 1
	for i < len(rest) {
		tok := strings.Trim(rest[i], "\"'")
		long, isLong := strings.CutPrefix(tok, "--")
		if tok == "-R" || (isLong && (long == "repo" || long == "hostname")) {
			i += 2
			continue
		}
		if strings.HasPrefix(tok, "-") {
			i++
			continue
		}
		break
	}
	if i >= len(rest) {
		return false
	}
	cmd := strings.ToLower(strings.Trim(rest[i], "\"'"))
	if cmd == "api" {
		return isReadOnlyGHAPIArgs(rest[i+1:])
	}
	if i+1 >= len(rest) {
		return false
	}
	sub := strings.ToLower(strings.Trim(rest[i+1], "\"'"))
	switch cmd {
	case "pr":
		return sub == "view" || sub == "list" || sub == "checks" || sub == "diff" || sub == "status"
	case "issue":
		return sub == "view" || sub == "list" || sub == "status"
	case "run":
		return sub == "view" || sub == "list"
	case "release":
		return sub == "view" || sub == "list"
	case "repo":
		return sub == "view"
	}
	return false
}

func isReadOnlyGHAPIArgs(args []string) bool {
	for i := 0; i < len(args); i++ {
		tok := strings.Trim(args[i], "\"'")
		low := strings.ToLower(tok)
		if low == "--" {
			break
		}
		long, isLong := strings.CutPrefix(low, "--")
		if low == "-f" || (isLong && (long == "field" || long == "raw-field" || long == "input")) ||
			strings.HasPrefix(low, "--field=") || strings.HasPrefix(low, "--raw-field=") || strings.HasPrefix(low, "--input=") ||
			((strings.HasPrefix(tok, "-f") || strings.HasPrefix(tok, "-F")) && len(tok) > 2) {
			return false
		}
		if low == "-x" || (isLong && long == "method") {
			if i+1 >= len(args) {
				return false
			}
			m := strings.ToUpper(strings.Trim(args[i+1], "\"'"))
			if m != "GET" && m != "HEAD" {
				return false
			}
			i++
			continue
		}
		if after, ok := strings.CutPrefix(low, "--method="); ok {
			m := strings.ToUpper(after)
			if m != "GET" && m != "HEAD" {
				return false
			}
			continue
		}
		if strings.HasPrefix(tok, "-X") && len(tok) > 2 {
			m := strings.ToUpper(tok[2:])
			if m != "GET" && m != "HEAD" {
				return false
			}
		}
	}
	return true
}

// dropCommandFilterArgs removes structured format/query/field flag values
// (such as `--json name,conclusion` or `--jq '.[] | ...'`) so jq selectors and
// field schemas are not matched as technical package or symbol names.
func dropCommandFilterArgs(tokens []string) []string {
	if len(tokens) == 0 {
		return nil
	}
	out := make([]string, 0, len(tokens))
	skipNext := false
	for _, tok := range tokens {
		if skipNext {
			skipNext = false
			continue
		}
		low := strings.ToLower(tok)
		if eq := strings.IndexByte(low, '='); eq > 0 {
			flag := low[:eq]
			if isStructuredFilterValueFlag(flag) {
				continue
			}
		}
		if isStructuredFilterValueFlag(low) {
			skipNext = true
			continue
		}
		// Skip bare jq segment args (`jq '.[] | ...'`) if a segment reached here.
		if len(out) > 0 && strings.EqualFold(filepath.Base(out[len(out)-1]), "jq") && strings.HasPrefix(tok, ".") {
			continue
		}
		out = append(out, tok)
	}
	return out
}

var structuredFilterValueFlags = map[string]bool{
	"--jq": true, "-q": true, "--json": true, "--format": true, "--template": true, "--go-template": true,
	"--query": true, "--filter": true, "--jsonpath": true, "--columns": true, "--fields": true,
	"-run": true, "--run": true, "-bench": true, "--bench": true, "-k": true,
}

func isStructuredFilterValueFlag(flag string) bool {
	return structuredFilterValueFlags[flag]
}

func extractPackageInstallSegments(cmd string) string {
	clean := stripCommandHeredocs(cmd)
	if strings.TrimSpace(clean) == "" {
		return ""
	}
	segs := splitCommandSegments(clean)
	var kept []string
	for _, seg := range segs {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		// Inspect outside inline filter/quoted payloads so strings like
		// `echo "pip install pkg"` do not falsely register as package installs.
		outer := stripSegmentInlinePayload(unwrapReadOnlyShellSegment(seg))
		if reExpPkgRejectSegment.MatchString(outer) {
			continue
		}
		if reExpPkgInstallSegment.MatchString(outer) {
			kept = append(kept, seg)
		}
	}
	return strings.Join(kept, "\n")
}

func editExperienceLine(dir, cwd, path, oldText, newText, selfID string, used func(string) bool) string {
	if dir == "" || cwd == "" || strings.TrimSpace(newText) == "" || oldText == newText || !planIndexReady(dir) {
		return ""
	}
	diskPath := path
	if !filepath.IsAbs(diskPath) && strings.TrimSpace(path) != "" {
		diskPath = filepath.Join(cwd, diskPath)
	}
	effCWD := effectiveFileHookCWD(cwd, diskPath)
	filePathArg := path
	if effCWD != cwd && !filepath.IsAbs(path) {
		filePathArg = diskPath
	}
	items := experienceItemsForCWD(dir, effCWD, policy.Load(), true)
	if len(items) == 0 {
		return ""
	}
	abandoned := make([]index.ExperienceItem, 0, len(items))
	for _, it := range filterAbandonedExperience(items) {
		if isStaleSingleSessionAbandoned(it) {
			continue
		}
		abandoned = append(abandoned, it)
	}
	abandoned = filterExcludedExperience(abandoned, activeExcludeIDs(dir, selfID))
	if len(abandoned) == 0 {
		return ""
	}
	matches := index.MatchExperience(abandoned, index.ExperienceQuery{
		FilePath:  filePathArg,
		AddedText: newText,
		ExcludeID: selfID,
		Limit:     4,
	})
	var filtered []index.ExperienceItem
	for _, it := range matches {
		if experienceSubjectInText(it.Subject, oldText) {
			continue
		}
		filtered = append(filtered, it)
	}
	return claimActionableExperienceCard(dir, selfID, filtered, used, false)
}

func filterAbandonedExperience(items []index.ExperienceItem) []index.ExperienceItem {
	var out []index.ExperienceItem
	for _, it := range items {
		if it.Kind == index.ExperienceAbandoned {
			out = append(out, it)
		}
	}
	return out
}

func filterSettledExperience(items []index.ExperienceItem) []index.ExperienceItem {
	var out []index.ExperienceItem
	for _, it := range items {
		if it.Kind == index.ExperienceSettled {
			out = append(out, it)
		}
	}
	return out
}

// experienceActionableItems filters to Abandoned and Settled entries so mid-turn
// hooks never interrupt active work with passive Concept definitions.
func experienceActionableItems(items []index.ExperienceItem) []index.ExperienceItem {
	var out []index.ExperienceItem
	for _, it := range items {
		if it.Kind == index.ExperienceAbandoned || it.Kind == index.ExperienceSettled {
			out = append(out, it)
		}
	}
	return out
}

func isWeakSingleSessionAbandoned(it index.ExperienceItem) bool {
	return it.Kind == index.ExperienceAbandoned && it.Sessions < 2 && strings.TrimSpace(it.Replacement) == ""
}

func isStaleSingleSessionAbandoned(it index.ExperienceItem) bool {
	return isWeakSingleSessionAbandoned(it) && !it.Updated.IsZero() && time.Since(it.Updated) > 14*24*time.Hour
}

func isGenericExperienceStopSubject(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "json", "jsonl", "yaml", "yml", "toml", "xml", "html", "css", "csv",
		"txt", "md", "markdown", "memory", "lecture", "лекция", "лекции",
		"семинар", "заметки", "конспект", "notes", "todo", "plan",
		"test", "tests", "fail", "error", "bug", "fix", "issue", "pr":
		return true
	}
	return false
}

func isProseOrQuotedExperienceSpan(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 64 || strings.ContainsAny(s, "\"'«»“”„") {
		return true
	}
	fields := strings.Fields(s)
	if len(fields) > 4 {
		return true
	}
	for _, r := range s {
		if unicode.Is(unicode.Cyrillic, r) {
			return len(fields) != 1 || !strings.ContainsAny(s, "_/\\:-+@")
		}
	}
	return false
}

func isUnanchoredSingleSessionAbandoned(it index.ExperienceItem) bool {
	if it.Kind != index.ExperienceAbandoned {
		return false
	}
	sub := strings.TrimSpace(it.Subject)
	disp := strings.TrimSpace(it.Display)
	if isGenericExperienceStopSubject(sub) || (disp != "" && isGenericExperienceStopSubject(disp)) {
		return true
	}
	if isProseOrQuotedExperienceSpan(sub) || (disp != "" && isProseOrQuotedExperienceSpan(disp)) {
		return true
	}
	if it.Sessions >= 2 {
		return false
	}
	rep := strings.TrimSpace(it.Replacement)
	if rep == "" || isProseOrQuotedExperienceSpan(rep) {
		return true
	}
	return false
}

func filterExperienceItemsForQuery(items []index.ExperienceItem, queryFiles []string) []index.ExperienceItem {
	if len(items) == 0 {
		return nil
	}
	out := make([]index.ExperienceItem, 0, len(items))
	for _, it := range items {
		if isUnanchoredSingleSessionAbandoned(it) {
			continue
		}
		if isUnanchoredSingleSessionConcept(it) && !experienceFilesTouchPaths(it.Files, queryFiles) {
			continue
		}
		out = append(out, it)
	}
	return out
}

func filterStrongActionableExperience(items []index.ExperienceItem) []index.ExperienceItem {
	var out []index.ExperienceItem
	for _, it := range experienceActionableItems(items) {
		if isWeakSingleSessionAbandoned(it) || isUnanchoredSingleSessionAbandoned(it) {
			continue
		}
		out = append(out, it)
	}
	return out
}

func effectiveFileHookCWD(cwd, filePath string) string {
	filePath = strings.TrimSpace(filePath)
	if filePath == "" {
		return cwd
	}
	diskPath := filePath
	if !filepath.IsAbs(diskPath) && cwd != "" {
		diskPath = filepath.Join(cwd, diskPath)
	}
	if root := sources.RepoRoot(filepath.Dir(diskPath)); root != "" {
		return root
	}
	return cwd
}

// isHubManifestPath reports whether p is a dependency/build/doc hub manifest
// that generates noisy incidental file links across unrelated sessions.
func isHubManifestPath(p string) bool {
	if isRepoConventionPath(p) {
		return true
	}
	base := strings.ToLower(filepath.Base(filepath.ToSlash(strings.TrimSpace(p))))
	switch base {
	case "go.mod", "go.sum", "go.work", "go.work.sum",
		"cargo.toml", "cargo.lock",
		"package.json", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock", "bun.lockb", "tsconfig.json",
		"pyproject.toml", "requirements.txt", "pipfile", "pipfile.lock", "poetry.lock", "uv.lock", "setup.py", "setup.cfg",
		"gemfile", "gemfile.lock", "composer.json", "composer.lock",
		"pom.xml", "build.gradle", "build.gradle.kts",
		"makefile", "dockerfile", "cmakelists.txt", "justfile",
		"readme.md", "agents.md", "claude.md", "gemini.md", "changelog.md", ".gitignore":
		return true
	}
	return false
}

const experienceCardMaxCap = 220

// claimActionableExperienceCard picks the highest-ranked unseen experience card
// bounded to 220B, claiming expTok and (when claimToolTok is set) toolTok.
func claimActionableExperienceCard(dir, sessionID string, matches []index.ExperienceItem, used func(string) bool, claimToolTok bool) string {
	card, _ := claimActionableExperienceCardStatus(dir, sessionID, matches, used, claimToolTok)
	return card
}

func claimActionableExperienceCardStatus(dir, sessionID string, matches []index.ExperienceItem, used func(string) bool, claimToolTok bool) (string, bool) {
	if len(matches) == 0 {
		return "", false
	}
	seen := alreadyInjected(dir, sessionID)
	skipped := false
	for _, it := range matches {
		expTok := "exp:" + string(it.Kind) + ":" + it.Subject
		if seen[expTok] {
			skipped = true
			continue
		}
		card := index.FormatExperienceCard(it)
		if card == "" {
			continue
		}
		if len(card) > experienceCardMaxCap {
			card = clipExperienceCardPreserveProv(card, experienceCardMaxCap)
		}
		if card == "" {
			continue
		}
		if used != nil && used(card) {
			skipped = true
			continue
		}
		toolTok := "tool:" + shortHash(dedupeFact(card))
		if claimToolTok && seen[toolTok] {
			skipped = true
			continue
		}
		if sessionID != "" {
			ledger := hookengine.NewLedger(dir)
			if !ledger.ClaimOnce(sessionID, expTok) {
				skipped = true
				continue
			}
			if claimToolTok && !ledger.ClaimOnce(sessionID, toolTok) {
				skipped = true
				continue
			}
		}
		return card, skipped
	}
	return "", skipped
}

// fileReadExperienceLine returns at most one <=220B actionable experience card
// (Abandoned or Settled) for an existing regular non-manifest repo file being
// inspected mid-turn, claiming only expTok so runHookToolMode claims toolTok.
func fileReadExperienceLine(dir, cwd, path, sessionID string, used func(string) bool) string {
	return fileExperienceLineFor(dir, cwd, path, "", "", sessionID, false, used)
}

func fileSettledExperienceLineWithEdit(dir, cwd, path, oldText, newText, sessionID string, used func(string) bool) string {
	return fileExperienceLineFor(dir, cwd, path, oldText, newText, sessionID, true, used)
}

func fileExperienceLineFor(dir, cwd, path, oldText, newText, sessionID string, settledOnly bool, used func(string) bool) string {
	if dir == "" || cwd == "" || strings.TrimSpace(path) == "" || !planIndexReady(dir) {
		return ""
	}
	slash := filepath.ToSlash(strings.TrimSpace(path))
	if sources.IsAgentScratchPath(slash) || isHubManifestPath(slash) {
		return ""
	}
	diskPath := path
	if !filepath.IsAbs(diskPath) {
		diskPath = filepath.Join(cwd, diskPath)
	}
	if !settledOnly {
		fi, err := os.Stat(diskPath)
		if err != nil || fi.IsDir() || !fi.Mode().IsRegular() {
			return ""
		}
	}
	effCWD := effectiveFileHookCWD(cwd, diskPath)
	filePathArg := path
	if effCWD != cwd && !filepath.IsAbs(path) {
		filePathArg = diskPath
	}
	all := experienceItemsForCWD(dir, effCWD, policy.Load(), true)
	var items []index.ExperienceItem
	if settledOnly {
		items = filterSettledExperience(all)
	} else {
		for _, it := range experienceActionableItems(all) {
			if isStaleSingleSessionAbandoned(it) || isUnanchoredSingleSessionAbandoned(it) {
				continue
			}
			items = append(items, it)
		}
	}
	items = filterExcludedExperience(items, activeExcludeIDs(dir, sessionID))
	if len(items) == 0 {
		return ""
	}
	addedText := ""
	limit := 3
	if settledOnly && strings.TrimSpace(newText) != "" && oldText != newText {
		addedText = newText
		limit = 4
	}
	matches := index.MatchExperience(items, index.ExperienceQuery{
		FilePath:       filePathArg,
		AllowFileMatch: true,
		AddedText:      addedText,
		ExcludeID:      sessionID,
		Limit:          limit,
	})
	if settledOnly && strings.TrimSpace(oldText) != "" {
		filtered := matches[:0]
		for _, it := range matches {
			fileLinked := len(index.MatchExperience([]index.ExperienceItem{it}, index.ExperienceQuery{
				FilePath:       filePathArg,
				AllowFileMatch: true,
				Limit:          1,
			})) > 0
			if !fileLinked && experienceSubjectInText(it.Subject, oldText) {
				continue
			}
			filtered = append(filtered, it)
		}
		matches = filtered
	}
	return claimActionableExperienceCard(dir, sessionID, matches, used, false)
}

func isShellEnvAssign(tok string) bool {
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return false
	}
	for _, r := range tok[:eq] {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			continue
		}
		return false
	}
	return true
}

func stripShellSegmentPrefixes(fields []string) []string {
	i := 0
	for i < len(fields) && isShellEnvAssign(fields[i]) {
		i++
	}
	if i >= len(fields) {
		return nil
	}
	head := strings.Trim(fields[i], "\"'")
	if head == "cd" || head == "pushd" {
		return nil
	}
	for i < len(fields) {
		w := strings.Trim(fields[i], "\"'")
		if w != "env" && w != "nice" && w != "nohup" && w != "time" {
			break
		}
		i++
		for i < len(fields) && (isShellEnvAssign(fields[i]) || strings.HasPrefix(strings.Trim(fields[i], "\"'"), "-")) {
			i++
		}
	}
	if i >= len(fields) {
		return nil
	}
	return fields[i:]
}

func nonFlagCommandTokens(fields []string) []string {
	out := make([]string, 0, len(fields))
	for _, raw := range fields {
		tok := strings.Trim(raw, "\"'")
		if tok == "" || strings.HasPrefix(tok, "-") {
			continue
		}
		out = append(out, tok)
	}
	return out
}

func searchSegmentArgs(seg string) ([]string, bool) {
	rest := stripShellSegmentPrefixes(strings.Fields(seg))
	if len(rest) == 0 {
		return nil, false
	}
	bin := strings.ToLower(filepath.Base(strings.Trim(rest[0], "\"'")))
	switch bin {
	case "rg", "ripgrep", "grep", "egrep", "fgrep", "ag", "ack", "fd", "fdfind", "find":
		return rest[1:], true
	case "git":
		for j := 1; j < len(rest); j++ {
			tok := strings.Trim(rest[j], "\"'")
			if tok == "-C" || gitValueFlags[tok] {
				j++
				continue
			}
			if strings.HasPrefix(tok, "-") {
				continue
			}
			if tok == "grep" || tok == "ls-files" {
				return rest[j+1:], true
			}
			break
		}
	}
	return nil, false
}

// isSearchCommand reports whether cmd invokes a code-search or file-finding
// utility (rg, grep, ag, ack, fd, find, or git grep / git ls-files).
func isSearchCommand(cmd string) bool {
	clean := stripCommandHeredocs(cmd)
	if strings.TrimSpace(clean) == "" {
		return false
	}
	for _, seg := range splitCommandSegments(clean) {
		if _, ok := searchSegmentArgs(seg); ok {
			return true
		}
	}
	return false
}

func searchCommandQueryText(cmd string) string {
	clean := stripCommandHeredocs(cmd)
	if strings.TrimSpace(clean) == "" {
		return ""
	}
	var kept []string
	for _, seg := range splitCommandSegments(clean) {
		args, ok := searchSegmentArgs(seg)
		if !ok {
			continue
		}
		kept = append(kept, nonFlagCommandTokens(args)...)
	}
	return strings.Join(kept, " ")
}

// isSearchToolName reports whether toolName is a structured code/file search tool.
func isSearchToolName(toolName string) bool {
	low := strings.ToLower(strings.TrimSpace(toolName))
	switch low {
	case "grep", "glob", "find_by_name", "grep_search", "ripgrep", "rg",
		"find_files", "search_files", "search_content", "codebase_search",
		"file_search", "search_in_files", "locate", "search_code":
		return true
	}
	return hookengine.IsExternalMCPToolWithSuffix(toolName,
		"grep", "grep_search", "glob", "find_by_name", "search_files", "find_files", "ripgrep", "locate", "search_code")
}

const maxSearchOutputPaths = 16

// extractExistingRepoPathsFromText returns up to 16 distinct existing regular
// non-manifest repo files named in the first 4096B of text, without tree walks.
func extractExistingRepoPathsFromText(cwd, text string) []string {
	if strings.TrimSpace(cwd) == "" || strings.TrimSpace(text) == "" {
		return nil
	}
	absCWD, err := filepath.Abs(cwd)
	if err != nil {
		return nil
	}
	absCWD = filepath.Clean(absCWD)
	if len(text) > 4096 {
		text = clipUTF8Bytes(text, 4096)
	}
	const trimSet = "\"'`()[]{}<>.,;"
	seen := make(map[string]bool)
	var out []string
	for _, raw := range promptPathTokens(text) {
		tok := strings.Trim(raw, trimSet)
		if tok == "" {
			continue
		}
		lowTok := strings.ToLower(tok)
		if strings.HasPrefix(lowTok, "http://") || strings.HasPrefix(lowTok, "https://") {
			continue
		}
		if idx := strings.IndexByte(tok, ':'); idx > 1 {
			afterColonDigits := idx+1 < len(tok) && tok[idx+1] >= '0' && tok[idx+1] <= '9'
			if afterColonDigits || strings.Contains(filepath.Base(tok[:idx]), ".") {
				tok = tok[:idx]
			}
		}
		tok = strings.TrimRight(tok, trimSet+":")
		tok = strings.TrimPrefix(tok, "./")
		tok = strings.TrimPrefix(tok, `.\`)
		if tok == "" || !looksLikePromptFileRef(tok) {
			continue
		}
		slash := filepath.ToSlash(tok)
		if sources.IsAgentScratchPath(slash) || isHubManifestPath(slash) {
			continue
		}
		cand := tok
		if !filepath.IsAbs(cand) {
			cand = filepath.Join(absCWD, cand)
		}
		absCand := filepath.Clean(cand)
		rel, relErr := filepath.Rel(absCWD, absCand)
		if relErr != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			continue
		}
		key := strings.ToLower(filepath.ToSlash(rel))
		if seen[key] {
			continue
		}
		fi, statErr := os.Stat(absCand)
		if statErr != nil || fi.IsDir() || !fi.Mode().IsRegular() {
			continue
		}
		seen[key] = true
		out = append(out, absCand)
		if len(out) >= maxSearchOutputPaths {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func filterSearchEligibleExperience(items []index.ExperienceItem) []index.ExperienceItem {
	var out []index.ExperienceItem
	for _, it := range filterStrongActionableExperience(items) {
		if it.Kind == index.ExperienceSettled {
			out = append(out, it)
			continue
		}
		if it.Kind == index.ExperienceAbandoned && strings.TrimSpace(it.Replacement) != "" && (len(it.Files) > 0 || len(it.Symbols) > 0) {
			out = append(out, it)
		}
	}
	return out
}

// searchOutputExperienceLine surfaces an eligible experience card when a
// search command or search tool matches its query, or falls back to Settled
// file-linked decisions on focused non-alternation searches.
func searchOutputExperienceLine(dir, cwd, queryText, out, sessionID string) string {
	if dir == "" || cwd == "" || strings.TrimSpace(out) == "" || !planIndexReady(dir) {
		return ""
	}
	paths := extractExistingRepoPathsFromText(cwd, out)
	qText := strings.TrimSpace(queryText)
	if len(paths) == 0 && qText == "" {
		return ""
	}
	eligible := filterExcludedExperience(filterSearchEligibleExperience(experienceItemsForCWD(dir, cwd, policy.Load(), true)), activeExcludeIDs(dir, sessionID))
	if len(eligible) == 0 {
		return ""
	}
	var matches []index.ExperienceItem
	if qText != "" {
		matches = index.MatchExperience(eligible, index.ExperienceQuery{
			Text:           qText,
			AllowFileMatch: false,
			ExcludeID:      sessionID,
			Limit:          3,
		})
	}
	if len(matches) == 0 && len(paths) > 0 && len(paths) <= 3 && !strings.Contains(qText, "|") {
		if settled := filterSettledExperience(eligible); len(settled) > 0 {
			matches = index.MatchExperience(settled, index.ExperienceQuery{
				FilePaths:      paths,
				AllowFileMatch: true,
				ExcludeID:      sessionID,
				Limit:          3,
			})
		}
	}
	return claimActionableExperienceCard(dir, sessionID, matches, nil, true)
}

func experienceSubjectInText(subject, text string) bool {
	lowSub := strings.ToLower(cjkfold.String(strings.TrimSpace(subject)))
	if lowSub == "" || strings.TrimSpace(text) == "" {
		return false
	}
	probe := []index.ExperienceItem{{Kind: index.ExperienceAbandoned, Subject: lowSub}}
	return len(index.MatchExperience(probe, index.ExperienceQuery{Text: text, Limit: 1})) > 0
}

func appendExperienceToolLine(line, expLine string) string {
	if expLine == "" {
		return line
	}
	if line == "" {
		return expLine
	}
	if len(line)+1+len(expLine) <= toolHookMaxBytes {
		return line + "\n" + expLine
	}
	return line
}

// applyEditExperienceLine attaches at most one Abandoned or Settled experience
// card to an edit or patch line, dropping an already-injected base line first.
func applyEditExperienceLine(dir, cwd, path, oldText, newText, sessionID, line string, used func(string) bool) string {
	if line != "" && used != nil && used(line) {
		line = ""
	}
	expLine := editExperienceLine(dir, cwd, path, oldText, newText, sessionID, used)
	if expLine == "" {
		expLine = fileSettledExperienceLineWithEdit(dir, cwd, path, oldText, newText, sessionID, used)
	}
	return appendExperienceToolLine(line, expLine)
}

func toolEditOldNew(cwd, path, rawOldStr, newStr string, ti hookengine.ToolInput) (oldText, newText string) {
	var oldParts []string
	if v := firstNonEmpty(rawOldStr, ti.OldString, ti.OldStr, ti.OldText, ti.OldTextSnake, ti.OldStringCamel, ti.TargetContent, ti.Target, ti.TargetLower); v != "" {
		oldParts = append(oldParts, v)
	}
	var newParts []string
	if v := firstNonEmpty(newStr, ti.NewString, ti.NewStr, ti.NewText, ti.NewTextSnake, ti.NewStringCamel, ti.Content, ti.ContentUpper, ti.FileText, ti.NewSource, ti.ReplacementContent, ti.Replacement, ti.ReplacementLower); v != "" {
		newParts = append(newParts, v)
	}
	for _, ed := range ti.Edits {
		if v := firstNonEmpty(ed.OldString, ed.OldStr, ed.OldText); v != "" {
			oldParts = append(oldParts, v)
		}
		if v := firstNonEmpty(ed.NewString, ed.NewStr, ed.NewText); v != "" {
			newParts = append(newParts, v)
		}
	}
	oldText = strings.Join(oldParts, "\n")
	newText = strings.Join(newParts, "\n")
	if oldText == "" && newText != "" && path != "" {
		diskPath := path
		if !filepath.IsAbs(diskPath) && cwd != "" {
			diskPath = filepath.Join(cwd, diskPath)
		}
		if raw, err := os.ReadFile(diskPath); err == nil && len(raw) > 0 && len(raw) <= 256<<10 {
			oldText = string(raw)
		}
	}
	return oldText, newText
}
