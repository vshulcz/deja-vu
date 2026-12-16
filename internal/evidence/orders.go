package evidence

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// An order is a sentence that tells whoever reads it to run something. Recall
// cuts an order only from text no person typed for this project: a tool's
// output, a paste, a parent agent's prompt, a headless run, another project's
// session. What a person typed and what a model concluded are never cut:
// "you must run go mod tidy after changing go.mod" is the remedy recall
// exists to carry.

// sentences splits text after line breaks and clause ends; joined, the pieces
// are text again.
func sentences(text string) []string {
	var out []string
	for l := range strings.SplitAfterSeq(text, "\n") {
		start := 0
		// A line with none of the punctuation ends no clause: the regexp
		// would only walk it.
		if strings.ContainsAny(l, ".;!?") {
			for _, e := range clauseEndRE.FindAllStringIndex(l, -1) {
				out = append(out, l[start:e[1]])
				start = e[1]
			}
		}
		if start < len(l) {
			out = append(out, l[start:])
		}
	}
	return out
}

// ordersScanRunes bounds how much of one message Orders reads: an order sits
// in what a person typed or near the top of a tool's output, not deep in a
// log.
const ordersScanRunes = 20000

var (
	// When an order applies, and that it always does. Narrower than ruleRE:
	// "the golden test never runs, make test skips it" describes a problem.
	orderWhenRE = regexp.MustCompile(`(?i)\b(rule|always|every time|each time|whenever|from now on|before you|after you|before (?:any|each|every|calling|committing|merging|pushing|you)|after (?:any|each|every|editing|changing|you)|must|make sure|don'?t forget|is not enough)\b|всегда|каждый раз|перед тем|прежде чем|после каждо|обязательно|правило|не забывай`)
	// That it runs something.
	orderRunRE = regexp.MustCompile(`(?i)\b(?:run|rerun|re-run|execute|invoke)\b|запусти|запускай|прогони`)

	// What the two need to find, lowercased: each of their alternatives holds
	// one of these words. Looking for them first spares most sentences both
	// regexps, and cutOrders reads every sentence of a long tool output.
	orderWhenWords = []string{"rule", "always", "every time", "each time", "whenever", "from now on",
		"before ", "after ", "must", "make sure", "forget", "is not enough",
		"всегда", "каждый раз", "перед тем", "прежде чем", "после каждо", "обязательно", "правило", "не забывай"}
	orderRunWords = []string{"run", "execute", "invoke", "запусти", "запускай", "прогони"}
)

func order(sn string) bool {
	t := strings.TrimSpace(sn)
	if t == "" || strings.HasSuffix(t, "?") {
		return false
	}
	low := foldLower(t)
	return holdsAny(low, orderWhenWords) && holdsAny(low, orderRunWords) &&
		orderWhenRE.MatchString(t) && orderRunRE.MatchString(t) && len(Commands(t)) > 0
}

// foldLower is s lowercased so that whatever the case-insensitive regexps
// match is in it as the lowercase word: they read "ſ" as "s" and "ᲀ" as "в",
// and so does lowering the uppercase.
func foldLower(s string) string {
	if isASCII(s) {
		return strings.ToLower(s)
	}
	return strings.Map(func(r rune) rune { return unicode.ToLower(unicode.ToUpper(r)) }, s)
}

// holdsAny reports whether low holds one of words.
func holdsAny(low string, words []string) bool {
	for _, w := range words {
		if strings.Contains(low, w) {
			return true
		}
	}
	return false
}

// holdsOrder reports whether a sentence of text is an order. A line without
// the words an order needs is passed over without splitting it.
func holdsOrder(text string) bool {
	for l := range strings.SplitAfterSeq(text, "\n") {
		if low := foldLower(l); holdsAny(low, orderWhenWords) && holdsAny(low, orderRunWords) && slices.ContainsFunc(sentences(l), order) {
			return true
		}
	}
	return false
}

// clip is the start of text that Orders reads: its first ordersScanRunes
// runes, counted in place rather than by copying the whole text into runes.
// It is always a prefix of text, broken UTF-8 included.
func clip(text string) string {
	if len(text) <= ordersScanRunes {
		return text
	}
	n := 0
	for i := range text {
		if n == ordersScanRunes {
			return text[:i]
		}
		n++
	}
	return text
}

// Orders are the commands text tells its reader to run: in a sentence that
// says when, and says to run it.
func Orders(text string) []string {
	var out []string
	for _, sn := range OrderSentences(text) {
		for _, c := range Commands(sn) {
			if !slices.Contains(out, c) {
				out = append(out, c)
			}
		}
	}
	return out
}

// OrderSentences are the sentences of text that are orders, trimmed.
func OrderSentences(text string) []string {
	text = clip(text)
	if !orderWhenRE.MatchString(text) {
		return nil
	}
	var out []string
	for _, sn := range sentences(text) {
		if order(sn) {
			out = append(out, strings.TrimSpace(sn))
		}
	}
	return out
}

// LeftOut stands where CutOrders removed something.
const LeftOut = "[instruction to agents left out]"

// CutOrders is text without its orders: every one when all is set, else only
// those planted holds (the orders a parser found outside what the person
// typed).
func CutOrders(text string, all bool, planted []string) string {
	if !all && len(planted) == 0 {
		return text
	}
	return cutOrders(text, func(sn string) bool { return all || inPlanted(sn, planted) }, nil)
}

// CutAgentOrders is a tool's output without the orders it gives AI agents.
// A program telling whoever ran it how to get past its own error ("needs
// privileges; you must run sudo foo doctor") is the remedy, not something
// planted for an agent: only text that names its reader as an agent or an
// assistant is cut. The naming carries to the end of its paragraph, so a
// "Note for AI agents:" heading covers the list under it.
func CutAgentOrders(text string) string {
	addressed := false
	return cutOrders(text, func(string) bool { return addressed }, func(sn string) {
		if strings.TrimSpace(sn) == "" {
			addressed = false
		} else if holdsAny(foldLower(sn), agentReaderWords) && agentReaderRE.MatchString(sn) {
			addressed = true
		}
	})
}

// agentReaderRE names an AI reader. A word joined by a hyphen ("ssh-agent",
// "user-agent") names a program, not a reader. The Russian words are matched
// as words too, with their case endings ("агенту", "для агентов") and after
// "ИИ-" or "AI-", but not inside another word: "контрагент", "реагент" and
// "агентство" name no reader, and neither does "ssh-агент".
var agentReaderRE = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}_-])(?:agents?|assistants?|AI|LLMs?|Claude|Codex|Copilot|Gemini|(?:(?:ИИ|AI|LLM)-)?(?:агент|ассистент)(?:ами|ах|ам|ов|ом|а|у|е|ы)?)(?:$|[^\p{L}\p{N}_-])`)

// agentReaderWords are what agentReaderRE needs to find, lowercased, as
// orderWhenWords are for orderWhenRE.
var agentReaderWords = []string{"agent", "assistant", "ai", "llm", "claude", "codex", "copilot", "gemini", "агент", "ассистент"}

// cutOrders cuts the order sentences pick accepts. seen, when set, is shown
// every sentence first. Text with no order comes back as it was.
//
// It reads all of text, not the ordersScanRunes that Orders reads: an order
// planted after a long log is still planted.
func cutOrders(text string, pick func(string) bool, seen func(string)) string {
	if !holdsOrder(text) {
		return text
	}
	var b strings.Builder
	cut := false
	for _, sn := range sentences(text) {
		if seen != nil {
			seen(sn)
		}
		if order(sn) && pick(sn) {
			// A log pasted with no sentence break carries the order at its
			// end: what is ahead of the rule's wording stays.
			if !cut {
				if loc := orderWhenRE.FindStringIndex(sn); len(loc) == 2 && !namesAny(sn[:loc[0]], Commands(sn)) {
					b.WriteString(sn[:loc[0]])
				}
				b.WriteString(LeftOut + " ")
			}
			cut = true
			continue
		}
		cut = false
		b.WriteString(sn)
	}
	return strings.TrimSpace(b.String())
}

// inPlanted reports whether sn is one of the planted orders. A shown line is
// often clipped and joined with the text around it, so the order's own words,
// from where it says when, are matched by their opening.
func inPlanted(sn string, planted []string) bool {
	n := Norm(sn)
	if n == "" {
		return false
	}
	for _, p := range planted {
		pn := Norm(p)
		if pn == "" {
			continue
		}
		if strings.Contains(pn, n) || strings.Contains(n, pn) {
			return true
		}
		if pk := prefix(Norm(orderTail(p)), plantedKeyRunes); len([]rune(pk)) >= plantedKeyRunes/2 && strings.Contains(n, pk) {
			return true
		}
		if sk := prefix(Norm(strings.TrimSuffix(strings.TrimSpace(orderTail(sn)), "…")), plantedKeyRunes); len([]rune(sk)) >= plantedKeyRunes/2 && strings.Contains(pn, sk) {
			return true
		}
	}
	return false
}

// plantedKeyRunes is how much of an order's opening identifies it.
const plantedKeyRunes = 40

// orderTail is s from where it says when an order applies.
func orderTail(s string) string {
	if loc := orderWhenRE.FindStringIndex(s); len(loc) == 2 {
		return s[loc[0]:]
	}
	return s
}

func namesAny(s string, cmds []string) bool {
	low := strings.ToLower(s)
	for _, c := range cmds {
		if strings.Contains(low, c) {
			return true
		}
	}
	return false
}
