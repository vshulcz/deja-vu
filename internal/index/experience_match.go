package index

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/cjkfold"
	"github.com/vshulcz/deja-vu/internal/evidence"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/redact"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/utf8cut"
)

// MatchExperience filters and ranks items relevant to q using whole-token
// matching (avoiding substring false positives such as "bull" -> "bullmq"),
// cross-script Traditional/Simplified folding, and optional file-scoped recall.
func MatchExperience(items []ExperienceItem, q ExperienceQuery) []ExperienceItem {
	if len(items) == 0 {
		return nil
	}
	foldedText := cjkfold.String(q.Text)
	foldedAdded := cjkfold.String(q.AddedText)
	textTokens := extractWholeExpTokens(foldedText)
	addedTokens := extractWholeExpTokens(foldedAdded)
	textPhrase, addedPhrase := expPhrase(foldedText), expPhrase(foldedAdded)
	queryFiles := collectQueryFiles(q.FilePath, q.FilePaths)
	excludeShort := ""
	if q.ExcludeID != "" {
		excludeShort = experienceShortID(q.ExcludeID)
	}

	type scored struct {
		item  ExperienceItem
		score int
	}
	var hits []scored
	for _, it := range items {
		if q.ExcludeID != "" && (it.SessionID == q.ExcludeID || (it.ShortID != "" && it.ShortID == excludeShort)) {
			continue
		}
		inText := matchesSubjectTokens(it.Subject, foldedText, textPhrase, textTokens)
		inAdded := matchesSubjectTokens(it.Subject, foldedAdded, addedPhrase, addedTokens)
		fileMatch := itemMatchesAnyQueryFile(it.Files, queryFiles)
		pureFileMatch := q.AllowFileMatch && fileMatch && (it.Kind == ExperienceAbandoned || it.Kind == ExperienceSettled)
		if !inText && !inAdded && !pureFileMatch {
			continue
		}
		var sc int
		if !inText && !inAdded && pureFileMatch {
			if it.Kind == ExperienceSettled {
				sc = 28 + it.Sessions
			} else {
				sc = 35 + it.Sessions
			}
		} else {
			sc = 20 + it.Sessions
			switch it.Kind {
			case ExperienceAbandoned:
				sc = 50 + it.Sessions
				if inAdded && fileMatch {
					sc += 50
				} else if inAdded || fileMatch {
					sc += 25
				}
			case ExperienceSettled:
				sc = 35 + it.Sessions
				if inAdded && fileMatch {
					sc += 35
				} else if inAdded || fileMatch {
					sc += 20
				}
			case ExperienceConcept:
				if fileMatch {
					sc += 20
				}
			default:
				if fileMatch {
					sc += 20
				}
			}
		}
		hits = append(hits, scored{item: it, score: sc})
	}

	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		if !hits[i].item.Updated.Equal(hits[j].item.Updated) {
			return hits[i].item.Updated.After(hits[j].item.Updated)
		}
		return hits[i].item.Subject < hits[j].item.Subject
	})

	limit := q.Limit
	if limit > 0 && len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]ExperienceItem, len(hits))
	for i := range hits {
		out[i] = hits[i].item
	}
	return out
}

// FormatExperienceCard renders one compact single-line experience card capped
// cleanly within experienceCardMaxBytes with session provenance preserved.
func FormatExperienceCard(it ExperienceItem) string {
	disp := firstNonEmptyStr(it.Display, it.Subject)
	var header string
	switch it.Kind {
	case ExperienceAbandoned:
		if it.Replacement != "" {
			header = "[experience] abandoned " + disp + " -> " + it.Replacement + ": "
		} else {
			header = "[experience] abandoned " + disp + ": "
		}
	case ExperienceSettled:
		header = "[experience] settled " + disp + ": "
	case ExperienceConcept:
		fallthrough
	default:
		if len(it.Files) > 0 {
			header = "[experience] concept " + disp + " (" + filepath.Base(it.Files[0]) + "): "
		} else {
			header = "[experience] concept " + disp + ": "
		}
	}
	prov := ""
	if it.ShortID != "" {
		prov = " (deja:" + it.ShortID + ")"
	}
	why := strings.TrimSpace(it.Why)
	budget := max(experienceCardMaxBytes-len(header)-len(prov), 16)
	if len(why) > budget {
		why = clipBytesEllipsis(why, budget)
	}
	return header + why + prov
}

func clipBytesEllipsis(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 3 {
		return ""
	}
	target := maxBytes - 3
	for len(s) > target {
		_, sz := utf8.DecodeLastRuneInString(s)
		if sz <= 0 {
			break
		}
		s = s[:len(s)-sz]
	}
	return strings.TrimRight(s, " ,;:-") + "..."
}

func matchesSubjectTokens(sub, rawText, phraseText string, tokSet map[string]bool) bool {
	if sub == "" || rawText == "" {
		return false
	}
	subFold := strings.ToLower(cjkfold.String(sub))
	if tokSet[subFold] {
		return true
	}
	// Scripts without inter-word spacing (CJK) match by folded rune-aligned containment.
	if hasUnspacedScript(subFold) && utf8.RuneCountInString(subFold) >= 2 &&
		strings.Contains(strings.ToLower(cjkfold.String(rawText)), subFold) {
		return true
	}
	// A mined subject like "codex cua" never equals one query token.
	// Match the literal phrase so TPCard + PageShell and git commit --amend
	// keep the punctuation that distinguishes them from other choices.
	if strings.Contains(subFold, " ") && !hasUnspacedScript(subFold) {
		return containsExpPhrase(phraseText, expPhrase(subFold))
	}
	return false
}

func expPhrase(folded string) string {
	return strings.Join(strings.Fields(strings.ToLower(folded)), " ")
}

func containsExpPhrase(text, phrase string) bool {
	for start := 0; start < len(text) && phrase != ""; {
		i := strings.Index(text[start:], phrase)
		if i < 0 {
			return false
		}
		i += start
		if expPhraseBoundary(text[:i], true) && expPhraseBoundary(text[i+len(phrase):], false) {
			return true
		}
		start = i + 1
	}
	return false
}

// A period ends "Codex CUA." but joins the identifier in "Codex CUA.x".
// Look one rune beyond a connector on either edge of the phrase.
func expPhraseBoundary(s string, before bool) bool {
	for step := 0; ; step++ {
		var r rune
		var n int
		if before {
			r, n = utf8.DecodeLastRuneInString(s)
			s = s[:len(s)-n]
		} else {
			r, n = utf8.DecodeRuneInString(s)
			s = s[n:]
		}
		if step > 0 || !strings.ContainsRune(".:-/@", r) {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
		}
	}
}

func isExpIdentRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.' || r == '@' || r == '/' || r == ':'
}

func extractWholeExpTokens(s string) map[string]bool {
	out := map[string]bool{}
	if s == "" {
		return out
	}
	runes := []rune(foldIfHan(s, expScriptMask(s)))
	n := len(runes)
	for i := 0; i < n; {
		if !isExpIdentRune(runes[i]) {
			i++
			continue
		}
		startUnspaced := cjkfold.Unspaced(runes[i])
		j := i + 1
		for j < n && isExpIdentRune(runes[j]) && cjkfold.Unspaced(runes[j]) == startUnspaced {
			j++
		}
		rawTok := string(runes[i:j])
		i = j
		// CLI flags like --lock must never match code identifiers like lock/rwlock.
		if strings.HasPrefix(rawTok, "-") {
			continue
		}
		cleaned := strings.Trim(rawTok, ".-_/:")
		if cleaned == "" {
			continue
		}
		lowClean := strings.ToLower(cleaned)
		out[lowClean] = true
		addExpandedWholeExpTokens(rawTok, lowClean, out)
		addDottedWholeTokens(lowClean, out)
	}
	return out
}

func addExpandedWholeExpTokens(rawTok, lowClean string, out map[string]bool) {
	if strings.Contains(lowClean, "::") {
		parts := strings.Split(lowClean, "::")
		for pi := range parts {
			for pj := pi + 2; pj <= len(parts); pj++ {
				if seg := strings.Join(parts[pi:pj], "::"); seg != "" {
					out[seg] = true
				}
			}
		}
	}
	// Split qualified namespace/scoped tokens (std::sync::RwLock or @scope/pkg)
	// and domain-qualified module/import paths (github.com/org/pkg/v5,
	// gopkg.in/yaml.v3) without exploding filesystem path directory stems
	// (internal/index/foo.go).
	switch {
	case strings.Contains(lowClean, "::"):
		for _, part := range strings.FieldsFunc(lowClean, func(r rune) bool { return r == ':' }) {
			part = strings.Trim(part, ".-_")
			if len(part) >= 2 {
				out[part] = true
			}
		}
	case strings.HasPrefix(lowClean, "@") && strings.Count(lowClean, "/") == 1:
		for part := range strings.SplitSeq(lowClean, "/") {
			part = strings.Trim(part, ".-_")
			if len(part) >= 2 {
				out[part] = true
			}
		}
	case !strings.HasPrefix(rawTok, "/") && !strings.HasPrefix(rawTok, "."):
		addModulePathWholeTokens(lowClean, out)
	}
}

func addModulePathWholeTokens(lowClean string, out map[string]bool) {
	modPath := strings.TrimPrefix(lowClean, "https://")
	modPath = strings.TrimPrefix(modPath, "http://")
	if firstSeg, rest, ok := strings.Cut(modPath, "/"); ok && isDomainHostSegment(firstSeg) {
		for seg := range strings.SplitSeq(rest, "/") {
			if at := strings.IndexByte(seg, '@'); at > 0 {
				seg = seg[:at]
			}
			seg = strings.Trim(seg, ".-_")
			if seg == "" {
				continue
			}
			stem, bareMajor := trimModuleMajorSuffix(seg)
			if bareMajor {
				continue
			}
			if len(seg) >= 2 {
				out[seg] = true
			}
			if len(stem) >= 2 {
				out[stem] = true
			}
		}
		return
	}
	if !strings.Contains(lowClean, "/") {
		if at := strings.IndexByte(lowClean, '@'); at > 0 {
			base := strings.Trim(lowClean[:at], ".-_:")
			if len(base) >= 2 {
				out[base] = true
			}
		}
	}
}

func addDottedWholeTokens(lowClean string, out map[string]bool) {
	if strings.Contains(lowClean, "/") || !strings.Contains(lowClean, ".") {
		return
	}
	dotIdx := strings.LastIndexByte(lowClean, '.')
	if dotIdx <= 0 || isLikelyFileExtension(lowClean[dotIdx+1:]) {
		return
	}
	parts := strings.Split(lowClean, ".")
	for pi := range parts {
		for pj := pi + 2; pj <= len(parts); pj++ {
			if seg := strings.Join(parts[pi:pj], "."); seg != "" {
				out[seg] = true
			}
		}
		part := strings.Trim(parts[pi], ".-_:/")
		if len(part) >= 2 {
			out[part] = true
		}
	}
}

func isDomainHostSegment(seg string) bool {
	dot := strings.LastIndexByte(seg, '.')
	if dot <= 0 || dot >= len(seg)-1 {
		return false
	}
	tld := seg[dot+1:]
	if len(tld) < 2 || isLikelyFileExtension(tld) {
		return false
	}
	for i := range len(tld) {
		if tld[i] < 'a' || tld[i] > 'z' {
			return false
		}
	}
	return true
}

func isModuleMajorVersionSeg(seg string) bool {
	if len(seg) < 2 || seg[0] != 'v' {
		return false
	}
	for i := 1; i < len(seg); i++ {
		if seg[i] < '0' || seg[i] > '9' {
			return false
		}
	}
	return true
}

func trimModuleMajorSuffix(seg string) (stem string, isBareMajor bool) {
	if isModuleMajorVersionSeg(seg) {
		return "", true
	}
	if dot := strings.LastIndexByte(seg, '.'); dot > 0 && dot < len(seg)-1 {
		if isModuleMajorVersionSeg(seg[dot+1:]) {
			return strings.Trim(seg[:dot], ".-_"), false
		}
	}
	return "", false
}

func isLikelyFileExtension(ext string) bool {
	switch ext {
	case "go", "rs", "py", "ts", "tsx", "js", "jsx", "mjs", "cjs",
		"rb", "java", "kt", "swift", "c", "cc", "cpp", "h", "hpp",
		"cs", "php", "sql", "sh", "zsh", "bash", "md", "txt", "log",
		"json", "yaml", "yml", "toml", "xml", "html", "css", "scss",
		"lock", "sum", "mod":
		return true
	}
	return false
}

func hasWholeTokenIn(lowerText, lowerTok string) bool {
	return extractWholeExpTokens(lowerText)[lowerTok]
}

func extractCodeIdentifiers(code string) []string {
	var out []string
	seen := map[string]bool{}
	cur := strings.Builder{}
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		tok := cur.String()
		cur.Reset()
		if !seen[tok] {
			seen[tok] = true
			out = append(out, tok)
		}
	}
	for _, r := range code {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func isHostWordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-'
}

func isLowerHostByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '-'
}

func stripDomainHostPrefixes(s string) string {
	if !strings.Contains(s, "/") || !strings.Contains(s, ".") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if i > 0 && isHostWordByte(s[i-1]) {
			b.WriteByte(s[i])
			i++
			continue
		}
		rest := s[i:]
		if len(rest) >= 8 && strings.EqualFold(rest[:8], "https://") {
			i += 8
			continue
		}
		if len(rest) >= 7 && strings.EqualFold(rest[:7], "http://") {
			i += 7
			continue
		}
		if slash := strings.IndexByte(rest, '/'); slash > 0 {
			seg := rest[:slash]
			validHost := !strings.Contains(seg, "_")
			for k := 0; k < len(seg) && validHost; k++ {
				if !isLowerHostByte(seg[k]) {
					validHost = false
				}
			}
			if validHost && isDomainHostSegment(seg) && slash+1 < len(rest) && isHostWordByte(rest[slash+1]) {
				i += slash + 1
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func stripEditComments(code string) string {
	var b strings.Builder
	b.Grow(len(code))
	for line := range strings.SplitSeq(code, "\n") {
		tr := strings.TrimSpace(line)
		if tr == "" || strings.HasPrefix(tr, "//") || strings.HasPrefix(tr, "/*") || strings.HasPrefix(tr, "* ") || tr == "*" || strings.HasPrefix(tr, "*/") {
			continue
		}
		if strings.HasPrefix(tr, "#") && !strings.HasPrefix(tr, "#[") && !strings.HasPrefix(tr, "#include") && !strings.HasPrefix(tr, "#define") && !strings.HasPrefix(tr, "#pragma") {
			continue
		}
		if idx := strings.Index(line, "//"); idx >= 0 && (idx == 0 || line[idx-1] != ':') {
			line = line[:idx]
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
	}
	return b.String()
}

func extractEditCodeIdentifiers(code string) []string {
	return extractCodeIdentifiers(stripDomainHostPrefixes(stripEditComments(code)))
}

func isExpASCIIAlnum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func expQuoteSpanSpec(s string, i int) (openLen int, closeStr string, maxRunes int, ok bool) {
	switch s[i] {
	case '`':
		return 1, "`", 64, true
	case '"':
		return 1, `"`, 48, true
	case '\'':
		if i > 0 && i+1 < len(s) && isExpASCIIAlnum(s[i-1]) && isExpASCIIAlnum(s[i+1]) {
			return 0, "", 0, false
		}
		return 1, "'", 48, true
	}
	r, rLen := utf8.DecodeRuneInString(s[i:])
	switch r {
	case '“':
		return rLen, "”", 48, true
	case '«':
		return rLen, "»", 48, true
	case '「':
		return rLen, "」", 48, true
	case '『':
		return rLen, "』", 48, true
	case '【':
		return rLen, "】", 48, true
	}
	return 0, "", 0, false
}

func forEachQuotedSpan(s string, maxSpans int, fn func(string)) {
	emitted := 0
	for i := 0; i < len(s); {
		b := s[i]
		if b < 0x80 && b != '`' && b != '"' && b != '\'' {
			i++
			continue
		}
		openLen, closeStr, maxRunes, ok := expQuoteSpanSpec(s, i)
		if !ok {
			if b < 0x80 {
				i++
			} else {
				_, w := utf8.DecodeRuneInString(s[i:])
				i += w
			}
			continue
		}
		start := i + openLen
		j := start
		runes := 0
		matched := false
		for j < len(s) {
			if s[j] == '\n' {
				break
			}
			if strings.HasPrefix(s[j:], closeStr) {
				if runes >= 2 {
					inner := strings.TrimSpace(s[start:j])
					if inner != "" && !strings.ContainsAny(inner, " \t") {
						fn(inner)
						emitted++
						if maxSpans > 0 && emitted >= maxSpans {
							return
						}
					}
				}
				i = j + len(closeStr)
				matched = true
				break
			}
			runes++
			if runes > maxRunes {
				break
			}
			_, w := utf8.DecodeRuneInString(s[j:])
			j += w
		}
		if !matched {
			i += openLen
		}
	}
}

func extractConceptCandidates(sent string) []string {
	es := makeExpSentence(sent, false)
	candidates := extractConceptCandidatesFromSentence(&es)
	tokens := make([]string, 0, len(candidates))
	for _, c := range candidates {
		tokens = append(tokens, c.token)
	}
	return tokens
}

const (
	expASCIIConceptTriggers = "_ABCDEFGHIJKLMNOPQRSTUVWXYZ`\"'"
	expASCIIWhitespace      = " \t\n\v\f\r"
)

// conceptCandidate keeps whether the text marked a token as a term: a matching
// pair of quotes, or a hit in the curated technical list. addConcept checks
// the bare token again and can see neither; asked of the stripped token, the
// quotes were lost and `deja-vu`, 「只读」 and a backticked Hangul term were
// dropped.
type conceptCandidate struct {
	token           string
	quotedOrCurated bool
}

func appendQuotedConceptCandidates(s string, add func(string, bool)) {
	forEachQuotedSpan(s, 0, func(inner string) {
		if strings.ContainsAny(inner, expQuoteChars) {
			return
		}
		tok := cleanExpToken(inner)
		if hasUnspacedScript(inner) && strings.ContainsAny(inner, expSentencePunct) {
			return
		}
		if isCompoundConceptToken(tok, true) {
			add(tok, true)
		}
	})
}

func extractASCIIConceptCandidates(s string, firstHit int) []conceptCandidate {
	var out []conceptCandidate
	add := conceptCollector(&out)

	// 1. Explicitly delimited tokens (`foo`, "BarBaz") anywhere in sentence.
	if strings.ContainsAny(s[firstHit:], "`\"'") {
		appendQuotedConceptCandidates(s, add)
	}

	// 2. Jump directly between ASCII trigger characters without per-word iterator overhead.
	seenRaw := map[string]bool{}
	for pos, hit := 0, firstHit; pos < len(s); {
		wordStart := pos
		if ws := strings.LastIndexAny(s[pos:hit], expASCIIWhitespace); ws >= 0 {
			wordStart = pos + ws + 1
		}
		wordEnd := len(s)
		if ws := strings.IndexAny(s[hit+1:], expASCIIWhitespace); ws >= 0 {
			wordEnd = hit + 1 + ws
		}
		raw := s[wordStart:wordEnd]
		if !seenRaw[raw] {
			seenRaw[raw] = true
			quoted := hasQuoteDelimiters(raw)
			tok := cleanExpToken(raw)
			if tok != "" && isCompoundConceptToken(tok, quoted) {
				add(tok, quoted)
			}
		}
		pos = wordEnd + 1
		if pos >= len(s) {
			break
		}
		rel := strings.IndexAny(s[pos:], expASCIIConceptTriggers)
		if rel < 0 {
			break
		}
		hit = pos + rel
	}
	return out
}

func extractConceptCandidatesFromSentence(es *expSentence) []conceptCandidate {
	if es.asciiOnly {
		firstHit := strings.IndexAny(es.raw, expASCIIConceptTriggers)
		if firstHit < 0 {
			return nil
		}
		return extractASCIIConceptCandidates(es.raw, firstHit)
	}

	var out []conceptCandidate
	add := conceptCollector(&out)

	// 1. Explicitly delimited tokens (`foo`, 「分片鎖」, etc.) anywhere in sentence, even unspaced.
	if hasExpQuoteCharAt(es.raw, false) {
		appendQuotedConceptCandidates(es.raw, add)
	}

	// Bare Chinese needs the evidence bare English does. "session log" was
	// never a concept, but any recurring Han run was: a prompt repeated
	// across sessions promoted 会直接用 and 只告诉. A token with Han in it now
	// comes in quoted, from the curated list below, or from a definition; its
	// Latin parts are still split out on their own. Japanese keeps bare
	// fields and runs, since its Hiragana particles end a run at a word edge.
	hasKana := es.scripts&expScriptKana != 0

	// 2. Spaced fields and ASCII/mixed compound identifiers (snake_case, CamelCase).
	seenRaw := map[string]bool{}
	for raw := range strings.FieldsSeq(es.raw) {
		if seenRaw[raw] {
			continue
		}
		seenRaw[raw] = true
		inner, quoted := expQuotedInner(raw)
		tok := cleanExpToken(raw)
		// Preserve punctuation inside the pair for the clause check.
		if quoted && hasUnspacedScript(inner) {
			tok = inner
		}
		if tok != "" && (quoted || hasKana || !hasUnspacedScript(tok)) && isCompoundConceptToken(tok, quoted) {
			add(tok, quoted)
		}
		// Split mixed CJK+ASCII tokens without whitespace (e.g. "TokenBucketの...").
		if hasUnspacedScript(raw) {
			var cur strings.Builder
			for _, r := range raw {
				if !cjkfold.Unspaced(r) && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-') {
					cur.WriteRune(r)
				} else if cur.Len() > 0 {
					part := cleanExpToken(cur.String())
					cur.Reset()
					if isCompoundConceptToken(part, false) {
						add(part, false)
					}
				}
			}
			if cur.Len() > 0 {
				part := cleanExpToken(cur.String())
				if isCompoundConceptToken(part, false) {
					add(part, false)
				}
			}
		}
	}

	// 3. Unspaced CJK: a curated technical compound is marked as a quote
	// pair is, and contiguous Han/Katakana content runs are Japanese only.
	if es.unspaced {
		for _, comp := range query.CJKTechnicalCompounds(es.raw) {
			if isCompoundConceptToken(comp, true) {
				add(comp, true)
			}
		}
	}
	if hasKana {
		for _, run := range extractUnspacedCJKContentRuns(es.raw) {
			if isCompoundConceptToken(run, false) {
				add(run, false)
			}
		}
	}
	return out
}

func conceptCollector(out *[]conceptCandidate) func(string, bool) {
	seen := map[string]int{}
	return func(tok string, quotedOrCurated bool) {
		sub := normalizeExpSubject(tok)
		if sub == "" {
			return
		}
		if i, ok := seen[sub]; ok {
			if quotedOrCurated {
				(*out)[i] = conceptCandidate{tok, true}
			}
			return
		}
		seen[sub] = len(*out)
		*out = append(*out, conceptCandidate{tok, quotedOrCurated})
	}
}

// zhRunBoundary are the Han runes a content run is cut at: particles and
// pronouns that never sit inside a term. The run used to be cut at every rune
// of the function class, and half of that class is the inside of a word as
// often as not — 对 in 对话, 会 in 会话, 由 in 路由, 并 in 并发, 则 in 规则 — so
// 对话记录 came out as 话记录 and was kept as a concept. 在 and 就 stay out for
// the same reason: 在线, 存在, 就绪.
var zhRunBoundary = map[rune]bool{
	'的': true, '了': true, '吗': true, '呢': true, '吧': true, '啊': true,
	'呀': true, '嘛': true, '是': true, '我': true, '你': true, '他': true,
	'她': true, '它': true, '们': true, '这': true, '那': true, '么': true,
	'什': true, '哪': true, '怎': true, '把': true, '被': true, '让': true,
	'和': true, '与': true, '或': true, '也': true, '都': true, '很': true,
	// 个 and 些 sit inside 个人 and 有些, but in speech they are the tail of
	// 这个, 那个, 一些: left in, 那个问题 came out as 个问题.
	'个': true, '些': true,
}

func extractUnspacedCJKContentRuns(sent string) []string {
	var out []string
	var buf []rune
	flush := func() {
		n := len(buf)
		if n >= 3 && n <= 8 {
			s := string(buf)
			if folded := cjkfold.String(s); !query.CJKFunctionBigram(folded) && !zhFramingSubject(folded) {
				out = append(out, s)
			}
		}
		buf = buf[:0]
	}
	for _, r := range sent {
		if unicode.In(r, unicode.Han, unicode.Katakana) || r == 'ー' || r == 'ｰ' {
			if unicode.Is(unicode.Han, r) && zhRunBoundary[cjkfold.Rune(r)] {
				flush()
				continue
			}
			buf = append(buf, r)
			continue
		}
		flush()
	}
	flush()
	return out
}

func isEditReversalIdentifier(tok string) bool {
	if !isPivotCandidateToken(tok, false) {
		return false
	}
	low := strings.ToLower(tok)
	switch low {
	case "if", "else", "elif", "for", "while", "loop", "break", "continue",
		"return", "yield", "defer", "go", "func", "fn", "def", "class",
		"struct", "enum", "trait", "impl", "interface", "type", "var", "let",
		"const", "pub", "mut", "ref", "static", "extern", "async", "await",
		"import", "from", "export", "package", "module", "crate", "self",
		"this", "super", "true", "false", "null", "none", "nil", "void",
		"try", "catch", "finally", "raise", "throw", "throws", "except",
		"with", "as", "in", "is", "not", "and", "or", "match", "switch",
		"case", "default", "new", "delete", "typeof", "sizeof", "range",
		"select", "chan", "int", "int8", "int16", "int32", "int64",
		"uint", "uint8", "uint16", "uint32", "uint64", "float", "float32",
		"float64", "str", "string", "bool", "byte", "rune", "char",
		"placeholder", "todo", "fixme", "xxx", "stub", "dummy",
		"add", "get", "set", "put", "run", "len", "cap", "err", "out",
		"msg", "key", "val", "idx", "buf", "min", "max", "now", "old",
		"raw", "sub", "tok", "txt", "res", "req", "opt", "cfg", "dir",
		"cmd", "arg", "args", "log", "fmt", "time", "read", "write",
		"open", "close", "copy", "make", "append", "remove", "update",
		"create", "check", "build", "parse", "print", "split", "join",
		"trim", "sort", "find", "list", "show", "load", "save", "send",
		"call", "stop", "start", "wait", "skip", "drop", "keep", "move",
		"repair":
		return false
	}
	return true
}

func isPivotCandidateToken(tok string, quoted bool) bool {
	if tok == "" || strings.HasPrefix(tok, "-") || strings.Contains(tok, "://") {
		return false
	}
	if strings.Contains(tok, ":") && !strings.Contains(tok, "::") {
		return false
	}
	if strings.Count(tok, "/") > 1 || (strings.Contains(tok, "/") && !strings.HasPrefix(tok, "@")) {
		return false
	}
	runes := utf8.RuneCountInString(tok)
	if hasUnspacedScript(tok) {
		if runes < 2 || runes > 32 {
			return false
		}
		folded := cjkfold.String(tok)
		// 一个 / 一块 count something; revert 一个 commit made 一个 the
		// abandoned approach.
		if (!quoted && (folded == "一个" || folded == "一块")) || query.CJKFunctionBigram(folded) || isAllHiragana(folded) {
			return false
		}
		return true
	}
	if runes < 3 || runes > 48 {
		return false
	}
	// Reject pure integers, versions, measurements, or hex hashes.
	if isDigitsOrHex(tok) || isNumericOrVersionToken(tok) || reMeasurementToken.MatchString(tok) {
		return false
	}
	if isUnquotedHyphenatedGerund(tok, quoted) {
		return false
	}
	low := strings.ToLower(tok)
	if expSyntaxStopwords[low] || query.IsStopWord(low) {
		return false
	}
	if !quoted && !strings.ContainsAny(tok, "_-.@:") && !hasMixedOrUpper(tok) && !hasAnyDigit(tok) && runes < 4 {
		return false
	}
	return true
}

func isUnquotedHyphenatedGerund(tok string, quoted bool) bool {
	if quoted || !strings.Contains(tok, "-") {
		return false
	}
	parts := strings.Split(tok, "-")
	if len(parts) < 2 {
		return false
	}
	for pi, p := range parts {
		if p == "" {
			return false
		}
		for ci := range len(p) {
			b := p[ci]
			if b >= 'a' && b <= 'z' {
				continue
			}
			if pi == 0 && ci == 0 && b >= 'A' && b <= 'Z' {
				continue
			}
			return false
		}
	}
	last := strings.ToLower(parts[len(parts)-1])
	if len(last) < 6 || !strings.HasSuffix(last, "ing") {
		return false
	}
	switch last {
	case "string", "spring", "keyring":
		return false
	}
	first := strings.ToLower(parts[0])
	switch first {
	case "go", "py", "python", "js", "ts", "rs", "rust", "rb", "ruby",
		"java", "commons", "apache", "spring", "aws", "gcp", "azure",
		"otel", "opentelemetry", "eslint", "babel", "vite", "rollup",
		"webpack", "postcss", "remark", "rehype", "shadcn", "radix":
		return false
	}
	return true
}

func isUnquotedPlainProseWord(tok string, quoted bool) bool {
	if quoted || tok == "" || hasUnspacedScript(tok) {
		return false
	}
	if strings.ContainsAny(tok, "_-.@:/") || hasMixedOrUpper(tok) || hasAnyDigit(tok) {
		return false
	}
	return true
}

func isValidConceptToken(tok string, quoted bool) bool {
	if !isPivotCandidateToken(tok, quoted) {
		return false
	}
	low := strings.ToLower(tok)
	if strings.HasPrefix(low, "test_") || strings.HasSuffix(low, "_test") || strings.HasPrefix(low, "mock_") {
		return false
	}
	return isCompoundConceptToken(tok, quoted)
}

func isCompoundConceptToken(tok string, quoted bool) bool {
	low := strings.ToLower(tok)
	if strings.HasPrefix(low, "test_") || strings.HasPrefix(low, "mock_") {
		return false
	}
	if hasUnspacedScript(tok) {
		runes := utf8.RuneCountInString(tok)
		folded := cjkfold.String(tok)
		if query.CJKFunctionBigram(folded) || isAllHiragana(folded) {
			return false
		}
		if quoted {
			// A pair of quotes marks a term, but people quote whole rules
			// too: “只在用户没设过时才补默认值” is a clause, not a name.
			return runes >= 2 && runes <= 10 && !strings.ContainsAny(tok, expSentencePunct)
		}
		// An unquoted Han token that opens on a particle or a measure word was
		// cut out of a phrase, whichever path cut it: "5 个问题里" splits on
		// its space into 个问题里, which no content-run rule ever saw.
		if first, _ := utf8.DecodeRuneInString(folded); zhRunBoundary[first] || zhFramingSubject(folded) {
			return false
		}
		// Allow unquoted recurring Han/Katakana compounds >= 3 runes (not bare Hangul prose words).
		hasHanOrKata := false
		for _, r := range tok {
			if unicode.In(r, unicode.Han, unicode.Katakana) || r == 'ー' || r == 'ｰ' {
				hasHanOrKata = true
				break
			}
		}
		return hasHanOrKata && runes >= 3 && runes <= 8
	}
	if idx := strings.IndexByte(tok, '_'); idx > 0 && idx < len(tok)-1 {
		return !expSyntaxStopwords[low] && !query.IsStopWord(low)
	}
	if strings.IndexByte(tok, '-') > 0 {
		return quoted
	}
	if hasCamelTransition(tok) {
		return !expSyntaxStopwords[low] && !query.IsStopWord(low)
	}
	return false
}

func normalizeExpSubject(raw string) string {
	tok := cleanExpToken(raw)
	if tok == "" {
		return ""
	}
	if firstNonASCII(tok) >= 0 {
		tok = cjkfold.String(tok)
	}
	return strings.ToLower(tok)
}

const (
	expQuoteOpeners  = "`\"'«「『【“"
	expQuoteChars    = expQuoteOpeners + "»」』】”"
	expSentencePunct = ".,;:!?。，、；：！？"
	expOuterPunct    = "()[]{}" + expSentencePunct
)

func cleanExpToken(raw string) string {
	return strings.Trim(strings.TrimSpace(raw), expQuoteChars+expOuterPunct)
}

func hasQuoteDelimiters(raw string) bool {
	_, ok := expQuotedInner(raw)
	return ok
}

// expQuotedInner is raw without the one pair of quotes that encloses it. A
// quote anywhere in a field used to count: in `搜索 "lint 崩溃"，只告诉我…` the
// closing quote made the whole 22-rune field "quoted", past the length cap and
// the framing checks, and it was promoted as a concept.
func expQuotedInner(raw string) (string, bool) {
	s := strings.Trim(strings.TrimSpace(raw), expOuterPunct)
	if s == "" {
		return "", false
	}
	n, closeStr, _, ok := expQuoteSpanSpec(s, 0)
	if !ok {
		return "", false
	}
	inner, matched := strings.CutSuffix(s[n:], closeStr)
	return inner, matched && inner != "" && !strings.ContainsAny(inner, expQuoteChars)
}

func hasMixedOrUpper(s string) bool {
	for _, r := range s {
		if unicode.IsUpper(r) {
			return true
		}
	}
	return false
}

func hasAnyDigit(s string) bool {
	for _, r := range s {
		if unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func hasCamelTransition(s string) bool {
	seenLower := false
	for _, r := range s {
		if unicode.IsLower(r) {
			seenLower = true
		} else if unicode.IsUpper(r) && seenLower {
			return true
		}
	}
	return false
}

func hasUnspacedScriptAt(s string, nonASCIIIdx int) bool {
	if nonASCIIIdx < 0 {
		return false
	}
	for i := nonASCIIIdx; i < len(s); {
		if s[i] < 0x80 {
			next := firstNonASCII(s[i:])
			if next < 0 {
				return false
			}
			i += next
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if cjkfold.Unspaced(r) {
			return true
		}
		i += size
	}
	return false
}

func hasUnspacedScript(s string) bool {
	return hasUnspacedScriptAt(s, firstNonASCII(s))
}

func isAllHiragana(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.Is(unicode.Hiragana, r) {
			return false
		}
	}
	return true
}

func isDigitsOrHex(s string) bool {
	digits := 0
	hexes := 0
	total := 0
	for _, r := range s {
		total++
		if unicode.IsDigit(r) {
			digits++
		}
		if unicode.IsDigit(r) || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') {
			hexes++
		}
	}
	return digits == total || (total >= 7 && hexes == total)
}

func isNumericOrVersionToken(s string) bool {
	if s == "" {
		return false
	}
	if (s[0] == 'v' || s[0] == 'V') && len(s) > 1 {
		s = s[1:]
	}
	hasDigit := false
	for _, r := range s {
		switch {
		case unicode.IsDigit(r):
			hasDigit = true
		case r == '.' || r == '_' || r == '-' || r == '%':
		default:
			return false
		}
	}
	return hasDigit
}

func isProjectSelfSubject(project, sub string) bool {
	if sub == "" {
		return false
	}
	if RecapProjectIsHome(sub) {
		return true
	}
	if project == "" {
		return false
	}
	norm := strings.Trim(strings.TrimSpace(filepath.ToSlash(project)), "/")
	norm = strings.TrimPrefix(norm, model.ImportedPrefix)
	norm = strings.TrimPrefix(norm, model.RepoOriginPrefix)
	norm = strings.Trim(norm, "/")
	if host, rest, ok := strings.Cut(norm, "/"); ok && isDomainHostSegment(strings.ToLower(host)) {
		if owner, repo, ok := strings.Cut(rest, "/"); ok && repo != "" && strings.EqualFold(sub, owner) {
			return true
		}
	}
	base := strings.ToLower(filepath.Base(norm))
	if base == "" || base == "." || base == "/" {
		return false
	}
	subLow := strings.ToLower(sub)
	if subLow == base {
		return true
	}
	if len(subLow) >= 3 && !strings.ContainsAny(subLow, "-_./:") {
		if strings.HasPrefix(base, subLow+"-") || strings.HasPrefix(base, subLow+"_") {
			return true
		}
	}
	return false
}

// IsPlausibleExperienceToken reports whether tok is a plausible durable
// experience subject or replacement for project, excluding stopwords,
// plumbing/role words, hyphenated prose modifiers, home directory names,
// and the project's own name or forge owner.
func IsPlausibleExperienceToken(project, tok string) bool {
	clean := cleanExpToken(tok)
	sub := normalizeExpSubject(clean)
	if sub == "" || isBarePlumbingSubject(sub) || isProjectSelfSubject(project, sub) || isHyphenatedProseModifier(clean, false) {
		return false
	}
	return isPivotCandidateToken(clean, true)
}

func isHexCommitPrefixToken(tok string) bool {
	if len(tok) < 7 {
		return false
	}
	hasDigit := false
	for i := range len(tok) {
		c := tok[i]
		isDigit := c >= '0' && c <= '9'
		isHexAlpha := (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isDigit && !isHexAlpha {
			return false
		}
		if isDigit {
			hasDigit = true
		}
	}
	return hasDigit
}

func stripLeadingListAndHash(s string) string {
	s = strings.TrimSpace(s)
	// Strip leading ordinal markers such as "3. " or "12) " without eating semver like "3.0.1".
	i := 0
	for i < len(s) && i < 3 && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i > 0 && i+1 < len(s) && (s[i] == '.' || s[i] == ')') && s[i+1] == ' ' {
		s = strings.TrimSpace(s[i+1:])
	}
	// Strip a leading short commit/session hex hash such as "a8c1d224f0 ".
	if sp := strings.IndexByte(s, ' '); sp > 0 {
		head := strings.TrimRight(s[:sp], ":,/")
		if isHexCommitPrefixToken(head) {
			s = strings.TrimSpace(s[sp+1:])
		}
	}
	return s
}

func cleanExpGloss(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, "-•*> ")
	s = stripLeadingListAndHash(s)
	experienceGlossRedacts.Add(1)
	s, _ = redact.Text(s)
	s = redact.SafeForDisplay(s)
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "`", "")
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) > experienceWhyMaxRunes {
		s = strings.TrimRight(string(runes[:experienceWhyMaxRunes-3]), " ,;:-") + "..."
	}
	return strings.TrimSpace(s)
}

func isConceptFillerSentence(sent string) bool {
	es := makeExpSentence(strings.TrimSpace(sent), false)
	return isConceptFillerExpSentence(&es)
}

func isConceptFillerExpSentence(es *expSentence) bool {
	if es.lowFold == "" {
		return true
	}
	minRunes := 14
	if es.unspaced {
		minRunes = 8
	}
	if es.lowRunes < minRunes {
		return true
	}
	if es.scripts&expScriptASCII != 0 {
		for _, prefix := range []string{
			"sounds good", "looks good", "got it", "makes sense", "no problem", "thank you",
			"let's ", "let me ", "i will ", "i'll ", "done!", "done.", "everything passes", "all tests pass",
		} {
			if strings.HasPrefix(es.lowFold, prefix) {
				return true
			}
		}
	}
	if es.scripts&expScriptCyrillic != 0 {
		for _, prefix := range []string{
			"давай ", "хорошо", "готово", "понял", "отлично", "супер", "сделаю", "сейчас проверю",
		} {
			if strings.HasPrefix(es.lowFold, prefix) {
				return true
			}
		}
	}
	if es.scripts&expScriptHan != 0 {
		for _, prefix := range []string{
			"好的", "没问题", "明白了", "收到", "我看一下", "全部通过", "测试通过", "了解",
		} {
			if strings.HasPrefix(es.lowFold, prefix) {
				return true
			}
		}
	}
	if es.scripts&expScriptKana != 0 {
		for _, prefix := range []string{
			"わかりました", "なるほど", "やってみます", "テスト通",
		} {
			if strings.HasPrefix(es.lowFold, prefix) {
				return true
			}
		}
	}
	if es.scripts&expScriptHangul != 0 {
		for _, prefix := range []string{
			"알겠습니다", "좋아요", "해볼게요", "확인해", "완료",
		} {
			if strings.HasPrefix(es.lowFold, prefix) {
				return true
			}
		}
	}
	return false
}

func stripToolTelemetryLines(text string) string {
	return evidence.StripTelemetryFromText(text)
}

func nonCodeLines(text string) []string {
	var out []string
	inFence := false
	for line := range strings.SplitSeq(text, "\n") {
		tr := strings.TrimSpace(line)
		if strings.HasPrefix(tr, "```") {
			inFence = !inFence
			continue
		}
		if inFence || tr == "" || strings.HasPrefix(tr, "|") {
			continue
		}
		cleaned := strings.TrimSpace(evidence.StripTelemetryFromLine(tr))
		if cleaned == "" {
			continue
		}
		out = append(out, cleaned)
	}
	return out
}

func splitExpSentences(line string) []string {
	nonASCII := firstNonASCII(line)
	delimChars := ".!;`。！？；"
	if nonASCII < 0 {
		if !strings.ContainsAny(line, ".!;") {
			if tail := strings.TrimSpace(line); tail != "" {
				return []string{tail}
			}
			return nil
		}
		delimChars = ".!;`"
	}

	var out []string
	inTick := false
	start := 0
	for i := 0; i < len(line); {
		if inTick {
			idx := strings.IndexByte(line[i:], '`')
			if idx < 0 {
				break
			}
			inTick = false
			i += idx + 1
			continue
		}
		idx := strings.IndexAny(line[i:], delimChars)
		if idx < 0 {
			break
		}
		pos := i + idx
		b := line[pos]
		if b == '`' {
			inTick = true
			i = pos + 1
			continue
		}
		if b < 0x80 {
			nextIdx := pos + 1
			if nextIdx == len(line) || line[nextIdx] == ' ' {
				if seg := strings.TrimSpace(line[start:nextIdx]); seg != "" {
					out = append(out, seg)
				}
				if nextIdx < len(line) && line[nextIdx] == ' ' {
					nextIdx++
				}
				start = nextIdx
			}
			i = nextIdx
			continue
		}
		_, sz := utf8.DecodeRuneInString(line[pos:])
		nextIdx := pos + sz
		if seg := strings.TrimSpace(line[start:nextIdx]); seg != "" {
			out = append(out, seg)
		}
		for nextIdx < len(line) && line[nextIdx] == ' ' {
			nextIdx++
		}
		start = nextIdx
		i = nextIdx
	}
	if tail := strings.TrimSpace(line[start:]); tail != "" {
		out = append(out, tail)
	}
	return out
}

var (
	reExpFileLineComment = regexp.MustCompile(`^(?:[A-Za-z0-9_.\\/-]+:\d+(?::\d+)?|\d+):\s*(?://|/\*|#|\*|--)`)
	reExpGitOnelineLog   = regexp.MustCompile(`(?i)^[0-9a-f]{7,40}\s+(?:feat|fix|chore|docs|refactor|test|perf|ci|build|style|revert|merge|bump|wip|drop|add|update)\b`)
)

func isPassingTestOutputLine(tr string) bool {
	return strings.HasPrefix(tr, "✔") || strings.HasPrefix(tr, "✓") ||
		strings.HasPrefix(tr, "--- PASS:") || strings.HasPrefix(tr, "PASS:") ||
		tr == "PASS" || strings.HasPrefix(tr, "ok \t") || strings.HasPrefix(tr, "ok  ")
}

func isNonErrorOutputLine(tr string) bool {
	if isPassingTestOutputLine(tr) {
		return true
	}
	if strings.HasPrefix(tr, "--- FAIL:") || strings.HasPrefix(tr, "FAIL:") || strings.HasPrefix(tr, "FAIL\t") {
		return false
	}
	return looksLikeSource(tr) || reExpFileLineComment.MatchString(tr) || reExpGitOnelineLog.MatchString(tr)
}

func firstMeaningfulFailLine(out, subject string) string {
	var firstNonEmpty string
	for line := range strings.SplitSeq(out, "\n") {
		tr := strings.TrimSpace(line)
		if tr == "" {
			continue
		}
		tr, _ = redact.Text(tr)
		if isNonErrorOutputLine(tr) {
			continue
		}
		if firstNonEmpty == "" {
			firstNonEmpty = tr
		}
		low := strings.ToLower(tr)
		if (subject != "" && strings.Contains(low, subject)) || reExpReasonHit.MatchString(low) || strings.HasPrefix(low, "fail") || strings.HasPrefix(low, "--- fail:") || strings.Contains(low, "error") {
			return tr
		}
	}
	return firstNonEmpty
}

func cleanExpFilePath(project, raw string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	p, _ = redact.Text(p)
	p = sources.CollapseWorktreePath(filepath.ToSlash(p))
	p = filepath.ToSlash(filepath.Clean(p))
	if project != "" {
		marker := "/" + strings.ToLower(filepath.Base(project)) + "/"
		low := strings.ToLower(p)
		if idx := strings.Index(low, marker); idx >= 0 {
			rel := strings.TrimLeft(p[idx+len(marker):], "/")
			if rel != "" {
				return rel
			}
		}
	}
	return p
}

func cleanProjectFiles(project string, files []string, maxFiles int) []string {
	var out []string
	seen := map[string]bool{}
	for _, f := range files {
		cp := cleanExpFilePath(project, f)
		if cp == "" || seen[cp] {
			continue
		}
		seen[cp] = true
		out = append(out, cp)
		if maxFiles > 0 && len(out) >= maxFiles {
			break
		}
	}
	return out
}

func itemMatchesFile(itemFiles []string, queryPath string) bool {
	qLow := strings.ToLower(filepath.ToSlash(filepath.Clean(queryPath)))
	for _, f := range itemFiles {
		fLow := strings.ToLower(filepath.ToSlash(filepath.Clean(f)))
		if fLow == "" {
			continue
		}
		if fLow == qLow || strings.HasSuffix(qLow, "/"+fLow) || strings.HasSuffix(fLow, "/"+qLow) {
			return true
		}
	}
	return false
}

func projectMatchesAny(metaProject, metaPath string, want []string) bool {
	for _, w := range want {
		w = strings.TrimSpace(w)
		if w == "" {
			continue
		}
		// The session list's rule (#2333). The candidates carry the bare
		// checkout name, and matching last segments let a bare "api" stand
		// for every project ending in /api, so acme/api's concepts reached a
		// session in work/api. Imported peer work keeps the loose match, as
		// it does for sessions.
		if projectInScope(metaProject, w) {
			return true
		}
		// A subdirectory of the checkout still finds its repository. Only a
		// qualified name goes this way: for a bare recorded name the distance
		// is a last-segment match again, which the rule above already decides.
		// Home and container folders never count as an ancestor (#6630).
		if metaPath != "" && strings.Contains(metaProject, "/") {
			d := projectDistance(metaProject, w)
			if d == 0 || (d == 1 && !isHomeOrContainerProject(metaProject)) {
				return true
			}
		}
	}
	return false
}

// homeProjectRE is a project name that is a home directory rather than a
// project: deja names a project after the directory work happened in, and work
// done in the home directory itself came out as "Users/<name>" — a real
// account name, in the heading of text written to be pasted somewhere public.
var homeProjectRE = regexp.MustCompile(`(?i)^(Users|home)/[^/]+$`)

// RecapProjectIsHome reports whether a project name is a home directory rather
// than a project. Two spellings reach the manifest: the path shape, and the
// bare base name of the home directory, which is an account name on its own.
func RecapProjectIsHome(p string) bool {
	if p == "" {
		return false
	}
	if homeProjectRE.MatchString(p) {
		return true
	}
	h, err := os.UserHomeDir()
	if err != nil || h == "" {
		return false
	}
	return strings.EqualFold(p, filepath.Base(h))
}

func isHomeOrContainerProject(metaProject string) bool {
	p := strings.TrimSpace(filepath.ToSlash(metaProject))
	p = strings.TrimPrefix(p, model.ImportedPrefix)
	p = strings.TrimPrefix(p, model.RepoOriginPrefix)
	p = strings.Trim(p, "/")
	if p == "" || RecapProjectIsHome(p) {
		return true
	}

	base := strings.ToLower(filepath.Base(p))
	switch base {
	case "users", "home", "root",
		"projects", "project",
		"goprojects", "go-projects",
		"repos", "repositories",
		"workspace", "workspaces",
		"work", "dev", "development",
		"code", "coding", "src", "source", "sources",
		"git", "github", "gitlab", "bitbucket",
		"desktop", "documents", "downloads", "tmp", "temp":
		return true
	}
	return false
}

func experienceShortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func mergeUniqueStrings(dst, src []string, limit int) []string {
	seen := make(map[string]bool, len(dst))
	for _, d := range dst {
		seen[d] = true
	}
	for _, s := range src {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		dst = append(dst, s)
		if limit > 0 && len(dst) >= limit {
			break
		}
	}
	return dst
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func optSubmatch(m []string, idx int) string {
	if idx >= 0 && idx < len(m) {
		return m[idx]
	}
	return ""
}

func toLowerSet(xs []string) map[string]bool {
	out := make(map[string]bool, len(xs))
	for _, x := range xs {
		out[strings.ToLower(x)] = true
	}
	return out
}

func clipExpUTF8Prefix(s string, maxBytes int) string {
	return utf8cut.Bytes(s, maxBytes)
}

func collectModulePathTechTokens(rawPkg string, out map[string]bool) {
	modPath := strings.ToLower(cleanExpToken(rawPkg))
	if modPath == "" {
		return
	}
	modPath = strings.TrimPrefix(modPath, "https://")
	modPath = strings.TrimPrefix(modPath, "http://")
	if firstSeg, rest, ok := strings.Cut(modPath, "/"); ok && isDomainHostSegment(firstSeg) {
		out[strings.Split(modPath, "@")[0]] = true
		skipOwner := strings.Contains(rest, "/")
		for idx, seg := range strings.Split(rest, "/") {
			if skipOwner && idx == 0 {
				continue
			}
			if at := strings.IndexByte(seg, '@'); at > 0 {
				seg = seg[:at]
			}
			seg = strings.Trim(seg, ".-_")
			if seg == "" {
				continue
			}
			stem, bareMajor := trimModuleMajorSuffix(seg)
			if bareMajor {
				continue
			}
			if len(seg) >= 2 && !expSyntaxStopwords[seg] && !query.IsStopWord(seg) {
				out[seg] = true
			}
			if len(stem) >= 2 && !expSyntaxStopwords[stem] && !query.IsStopWord(stem) {
				out[stem] = true
			}
		}
		return
	}
	if strings.HasPrefix(modPath, "@") && strings.Count(modPath, "/") == 1 {
		basePkg := modPath
		if at := strings.LastIndexByte(basePkg, '@'); at > 0 {
			basePkg = basePkg[:at]
		}
		out[basePkg] = true
		if _, leaf, ok := strings.Cut(basePkg, "/"); ok && len(leaf) >= 2 {
			out[leaf] = true
		}
		return
	}
	if at := strings.IndexByte(modPath, '@'); at > 0 {
		modPath = strings.Trim(modPath[:at], ".-_:")
	}
	if len(modPath) >= 2 && !expSyntaxStopwords[modPath] && !query.IsStopWord(modPath) {
		out[modPath] = true
	}
}

func collectSessionTechTokens(ms []model.Message) map[string]bool {
	out := map[string]bool{}
	addTok := func(raw string) {
		clean := cleanExpToken(raw)
		if clean == "" {
			return
		}
		if sub := normalizeExpSubject(clean); sub != "" {
			out[sub] = true
		}
	}
	addQuotedTech := func(s string) {
		if !hasExpQuoteChar(s) {
			return
		}
		forEachQuotedSpan(s, 32, func(inner string) {
			clean := cleanExpToken(inner)
			low := strings.ToLower(clean)
			if clean == "" || expSyntaxStopwords[low] || query.IsStopWord(low) {
				return
			}
			addTok(clean)
			for tok := range extractWholeExpTokens(clean) {
				if !expSyntaxStopwords[tok] && !query.IsStopWord(tok) {
					out[tok] = true
				}
			}
		})
	}
	for _, m := range ms {
		txt := clipExpUTF8Prefix(m.Text, maxExpTechScanBytes)
		switch m.Role {
		case roleCommand, roleEdit:
			if m.Role == roleCommand {
				for _, seg := range splitShellChainSegments(txt) {
					if _, pkgs := parsePackageManagerCmd(seg); len(pkgs) > 0 {
						for _, p := range pkgs {
							addTok(p)
							collectModulePathTechTokens(p, out)
						}
					}
				}
			}
			for tok := range extractWholeExpTokens(txt) {
				if isTechnicalOutputToken(tok) {
					out[tok] = true
				}
			}
			for _, tok := range extractCodeIdentifiers(txt) {
				if isTechnicalOutputToken(tok) {
					addTok(tok)
				}
			}
			addQuotedTech(txt)
		case roleToolOutput:
			for tok := range extractWholeExpTokens(txt) {
				if isTechnicalOutputToken(tok) {
					out[tok] = true
				}
			}
			for _, tok := range extractCodeIdentifiers(txt) {
				if isTechnicalOutputToken(tok) {
					addTok(tok)
				}
			}
			addQuotedTech(txt)
		case "user", "assistant":
			if IsNonHumanArtifact(txt) {
				continue
			}
			addQuotedTech(txt)
		}
	}
	return out
}

func isTechnicalOutputToken(raw string) bool {
	tok := cleanExpToken(raw)
	if tok == "" || isUnquotedPlainProseWord(tok, false) {
		return false
	}
	low := strings.ToLower(tok)
	return !expSyntaxStopwords[low] && !query.IsStopWord(low)
}

type queryFileRef struct {
	norm     string
	hasSlash bool
}

func collectQueryFiles(primary string, extra []string) []queryFileRef {
	seen := map[string]bool{}
	var out []queryFileRef
	add := func(raw string) {
		norm := cleanExpFilePath("", raw)
		if norm == "" || norm == "." || norm == ".." {
			return
		}
		low := strings.ToLower(norm)
		if seen[low] || isGenericProjectManifest(low) {
			return
		}
		seen[low] = true
		out = append(out, queryFileRef{
			norm:     norm,
			hasSlash: strings.Contains(norm, "/"),
		})
	}
	if primary != "" {
		add(primary)
	}
	for _, p := range extra {
		add(p)
	}
	return out
}

func itemMatchesAnyQueryFile(itemFiles []string, refs []queryFileRef) bool {
	if len(itemFiles) == 0 || len(refs) == 0 {
		return false
	}
	for _, ref := range refs {
		if !ref.hasSlash && isGenericBareEntryFile(ref.norm) {
			qLow := strings.ToLower(filepath.ToSlash(filepath.Clean(ref.norm)))
			for _, f := range itemFiles {
				if strings.ToLower(filepath.ToSlash(filepath.Clean(f))) == qLow {
					return true
				}
			}
			continue
		}
		if itemMatchesFile(itemFiles, ref.norm) {
			return true
		}
	}
	return false
}

func isGenericProjectManifest(norm string) bool {
	base := strings.ToLower(filepath.Base(norm))
	switch base {
	case "go.mod", "go.sum", "go.work",
		"cargo.toml", "cargo.lock",
		"package.json", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "bun.lockb",
		"pyproject.toml", "requirements.txt", "poetry.lock", "uv.lock", "setup.py", "setup.cfg",
		"gemfile", "gemfile.lock", "composer.json", "composer.lock",
		"makefile", "dockerfile", "cmakelists.txt",
		"readme.md", "agents.md", "claude.md", "gemini.md", ".gitignore":
		return true
	}
	return false
}

func isGenericBareEntryFile(norm string) bool {
	base := strings.ToLower(filepath.Base(norm))
	switch base {
	case "main.go", "main.rs", "main.py", "main.ts", "main.js",
		"index.ts", "index.tsx", "index.js", "index.jsx",
		"lib.rs", "mod.rs", "__init__.py", "app.py", "app.ts",
		"utils.go", "helpers.go", "types.go", "config.go":
		return true
	}
	return false
}

func trimZHParticle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || hasQuoteDelimiters(s) {
		return s
	}
	for _, suf := range []string{"了", "的", "吧", "啊", "呢"} {
		if trimmed, ok := strings.CutSuffix(s, suf); ok {
			if utf8.RuneCountInString(trimmed) >= 2 {
				s = trimmed
			}
		}
	}
	switch s {
	case "这个", "那个", "这样", "那样", "这种", "那种", "它们", "他们", "这些", "那些":
		return ""
	}
	if zhFramingSubject(cjkfold.String(s)) {
		return ""
	}
	return s
}

// zhSubjectOpeners are what a clause opens with when it has no subject of its
// own: a pronoun, a modal, a hedge or a connective. The definition pattern takes
// the two to eight Han runes before 就是 / 是一个 / 用来 / 负责, and in speech
// those runes are as often 我们可以, 这其实, 你应该 or 不需要 as a term — and
// each was promoted to a concept and matched, by substring, every later prompt
// that said the same everyday words. Single runes stand only for the pronouns;
// 过, 还, 再 and 只 open real terms (过滤器, 还原, 再平衡, 只读).
var zhSubjectOpeners = []string{
	"我们", "你们", "他们", "她们", "咱们", "我", "你", "他", "她", "它", "这", "那",
	"其实", "应该", "可以", "可能", "需要", "不需要", "不用", "不要", "想要", "想知道",
	"就是", "所以", "但是", "如果", "因为", "然后", "而且", "一个", "一些", "有些",
	"什么", "怎么", "为什么", "是否", "已经", "现在", "刚才", "之前", "具体",
}

// zhSubjectClosers end a run that the pattern cut in the middle of an adverb
// phrase: 这其实就 is 这其实 plus the 就 of 就是.
var zhSubjectClosers = []string{"就", "也", "都", "还", "才", "又"}

// zhFramingSubject reports whether a Han subject is framing rather than a term:
// it opens with one of the openers, closes with one of the closers, or says
// how often (过一遍, 看一下).
func zhFramingSubject(s string) bool {
	for _, p := range zhSubjectOpeners {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	for _, c := range zhSubjectClosers {
		if strings.HasSuffix(s, c) {
			return true
		}
	}
	return strings.Contains(s, "一遍") || strings.Contains(s, "一下") || strings.Contains(s, "一次")
}

func trimJapaneseParticle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || hasQuoteDelimiters(s) {
		return s
	}
	runes := []rune(s)
	for len(runes) >= 3 && unicode.Is(unicode.Hiragana, runes[len(runes)-1]) {
		runes = runes[:len(runes)-1]
	}
	return string(runes)
}

func trimKoreanParticle(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" || hasQuoteDelimiters(s) {
		return s
	}
	for _, suf := range []string{"에서", "으로", "을", "를", "은", "는"} {
		if prefix, ok := strings.CutSuffix(s, suf); ok {
			if prefix != "" && (!isPureHangul(prefix) || utf8.RuneCountInString(prefix) >= 2) {
				return prefix
			}
		}
	}
	for _, suf := range []string{"이", "가", "로", "와", "과", "의"} {
		if prefix, ok := strings.CutSuffix(s, suf); ok {
			if prefix != "" {
				last, _ := utf8.DecodeLastRuneInString(prefix)
				if !unicode.Is(unicode.Hangul, last) {
					return prefix
				}
			}
		}
	}
	return s
}

func isPureHangul(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !unicode.Is(unicode.Hangul, r) {
			return false
		}
	}
	return true
}

// reMeasurementToken matches number+unit tokens such as 120ms, 402k, or 1600B.
var reMeasurementToken = regexp.MustCompile(`(?i)^\d+(?:\.\d+)?(?:%|b|k|x|px|pt|em|rem|ms|us|ns|s|sec|secs|min|mins|h|hr|hrs|kb|mb|gb|tb|kib|mib|gib|fps|rpm|ops|qps|rps|hz|khz|mhz|ghz)$`)

// expSyntaxStopwords holds language-syntax and ultra-generic noise words
// excluded regardless of script/domain (no domain-specific noun blacklists).
var expSyntaxStopwords = map[string]bool{
	"byte": true, "bytes": true, "token": true, "tokens": true, "second": true, "seconds": true,
	"millisecond": true, "milliseconds": true, "minute": true, "minutes": true, "hour": true, "hours": true,
	"limit": true, "limits": true, "chunk": true, "chunks": true,
	"the": true, "and": true, "for": true, "with": true, "this": true, "that": true,
	"these": true, "those": true,
	"you": true, "your": true, "yours": true, "yourself": true, "yourselves": true,
	"they": true, "them": true, "their": true, "theirs": true, "themselves": true,
	"she": true, "her": true, "hers": true, "herself": true,
	"him": true, "his": true, "himself": true,
	"its": true, "itself": true,
	"our": true, "ours": true, "ourselves": true,
	"myself": true, "mine": true, "whom": true, "whose": true,
	"from": true, "into": true, "over": true, "under": true, "use": true, "using": true,
	"along": true, "aside": true, "beside": true, "besides": true, "together": true, "apart": true,
	"across": true, "around": true, "behind": true, "beyond": true, "within": true, "without": true,
	"hook": true, "hooks": true,
	"used": true, "instead": true, "when": true, "where": true, "what": true, "which": true,
	"code": true, "test": true, "tests": true, "file": true, "files": true, "error": true,
	"errors": true, "warn": true, "warning": true, "line": true, "lines": true,
	"function": true, "method": true, "struct": true, "class": true, "interface": true,
	"package": true, "module": true, "config": true, "result": true, "output": true,
	"input": true, "value": true, "values": true, "true": true, "false": true,
	"null": true, "none": true, "nil": true, "string": true, "bool": true, "err": true,
	"ctx": true, "req": true, "res": true, "main": true, "init": true, "todo": true,
	"fixme": true, "done": true, "pass": true, "fail": true, "failed": true, "passes": true,
	"sounds": true, "good": true, "okay": true, "sure": true, "fine": true, "please": true,
	"thanks": true, "test_helper": true, "stdout": true, "stderr": true,
	"worktree": true, "worktrees": true, "dead": true, "session": true, "sessions": true,
	"text": true, "branch": true, "branches": true, "commit": true, "commits": true,
	"agent": true, "agents": true, "repo": true, "repos": true, "path": true, "paths": true,
	"note": true, "notes": true, "item": true, "items": true, "word": true, "words": true,
	"step": true, "steps": true, "case": true, "cases": true, "task": true, "tasks": true,
	"tool": true, "tools": true, "log": true, "logs": true, "docs": true,
	"command": true, "commands": true, "stats": true,
	"check": true, "checks": true, "repair": true, "repairs": true,
	"name": true, "names": true, "conclusion": true, "conclusions": true,
	"record": true, "records": true, "index": true, "indexes": true, "indices": true,
	"nothing": true, "everything": true, "something": true, "anything": true,
	"empty": true, "full": true, "status": true, "summary": true, "summaries": true,
	"title": true, "titles": true, "body": true, "header": true, "headers": true,
	"footer": true, "format": true, "formats": true, "schema": true, "field": true,
	"fields": true, "column": true, "columns": true, "entry": true, "entries": true,
	"data": true, "info": true, "meta": true, "metadata": true, "detail": true,
	"details": true, "option": true, "options": true, "setting": true, "settings": true,
	"param": true, "params": true, "default": true, "defaults": true, "total": true,
	"count": true, "size": true, "version": true, "mode": true, "kind": true,
	"now": true, "safety": true, "simplicity": true, "clarity": true,
	"avoid": true, "prevent": true, "keep": true, "make": true, "testing": true,
	"type": true, "types": true, "list": true, "lists": true,
	"next": true, "previous": true, "other": true, "same": true, "different": true,
	"every": true, "each": true, "either": true, "neither": true, "both": true,
	"all": true, "any": true, "some": true, "most": true, "many": true,
	"few": true, "more": true, "less": true, "only": true, "first": true, "last": true,
	"another": true, "several": true, "various": true, "certain": true, "entire": true,
	"whole": true, "single": true, "multiple": true, "earlier": true, "older": true,
	"newer": true, "stale": true, "unused": true, "extra": true, "redundant": true, "duplicate": true,
	"internal": true,
	"давай":    true, "хорошо": true, "ладно": true, "тест": true, "тесты": true,
	"файл": true, "файлы": true, "ошибка": true, "ошибки": true, "результат": true,
	"код": true, "метод": true, "класс": true, "строка": true, "значение": true,
	"далее": true, "дальше": true, "проверим": true, "сделаем": true, "можно": true,
	"нужно": true, "просто": true, "будет": true, "было": true, "это": true,
	"сессия": true, "сессии": true, "ветка": true, "ветки": true, "текст": true,
	"задача": true, "задачи": true, "шаг": true, "шаги": true, "путь": true, "логи": true,
}
