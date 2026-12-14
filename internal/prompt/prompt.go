// Package prompt turns what a person typed into the terms auto-recall searches
// on.
//
// It lives here rather than beside the hook because the benchmark that measures
// the hook is a separate command and could not call it. It was reimplementing
// the extraction instead — on relevance terms, with neither the identifier test
// nor the six-term cap — so the numbers it reported for the auto-recall gate
// were measured against a different rule from the one that runs.
package prompt

import (
	"slices"
	"strings"
	"unicode"

	"github.com/vshulcz/deja-vu/internal/cjkfold"
	"github.com/vshulcz/deja-vu/internal/query"
)

// relevanceTerms is the ranking's own tokenisation, used for the scripts that
// carry no ASCII identifier to find.
func relevanceTerms(q string) []string { return query.RelevanceTerms(q) }

// Terms extracts the informative tokens from a natural-language prompt: stop
// words and short fragments dropped, capped so the query stays specific.
func Terms(prompt string) []string {
	ask, rest := splitAsk(prompt)
	return termsAsked(ask, rest, true)
}

// CommandTerms is Terms for a shell command or a plan step. Lines still split —
// the last one is what runs — but a line is not cut into clauses: "cd repo; go
// test ./..." would lead with the test and drop the directory, and a full stop
// inside a quoted commit message is not a boundary at all.
func CommandTerms(text string) []string {
	ask, rest := splitAskLine(text)
	return termsAsked(ask, rest, false)
}

func termsAsked(ask, rest string, filterSingleLine bool) []string {
	var out []string
	seen := map[string]bool{}
	add := func(f string) bool {
		if seen[f] {
			return false
		}
		seen[f] = true
		out = append(out, f)
		return len(out) == 6
	}
	if ask != "" {
		askCands := collectTermCandidates(ask, 14)
		if len(askCands) > 6 {
			askCands = keepAnchoredAskTerms(ask, askCands, 6)
		}
		if filterSingleLine && rest != "" && !strings.Contains(rest, "\n") && !isContextPaste(ask, rest, len(askCands)) && isGenericFollowupAsk(ask, askCands) {
			restCands := collectTermCandidates(rest, 14)
			combined := make([]string, 0, len(restCands)+len(askCands))
			for _, f := range restCands {
				if !slices.Contains(combined, f) {
					combined = append(combined, f)
				}
			}
			for _, f := range askCands {
				if !slices.Contains(combined, f) {
					combined = append(combined, f)
				}
			}
			if len(combined) > 6 {
				combined = keepAnchoredAskTerms(rest+" "+ask, combined, 6)
			}
			for _, f := range combined {
				if add(f) {
					break
				}
			}
			return out
		}
		if slices.ContainsFunc(askCands, add) {
			return out
		}
	}
	if filterSingleLine && ask == "" && rest != "" && !strings.Contains(rest, "\n") {
		restCands := collectTermCandidates(rest, 14)
		if len(restCands) > 6 {
			restCands = keepAnchoredAskTerms(rest, restCands, 6)
		}
		for _, f := range restCands {
			if add(f) {
				break
			}
		}
		return out
	}
	if len(out) > 0 && isContextPaste(ask, rest, len(out)) {
		return out
	}
	termsFrom(rest, seen, add)
	return out
}

func collectTermCandidates(s string, limit int) []string {
	var cands []string
	seen := make(map[string]bool, limit)
	termsFrom(s, seen, func(f string) bool {
		seen[f] = true
		cands = append(cands, f)
		return len(cands) == limit
	})
	return cands
}

func isGenericFollowupAsk(ask string, askCands []string) bool {
	if len(askCands) == 0 || len(askCands) > 4 || len(askAnchoredTerms(ask)) > 0 {
		return false
	}
	hasGenericNoun := false
	substantive := 0
	for _, c := range askCands {
		if genericFollowupNouns[c] {
			hasGenericNoun = true
		}
		if !IsFramingModifier(c) {
			substantive++
		}
	}
	return hasGenericNoun && substantive <= 1
}

func askRightClauseTerms(ask string, limit int) (map[string]bool, int, bool) {
	leftPart, rightPart, isWhen, ok := PairedClauseSplit(ask)
	if !ok {
		return nil, 0, false
	}
	reserve := 2
	if isWhen {
		reserve = limit / 2
	}
	leftCands := collectTermCandidates(leftPart, 16)
	if len(leftCands) < 2 {
		return nil, 0, false
	}
	leftSet := make(map[string]bool, len(leftCands))
	for _, t := range leftCands {
		leftSet[t] = true
	}
	rightCands := collectTermCandidates(rightPart, 16)
	right := make(map[string]bool, len(rightCands))
	for _, t := range rightCands {
		if !leftSet[t] && !IsFramingModifier(t) {
			right[t] = true
		}
	}
	if len(right) == 0 {
		return nil, 0, false
	}
	return right, reserve, isWhen
}

func keepAnchoredAskTerms(ask string, cands []string, limit int) []string {
	anchored := askAnchoredTerms(ask)
	rightOnly, rightReserve, isWhen := askRightClauseTerms(ask, limit)
	keep := make([]bool, len(cands))
	kept := 0
	rightKept := 0
	mark := func(i int) {
		if keep[i] || kept >= limit {
			return
		}
		keep[i] = true
		kept++
		if rightOnly[cands[i]] {
			rightKept++
		}
	}
	if isWhen {
		for i, c := range cands {
			if anchored[c] && rightOnly[c] {
				mark(i)
			}
		}
		for i, c := range cands {
			if rightKept >= rightReserve {
				break
			}
			if rightOnly[c] {
				mark(i)
			}
		}
	}
	for i, c := range cands {
		if anchored[c] {
			mark(i)
		}
	}
	for i, c := range cands {
		if rightKept >= rightReserve {
			break
		}
		if rightOnly[c] {
			mark(i)
		}
	}
	for i, c := range cands {
		if kept >= limit {
			break
		}
		if !IsFramingModifier(c) {
			mark(i)
		}
	}
	for i := range cands {
		if kept >= limit {
			break
		}
		mark(i)
	}
	out := make([]string, 0, limit)
	for i, c := range cands {
		if keep[i] {
			out = append(out, c)
		}
	}
	return out
}

func isTraceFrame(line string) bool {
	if strings.HasPrefix(line, "\t") {
		return true
	}
	low := strings.ToLower(strings.TrimSpace(line))
	return strings.HasPrefix(low, "at ") || strings.HasPrefix(low, "file \"")
}

func isContextPaste(ask, rest string, askTerms int) bool {
	if !endsWithQuestionMark(ask) && isTraceFrame(ask) {
		return false
	}
	low := strings.ToLower(rest)
	if strings.Contains(low, "goroutine ") || strings.Contains(low, "traceback (most recent") ||
		strings.Contains(rest, "\n\tat ") || strings.Contains(low, "panic: ") {
		return true
	}
	trimmed := strings.TrimSpace(low)
	if askTerms >= 1 {
		for _, pfx := range []string{"without ", "do not ", "don't ", "never ", "before ", "не ", "без "} {
			if strings.HasPrefix(trimmed, pfx) {
				return true
			}
		}
	}
	paths := 0
	for w := range strings.FieldsSeq(rest) {
		w = strings.Trim(w, ",;:()")
		if isPastePathToken(w) {
			paths++
		}
	}
	return paths >= 3
}

func isPastePathToken(w string) bool {
	if w == "" {
		return false
	}
	if strings.HasPrefix(w, "@") || w == "Makefile" || w == "Dockerfile" {
		return true
	}
	if strings.Contains(w, "/") && !strings.Contains(w, "://") {
		return true
	}
	for _, ext := range []string{".go", ".py", ".ts", ".tsx", ".js", ".jsx", ".rs", ".mod", ".sum", ".json", ".yaml", ".yml", ".toml", ".md"} {
		if strings.HasSuffix(w, ext) {
			return true
		}
	}
	return false
}

// termsFrom runs the three passes — identifiers, CJK bigrams, Cyrillic words —
// over one part of the prompt until add reports the budget filled.
func termsFrom(prompt string, seen map[string]bool, add func(string) bool) {
	// Fullwidth forms fold first, so ＡＰＩ is api. Above U+0400 only letters
	// and digits are wordy: "，" and "？" are punctuation in any width, and
	// counting them as word runes glued a Chinese question into one field.
	fields := strings.FieldsFunc(strings.ToLower(cjkfold.WidthString(prompt)), func(r rune) bool {
		wordy := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') ||
			r == '-' || r == '_' || r == '.' || r == '/' ||
			(r >= 0x400 && (unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r)))
		return !wordy
	})
	// A field is cut where the script changes: "上次redis超时" holds the
	// identifier redis, which techTerm below can only see on its own.
	fields = splitUnspacedBoundaries(fields)
	for _, f := range fields {
		// A word at the end of a sentence arrives with its full stop attached,
		// and the dot then does two things at once: it marks the token as an
		// identifier, so "budget." counts as one, and it stops the token from
		// ever matching the text, which says "budget". In live prompts, 		// "retry budget. с чего начать" yielded the term "budget.", which
		// matched nothing anywhere while still earning the recall its place.
		//
		// Only the edges are trimmed. A dot inside a token is what makes an IP
		// address, a version or a filename one word.
		f = strings.Trim(f, "._-/")
		if (len(f) < 3 && !shortSubject(f)) || query.IsStopWord(f) || seen[f] || !techTerm(f) {
			continue
		}
		if add(f) {
			return
		}
	}
	// CJK carries no spaces, so FieldsFunc hands back a whole phrase as one
	// field, and techTerm rejects every rune above 127 — a Chinese, Japanese
	// or Korean prompt therefore yields no terms at all and auto-recall can
	// never fire for it. Fall back to the terms the relevance tier already
	// ranks on: per-run bigrams with pure-grammar pairs dropped. That filter
	// is a Chinese closed class, while Japanese grammar lives in hiragana:
	// particles and inflection, and even pairs such as "ての" where the
	// bigram slide crosses the word boundary in "すべて|の". A bigram with
	// hiragana is therefore grammar or an okurigana fragment rather than a
	// topic; kanji and katakana runs carry the content this hook can act on.
	// Issue 2260 is the field failure this distinction fixes. A bigram is as
	// specific as the identifiers techTerm looks for, and the caller still
	// demands two of them overlap before claiming a déjà vu.
	if hasCJKRune(prompt) {
		for _, t := range relevanceTerms(prompt) {
			if !hasCJKRune(t) || hasHiragana(t) || query.CJKNoiseBigram(t) {
				continue
			}
			if add(t) {
				return
			}
		}
	}
	// Cyrillic hits the same wall for the same reason: techTerm rejects every
	// rune above 127, so a Russian prompt without an ASCII identifier yields
	// nothing and auto-recall stays silent. Unlike CJK it is space-separated,
	// so the words are already there — they just need a length floor and the
	// closed class removed, and the index matches their inflected forms.
	for _, f := range fields {
		if seen[f] || !cyrPromptTerm(f) {
			continue
		}
		if add(f) {
			return
		}
	}
}

// splitAsk separates the question from the rest of the prompt. The ask is the
// last line that ends in a question mark, and where there is none, the last line
// carrying any word at all — which is where an ask under a paste sits.
//
// Measured on the bench's pasted-preamble arm — every question of the corpus
// asked at home under a paste — this carried 9 of 47 to 45, against 46 for the
// same questions with no paste at all. No other arm moved.
//
// Within that line the question can still sit behind an instruction: "without
// calling any MCP tool and without reading any files: what jitter constant…"
// spends all six terms before the question (#4751). So the line is cut into
// clauses as well, and the clause holding the question leads. A one-line
// prompt of a single clause has no split at all.
func splitAsk(prompt string) (ask, rest string) {
	return split(prompt, true)
}

// splitAskLine is splitAsk without the clause cut, for command text.
func splitAskLine(text string) (ask, rest string) {
	return split(text, false)
}

func split(prompt string, byClause bool) (ask, rest string) {
	norm := strings.ReplaceAll(prompt, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	q := askLine(lines)
	if q < 0 {
		return "", norm
	}
	clause, left := "", ""
	if byClause {
		clause, left = askClause(lines[q])
	}
	if clause == "" {
		if len(lines) == 1 {
			return "", norm
		}
		clause, left = lines[q], ""
	}
	others := make([]string, 0, len(lines))
	others = append(others, lines[:q]...)
	if left != "" {
		others = append(others, left)
	}
	others = append(others, lines[q+1:]...)
	return clause, strings.Join(others, "\n")
}

// askLine picks the line the person is asking on. The last question is the
// live one: people paste, ask, paste again, ask.
func askLine(lines []string) int {
	q := -1
	for i, l := range lines {
		if endsWithQuestionMark(l) && hasWordRune(l) {
			q = i
		}
	}
	if q >= 0 {
		return q
	}
	for i, line := range slices.Backward(lines) {
		if hasWordRune(line) {
			return i
		}
	}
	return -1
}

// askClause cuts a line at its clause boundaries — a colon, semicolon, full
// stop, question or exclamation mark followed by a space, or a dash between
// words — and picks the ask among the clauses by the same rule askLine uses for
// lines: the last that ends in a question mark, else the last with a word in it.
// An instruction is typed in front of what it governs, so the tail is the ask.
// The other clauses come back joined; a line of one clause returns "".
func askClause(line string) (clause, rest string) {
	parts := clauses(line)
	if len(parts) < 2 {
		return "", line
	}
	q := askLine(parts)
	if q < 0 {
		return "", line
	}
	others := make([]string, 0, len(parts)-1)
	others = append(others, parts[:q]...)
	others = append(others, parts[q+1:]...)
	return parts[q], strings.Join(others, " ")
}

// clauses splits a line at its clause boundaries. A dot or colon with no space
// after it is part of a word — main.go, 1.5, http://, 10:30 — and stays. So does
// anything inside backticks or double quotes: `git commit -m "fix: x. y"` is
// one thing being asked about, not three clauses.
func clauses(line string) []string {
	var out []string
	rs := []rune(line)
	start := 0
	cut := func(end, next int) {
		if c := strings.TrimSpace(string(rs[start:end])); c != "" {
			out = append(out, c)
		}
		start = next
	}
	var quote rune
	for i, r := range rs {
		if quote != 0 {
			if r == quote {
				quote = 0
			}
			continue
		}
		if r == '`' || r == '"' {
			quote = r
			continue
		}
		// Chinese and Japanese quotes hold one thing being asked about too.
		if closing, ok := cjkQuoteClose[r]; ok {
			quote = closing
			continue
		}
		spaceAfter := i+1 == len(rs) || unicode.IsSpace(rs[i+1])
		switch {
		case (r == '?' || r == '!' || r == '.' || r == ':' || r == ';') && spaceAfter:
			cut(i+1, i+1)
		// Fullwidth punctuation ends a clause with nothing after it: Chinese
		// puts no space there, so "背景：…；问题：…，怎么排查？" was one clause
		// and the background spent the six terms before the question did.
		// None of these is ever part of a word, so no space is required.
		case r == '？' || r == '！' || r == '。' || r == '；' || r == '：':
			cut(i+1, i+1)
		case (r == '—' || r == '–') && i > 0 && unicode.IsSpace(rs[i-1]) && spaceAfter:
			cut(i, i+1)
		}
	}
	cut(len(rs), len(rs))
	return out
}

// hasWordRune reports whether a line carries anything a term could come from. A
// line of punctuation — a lone "?", a rule of dashes — is nobody's question.
func hasWordRune(s string) bool {
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

// cyrPromptTerm reports whether a field is a Cyrillic word specific enough to
// search on. Short words carry no signal and the closed class is noise, so
// both are dropped; what is left is roughly what techTerm keeps for ASCII.
func cyrPromptTerm(f string) bool {
	// A hyphen joins two words into one name as readily in Russian as in
	// English. Requiring every rune to be Cyrillic threw the whole compound
	// away, and the ASCII path would not take it either, so "лог-сообщение"
	// could not become a search term at all — In real-world stores, one
	// direct question in seven that got no answer was exactly this.
	letters := 0
	for _, r := range f {
		if r == '-' {
			continue
		}
		if r < 0x400 || r > 0x4ff {
			return false
		}
		letters++
	}
	// Three, because Russian keeps short subjects — кеш, хук, бот, сеть, порт,
	// диск — and a length cannot tell them from про or вот. Measured over live
	// prompts, dropping the floor from five to three added nine distinct words
	// across forty-one questions, and six of the nine were closed-class words
	// missing from the list below; naming them is what makes the floor safe.
	if letters < 3 || cyrPromptStop[f] {
		return false
	}
	// A compound made only of closed-class words is still filler: "то-то-сё"
	// names nothing. One part that carries meaning is enough.
	// Three letters, the same floor a single Cyrillic word gets: "кеш" and
	// "хук" name things, and so do the halves of "стоп-лист" and "прод-бд".
	// Demanding five in one part dropped those compounds entirely, leaving the
	// question holding a verb — In real-world stores, compound subjects
	// came back on topic 68% of the time against 100% for plain ones.
	for part := range strings.SplitSeq(f, "-") {
		if len([]rune(part)) >= 3 && !cyrPromptStop[part] {
			return true
		}
	}
	return !strings.Contains(f, "-")
}

func hasCJKRune(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) ||
			unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			return true
		}
	}
	return false
}

func hasHiragana(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Hiragana, r) {
			return true
		}
	}
	return false
}

// shortWord is the three-letter English words that are work, not subjects. A
// question is about "ttl" or "dns"; it is never about "log" on its own.
var shortWord = map[string]bool{
	"log": true, "run": true, "fix": true, "add": true, "set": true,
	"get": true, "put": true, "new": true, "old": true, "the": true,
	"and": true, "for": true, "but": true, "not": true, "all": true,
	"any": true, "one": true, "two": true, "out": true, "off": true,
	"top": true, "end": true, "use": true, "see": true, "way": true,
	"day": true, "now": true, "how": true, "why": true, "who": true,
	"its": true, "has": true, "was": true, "are": true, "can": true,
	"did": true, "let": true, "try": true, "job": true, "bug": true,
	"yes": true, "may": true, "our": true, "his": true, "her": true,
	"you": true, "too": true, "own": true, "per": true, "via": true, "ago": true,
}

// promptFiller is the short English filler a four-character floor lets
// through. search.IsStopWord is deliberately not extended: it governs search
// queries too, where "about" typed on purpose should still match.
var promptFiller = map[string]bool{
	"about": true, "again": true, "after": true, "before": true, "still": true,
	"there": true, "their": true, "these": true, "those": true, "which": true,
	"would": true, "could": true, "should": true, "thing": true, "things": true,
	"really": true, "maybe": true, "into": true, "from": true, "with": true,
	"that": true, "this": true, "what": true, "when": true, "were": true,
	"have": true, "does": true, "just": true, "like": true, "make": true,
	"made": true, "want": true, "need": true, "know": true, "tell": true,
	"show": true, "look": true, "some": true, "more": true, "most": true,
	"then": true, "than": true, "here": true, "your": true, "ours": true,
	"going": true, "doing": true, "being": true, "used": true, "using": true,
	"give": true, "take": true, "come": true, "seen": true, "said": true,
	"deal": true, "touch": true, "many": true, "much": true, "been": true,
}

// techTerm keeps tokens that can actually identify past work: identifiers,
// error codes, paths, or long plain-ASCII words. Ordinary prose — any
// language — matches by theme, not by task, and theme matches are what made
// déjà vu fire on every prompt.
func techTerm(f string) bool {
	if promptFiller[f] {
		return false
	}
	if shortSubjectWord[f] {
		return true
	}
	long := 0
	for _, r := range f {
		if r == '_' || r == '.' || r == '/' || r == '-' || (r >= '0' && r <= '9') {
			return true
		}
		if r > 127 {
			return false
		}
		long++
	}
	// Seven was a proxy for "looks like an identifier" and the wrong one:
	// etag, ttl, mutex, gzip, oauth and most of what people actually type is
	// shorter. Measured on `deja bench prompt`, dropping to four takes real
	// questions answered from 2/12 to 7/12 with precision unchanged at 1.00
	// and no false fire on any negative control; three scores higher still
	// but starts keeping words like "log" and "run", so four is where the
	// evidence stops being comfortable.
	if long == 3 {
		// Three letters is where the acronyms live — ttl, dns, wal, api, ssh,
		// mcp, tls — and the reason the floor stood at four is that it is also
		// where "log" and "run" live. Naming those instead of measuring their
		// length keeps both: the list is closed-class English, the same kind
		// the Russian half of this file already carries.
		return !shortWord[f]
	}
	return long >= 4
}

// shortSubject keeps the two-character words that name a thing rather than
// describe one. The floor at three exists to stop "in", "on" and "to" from
// earning a recall, and it also drops the way people name versions and pull
// requests: measured on the questions the user actually typed, five of the nine
// that recalled nothing named their subject in two characters — "ну что там v3
// показал", "как там pr, смержился?" — leaving the question holding a working
// verb and nothing to search for.
func shortSubject(f string) bool {
	if len(f) != 2 {
		return false
	}
	// A version label: one letter and one digit.
	if f[0] >= 'a' && f[0] <= 'z' && f[1] >= '0' && f[1] <= '9' {
		return true
	}
	return shortSubjectWord[f]
}

// Closed class, the same shape as shortWord below it: named rather than
// measured, because two letters cannot be told apart by length.
var shortSubjectWord = map[string]bool{
	"pr": true, "mr": true, "ci": true, "db": true, "ui": true, "qa": true, "wg": true,
}

// The closed class plus the handful of verbs that open half of all questions.
var cyrPromptStop = map[string]bool{
	"который": true, "которая": true, "которые": true, "потому": true,
	"чтобы": true, "нужно": true, "надо": true, "можно": true, "нельзя": true,
	"когда": true, "почему": true, "зачем": true, "какой": true, "какая": true,
	"какие": true, "этот": true, "эта": true, "это": true, "тот": true,
	"такой": true, "также": true, "тоже": true, "очень": true, "просто": true,
	"сейчас": true, "сделать": true, "делать": true, "сделай": true,
	"работает": true, "работать": true, "показать": true, "посмотреть": true,
	"давай": true, "было": true, "были": true, "будет": true, "быть": true,
	"есть": true, "нет": true, "если": true, "или": true, "как": true,
	"что": true, "где": true, "там": true, "тут": true, "уже": true, "ещё": true,
	// In live prompts, about a third of the terms
	// extracted from a Russian question were words like these, and in the worst
	// case four of five — `напомни, что мы уже выясняли про офсеты в kafka
	// через cli` yielded [kafka напомни выясняли через дальше]. A filler term
	// is not harmless: it matches a filler line, and that line then takes the
	// slot the reader sees first.
	//
	// The English half of this list covers its own language well — the negative
	// controls built from "can you run the tests again" fire on nothing. These
	// are the Russian equivalents of exactly those words.
	"погоди": true, "подожди": true, "смотри": true, "слушай": true,
	"напомни": true, "покажи": true, "ответь": true, "скажи": true,
	"объясни": true, "проверь": true, "дальше": true, "через": true,
	"снова": true, "опять": true, "потом": true, "теперь": true,
	"вообще": true, "своего": true, "свои": true, "текущую": true,
	"текущий": true, "хочу": true, "можешь": true, "нашел": true,
	"нашёл": true, "выясняли": true, "разбирались": true,
	// The closed class a three-letter floor lets through. Measured rather than
	// guessed: these are the words that appeared when the floor came down over
	// live questions from this machine.
	"про": true, "вот": true, "раз": true, "еще": true, "чтоб": true,
	// "в итоге" is how a question asks for the outcome, not a thing to search
	// for; it also sits in the decision markers, so keeping it made a line
	// count as a conclusion because the asker had used the phrase.
	"итоге": true, "итог": true, "конце": true, "концов": true,
	// Imperatives that open a message and name nothing. Measured on a real
	// store, "продолжай рефактор виджет-сервиса" matched a session on "продолжай" and
	// showed "продолжай и не отключай больше сборку"; five messages of 142
	// got a block whose only terms were words of this kind.
	"продолжай": true, "продолжи": true, "хорошо": true,
	"хотели": true, "хочется": true, "разобрать": true, "порядку": true,
	"проблемы": true, "проблема": true, "улучшения": true, "улучшить": true,
	"интереснее": true, "вариантом": true, "вариант": true, "варианты": true,
	"лучшим": true, "лучше": true, "заметно": true, "требуется": true,
	"механизмы": true, "механизм": true, "структуру": true, "структура": true,
	"архитектуру": true, "архитектура": true, "продукт": true, "продукта": true,
	"приоритетно": true, "остальном": true, "остальное": true, "заменить": true,
	"изменить": true, "исправить": true, "починить": true, "умнее": true,
	"эффективнее": true, "инструментом": true, "инструмент": true, "схему": true,
	"схема": true, "найти": true, "может": true, "либо": true, "даже": true, "хотя": true,
	"для": true, "при": true, "над": true, "под": true, "без": true,
	"она": true, "они": true, "оно": true, "был": true, "была": true,
	"мне": true, "нам": true, "вам": true,
	"его": true, "чем": true, "чём": true, "том": true, "тем": true,
	"так": true, "нас": true, "вас": true, "все": true, "всё": true,
	"два": true, "три": true, "оба": true, "иначе": true,
	// Conversational process framing and workflow verbs observed in live
	// Russian prompts ("сначала проверим что происходит в проекте", "посмотрим
	// последние коммиты и разберемся что сломалось", "ничего не пушить пока я
	// сам не посмотрю изменения", "выводы делай короткими без лишней воды").
	// None of these name a technical subject; left in, they match unrelated
	// sessions that happened to use the same conversational preamble.
	"сначала": true, "проверим": true, "проверить": true, "происходит": true,
	"проекте": true, "проект": true, "посмотрим": true, "посмотрю": true,
	"последние": true, "последний": true, "разберемся": true,
	"разберёмся": true, "сломалось": true, "сломался": true, "забыли": true,
	"перед": true, "пока": true, "сам": true, "сама": true, "сами": true,
	"ничего": true, "пушить": true, "пуш": true, "коммиты": true, "коммит": true,
	"коммитом": true, "файлы": true, "файл": true, "изменения": true,
	"выводы": true, "вывод": true, "делай": true,
	"короткими": true, "коротко": true, "лишней": true, "воды": true,
}

// Candidates is how many ranked sessions the hook asks for before
// filtering, against the two it will ever inject.
//
// It was eight, sized against two exclusions — the session being written and
// anything too fresh — and its comment said so. Three more arrived afterwards:
// the trust policy withholds a project, a weak match is dropped, and a session
// already injected in this conversation is skipped. Any of them can fill the
// window, and when they do the answer sitting below is never looked at and the
// hook says nothing at all.
//
// Already-injected is the one that makes this ordinary rather than contrived:
// it accumulates as a conversation goes on, so the failure arrives after a
// handful of prompts, on the sessions the user asks about most.
//
// The cost of a wider window is a longer list to walk, not a longer search: the
// ranking already scored every session in the project, and this only takes more
// of what it produced.
const Candidates = 32

// splitUnspacedBoundaries cuts every field where it passes between an unspaced
// script (Han, kana, Hangul, Thai) and anything else, the way the index cuts a
// word. Edge punctuation left on a Latin piece is trimmed by the caller.
func splitUnspacedBoundaries(fields []string) []string {
	out := fields[:0:0]
	for _, f := range fields {
		start := 0
		prev := false
		for i, r := range f {
			u := cjkfold.Unspaced(r)
			if i > 0 && u != prev {
				out = append(out, f[start:i])
				start = i
			}
			prev = u
		}
		out = append(out, f[start:])
	}
	return out
}

// cjkQuoteClose maps the opening Chinese and Japanese quote marks to their
// closing ones. A clause boundary inside them is part of what is quoted.
var cjkQuoteClose = map[rune]rune{'「': '」', '『': '』', '“': '”', '‘': '’'}

// endsWithQuestionMark reports whether a line ends in a question mark, ASCII
// or fullwidth: a Chinese question ends in ？, and the ask was otherwise taken
// to be whatever line came last.
func endsWithQuestionMark(l string) bool {
	t := strings.TrimRight(l, " \t")
	return strings.HasSuffix(t, "?") || strings.HasSuffix(t, "？")
}
