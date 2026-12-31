package main

import (
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/prompt"
	"github.com/vshulcz/deja-vu/internal/search"
)

func symbolBriefAlreadyCoversTarget(sbLine, locLine string) bool {
	rest, ok := strings.CutPrefix(locLine, "likely target: ")
	if !ok {
		return false
	}
	head, _, _ := strings.Cut(rest, " — ")
	firstTarget, _, _ := strings.Cut(head, ", ")
	firstTarget = strings.TrimSpace(firstTarget)
	return firstTarget != "" && strings.Contains(sbLine, firstTarget)
}

func isLocalizableSourcePath(path, base string) bool {
	low := strings.ToLower(base)
	if strings.HasPrefix(low, ".") || isTestFilePath(path) {
		return false
	}
	if strings.HasSuffix(low, ".pb.go") || strings.HasSuffix(low, ".gen.go") || strings.HasSuffix(low, ".min.js") || strings.HasSuffix(low, ".d.ts") {
		return false
	}
	switch strings.ToLower(filepath.Ext(low)) {
	case ".go", ".py", ".ts", ".tsx", ".js", ".jsx", ".rs":
		return true
	}
	return false
}

func splitIdentifierWords(s string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	runes := []rune(s)
	for i, r := range runes {
		if r == '_' || r == '-' || r == '.' || r == '/' {
			flush()
			continue
		}
		if unicode.IsUpper(r) && len(cur) > 0 {
			prevLower := unicode.IsLower(runes[i-1])
			nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if prevLower || (unicode.IsUpper(runes[i-1]) && nextLower) {
				flush()
			}
		}
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur = append(cur, r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

var localizeStopWords = map[string]bool{
	"the": true, "and": true, "for": true, "with": true, "from": true, "into": true,
	"this": true, "that": true, "what": true, "when": true, "where": true, "which": true,
	"have": true, "has": true, "had": true, "been": true, "were": true, "will": true,
	"would": true, "should": true, "could": true, "about": true, "after": true, "before": true,
	"under": true, "over": true, "between": true, "without": true, "also": true, "only": true,
	"make": true, "made": true, "keep": true, "take": true, "give": true, "look": true,
	"looks": true, "good": true, "thanks": true, "thank": true, "please": true, "need": true,
	"needs": true, "want": true, "check": true, "checks": true, "work": true, "works": true,
	"test": true, "tests": true, "testing": true, "file": true, "files": true, "code": true,
	"line": true, "lines": true, "string": true, "strings": true, "error": true, "errors": true,
	"data": true, "type": true, "types": true, "func": true, "function": true, "method": true,
	"value": true, "values": true, "time": true, "main": true, "init": true, "util": true,
	"utils": true, "helper": true, "helpers": true, "common": true, "base": true, "core": true,
	"read": true, "write": true, "open": true, "close": true, "start": true, "stop": true,
	"build": true, "run": true, "runs": true, "pass": true, "fail": true, "fix": true, "bug": true,
	"commit": true, "push": true, "pull": true, "merge": true, "branch": true, "rebase": true,
	"status": true, "diff": true, "review": true, "issue": true, "issues": true, "release": true,
	"change": true, "changes": true, "update": true, "updated": true, "using": true, "used": true,
	"first": true, "last": true, "next": true, "same": true, "some": true, "more": true, "most": true,
	"each": true, "every": true, "other": true, "there": true, "their": true, "these": true, "those": true,
}

var commonThreeLetterStopWords = map[string]bool{
	"the": true, "and": true, "for": true, "are": true, "but": true, "not": true, "you": true, "all": true,
	"any": true, "can": true, "had": true, "her": true, "was": true, "one": true, "our": true, "out": true,
	"day": true, "get": true, "has": true, "him": true, "his": true, "how": true, "its": true, "may": true,
	"new": true, "now": true, "old": true, "see": true, "two": true, "way": true, "who": true, "did": true,
	"let": true, "put": true, "say": true, "she": true, "too": true, "use": true, "add": true, "fix": true,
	"run": true, "set": true, "try": true, "why": true, "yes": true, "yet": true, "per": true, "via": true,
	"off": true, "own": true, "end": true, "top": true, "big": true, "bad": true, "far": true, "few": true,
	"lot": true, "bit": true, "got": true, "non": true, "pre": true, "sub": true, "nor": true, "etc": true,
}

// asciiMorphRoot folds common English inflectional suffixes on ASCII tokens
// so prompt inflections match repository identifiers and session titles.
func asciiMorphRoot(w string) string {
	if len(w) < 5 {
		return w
	}
	for _, r := range w {
		if r > 127 {
			return w
		}
	}
	collapseDoubled := func(s string) string {
		if len(s) >= 4 && s[len(s)-1] == s[len(s)-2] {
			c := s[len(s)-1]
			if c != 's' && c != 'l' && c != 'f' {
				return s[:len(s)-1]
			}
		}
		return s
	}
	var stem string
	switch {
	case strings.HasSuffix(w, "ies") && len(w) >= 6:
		return w[:len(w)-3] + "y"
	case strings.HasSuffix(w, "ied") && len(w) >= 6:
		return w[:len(w)-3] + "y"
	case strings.HasSuffix(w, "ing") && len(w) >= 7:
		stem = collapseDoubled(w[:len(w)-3])
	case strings.HasSuffix(w, "ed") && len(w) >= 6:
		stem = collapseDoubled(w[:len(w)-2])
	case strings.HasSuffix(w, "es") && len(w) >= 5:
		base := w[:len(w)-2]
		if strings.HasSuffix(base, "ch") || strings.HasSuffix(base, "sh") || strings.HasSuffix(base, "s") || strings.HasSuffix(base, "x") || strings.HasSuffix(base, "z") {
			stem = base
		} else {
			stem = w[:len(w)-1]
		}
	case strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") && !strings.HasSuffix(w, "us") && !strings.HasSuffix(w, "is") && len(w) >= 5:
		stem = w[:len(w)-1]
	default:
		stem = w
	}
	if strings.HasSuffix(stem, "e") && len(stem) >= 5 && !strings.HasSuffix(stem, "ee") && !strings.HasSuffix(stem, "le") {
		return stem[:len(stem)-1]
	}
	return stem
}

func extractPromptASCIIWords(asked string) []string {
	var words []string
	var cur []rune
	flush := func() {
		if len(cur) >= 3 {
			words = append(words, strings.ToLower(string(cur)))
		}
		cur = cur[:0]
	}
	for _, r := range asked {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			cur = append(cur, r)
		} else {
			flush()
		}
	}
	flush()
	return words
}

func extractPromptCrossScriptASCIIWords(s string) []string {
	var nonASCII []string
	var cur []rune
	flush := func() {
		if len(cur) >= 3 {
			nonASCII = append(nonASCII, string(cur))
		}
		cur = cur[:0]
	}
	for _, r := range s {
		if r > 127 && unicode.IsLetter(r) {
			cur = append(cur, unicode.ToLower(r))
		} else {
			flush()
		}
	}
	flush()
	if len(nonASCII) == 0 {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	out = appendCrossScriptASCII(out, seen, index.CrossScriptTerms(nonASCII), 8)
	if len(out) < 4 {
		if stems := nonASCIIStemVariants(nonASCII); len(stems) > 0 {
			out = appendCrossScriptASCII(out, seen, index.CrossScriptTerms(stems), 8)
		}
	}
	return out
}

func appendCrossScriptASCII(out []string, seen map[string]bool, cands []string, limit int) []string {
	for _, cand := range cands {
		if limit > 0 && len(out) >= limit {
			break
		}
		low := strings.ToLower(cand)
		if len(low) < 4 || seen[low] || !isASCIIAlnumWord(low) {
			continue
		}
		seen[low] = true
		out = append(out, low)
	}
	return out
}

func isASCIIAlnumWord(s string) bool {
	for i := range len(s) {
		b := s[i]
		if (b < 'a' || b > 'z') && (b < '0' || b > '9') {
			return false
		}
	}
	return s != ""
}

func nonASCIIStemVariants(words []string) []string {
	var stems []string
	seen := map[string]bool{}
	for _, w := range words {
		runes := []rune(w)
		n := len(runes)
		if n < 6 {
			continue
		}
		for _, cut := range []int{2, 3} {
			if cut == 3 && n < 9 {
				continue
			}
			stem := string(runes[:n-cut])
			if !seen[stem] {
				seen[stem] = true
				stems = append(stems, stem)
			}
		}
	}
	return stems
}

// promptTaskTargetsLine maps natural-language module phrases, rare repository
// identifiers, and historical prompt-to-edit correlations onto live repository
// source files and their verified test recipes at Turn 0.
func promptTaskTargetsLine(dir, cwd, asked string, seen, skip map[string]bool) (string, []string) {
	if cwd == "" || policy.SourceHintsOff() || !policy.Load().Allows(policy.ActivationAuto, "") {
		return "", nil
	}
	asked = strings.TrimSpace(digest.StripHarnessBlocks(asked))
	if asked == "" || !promptHasDomainSpecificity(asked, prompt.Terms(focusPromptForTaskRecall(asked))) {
		return "", nil
	}
	targetAsked := stripExistingExplicitFileRefs(cwd, asked)
	focused, codeSpans, quotedPhrases := focusTaskPrompt(targetAsked)
	words := append(extractPromptASCIIWords(focused), extractPromptCrossScriptASCIIWords(focused)...)
	if len(words) == 0 && len(codeSpans) == 0 && len(quotedPhrases) == 0 &&
		(dir == "" || !hasNonASCIIHistoricalTerms(cwd, targetAsked)) {
		return "", nil
	}
	idx := hookRepoSymbolMap(dir, cwd)
	if idx.numFiles == 0 {
		return "", nil
	}
	explicitDirFiles := matchExplicitSmallRepoDirs(focused, words, &idx)
	projSelf := selfProjectWordSet(cwd)
	focusTerms := append(slices.Clone(words), prompt.Terms(focused)...)
	if len(explicitDirFiles) == 0 && isConversationalOrForeignToolPrompt(asked, focusTerms, projSelf, &idx) {
		return "", nil
	}
	if len(explicitDirFiles) == 0 && hasUnmatchedForeignToolWithoutRepoAnchor(cwd, asked, focused, focusTerms, quotedPhrases, projSelf, &idx) {
		return "", nil
	}
	phraseFiles := matchAdjacentStemPhrases(&idx, words)
	matchedFiles := appendUniqueRel(explicitDirFiles, phraseFiles...)

	// 2. Score files by separate structural (stem/declaration) DF, rare body DF,
	// literal diagnostic strings, NPMI co-occurrence neighbors, confirmed FixPairs,
	// and historical Title/Settled->Touched consensus.
	if len(matchedFiles) == 0 {
		matchedFiles = scoreTaskTargetCandidates(dir, cwd, targetAsked, focused, codeSpans, quotedPhrases, &idx, skip, explicitFileRefBasenames(asked))
	}

	if len(matchedFiles) == 0 {
		return "", nil
	}
	if len(matchedFiles) > 3 {
		matchedFiles = matchedFiles[:3]
	}
	line, extraToks := formatLocalizedTargetsLineForSeen(dir, cwd, "likely target: ", matchedFiles, seen, skip)
	if line == "" {
		return "", nil
	}
	pTok := "prompt:loc:" + shortHash(line)
	toks := []string{pTok}
	var ltTok string
	for _, et := range extraToks {
		toks = append(toks, et)
		if strings.HasPrefix(et, "prompt:lt:") {
			ltTok = et
		}
	}
	var tTok string
	if fact := dedupeFact(line); fact != line {
		tTok = "tool:" + shortHash(fact)
		toks = append(toks, tTok)
	}
	if seen != nil && (seen[pTok] || (tTok != "" && seen[tTok]) || (ltTok != "" && seen[ltTok])) {
		return "", nil
	}
	return line, toks
}

func isConversationalOrForeignToolPrompt(asked string, terms []string, projSelf map[string]bool, idx *repoSymbolMap) bool {
	if rePromptSpecAnchor.MatchString(asked) {
		return false
	}
	var structVeryRareCap int
	if idx != nil && idx.numFiles > 0 {
		structVeryRareCap = max(5, idx.numFiles/55)
	}
	domainTerms := 0
	for _, raw := range terms {
		t := strings.Trim(strings.ToLower(strings.TrimSpace(raw)), "._-/")
		rCount := len([]rune(t))
		if rCount < 3 || (rCount == 3 && !isAnchoredThreeCharASCII(t, idx, structVeryRareCap)) {
			continue
		}
		if localizeStopWords[t] || commonThreeLetterStopWords[t] || workflowMetaWords[t] || metaPlanningENWords[t] || isConversationalHistStop(t) || projSelf[t] || search.IsHexHashLike(t) {
			continue
		}
		if foreignCodingToolNames[t] {
			if idx == nil || (idx.stemDF[t] == 0 && idx.declDF[t] == 0 && idx.structDF[t] == 0) {
				continue
			}
		}
		domainTerms++
	}
	return domainTerms == 0
}

func hasUnmatchedForeignToolWithoutRepoAnchor(cwd, asked, focused string, terms, quotedPhrases []string, projSelf map[string]bool, idx *repoSymbolMap) bool {
	sawForeign := false
	for _, raw := range terms {
		t := strings.Trim(strings.ToLower(strings.TrimSpace(raw)), "._-/")
		if foreignCodingToolNames[t] && !projSelf[t] && (idx == nil || (idx.stemDF[t] == 0 && idx.declDF[t] == 0 && idx.structDF[t] == 0)) {
			sawForeign = true
			break
		}
	}
	if !sawForeign {
		return false
	}
	if len(explicitFileRefBasenames(asked)) > 0 ||
		len(extractExplicitRepoDirScopes(focused, idx)) > 0 ||
		len(matchDiagnosticPhraseFiles(cwd, idx, quotedPhrases, projSelf)) > 0 {
		return false
	}
	structVeryRareCap := max(5, idx.numFiles/55)
	structAnchors := 0
	seenStruct := map[string]bool{}
	for _, raw := range terms {
		t := strings.Trim(strings.ToLower(strings.TrimSpace(raw)), "._-/")
		if len(t) < 3 || localizeStopWords[t] || foreignCodingToolNames[t] || projSelf[t] {
			continue
		}
		if d := idx.declDF[t]; d >= 1 && d <= structVeryRareCap {
			return false
		}
		if s := idx.stemDF[t]; s >= 1 && s <= structVeryRareCap {
			return false
		}
		if !seenStruct[t] {
			if st := idx.structDF[t]; st >= 1 && st <= structVeryRareCap {
				seenStruct[t] = true
				structAnchors++
				if structAnchors >= 2 {
					return false
				}
			}
		}
	}
	return true
}

func scoreExplicitDirFile(f repoFileEntry, wSet map[string]bool) int {
	p := 0
	switch f.stem {
	case "index", "main", "mod", "init":
		p += 4
	case "lib", "client", "plugin", "handler":
		p += 3
	}
	if wSet[f.stem] {
		p += 5
	}
	for sw := range f.stemWords {
		if wSet[sw] {
			p += 2
		}
	}
	return p
}

func matchExplicitSmallRepoDirs(focused string, words []string, idx *repoSymbolMap) []string {
	scopes := extractExplicitRepoDirScopes(focused, idx)
	if len(scopes) == 0 {
		return nil
	}
	var dirs []string
	for d, n := range scopes {
		if n >= 1 && n <= 3 {
			dirs = append(dirs, d)
		}
	}
	if len(dirs) == 0 {
		return nil
	}
	lowFocused := strings.ToLower(focused)
	slices.SortFunc(dirs, func(a, b string) int {
		ia, ib := strings.Index(lowFocused, a), strings.Index(lowFocused, b)
		if ia != ib {
			return ia - ib
		}
		return strings.Compare(a, b)
	})
	wSet := make(map[string]bool, len(words))
	for _, w := range words {
		if len(w) >= 3 && !localizeStopWords[w] {
			wSet[w] = true
		}
	}
	type dirCand struct {
		rel  string
		prio int
	}
	var out []string
	for _, d := range dirs {
		var cands []dirCand
		for _, f := range idx.files {
			if filepath.ToSlash(filepath.Dir(f.rel)) != d || len(f.declExact) > 40 {
				continue
			}
			cands = append(cands, dirCand{rel: f.rel, prio: scoreExplicitDirFile(f, wSet)})
		}
		slices.SortFunc(cands, func(a, b dirCand) int {
			if a.prio != b.prio {
				return b.prio - a.prio
			}
			return strings.Compare(a.rel, b.rel)
		})
		for i := range min(2, len(cands)) {
			out = appendUniqueRel(out, cands[i].rel)
		}
	}
	if len(out) > 2 {
		out = out[:2]
	}
	return out
}

func isTechnicalStemStopWord(w string) bool {
	switch w {
	case "hook", "bench", "tool", "after", "before", "file", "files",
		"line", "lines", "time", "read", "write", "open", "close",
		"start", "stop", "build", "status", "diff", "review", "release",
		"init", "main", "core", "base":
		return true
	}
	return false
}

func lookupStemVariants(idx *repoSymbolMap, stem string, minLen int) []string {
	cands := []string{stem, stem + "s", strings.TrimSuffix(stem, "s")}
	if strings.HasSuffix(stem, "y") && len(stem) >= 6 {
		cands = append(cands, strings.TrimSuffix(stem, "y")+"ies")
	}
	if strings.HasSuffix(stem, "ies") && len(stem) >= 8 {
		cands = append(cands, strings.TrimSuffix(stem, "ies")+"y")
	}
	var out []string
	for _, cand := range cands {
		if cand == "" {
			continue
		}
		files := idx.byStem[cand]
		if len(files) == 0 || len(files) > 2 {
			continue
		}
		if len(cand) >= minLen || (len(cand) >= 7 && len(files) == 1) {
			out = appendUniqueRel(out, files...)
			if len(out) >= 3 {
				return out[:3]
			}
		}
	}
	return out
}

func lookupStemSuffixVariants(idx *repoSymbolMap, suffix string) []string {
	if idx == nil || len(suffix) < 10 {
		return nil
	}
	if idx.byStemSuffix == nil {
		return lookupStemSuffixVariantsLinear(idx, suffix)
	}
	var cand [3]int
	n := 0
	addBucket := func(key string) bool {
		for _, fi := range idx.byStemSuffix[key] {
			if slices.Contains(cand[:n], fi) {
				continue
			}
			if n == 2 {
				return false
			}
			cand[n] = fi
			n++
		}
		return true
	}
	if !addBucket(suffix) {
		return nil
	}
	if !addBucket(suffix + "s") {
		return nil
	}
	if trim := strings.TrimSuffix(suffix, "s"); trim != suffix && len(trim) >= 10 {
		if !addBucket(trim) {
			return nil
		}
	}
	if n == 0 {
		return nil
	}
	if n == 2 && cand[0] > cand[1] {
		cand[0], cand[1] = cand[1], cand[0]
	}
	hits := make([]string, n)
	for i := range n {
		hits[i] = idx.files[cand[i]].rel
	}
	return hits
}

func lookupStemSuffixVariantsLinear(idx *repoSymbolMap, suffix string) []string {
	if idx == nil || len(suffix) < 10 {
		return nil
	}
	sufA := "_" + suffix
	sufB := "_" + suffix + "s"
	sufC := "_" + strings.TrimSuffix(suffix, "s")
	var hits []string
	for _, f := range idx.files {
		if strings.HasSuffix(f.stem, sufA) || strings.HasSuffix(f.stem, sufB) || (len(sufC) >= 11 && strings.HasSuffix(f.stem, sufC)) {
			hits = append(hits, f.rel)
			if len(hits) > 2 {
				return nil
			}
		}
	}
	return hits
}

func matchAdjacentStemPhrases(idx *repoSymbolMap, words []string) []string {
	var matchedFiles []string
	for i := range words {
		if i+2 < len(words) {
			matchedFiles = appendUniqueRel(matchedFiles, matchTrigramRepoFiles(idx, words[i], words[i+1], words[i+2])...)
			w0, w2 := words[i], words[i+2]
			if !localizeStopWords[w0] && !localizeStopWords[w2] && !workflowMetaWords[w0] && !workflowMetaWords[w2] {
				b2 := w0 + "_" + w2
				if len(b2) >= 9 {
					if files := lookupStemVariants(idx, b2, 9); len(files) > 0 && len(files) <= 2 {
						matchedFiles = appendUniqueRel(matchedFiles, files...)
					}
				}
			}
		}
		if i+1 < len(words) {
			matchedFiles = appendUniqueRel(matchedFiles, matchBigramRepoFiles(idx, words[i], words[i+1])...)
		}
	}
	return matchedFiles
}

func matchTrigramRepoFiles(idx *repoSymbolMap, w0, w1, w2 string) []string {
	stopCount := 0
	for _, w := range []string{w0, w1, w2} {
		if localizeStopWords[w] {
			stopCount++
			if !isTechnicalStemStopWord(w) {
				return nil
			}
		} else if workflowMetaWords[w] {
			return nil
		}
	}
	if stopCount > 1 {
		return nil
	}
	s3 := w0 + "_" + w1 + "_" + w2
	if files := lookupStemVariants(idx, s3, 10); len(files) > 0 {
		return files
	}
	mr3 := asciiMorphRoot(w0) + "_" + asciiMorphRoot(w1) + "_" + asciiMorphRoot(w2)
	if mr3 != s3 {
		if files := lookupStemVariants(idx, mr3, 10); len(files) > 0 {
			return files
		}
	}
	if stopCount == 0 {
		return lookupStemSuffixVariants(idx, s3)
	}
	return nil
}

func matchBigramRepoFiles(idx *repoSymbolMap, w0, w1 string) []string {
	stop0, stop1 := localizeStopWords[w0], localizeStopWords[w1]
	if stop0 || stop1 {
		if stop0 == stop1 {
			return nil
		}
		nonStop, stopW := w0, w1
		if stop0 {
			nonStop, stopW = w1, w0
		}
		if len(nonStop) >= 4 && !workflowMetaWords[nonStop] && isTechnicalStemStopWord(stopW) {
			return appendUniqueRel(nil, lookupStemVariants(idx, w0+"_"+w1, 8)...)
		}
		return nil
	}
	return matchNonStopBigramFiles(idx, w0, w1)
}

func matchNonStopBigramFiles(idx *repoSymbolMap, w0, w1 string) []string {
	s2 := w0 + "_" + w1
	var matchedFiles []string
	if files := lookupStemVariants(idx, s2, 8); len(files) > 0 {
		matchedFiles = appendUniqueRel(matchedFiles, files...)
	} else {
		if mr2 := asciiMorphRoot(w0) + "_" + asciiMorphRoot(w1); mr2 != s2 {
			if files := lookupStemVariants(idx, mr2, 8); len(files) > 0 {
				matchedFiles = appendUniqueRel(matchedFiles, files...)
			}
		}
		if len(matchedFiles) == 0 && !workflowMetaWords[w0] && !workflowMetaWords[w1] {
			matchedFiles = appendUniqueRel(matchedFiles, lookupStemSuffixVariants(idx, s2)...)
		}
	}
	if len(matchedFiles) == 0 && !workflowMetaWords[w0] && !workflowMetaWords[w1] {
		matchedFiles = appendUniqueRel(matchedFiles, matchReverseBigramFiles(idx, w0, w1)...)
	}
	comp := w0 + w1
	if len(comp) >= 10 && idx.declDF[comp] > 0 && idx.declDF[comp] <= 2 {
		for _, f := range idx.files {
			if f.declExact[comp] {
				matchedFiles = appendUniqueRel(matchedFiles, f.rel)
			}
		}
	}
	return matchedFiles
}

func matchReverseBigramFiles(idx *repoSymbolMap, w0, w1 string) []string {
	rev := w1 + "_" + w0
	if len(rev) < 8 {
		return nil
	}
	if files := lookupStemVariants(idx, rev, 8); len(files) > 0 && len(files) <= 2 {
		return files
	}
	if mrRev := asciiMorphRoot(w1) + "_" + asciiMorphRoot(w0); mrRev != rev {
		if files := lookupStemVariants(idx, mrRev, 8); len(files) > 0 && len(files) <= 2 {
			return files
		}
	}
	return nil
}

type taskScoreParams struct {
	idx               *repoSymbolMap
	qWords            map[string]bool
	boostWords        map[string]bool
	bridgedOnly       map[string]bool
	dirScopes         map[string]int
	diagBoost         map[string]float64
	fixBoost          map[string]float64
	fixHits           map[string]int
	histBoost         map[string]float64
	histSessions      map[string]int
	bm25Boost         map[string]float64
	bm25Sessions      map[string]int
	cooccurVotes      map[string]int
	effectiveN        int
	structRareCap     int
	structVeryRareCap int
	bodyRareCap       int
}

func collectCooccurNeighborVotes(dir, asked string, idx *repoSymbolMap, qWords, projSelf map[string]bool, structVeryRareCap int) map[string]int {
	votes := map[string]int{}
	if dir == "" || !planIndexReady(dir) {
		return votes
	}
	for _, qt := range extractHistoricalQueryTermsWithIdx(asked, projSelf, idx) {
		if idx.structDF[qt] > 0 || idx.bodyDF[qt] > 0 {
			continue
		}
		nbs := index.CooccurNeighbors(dir, qt)
		if len(nbs) > 5 {
			nbs = nbs[:5]
		}
		seenNB := map[string]bool{}
		for _, nb := range nbs {
			nb = strings.Trim(strings.ToLower(nb), "._-/")
			if len(nb) < 4 || seenNB[nb] || qWords[nb] || localizeStopWords[nb] || projSelf[nb] {
				continue
			}
			if idx.structDF[nb] > 0 && idx.structDF[nb] <= structVeryRareCap {
				seenNB[nb] = true
				votes[nb]++
			}
		}
	}
	return votes
}

func collectBridgedOnlyTaskWords(focused string, codeSpans, quotedPhrases []string, qWords map[string]bool) map[string]bool {
	if len(qWords) == 0 {
		return nil
	}
	literal := map[string]bool{}
	mark := func(s string) {
		for _, w := range extractPromptASCIIWords(s) {
			literal[w] = true
			for _, sub := range splitIdentifierWords(w) {
				literal[sub] = true
			}
		}
	}
	for _, span := range codeSpans {
		mark(span)
	}
	for _, qp := range quotedPhrases {
		mark(qp)
	}
	mark(focused)
	var out map[string]bool
	for qw := range qWords {
		if !literal[qw] {
			if out == nil {
				out = map[string]bool{}
			}
			out[qw] = true
		}
	}
	return out
}

func scoreSingleRepoFile(f repoFileEntry, p *taskScoreParams) (float64, bool) {
	var score float64
	rareHits := 0
	anchorHit := false
	idx := p.idx
	var skipStem string
	bridgedStem := len(p.bridgedOnly) > 0 && p.bridgedOnly[f.stem]
	if !bridgedStem && p.qWords[f.stem] && idx.structDF[f.stem] <= p.structVeryRareCap && !workflowMetaWords[f.stem] {
		switch {
		case len(f.stem) >= 7 && idx.stemDF[f.stem] == 1:
			score += 7.5
			rareHits += 2
			anchorHit = true
			skipStem = f.stem
		case len(f.stem) >= 7 && idx.stemDF[f.stem] <= 3:
			score += 5.8
			rareHits += 2
			anchorHit = true
			skipStem = f.stem
		case len(f.stem) >= 5 && idx.stemDF[f.stem] <= 3:
			score += 5.0
			rareHits++
			anchorHit = true
			skipStem = f.stem
		}
	}
	if db := p.diagBoost[f.rel]; db > 0 {
		score += db
		rareHits += 2
		anchorHit = true
	}
	qwScore, qwRareHits, qwAnchor := scoreQueryWordsForFileExcluding(f, p, skipStem)
	score += qwScore
	rareHits += qwRareHits
	if qwAnchor {
		anchorHit = true
	}
	if rareHits >= 1 && len(f.pkg) >= 4 && p.qWords[f.pkg] && idx.structDF[f.pkg] > 0 && idx.structDF[f.pkg] <= max(18, idx.numFiles/12) {
		score += 1.4
	}
	addScore, addRare, dirAnchor, dirMatched := scoreRepoDirScope(f.rel, p.dirScopes, rareHits)
	score += addScore
	rareHits += addRare
	if dirAnchor {
		anchorHit = true
	}
	if fb := p.fixBoost[f.rel]; fb > 0 {
		score += fb
		if p.fixHits[f.rel] >= 2 && (rareHits >= 1 || fb >= 6.5 || p.fixHits[f.rel] >= 3) {
			rareHits += 2
			anchorHit = true
		} else if rareHits >= 1 {
			rareHits++
			anchorHit = true
		}
	}
	sessScore, sessRare, sessAnchor := scoreSessionBoostSignals(f.rel, p, rareHits, score, anchorHit)
	score += sessScore
	rareHits += sessRare
	if sessAnchor {
		anchorHit = true
	}
	coScore, coRare, coAnchor := scoreCooccurVotes(f, p, rareHits)
	score += coScore
	rareHits += coRare
	if coAnchor {
		anchorHit = true
	}
	if len(p.dirScopes) > 0 && !dirMatched && !anchorHit {
		score *= 0.78
	}
	return score, rareHits >= 2 && anchorHit && score >= 6.4
}

func scoreSessionBoostSignals(rel string, p *taskScoreParams, rareHits int, score float64, anchorHit bool) (float64, int, bool) {
	baseScore := score
	baseRare := rareHits
	if addScore, addRare, anchor := evalSessionBoostTier(p.histBoost[rel], p.histSessions[rel], 3.8, 4.2, 11.0, rareHits, score); addScore > 0 || addRare > 0 {
		score += addScore
		rareHits += addRare
		if anchor {
			anchorHit = true
		}
	}
	if addScore, addRare, anchor := evalSessionBoostTier(p.bm25Boost[rel], p.bm25Sessions[rel], 4.0, 4.3, 10.5, rareHits, score); addScore > 0 || addRare > 0 {
		score += addScore
		rareHits += addRare
		if anchor {
			anchorHit = true
		}
	}
	if !anchorHit && p.histSessions[rel] >= 1 && p.bm25Sessions[rel] >= 1 {
		combined := p.histBoost[rel] + p.bm25Boost[rel]
		if combined >= 5.2 {
			anchorHit = true
			if rareHits < 2 {
				rareHits = 2
			}
			if score < 6.6 {
				score = 6.6
			} else {
				score += min(1.4, combined*0.18)
			}
		}
	}
	return score - baseScore, rareHits - baseRare, anchorHit
}

func scoreRepoDirScope(rel string, dirScopes map[string]int, rareHits int) (addScore float64, addRare int, anchor, dirMatched bool) {
	if len(dirScopes) == 0 {
		return 0, 0, false, false
	}
	fDir := filepath.ToSlash(filepath.Dir(rel))
	if dirCount, ok := dirScopes[fDir]; ok {
		switch {
		case dirCount <= 8:
			return 4.6, 2, true, true
		case dirCount <= 30:
			return 2.6, 1, rareHits+1 >= 2, true
		default:
			return 1.5, 0, false, true
		}
	}
	for sd := range dirScopes {
		if strings.HasPrefix(fDir, sd+"/") || strings.HasPrefix(sd, fDir+"/") {
			return 0, 0, false, true
		}
	}
	return 0, 0, false, false
}

func scoreCooccurVotes(f repoFileEntry, p *taskScoreParams, rareHits int) (addScore float64, addRare int, anchor bool) {
	for nb, votes := range p.cooccurVotes {
		if !f.stemWords[nb] && !f.declWords[nb] && !f.declExact[nb] {
			continue
		}
		idf := math.Log(1.0 + float64(p.effectiveN)/float64(p.idx.structDF[nb]))
		if votes >= 2 {
			addScore += idf * 1.15
			addRare++
			anchor = true
		} else if rareHits+addRare >= 1 {
			addScore += idf * 0.55
			addRare++
		}
	}
	return addScore, addRare, anchor
}

func evalSessionBoostTier(boost float64, sessions int, multiMin, singleMin, multiCap float64, rareHits int, curScore float64) (addScore float64, addRare int, anchor bool) {
	if boost <= 0 {
		return 0, 0, false
	}
	switch {
	case sessions >= 2 && boost >= multiMin:
		return max(min(boost, multiCap), 6.5), 2, true
	case sessions == 1 && boost >= singleMin:
		return max(min(boost, 8.5), 6.4), 2, true
	case rareHits >= 1 && boost >= 2.2:
		return min(boost, 5.5), 1, true
	case rareHits > 0 || curScore > 0:
		return min(boost*0.45, 2.5), 0, false
	default:
		return 0, 0, false
	}
}

func resolveStructuralWordMatch(f repoFileEntry, idx *repoSymbolMap, qw string) (matchW string, sDF int, inStem, inDecl, inPkg bool) {
	matchW = qw
	sDF = idx.structDF[matchW]
	inStem = f.stemWords[matchW]
	inDecl = f.declWords[matchW] || f.declExact[matchW]
	inPkg = f.pkg == matchW
	if inStem || inDecl || inPkg {
		return matchW, sDF, inStem, inDecl, inPkg
	}
	r := asciiMorphRoot(qw)
	if r == qw || len(r) < 4 || idx.structDF[r] <= 0 {
		return matchW, sDF, inStem, inDecl, inPkg
	}
	if f.stemWords[r] || f.declWords[r] || f.declExact[r] || f.pkg == r {
		return r, idx.structDF[r], f.stemWords[r], f.declWords[r] || f.declExact[r], f.pkg == r
	}
	return matchW, sDF, inStem, inDecl, inPkg
}

func scoreQueryWordsForFileExcluding(f repoFileEntry, p *taskScoreParams, skipStem string) (score float64, rareHits int, anchorHit bool) {
	seenStem := map[string]bool{}
	if skipStem != "" {
		seenStem[skipStem] = true
	}
	breadth := 1.0 + 0.25*math.Log1p(float64(max(0, len(f.declWords)+len(f.bodyWords)/5-40))/40.0)
	type wordHit struct {
		score  float64
		rare   int
		anchor bool
	}
	var hits []wordHit
	bridgedStructHits := 0
	for qw := range p.qWords {
		if skipStem != "" && qw == skipStem {
			continue
		}
		isBridged := len(p.bridgedOnly) > 0 && p.bridgedOnly[qw]
		mult := 1.0
		if isBridged {
			mult = 0.65
		} else if p.boostWords[qw] {
			mult = 1.28
		}
		structCap := p.structRareCap
		anchorCap := p.structVeryRareCap
		bodyCap := p.bodyRareCap
		if isBridged {
			structCap = max(5, p.structRareCap/2)
			anchorCap = max(3, p.structVeryRareCap/2)
			bodyCap = max(3, p.bodyRareCap/2)
		}
		sScore, sRare, sAnchor, handled := scoreStructuralQueryWordMatch(f, p, seenStem, &bridgedStructHits, qw, mult, breadth, structCap, anchorCap, isBridged)
		if handled {
			if sScore > 0 {
				hits = append(hits, wordHit{score: sScore, rare: sRare, anchor: sAnchor})
			}
			continue
		}
		bScore, bRare, bAnchor := scoreBodyQueryWordMatch(f, p, seenStem, qw, mult, bodyCap, isBridged)
		if bScore > 0 {
			hits = append(hits, wordHit{score: bScore / breadth, rare: bRare, anchor: bAnchor})
		}
	}
	slices.SortFunc(hits, func(a, b wordHit) int {
		if a.score > b.score {
			return -1
		}
		if a.score < b.score {
			return 1
		}
		return 0
	})
	for i, h := range hits {
		if i >= 8 {
			break
		}
		if i < 5 {
			score += h.score
			rareHits += h.rare
			if h.anchor {
				anchorHit = true
			}
		} else {
			score += h.score * 0.22
		}
	}
	return score, rareHits, anchorHit
}

func scoreStructuralQueryWordMatch(
	f repoFileEntry,
	p *taskScoreParams,
	seenStem map[string]bool,
	bridgedStructHits *int,
	qw string,
	mult, breadth float64,
	structCap, anchorCap int,
	isBridged bool,
) (score float64, rareHits int, anchorHit bool, handled bool) {
	idx := p.idx
	matchW, sDF, inStem, inDecl, inPkg := resolveStructuralWordMatch(f, idx, qw)
	if !inStem && !inDecl && !inPkg {
		return 0, 0, false, false
	}
	if seenStem[matchW] {
		return 0, 0, false, true
	}
	if sDF <= 0 || sDF > structCap {
		return 0, 0, false, false
	}
	seenStem[matchW] = true
	idf := math.Log(1.0+float64(p.effectiveN)/float64(sDF)) * mult
	if !isBridged || inStem || (inDecl && sDF <= anchorCap) {
		rareHits++
	}
	if isBridged && (inStem || (inDecl && sDF <= anchorCap)) {
		*bridgedStructHits++
	}
	switch {
	case inStem:
		score += idf * 1.75
		if (!isBridged && sDF <= anchorCap) || *bridgedStructHits >= 2 {
			anchorHit = true
		}
	case !isBridged && f.declExact[matchW] && len(matchW) >= 6 && idx.declDF[matchW] >= 1 && idx.declDF[matchW] <= 3:
		score += idf * 2.2
		rareHits++
		anchorHit = true
	case f.declExact[matchW] && len(matchW) >= 7 && idx.declDF[matchW] <= 2:
		score += idf * 2.0
		if !isBridged || idx.declDF[matchW] == 1 {
			anchorHit = true
		}
	case !isBridged && inPkg && len(matchW) >= 5 && sDF <= anchorCap:
		score += idf * 1.45
		anchorHit = true
	case inDecl:
		score += (idf * 1.25) / breadth
		if (!isBridged && sDF <= anchorCap) || *bridgedStructHits >= 2 {
			anchorHit = true
		}
	default:
		score += idf * 0.75
	}
	return score, rareHits, anchorHit, true
}

func scoreBodyQueryWordMatch(
	f repoFileEntry,
	p *taskScoreParams,
	seenStem map[string]bool,
	qw string,
	mult float64,
	bodyCap int,
	isBridged bool,
) (score float64, rareHits int, anchorHit bool) {
	idx := p.idx
	bDF := idx.bodyDF[qw]
	bodyTF := f.bodyWords[qw]
	bodyOK := bodyTF > 0 && bDF > 0 && ((len(qw) >= 5 && bDF <= bodyCap) || (!isBridged && len(qw) == 4 && bDF <= max(4, bodyCap/2) && !commonFourLetterBodyStop[qw]))
	if !bodyOK {
		if r := asciiMorphRoot(qw); r != qw && len(r) >= 5 && !seenStem[r] && idx.bodyDF[r] > 0 && idx.bodyDF[r] <= bodyCap && f.bodyWords[r] > 0 {
			bDF = idx.bodyDF[r]
			bodyTF = f.bodyWords[r]
			bodyOK = true
		}
	}
	if !bodyOK {
		return 0, 0, false
	}
	idf := math.Log(1.0+float64(p.effectiveN)/float64(bDF)) * mult
	tfBoost := 1.0 + 0.15*math.Min(float64(bodyTF-1), 4)
	score += idf * 0.80 * tfBoost
	if !isBridged && bDF == 1 {
		score += 0.70 * mult
	}
	if !isBridged || bDF <= max(2, bodyCap/2) {
		rareHits++
	}
	if !isBridged && ((bDF <= 2 && bodyTF >= 1) || (bDF <= max(3, idx.numFiles/90) && bodyTF >= 2)) {
		anchorHit = true
	}
	return score, rareHits, anchorHit
}

func explicitFileRefBasenames(asked string) map[string]bool {
	out := map[string]bool{}
	for _, tok := range promptPathTokens(asked) {
		tok = strings.Trim(tok, "\"'`(),:;!?[]{}<>")
		if idx := strings.IndexByte(tok, ':'); idx > 0 {
			tok = tok[:idx]
		}
		if tok == "" || !looksLikePromptFileRef(tok) {
			continue
		}
		base := strings.ToLower(filepath.Base(tok))
		if base != "" {
			out[base] = true
		}
	}
	return out
}

func extractExplicitRepoDirScopes(asked string, idx *repoSymbolMap) map[string]int {
	if asked == "" || idx == nil || len(idx.byDir) == 0 {
		return nil
	}
	var out map[string]int
	for _, tok := range promptPathTokens(asked) {
		cand := strings.Trim(tok, "\"'`()[]{}.,:;!?<>")
		if colon := strings.IndexByte(cand, ':'); colon > 0 {
			cand = cand[:colon]
		}
		cand = strings.TrimPrefix(cand, "./")
		cand = strings.TrimSuffix(cand, "/")
		if cand == "" || strings.HasPrefix(cand, "/") || strings.Contains(cand, "..") || !strings.Contains(cand, "/") {
			continue
		}
		if looksLikePromptFileRef(cand) {
			continue
		}
		if n := idx.byDir[cand]; n > 0 {
			if out == nil {
				out = map[string]int{}
			}
			out[cand] = n
		}
	}
	return out
}

func addPromptIdentifierTaskWords(
	asked string,
	idx *repoSymbolMap,
	projSelf map[string]bool,
	structVeryRareCap int,
	qWords, boostWords map[string]bool,
) {
	for _, tok := range identifierTokens(asked) {
		low := strings.ToLower(tok)
		if len(low) < 5 || projSelf[low] || workflowMetaWords[low] || search.IsAllDigitsWord(low) {
			continue
		}
		rareStruct := (idx.declDF[low] >= 1 && idx.declDF[low] <= 3) || (idx.stemDF[low] >= 1 && idx.stemDF[low] <= 3)
		rareCompound := strings.Contains(low, "_") && len(low) >= 10 && idx.bodyDF[low] >= 1 && idx.bodyDF[low] <= 2
		if !rareStruct && !rareCompound {
			continue
		}
		qWords[low] = true
		boostWords[low] = true
		if !strings.Contains(low, "_") {
			continue
		}
		for part := range strings.SplitSeq(low, "_") {
			if len(part) >= 5 && !projSelf[part] && !localizeStopWords[part] && !workflowMetaWords[part] &&
				idx.structDF[part] >= 1 && idx.structDF[part] <= structVeryRareCap {
				qWords[part] = true
			}
		}
	}
}

func stripExistingExplicitFileRefs(cwd, asked string) string {
	if cwd == "" || asked == "" {
		return asked
	}
	out := asked
	for _, raw := range promptPathTokens(asked) {
		cand := strings.Trim(raw, "\"'`(),:;!?[]{}<>")
		withLine := cand
		if idx := strings.IndexByte(cand, ':'); idx > 0 {
			cand = cand[:idx]
		}
		cand = strings.TrimPrefix(cand, "./")
		if cand == "" || filepath.IsAbs(cand) || strings.Contains(cand, "..") || !looksLikePromptFileRef(cand) {
			continue
		}
		fi, err := os.Stat(filepath.Join(cwd, filepath.FromSlash(cand)))
		if err != nil || fi.IsDir() {
			continue
		}
		if withLine != "" && strings.Contains(out, withLine) {
			out = strings.ReplaceAll(out, withLine, " ")
		} else {
			out = strings.ReplaceAll(out, cand, " ")
		}
	}
	return strings.TrimSpace(out)
}

func scoreTaskTargetCandidates(dir, cwd, asked, focused string, codeSpans, quotedPhrases []string, idx *repoSymbolMap, skip map[string]bool, namedBases map[string]bool) []string {
	structRareCap := max(10, idx.numFiles/30)
	structVeryRareCap := max(5, idx.numFiles/55)
	bodyRareCap := max(6, idx.numFiles/42)
	projSelf := selfProjectWordSet(cwd)
	qWords, boostWords := selectPrioritizedTaskWords(focused, codeSpans, quotedPhrases, projSelf, idx, structVeryRareCap, 52)
	addPromptIdentifierTaskWords(asked, idx, projSelf, structVeryRareCap, qWords, boostWords)
	dirScopes := extractExplicitRepoDirScopes(focused, idx)
	diagBoost := matchDiagnosticPhraseFiles(cwd, idx, quotedPhrases, projSelf)
	fixBoost, fixHits := fixPairTargetBoost(dir, cwd, asked, skip)
	histBoost, histSessions := historicalTitleTouchedBoostWithIdx(dir, cwd, asked, idx, skip)
	var bm25Boost map[string]float64
	var bm25Sessions map[string]int
	if dir != "" {
		bm25Boost, bm25Sessions = bm25SessionTouchedBoostWithIdx(dir, cwd, asked, idx, skip)
	}
	if len(qWords) == 0 && len(dirScopes) == 0 && len(diagBoost) == 0 && len(fixBoost) == 0 &&
		(!hasNonASCIIHistoricalTerms(cwd, asked) || (len(histBoost) == 0 && len(bm25Boost) == 0)) {
		return nil
	}
	if namedBases == nil {
		namedBases = explicitFileRefBasenames(asked)
	}
	params := taskScoreParams{
		idx:               idx,
		qWords:            qWords,
		boostWords:        boostWords,
		bridgedOnly:       collectBridgedOnlyTaskWords(focused, codeSpans, quotedPhrases, qWords),
		dirScopes:         dirScopes,
		diagBoost:         diagBoost,
		fixBoost:          fixBoost,
		fixHits:           fixHits,
		histBoost:         histBoost,
		histSessions:      histSessions,
		bm25Boost:         bm25Boost,
		bm25Sessions:      bm25Sessions,
		cooccurVotes:      collectCooccurNeighborVotes(dir, asked, idx, qWords, projSelf, structVeryRareCap),
		effectiveN:        max(idx.numFiles, 24),
		structRareCap:     structRareCap,
		structVeryRareCap: structVeryRareCap,
		bodyRareCap:       bodyRareCap,
	}
	type cand struct {
		rel   string
		score float64
	}
	var cands []cand
	for _, f := range idx.files {
		if namedBases[strings.ToLower(filepath.Base(f.rel))] {
			continue
		}
		if score, ok := scoreSingleRepoFile(f, &params); ok {
			cands = append(cands, cand{rel: f.rel, score: score})
		}
	}
	if len(cands) == 0 {
		return nil
	}
	slices.SortFunc(cands, func(a, b cand) int {
		if a.score != b.score {
			if a.score > b.score {
				return -1
			}
			return 1
		}
		return strings.Compare(a.rel, b.rel)
	})
	maxSpecificCands := max(12, idx.numFiles/35)
	corroboratedTop := hasTargetCorroboration(cands[0].rel, &params) &&
		cands[0].score >= 7.2 &&
		(len(cands) <= 8 ||
			cands[0].score >= cands[min(8, len(cands)-1)].score*1.15 ||
			(params.histSessions[cands[0].rel] >= 2 && cands[0].score >= 8.0))
	concentrated := len(cands) <= maxSpecificCands ||
		cands[0].score >= cands[maxSpecificCands-1].score*1.28 ||
		(cands[0].score >= 11.0 && len(cands) > 5 && cands[0].score >= cands[5].score*1.35) ||
		corroboratedTop
	if !concentrated {
		return nil
	}
	var matchedFiles []string
	matchedFiles = appendUniqueRel(matchedFiles, cands[0].rel)
	if len(cands) > 1 && ((cands[1].score >= cands[0].score*0.58 && cands[1].score >= 6.8) ||
		(hasTargetCorroboration(cands[1].rel, &params) && cands[1].score >= cands[0].score*0.45 && cands[1].score >= 5.6)) {
		matchedFiles = appendUniqueRel(matchedFiles, cands[1].rel)
	}
	if len(cands) > 2 && ((cands[2].score >= cands[0].score*0.52 && cands[2].score >= 6.8) ||
		(hasTargetCorroboration(cands[2].rel, &params) && cands[2].score >= cands[0].score*0.42 && cands[2].score >= 5.6)) {
		matchedFiles = appendUniqueRel(matchedFiles, cands[2].rel)
	}
	return matchedFiles
}

func hasTargetCorroboration(rel string, p *taskScoreParams) bool {
	return p.fixHits[rel] >= 1 ||
		p.histSessions[rel] >= 1 ||
		p.bm25Sessions[rel] >= 1 ||
		p.diagBoost[rel] > 0
}
