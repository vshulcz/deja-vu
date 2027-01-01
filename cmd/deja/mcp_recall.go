package main

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/app"
	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/nfcfold"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/usage"
	"github.com/vshulcz/deja-vu/internal/utf8cut"
)

const defaultRecallLimit = 5

func checkRecallWindow(limit, offset int) error {
	if offset > math.MaxInt-limit {
		return errors.New("recall: offset plus limit is too large")
	}
	return nil
}

var recallDecisionPivotCues = []string{
	"switching from ",
	"switched from ",
	"switched to ",
	"replaced ",
	"instead of ",
	"decision:",
	"decided to use ",
	"we moved to ",
	"actually, we ",
	"ended up using ",
	"ended up with ",
	"settled on ",
	"reverted ",
	"rolled back ",
	"went with ",
	"перешли на ",
	"заменили ",
	"вместо ",
	"решили использовать ",
	"в итоге ",
	"остановились на ",
	"откатили ",
	"вернули ",
}

func hasRecallDecisionPivot(s string) bool {
	if s == "" {
		return false
	}
	low := strings.ToLower(s)
	for _, cue := range recallDecisionPivotCues {
		if strings.Contains(low, cue) {
			return true
		}
	}
	return false
}

func attachAnswerFromSession(h *search.Hit, full model.Session, queryText, anchor string) {
	anchorIdx := -1
	for mi, m := range full.Messages {
		if m.Text != anchor {
			continue
		}
		if m.Role == "user" {
			anchorIdx = mi
			break
		}
		if m.Role == "assistant" && anchorIdx < 0 {
			anchorIdx = mi
		}
	}
	if anchorIdx < 0 {
		return
	}
	anchorIsAssistant := full.Messages[anchorIdx].Role == "assistant"
	turnStart := anchorIdx
	if anchorIsAssistant {
		for turnStart > 0 && full.Messages[turnStart].Role != "user" {
			turnStart--
		}
		if full.Messages[turnStart].Role != "user" {
			turnStart = anchorIdx
		}
	}
	var origAns string
	if anchorIsAssistant {
		origAns = search.DecisionText(full.Messages[anchorIdx].Text)
	} else {
		origAns = search.AnswerAfter(full.Messages, turnStart)
	}
	about := contentWords(queryText)
	for w := range contentWords(full.Messages[turnStart].Text) {
		about[w] = true
	}
	for w := range contentWords(anchor) {
		about[w] = true
	}
	for w := range contentWords(origAns) {
		about[w] = true
	}
	pivAns := ""
	sawLaterUser := false
	limit := min(len(full.Messages), anchorIdx+64)
	for mj := anchorIdx + 1; mj < limit; mj++ {
		msg := full.Messages[mj]
		if msg.Role == "user" {
			sawLaterUser = true
			continue
		}
		if (!sawLaterUser && !anchorIsAssistant) || msg.Role != "assistant" || !hasRecallDecisionPivot(msg.Text) {
			continue
		}
		if len(about) > 0 && !sharesAWord(contentWords(msg.Text), about) {
			continue
		}
		if cand := search.DecisionText(msg.Text); cand != "" {
			pivAns = cand
		}
	}
	if pivAns != "" {
		if slices.ContainsFunc(h.Snippets, func(sn string) bool { return strings.Contains(sn, pivAns) }) {
			return
		}
		replaced := false
		if origAns != "" || anchorIsAssistant {
			for k, sn := range h.Snippets {
				if strings.HasPrefix(sn, search.UserRuleLabel) {
					continue
				}
				plain := strings.TrimPrefix(sn, "→ ")
				if (origAns != "" && (strings.Contains(sn, origAns) || (plain != "" && strings.Contains(origAns, plain)))) ||
					(anchorIsAssistant && strings.Contains(sn, anchor)) {
					h.Snippets[k] = "→ " + pivAns
					replaced = true
					break
				}
			}
		}
		if !replaced {
			if len(h.Snippets) < 3 {
				h.Snippets = append(h.Snippets, "→ "+pivAns)
			} else if last := len(h.Snippets) - 1; !strings.HasPrefix(h.Snippets[last], search.UserRuleLabel) {
				h.Snippets[last] = "→ " + pivAns
			}
		}
	} else if !anchorIsAssistant && origAns != "" && len(h.Snippets) < 3 {
		h.Snippets = append(h.Snippets, "→ "+origAns)
	}
}

func findMatchedAnchorMessage(h *search.Hit) string {
	quoted := h.QuotedMessages()
	if len(quoted) > 0 {
		for _, m := range h.Session.Messages {
			if m.Role == "user" && !digest.IsCompactionSummary(m.Text) && slices.Contains(quoted, m.Text) {
				return m.Text
			}
		}
		for _, m := range h.Session.Messages {
			if m.Role == "assistant" && !digest.IsCompactionSummary(m.Text) && slices.Contains(quoted, m.Text) {
				return m.Text
			}
		}
	}
	for _, m := range h.Session.Messages {
		if m.Role == "user" && !digest.IsCompactionSummary(m.Text) {
			return m.Text
		}
	}
	return ""
}

// attachAnswers puts the decision next to the question.
//
// A recall query describes a symptom, so the user turn wins on term overlap and
// its snippet restates what the caller already knows. Search cannot fix this on
// its own: it returns only the messages that matched, so the reply that resolved
// the session is not in memory at that point. Here the index is at hand, so the
// session is read back and the reply carried along.
func attachAnswers(dir string, hits []search.Hit, o search.Options) {
	type pending struct {
		hitIdx int
		anchor string
	}
	roles := map[string]bool{
		"user":               true,
		"assistant":          true,
		"edit":               true,
		"wrote":              true,
		"command":            true,
		index.RoleStubOthers: true,
	}
	var want []index.Identity
	var pend []pending
	seen := map[string]bool{}
	for i := range hits {
		h := &hits[i]
		if len(h.Snippets) == 0 || len(h.Snippets) > 3 {
			continue
		}
		anchor := findMatchedAnchorMessage(h)
		if anchor == "" {
			continue
		}
		if h.Session.Held == 0 || h.Session.Held > 256 || len(h.Session.Messages) > 256 {
			ep, ok, err := index.FindForRecallEpisodeWindow(dir, h.Session, []string{anchor}, 1, 64, false, roles)
			if err == nil && ok {
				ep = cutSession(ep, o)
				attachAnswerFromSession(h, ep, o.Query, anchor)
				continue
			}
		}
		id := index.Identity{Harness: h.Session.Harness, ID: h.Session.ID}
		if !seen[id.Key()] {
			seen[id.Key()] = true
			want = append(want, id)
		}
		pend = append(pend, pending{hitIdx: i, anchor: anchor})
	}
	if len(want) == 0 {
		return
	}
	sessions, err := index.FindManyByIdentityInRoles(dir, want, roles)
	if err != nil {
		return
	}
	byKey := make(map[string]model.Session, len(sessions))
	for _, s := range sessions {
		byKey[s.Key()] = s
	}
	for _, p := range pend {
		h := &hits[p.hitIdx]
		full, ok := byKey[h.Session.Key()]
		if !ok {
			continue
		}
		full = cutSession(full, o)
		attachAnswerFromSession(h, full, o.Query, p.anchor)
	}
}

// conclusionsAboutIt keeps the conclusions that have something to do with what
// was asked.
//
// "what this session concluded" is read off the whole session, and a session
// that ran for days concluded things about everything it touched. Measured on
// sixteen recall calls against a real store, 42% of the conclusion lines served
// shared no word with the query or with the excerpts they sat under — and a long
// session served the same three lines to a question about blame rows, one about
// the MCP dispatcher and one about a connection pool, because those were simply
// the newest things it had concluded.
//
// Excerpt words count as well as query words, which is what keeps a conclusion
// worded nothing like the question — the case the list exists for (#1011): "the
// backoff counted from zero" stays under an excerpt that says backoff.
func conclusionsAboutIt(cs []string, q string, snippets []string) ([]string, bool) {
	about := contentWords(q)
	for _, sn := range snippets {
		for w := range contentWords(sn) {
			about[w] = true
		}
	}
	if len(about) == 0 {
		// Nothing to judge against: a query of common words alone, which the
		// ranking answered on its own terms.
		return cs, true
	}
	kept := make([]string, 0, len(cs))
	for _, c := range cs {
		if sharesAWord(contentWords(c), about) {
			kept = append(kept, c)
		}
	}
	if len(kept) == 0 && len(cs) > 0 {
		// One line rather than none. A session that matched on words this gate
		// cannot see — a query in one language against a transcript in another,
		// which this store is full of — still concluded something, and a
		// conclusion nobody asked for is a memory that can still turn out to be
		// the one. Three of them is wallpaper; one is an offer.
		//
		// And it is offered as one: the second return is false, so the line
		// above it does not call it a conclusion about the question. On sixteen
		// recall calls against a real store this is what four of the answers
		// show, and an agent reads the label as the claim.
		return cs[:1], false
	}
	return kept, true
}

// longSessionTurns is how many user turns make a session one that worked on
// many things. On a real store the sessions recall quoted had at most 15 or at
// least 84, so anywhere between gives the same answers.
const longSessionTurns = 20

// conclusionSource is what recall reads "what this session concluded" from: the
// whole session, or for a long one the turns its excerpts were cut from.
//
// A long session concluded something about everything it touched, and read
// whole its newest conclusions win. On 453 real recall queries one session's
// last conclusion sat under 205 answers; checked by hand on 60 of them, the
// block was about the question on 13 and about other work on 47. Read around
// the quoted turns it was about the question on 19, about other work on 15, and
// absent on 26.
//
// A passage quoted from a compaction summary is no anchor: the turn around a
// summary is whatever the session did next.
func conclusionSource(whole model.Session, quoted []string) (model.Session, bool) {
	if userTurns(whole) < longSessionTurns {
		return whole, false
	}
	return episodeAround(whole, quoted), true
}

func userTurns(s model.Session) int {
	n := 0
	for _, m := range s.Messages {
		if m.Role == "user" {
			n++
		}
	}
	return n
}

// episodeAround is the part of a session around the messages a hit quoted: for
// each, the user turn it sits in through to the next user turn, plus later
// turns within 64 messages that carry a related decision pivot. Nothing when
// none of them is in the session.
func episodeAround(whole model.Session, quoted []string) model.Session {
	want := make(map[string]bool, len(quoted))
	for _, q := range quoted {
		if !digest.IsCompactionSummary(q) {
			want[q] = true
		}
	}
	ms := whole.Messages
	keep := make([]bool, len(ms))
	for i, m := range ms {
		if !want[m.Text] {
			continue
		}
		start := i
		for start > 0 && ms[start].Role != "user" {
			start--
		}
		end := i + 1
		for end < len(ms) && ms[end].Role != "user" {
			end++
		}
		epWords := map[string]bool{}
		for j := start; j < end; j++ {
			keep[j] = true
			for w := range contentWords(ms[j].Text) {
				epWords[w] = true
			}
		}
		limit := min(len(ms), end+64)
		for tStart := end; tStart < limit; {
			tEnd := tStart + 1
			for tEnd < len(ms) && ms[tEnd].Role != "user" {
				tEnd++
			}
			hasPivot := false
			for j := tStart; j < tEnd; j++ {
				msg := ms[j]
				if msg.Role != "assistant" || !hasRecallDecisionPivot(msg.Text) {
					continue
				}
				if len(epWords) == 0 || sharesAWord(contentWords(msg.Text), epWords) {
					hasPivot = true
					break
				}
			}
			if hasPivot {
				for j := tStart; j < tEnd; j++ {
					keep[j] = true
				}
			}
			tStart = tEnd
		}
	}
	ep := whole
	ep.Messages = nil
	for i, k := range keep {
		if k {
			ep.Messages = append(ep.Messages, ms[i])
		}
	}
	return ep
}

// sharesAWord is word overlap that holds for identifiers: `ManifestBuiltAt`
// lowercases to one token, so a question about the manifest shares nothing with
// it on equality alone, and the conclusion that named it was dropped for a query
// plainly about it.
func sharesAWord(words, about map[string]bool) bool {
	for w := range words {
		if about[w] {
			return true
		}
		for a := range about {
			if len(a) >= 5 && strings.Contains(w, a) {
				return true
			}
			if len(w) >= 5 && strings.Contains(a, w) {
				return true
			}
		}
	}
	return false
}

// conclusionGateSlack is how many extra conclusions to ask for, so the list can
// still show three after the gate above has dropped the ones about other work.
const conclusionGateSlack = 3

// contentWords are the words of a text that carry its subject: long enough to
// mean something and not a word every session holds.
func contentWords(s string) map[string]bool {
	out := map[string]bool{}
	for _, tok := range query.Tokens(s) {
		if utf8.RuneCountInString(tok) < 4 || query.IsStopWord(tok) {
			continue
		}
		out[tok] = true
	}
	return out
}

// shownAnswers counts the excerpts that are answer lines rather than matched
// text, which is how many conclusions the drop below can take.
func shownAnswers(snippets []string) int {
	n := 0
	for _, sn := range snippets {
		if strings.HasPrefix(strings.TrimSpace(sn), "→ ") {
			n++
		}
	}
	return n
}

// withoutShownAnswer drops conclusions the excerpts above already carry. The
// comparison is on the text alone: the answer line is written with an arrow
// prefix and a conclusion is not, and the same sentence can be trimmed to a
// different number of sentences on the two paths, so the shorter one being a
// prefix of the longer counts as the same fact.
func withoutShownAnswer(cs []string, snippets []string) []string {
	if len(cs) == 0 || len(snippets) == 0 {
		return cs
	}
	shown := make([]string, 0, len(snippets))
	for _, sn := range snippets {
		if t := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(sn), "→ ")); t != sn {
			shown = append(shown, t)
		}
	}
	if len(shown) == 0 {
		return cs
	}
	out := cs[:0:0]
	for _, c := range cs {
		dup := false
		for _, sh := range shown {
			if sameFact(c, sh) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, c)
		}
	}
	return out
}

// sameFact reports whether two lines say the same thing. One being a prefix of
// the other counts, because the answer line and the conclusions list trim to a
// different number of sentences — but only when the shorter one is long enough
// to be a fact rather than an opening: "We decided to" is the start of every
// second conclusion an agent writes, and dropping the specific line behind it
// would lose the answer to keep the preamble.
func sameFact(a, b string) bool {
	if a == b {
		return true
	}
	short, long := a, b
	if len(short) > len(long) {
		short, long = long, short
	}
	if utf8.RuneCountInString(short) < sameFactFloor {
		return false
	}
	return strings.HasPrefix(long, short)
}

// sameFactFloor is how much of a sentence has to agree before two lines count
// as one fact. Forty characters is past any shared opening — "we decided to
// use" is nineteen — and inside the shortest conclusion worth printing.
//
// Characters, not bytes. Counted in bytes the floor was forty for English and
// twenty for Russian, so a thirty-character preamble cleared it and the
// specific line behind it was dropped — the exact loss the paragraph above
// says the floor exists to prevent.
const sameFactFloor = 40

// recallListingLine makes one line of the recall listing safe to hand a model.
//
// The listing is built here rather than by the search printer, so it never
// went through SafeText: measured on a planted session, `recall` returned the
// escape byte, U+202E and U+200B verbatim inside the frame, while
// `recall_context` — which does print via search — returned the same session
// clean. The worst of it is the `→ ` answer line, which attachAnswers copies
// straight out of the transcript with no filter at all.
//
// Newlines are collapsed on top of SafeText because every line here is one
// row of a numbered list: a project name or an answer spanning two lines
// forges a second result, which is the shape #1080 fixed on the sync path.
func recallListingLine(s string) string { return search.SafeLine(s) }

// commandListingLine is recallListingLine for a command, which an agent runs
// rather than reads: the spacing inside it is part of it (#2052).
func commandListingLine(s string) string { return search.SafeCommand(s) }

// recallCountLine introduces the sessions below it.
//
// It said "deja recall for <the query>" whatever the tier, so an answer whose
// first line says no session is about this went on to head the payload with
// the question itself — and an agent read three unrelated sessions as the
// answer to it. On the relevance tier the line says what they are instead
// (#2074).
func recallCountLine(q, tier string, offset, served, total, strict int, namesTheAsked bool) string {
	return recallCountLineAbout(q, tier, offset, served, total, strict, namesTheAsked, false)
}

// recallCountLineAbout is recallCountLine with the total said as an estimate
// when about is set: retrieval scaled the unread part of it from a sample.
func recallCountLineAbout(q, tier string, offset, served, total, strict int, namesTheAsked, about bool) string {
	q = clampEcho(q)
	of := strconv.Itoa(total)
	if about {
		of = "about " + of
	}
	switch {
	case tier == search.TierRelevance && strict > 0 && offset > 0:
		return fmt.Sprintf("deja recall for %q (%d-%d of %s ranked; %d %s every word)\n", q, offset+1, offset+served, of, strict, holdOrHolds(strict))
	case tier == search.TierRelevance && strict > 0:
		// "none about it" over an answer that holds the whole query is the
		// count line's half of #3815.
		return fmt.Sprintf("deja recall for %q (%d of %s ranked; %d %s every word)\n", q, served, of, strict, holdOrHolds(strict))
	case tier == search.TierRelevance && namesTheAsked && offset > 0:
		// "none about it" is the same claim the lead makes, so it follows the
		// same reading: the exact match failed, and the first session named
		// what was asked (#2827).
		return fmt.Sprintf("ranked by wording for %q (%d-%d of %s)\n", q, offset+1, offset+served, of)
	case tier == search.TierRelevance && namesTheAsked:
		return fmt.Sprintf("ranked by wording for %q (%d of %s)\n", q, served, of)
	case tier == search.TierRelevance && offset > 0:
		// The tier before the page: page two of an answer to a question
		// nothing is about is still not a page of matches, and saying so only
		// on page one was the same contradiction one line further down.
		return fmt.Sprintf("nearest by wording to %q (%d-%d of %s ranked, none about it)\n", q, offset+1, offset+served, of)
	case offset > 0:
		return fmt.Sprintf("deja recall for %q (matches %d-%d of %s)\n", q, offset+1, offset+served, of)
	case tier == search.TierRelevance && (served < total || about):
		return fmt.Sprintf("nearest by wording to %q (%d of %s ranked, none about it)\n", q, served, of)
	case tier == search.TierRelevance:
		return fmt.Sprintf("nearest by wording to %q (%d ranked, none about it)\n", q, served)
	case served < total || about:
		// How many came back is not how many matched, and the agent is the
		// reader that cannot ask a human. "(5 match(es))" reads as five exist,
		// which is a different answer from sixteen thousand matched and here
		// are five — one is worth acting on, the other is a sample that will
		// fill a context window with whatever ranked highest (#1308).
		return fmt.Sprintf("deja recall for %q (%d of %s matched)\n", q, served, of)
	default:
		return fmt.Sprintf("deja recall for %q (%s)\n", q, search.MatchCount(served))
	}
}

// wholeSessionForMCP reads one session for a caller that must not wait.
//
// `findByPrefix` is the CLI helper and opens with a blocking `index.Ensure` —
// right for a command someone typed, wrong here. Every caller below has already
// been through `EnsureForSearchStale`, which deliberately refuses to wait: it
// serves the snapshot on disk and hands the rebuild to a detached warmup,
// because rebuilding inline blows the client's tool timeout. Calling the
// blocking version afterwards undid exactly that — and if the lock happened to
// be free it would run the whole rebuild on the server's thread rather than
// merely wait for it.
//
// By identity rather than by prefix, too: `FindByPrefix` matches the id across
// every harness and answers with the newest match, so the "full story" printed
// for a hit could be a different session that shares its id — a real case, not
// a theoretical one (#719). The hit knows its own harness; use it.
func wholeSessionForMCP(dir string, s model.Session) (model.Session, bool, error) {
	return index.FindByIdentity(dir, s.Harness, s.ID)
}

func wholeSessionForMCPInRoles(dir string, s model.Session, roles map[string]bool) (model.Session, bool, error) {
	return index.FindByIdentityInRoles(dir, s.Harness, s.ID, roles)
}

// recallCountLineReserve is what the "N more, call again with offset=N" line
// below the hits costs, kept out of the budget the hits spend. It is written
// after the loop, and the final trim cut the navigation line off the end,
// which is the one line an agent needs precisely when the answer was too big
// to fit.
//
// The count line above the hits is measured rather than guessed: it carries
// the query, and a constant that fitted a short one stopped covering an error
// string pasted in whole — which is exactly what the tool description asks
// agents to send.
const recallCountLineReserve = 80

// recallHeaderReserve is that plus the count line this answer will actually
// print.
func recallHeaderReserve(q, tier string, offset, limit, total int) int {
	// The longer of the two relevance lines: this reserves room before the
	// answer is built, and reserving for the shorter one would let the
	// other overrun what it was promised.
	short := len(recallCountLine(q, tier, offset, limit, total, 0, true))
	long := max(short, len(recallCountLine(q, tier, offset, limit, total, 0, false)))
	// The strict line names a count of its own and can be the longest of the
	// three, so reserve for it too rather than let it overrun (#3815).
	if strict := len(recallCountLine(q, search.TierRelevance, offset, limit, total, limit, false)); strict > long {
		long = strict
	}
	return recallCountLineReserve + long
}

// twinSessionsFor pairs each session with the same session as it exists on
// another machine, so a page holding both copies can say so. One manifest read
// per page; empty when the index cannot be read, which costs a marker rather
// than an answer.
func twinSessionsFor(dir string) map[string][]string {
	if !index.HasImportedOrigins(dir) {
		return nil
	}
	metas, err := index.AllMetaShared(dir)
	if err != nil {
		return nil
	}
	var originNeeded map[string]bool
	for _, m := range metas {
		if m.OrigID != "" {
			if originNeeded == nil {
				originNeeded = make(map[string]bool)
			}
			originNeeded[m.OrigKey()] = true
		}
	}
	if len(originNeeded) == 0 {
		return nil
	}
	pol := policy.Load()
	visible := make([]index.SessionMeta, 0, len(originNeeded)*2)
	if len(originNeeded) <= 4 {
		for _, m := range metas {
			if (m.OrigID != "" || originNeeded[m.Key()]) && metaVisible(pol, policy.ActivationMCP, m) {
				visible = append(visible, m)
			}
		}
		return index.TwinSessions(visible)
	}
	filter := newMetaFilter(pol, policy.ActivationMCP)
	for _, m := range metas {
		if (m.OrigID != "" || originNeeded[m.Key()]) && filter.allow(m) {
			visible = append(visible, m)
		}
	}
	return index.TwinSessions(visible)
}

// recallTextResult keeps the four-value shape its callers and tests read.
func recallTextResult(dir, q, harness string, limit, offset, budget int) (string, int, int64, []string, error) { //nolint:unparam // same shape as recallTextResultFrom; fix_fallback.go and many tests call it
	text, sessions, raw, ids, _, err := recallTextResultFrom(dir, q, harness, limit, offset, budget)
	return text, sessions, raw, ids, err
}

// recallTextResultFrom is recallTextResult plus the projects the answer was
// built from, which the digest log records so a stored digest can be checked
// against a rule tightened later (#2324).
func recallTextResultFrom(dir, q, harness string, limit, offset, budget int) (string, int, int64, []string, []string, error) {
	return recallTextResultIn(dir, q, harness, "", limit, offset, budget)
}

// recallTextResultIn is recall scoped to a project: project, when the caller
// names one, keeps only that project's sessions; otherwise the project of the
// directory the server runs in comes first, unless DEJA_RECALL_GLOBAL=1.
func recallTextResultIn(dir, q, harness, project string, limit, offset, budget int) (string, int, int64, []string, []string, error) {
	if limit <= 0 {
		limit = defaultRecallLimit
	}
	// An id resolves as an id here too. `recall` is the tool an agent reaches
	// for first and the block it reads prints a session id beside every
	// session: asked for the 120 most recent ids on a real store, recall
	// answered about *other* sessions 77 times, named the right one 37 and
	// said nothing 6 (#3717).
	if looksLikeSessionID(q) {
		if text, id, ok := contextByIDIn(dir, q, project, harness); ok {
			note := ""
			if id.note != "" {
				note = id.note + "\n"
			}
			// A deep read, not a page: it gets recall_context's room and cut
			// marker on top of what the caller reserved. It used to return
			// before any budget applied, up to 3653 bytes over (#4023).
			text = fitContextDigest(note+text, q, id.session, budget+contextMCPBudget-recallMCPBudget)
			return text, 1, id.size, []string{id.session}, id.projects, nil
		}
	}
	r, stopBatch, err := rankRecallBatch(dir, q, harness, project, offset+limit)
	if err != nil {
		return "", 0, 0, nil, nil, err
	}
	defer stopBatch()
	return recallFinishRankedIn(dir, q, project, limit, offset, budget, r)
}

func recallWithHeadersScopedIn(dir, q, harness, project string, limit, offset int, env, dated, scope string) (string, string, string, int, int64, []string, []string, error) {
	parsedScope, err := parseReadScope(scope)
	if err != nil {
		return "", "", "", 0, 0, nil, nil, err
	}
	if limit <= 0 {
		limit = defaultRecallLimit
	}
	if parsedScope == query.ScopeTeam {
		budget := app.RecallBodyBudget(recallMCPBudget, recallFrameOverhead, "", "", env, dated)
		text, sessions, ids, projects, terr := recallTeamOnly(dir, q, project, limit, offset, budget)
		return text, "", "", sessions, 0, ids, projects, terr
	}

	var teamHits []index.TeamHit
	var teamIDs []string
	var teamBlock string
	if parsedScope == query.ScopeAll && offset == 0 {
		teamHits, teamIDs, _ = queryTeamForMode(dir, q, "", parsedScope, "recall", project, "", nil, 5)
		teamBlock = formatTeamHitsSection("Team knowledge:", teamHits)
	}

	if looksLikeSessionID(q) {
		brief, blameHead := recallHeaderBlocks(dir, harness, project, offset, q)
		budget := app.RecallBodyBudget(recallMCPBudget, recallFrameOverhead, brief, blameHead, env, dated)
		reserve := teamRecallReserve(teamBlock, budget)
		text, sessions, raw, ids, projects, rerr := recallTextResultIn(dir, q, harness, project, limit, offset, budget-reserve)
		if teamBlock != "" && isManualIndexStop(rerr) {
			return teamBlock, brief, blameHead, len(teamHits), 0, teamIDs, teamHitProjects(teamHits), nil
		}
		if rerr != nil {
			return "", "", "", 0, 0, nil, nil, rerr
		}
		text, brief, blameHead, sessions, raw, ids, projects = mergeRecallTeamResult(text, brief, blameHead, sessions, raw, ids, projects, teamBlock, teamHits, teamIDs)
		return text, brief, blameHead, sessions, raw, ids, projects, nil
	}
	r, stopBatch, err := rankRecallBatch(dir, q, harness, project, offset+limit)
	if err != nil {
		if teamBlock != "" && isManualIndexStop(err) {
			return teamBlock, "", "", len(teamHits), 0, teamIDs, teamHitProjects(teamHits), nil
		}
		return "", "", "", 0, 0, nil, nil, err
	}
	defer stopBatch()
	var preScope *QueryScope
	if r.hasExplicitScope {
		preScope = &r.explicitScope
	}
	brief, blameHead := recallHeaderBlocksWithScope(dir, harness, project, offset, q, preScope, r.explicitScopeCWD)
	budget := app.RecallBodyBudget(recallMCPBudget, recallFrameOverhead, brief, blameHead, env, dated)
	reserve := teamRecallReserve(teamBlock, budget)
	text, sessions, raw, ids, projects, rerr := recallFinishRankedIn(dir, q, project, limit, offset, budget-reserve, r)
	if teamBlock != "" && isManualIndexStop(rerr) {
		return teamBlock, brief, blameHead, len(teamHits), 0, teamIDs, teamHitProjects(teamHits), nil
	}
	if rerr != nil {
		return "", "", "", 0, 0, nil, nil, rerr
	}
	text, brief, blameHead, sessions, raw, ids, projects = mergeRecallTeamResult(text, brief, blameHead, sessions, raw, ids, projects, teamBlock, teamHits, teamIDs)
	return text, brief, blameHead, sessions, raw, ids, projects, nil
}

func teamRecallReserve(teamBlock string, budget int) int {
	if teamBlock == "" {
		return 0
	}
	reserve := len(teamBlock) + 2
	if budget-reserve < 200 {
		return 0
	}
	return reserve
}

func teamHitProjects(hits []index.TeamHit) []string {
	var out []string
	for _, h := range hits {
		if h.ProjectKey != "" {
			out = appendUniqueIDs(out, []string{h.ProjectKey})
		}
	}
	return out
}

func recallTeamOnly(dir, q, project string, limit, offset, budget int) (string, int, []string, []string, error) {
	hits, _, err := queryTeamForMode(dir, q, "", query.ScopeTeam, "recall", project, "", nil, offset+limit)
	if err != nil {
		return "", 0, nil, nil, err
	}
	if offset > 0 {
		if offset >= len(hits) {
			return fmt.Sprintf("No more team knowledge matches for %q: %d total, offset %d.", clampEcho(q), len(hits), offset), 0, nil, nil, nil
		}
		hits = hits[offset:]
	}
	if len(hits) > limit {
		hits = hits[:limit]
	}
	if len(hits) == 0 {
		return fmt.Sprintf("No team knowledge found for %q.", clampEcho(q)), 0, nil, nil, nil
	}
	ids := collectTeamHitIDs(hits)
	projects := teamHitProjects(hits)
	text := formatTeamHitsSection("Team knowledge:", hits)
	if budget > 0 && len(text) > budget {
		for len(hits) > 1 && len(text) > budget {
			hits = hits[:len(hits)-1]
			ids = collectTeamHitIDs(hits)
			projects = teamHitProjects(hits)
			text = formatTeamHitsSection("Team knowledge:", hits)
		}
	}
	return text, len(hits), ids, projects, nil
}

func isManualIndexStop(err error) bool {
	var manualErr *index.ManualStopError
	return errors.As(err, &manualErr)
}

func mergeRecallTeamResult(text, brief, blameHead string, sessions int, raw int64, ids, projects []string, teamBlock string, teamHits []index.TeamHit, teamIDs []string) (string, string, string, int, int64, []string, []string) {
	if teamBlock == "" {
		return text, brief, blameHead, sessions, raw, ids, projects
	}
	teamProjects := teamHitProjects(teamHits)
	if sessions == 0 {
		return teamBlock, brief, blameHead, len(teamHits), 0, teamIDs, teamProjects
	}
	if strings.TrimSpace(text) != "" {
		text = strings.TrimRight(text, "\n") + "\n\n" + teamBlock
	} else {
		text = teamBlock
	}
	ids = appendUniqueIDs(ids, teamIDs)
	projects = appendUniqueIDs(projects, teamProjects)
	return text, brief, blameHead, sessions + len(teamHits), raw, ids, projects
}

func recallFinishRankedIn(dir, q, project string, limit, offset, budget int, r rankedRecall) (string, int, int64, []string, []string, error) {
	var fixHead string
	var fixCount int
	result, o, hits, policyHidden, cov := r.result, r.o, r.hits, r.policyHidden, r.cov
	if offset == 0 {
		var allowedProjects []string
		if r.hasExplicitScope {
			allowedProjects = r.o.Projects
			if len(allowedProjects) == 0 && r.o.Project != "" {
				allowedProjects = []string{r.o.Project}
			} else if len(allowedProjects) == 0 && strings.TrimSpace(project) != "" {
				allowedProjects = []string{strings.TrimSpace(project)}
			}
		}
		fixHead, fixCount = recallErrorFixesBlockIn(dir, q, allowedProjects)
	}
	unread, about := r.unread, r.about
	if len(hits) == 0 {
		if fixHead != "" {
			return strings.TrimSpace(fixHead), fixCount, 0, nil, nil, nil
		}
		return recallMissAnswerIn(dir, q, project, budget, cov, policyHidden)
	}
	// Before the page is cut, not after: demoting inside the page is a no-op
	// when every hit on it was rejected, and then the approaches the reader did
	// not reject sit below the cut and never reach the agent at all. On 30
	// matches with the 25 newest rejected, `limit 15` served 15 rejected
	// attempts and none of the 5 clean ones.
	total := len(hits) + unread
	attachLifecycles(dir, hits)
	twins := twinSessionsFor(dir)
	demoted := demoteRejected(hits)
	applyExperienceSupersession(dir, q, hits)
	if offset > 0 {
		// Past the read hits too: the total counts sessions ranking never
		// read, and filters can leave fewer hits than the pool held.
		if offset >= total || offset >= len(hits) {
			what := "matches"
			if result.Tier == search.TierRelevance {
				what = "sessions ranked by wording"
			}
			return fmt.Sprintf("No more %s for %q: %s total, offset %d.", what, clampEcho(q), app.AboutCount(total, about), offset), 0, 0, nil, nil, nil
		}
		hits = hits[offset:]
	}
	if len(hits) > limit {
		hits = hits[:limit]
	}
	if offset == 0 {
		if invHead := recallActiveInvariantsBlock(dir, q, hits); invHead != "" {
			fixHead = invHead + fixHead
		}
	}
	pageBudget := budget - len(fixHead)
	if pageBudget < 200 {
		pageBudget = budget
		fixHead = ""
	}
	out, served, raw, ids, projects := recallPage(dir, q, pageBudget, offset, limit, total, demoted, about, result, o, hits, twins, cov, r.added)
	if fixHead != "" {
		out = fixHead + out
	}
	return out, served, raw, ids, projects, nil
}

const recallInvariantsMaxBytes = 320

func isPlausibleInvariantReplacement(project, rep string) bool {
	return isPlausibleInvariantToken(project, rep)
}

func isPlausibleInvariantToken(project, tok string) bool {
	tok = strings.TrimSpace(tok)
	if tok == "" || !index.IsPlausibleExperienceToken(project, tok) {
		return false
	}
	low := strings.ToLower(tok)
	switch low {
	case "user", "assistant", "system",
		"stash", "stashes", "tag", "tags", "temp", "tmp", "cache", "caches",
		"debug", "head", "orig_head", "fetch_head", "wip",
		"something", "anything", "everything", "nothing",
		"still-open", "read-only", "write-only", "in-memory",
		"non-empty", "non-nil", "non-zero", "built-in",
		"long-running", "up-to-date", "out-of-date", "end-to-end",
		"one-off", "opt-in", "opt-out", "no-op",
		"best-effort", "fail-open", "fail-closed", "first-party",
		"third-party", "cross-project", "mid-session", "pre-existing",
		"short-lived", "single-line", "multi-line":
		return false
	}
	if query.IsStopWord(low) {
		return false
	}
	if !strings.ContainsAny(tok, "_-.@:/") {
		hasUpper, hasDigit, hasNonASCII := false, false, false
		for _, r := range tok {
			if unicode.IsUpper(r) {
				hasUpper = true
			}
			if unicode.IsDigit(r) {
				hasDigit = true
			}
			if r >= utf8.RuneSelf && unicode.IsLetter(r) {
				hasNonASCII = true
			}
		}
		if hasNonASCII && !hasUpper && !hasDigit {
			return false
		}
	}
	if strings.ContainsAny(tok, "_.@:/") {
		return true
	}
	upperCount := 0
	upperAfterFirst := false
	hasDigit := false
	for i, r := range tok {
		if unicode.IsUpper(r) {
			upperCount++
			if i > 0 {
				upperAfterFirst = true
			}
		}
		if unicode.IsDigit(r) {
			hasDigit = true
		}
	}
	if hasDigit || upperCount >= 2 || upperAfterFirst {
		return true
	}
	if strings.ContainsRune(tok, '-') {
		prefix, _, _ := strings.Cut(low, "-")
		switch prefix {
		case "pre", "post", "non", "multi", "single", "cross", "mid", "long", "short",
			"one", "two", "self", "auto", "re", "un", "co", "sub", "over", "under",
			"in", "out", "up", "down", "read", "write", "still", "first", "third",
			"best", "fail", "opt", "no", "all", "any", "high", "low", "full", "half",
			"near", "far", "real", "well", "dry", "hot", "cold", "new", "old", "per",
			"end", "off", "on":
			return false
		}
		return len(tok) >= 4
	}
	return isKnownTechInvariantWord(low)
}

func isKnownTechInvariantWord(low string) bool {
	switch low {
	case "postgres", "postgresql", "sqlite", "mysql", "mariadb", "redis", "valkey", "memcached",
		"kafka", "nats", "rabbitmq", "clickhouse", "duckdb", "cockroach", "cockroachdb",
		"mongodb", "mongo", "dynamodb", "cassandra", "elasticsearch", "opensearch", "meilisearch",
		"qdrant", "weaviate", "milvus", "pinecone", "chroma", "etcd", "consul", "vault",
		"terraform", "ansible", "docker", "podman", "containerd", "kubernetes", "k8s", "helm",
		"nginx", "caddy", "envoy", "traefik", "haproxy", "graphql", "grpc", "protobuf", "thrift",
		"avro", "parquet", "arrow", "prometheus", "grafana", "jaeger", "tempo", "loki", "otel",
		"opentelemetry", "sentry", "datadog", "tailwind", "svelte", "nextjs", "nuxt", "remix",
		"vite", "webpack", "esbuild", "turbopack", "rollup", "bun", "deno", "pnpm", "yarn",
		"cargo", "poetry", "uv", "bazel", "buck2", "nix", "flake", "prisma", "drizzle", "gorm",
		"sqlc", "sqlx", "ent", "sequelize", "typeorm", "sqlalchemy", "alembic", "flyway",
		"liquibase", "goose", "chi", "gin", "echo", "fiber", "fastapi", "flask", "django",
		"actix", "axum", "tokio", "serde", "rayon", "cobra", "viper", "bubbletea", "lipgloss",
		"badger", "pebble", "rocksdb", "leveldb", "boltdb", "bbolt", "lmdb", "fts5", "bleve",
		"tantivy", "lucene", "solr", "zod", "pydantic", "playwright", "cypress", "selenium",
		"vitest", "jest", "pytest", "mocha", "stripe", "twilio", "supabase", "firebase",
		"vercel", "cloudflare", "aws", "gcp", "azure", "openai", "anthropic", "ollama", "llama",
		"vllm", "pytorch", "tensorflow", "jax", "onnx", "triton", "cuda", "ffmpeg", "opencv",
		"imagemagick", "wasm", "ebpf":
		return true
	}
	for _, p := range []string{"pgx", "sql", "grpc", "proto", "json", "oauth"} {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	for _, s := range []string{"db", "rpc", "sql", "pool"} {
		if strings.HasSuffix(low, s) {
			return true
		}
	}
	return false
}

func recallActiveInvariantsBlock(dir, q string, hits []search.Hit) string {
	if len(hits) == 0 || strings.TrimSpace(q) == "" {
		return ""
	}
	topProj := strings.TrimSpace(hits[0].Session.Project)
	if topProj == "" || !policyAllowsProject(policy.Load(), policy.ActivationMCP, topProj) {
		return ""
	}
	items, _, err := index.ProjectExperienceBounded(dir, []string{topProj}, false, 12)
	if err != nil || len(items) == 0 {
		return ""
	}
	out := filterActiveInvariantsBlock(topProj, q, hits, items)
	if out == "" {
		return ""
	}
	if sess := currentMCPClientSession(); sess != nil {
		lines := strings.Split(strings.TrimSpace(out), "\n")
		if len(lines) < 2 {
			return ""
		}
		var kept []string
		for _, line := range lines[1:] {
			if strings.TrimSpace(line) == "" {
				continue
			}
			if sess.claimInvariantLine(dir, line) {
				kept = append(kept, line)
			}
		}
		if len(kept) == 0 {
			return ""
		}
		out = lines[0] + "\n" + strings.Join(kept, "\n") + "\n\n"
	}
	return out
}

func filterActiveInvariantsBlock(topProj, q string, hits []search.Hit, items []index.ExperienceItem) string {
	qLow := strings.ToLower(q)
	tokens := query.Tokens(q)
	topHits := hits[:min(len(hits), 5)]
	var lines []string
	for _, it := range items {
		if !strings.EqualFold(strings.TrimSpace(it.Project), topProj) || isUnanchoredSingleSessionAbandoned(it) {
			continue
		}
		if !index.IsPlausibleExperienceToken(topProj, it.Subject) {
			continue
		}
		label := strings.TrimSpace(it.Display)
		if label == "" {
			label = strings.TrimSpace(it.Subject)
		}
		if !isPlausibleInvariantToken(topProj, label) {
			continue
		}
		rep := strings.TrimSpace(it.Replacement)
		if it.Kind != index.ExperienceSettled && (it.Kind != index.ExperienceAbandoned || !isPlausibleInvariantReplacement(topProj, rep)) {
			continue
		}
		relevant := experienceSubjectMatchesQuery(qLow, tokens, it.Subject) ||
			(rep != "" && experienceSubjectMatchesQuery(qLow, tokens, rep))
		if !relevant {
			for _, h := range topHits {
				if hitMentionsExperienceSubject(h, it.Subject) || (rep != "" && hitMentionsExperienceSubject(h, rep)) {
					relevant = true
					break
				}
			}
		}
		if !relevant {
			continue
		}
		label = search.SafeLine(label)
		why := search.SafeLine(strings.TrimSpace(it.Why))
		var line string
		if it.Kind == index.ExperienceSettled {
			line = "- settled: " + label
			if why != "" {
				line += " — " + why
			}
		} else {
			line = "- active: " + search.SafeLine(rep) + " (replaces " + label
			if why != "" {
				line += " — " + why
			}
			line += ")"
		}
		lines = append(lines, line)
		if len(lines) >= 3 {
			break
		}
	}
	if len(lines) == 0 {
		return ""
	}
	const header = "Active project invariants:\n"
	var b strings.Builder
	b.WriteString(header)
	kept := 0
	for _, line := range lines {
		// Reserve 1 byte for trailing newline that closes the header block.
		rem := recallInvariantsMaxBytes - b.Len() - 2
		if rem <= 16 {
			break
		}
		if len(line) > rem {
			if kept > 0 {
				break
			}
			line = utf8cut.Bytes(line, rem)
		}
		b.WriteString(line)
		b.WriteByte('\n')
		kept++
	}
	if kept == 0 {
		return ""
	}
	b.WriteByte('\n')
	return b.String()
}

// recallErrorFixesBlockIn returns a compact remedy header when a default recall
// query is itself a recognised error line (`index.FrictionLine`) with a
// confirmed remedy on this machine, so agents that call `recall` instead of
// `fix` on an error still receive the command or edit that resolved it.
func recallErrorFixesBlockIn(dir, q string, allowedProjects []string) (string, int) {
	if _, ok := index.FrictionLine(q); !ok {
		return "", 0
	}
	pol := policy.Load()
	pairs := index.FixesFor(dir, q, 2, func(project string) bool {
		if !policyAllowsProject(pol, policy.ActivationMCP, project) {
			return false
		}
		return len(allowedProjects) == 0 || projectInAny(project, allowedProjects)
	})
	if len(pairs) == 0 {
		return "", 0
	}
	var b strings.Builder
	b.WriteString("Remedy from prior sessions on this machine:\n")
	shown := 0
	for _, p := range pairs {
		if p.Candidate {
			continue
		}
		if p.Edit != "" {
			line := search.SafePath(p.Edit)
			if p.Symbol != "" {
				line += " (" + search.SafeLine(p.Symbol) + ")"
			}
			if p.Why != "" {
				line += " — " + truncateToolLine(search.SafeLine(p.Why), 130)
			}
			fmt.Fprintf(&b, "  changed next: %s\n", line)
			shown++
		} else if p.Command != "" {
			fmt.Fprintf(&b, "  ran next: %s\n", commandListingLine(p.Command))
			shown++
		}
	}
	if shown == 0 {
		return "", 0
	}
	b.WriteByte('\n')
	return b.String(), shown
}

// rankedRecall is a recall's ranking before it is cut into a page: what the
// search found, scoped to the project the agent works in first.
type rankedRecall struct {
	result           index.SearchResult
	o                search.Options
	hits             []search.Hit
	policyHidden     int
	unread           int
	about            bool
	cov              index.Coverage
	explicitScope    QueryScope
	explicitScopeCWD string
	hasExplicitScope bool
	// added is the machine's best answer withMachineBest put on a
	// project-first page, by harness:id; empty when it put none there.
	added string
}

// rankRecall runs the search recall serves from. context_search reads the
// same ranking, so the two surfaces cannot disagree about what is relevant.
func rankRecall(dir, q, project string) (rankedRecall, error) {
	ranked, stopBatch, err := rankRecallBatch(dir, q, "", project, 5)
	defer stopBatch()
	return ranked, err
}

func rankRecallBatch(dir, q, harness, project string, window int) (rankedRecall, func(), error) {
	ranked, stopBatch, err := rankRecallWithOptionsBatch(dir, q, harness, project, window, true)
	if err != nil || len(ranked.hits) > 0 || ranked.policyHidden > 0 {
		return ranked, stopBatch, err
	}
	if shouldSkipCompoundRecall(dir, q, harness) {
		return ranked, stopBatch, nil
	}
	subQuery := decomposeCompoundRecallQuery(q)
	if subQuery == "" {
		return ranked, stopBatch, nil
	}
	stopBatch()
	fallback, fbStop, ferr := rankRecallWithOptionsBatch(dir, subQuery, harness, project, window, false)
	if ferr == nil && len(fallback.hits) > 0 {
		return fallback, fbStop, nil
	}
	fbStop()
	return ranked, index.EnterReadOnlyBatch(), nil
}

func shouldSkipCompoundRecall(dir, q, harness string) bool {
	if strings.Contains(q, "\"") {
		return true
	}
	trimmed := strings.TrimSpace(q)
	if looksLikeSessionID(trimmed) {
		if _, ok, err := index.FindByPrefixIn(dir, trimmed, harness); err == nil && ok {
			return true
		}
		if isOpaqueSessionIDQuery(trimmed) {
			return true
		}
	}
	if colon := strings.IndexByte(trimmed, ':'); colon > 0 && !strings.ContainsAny(trimmed, " \t\n/\\") && isOpaqueSessionIDQuery(trimmed[colon+1:]) {
		return true
	}
	return false
}

func isOpaqueSessionIDQuery(s string) bool {
	if len(s) < 8 || strings.ContainsAny(s, " \t\n") {
		return false
	}
	return isHexSegmentedID(s) || hasLeadingDigitsPrefix(s) || isPrefixedOpaqueID(s)
}

func isHexSegmentedID(s string) bool {
	hasDigit := false
	prevSep := false
	for i := range len(s) {
		c := s[i]
		if c == '-' || c == '_' {
			if i == 0 || i == len(s)-1 || prevSep {
				return false
			}
			prevSep = true
			continue
		}
		prevSep = false
		if c >= '0' && c <= '9' {
			hasDigit = true
			continue
		}
		if (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') {
			continue
		}
		return false
	}
	return hasDigit
}

func hasLeadingDigitsPrefix(s string) bool {
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	return n >= 6 && n < len(s) && (s[n] == '_' || s[n] == '-')
}

func isPrefixedOpaqueID(s string) bool {
	low := strings.ToLower(s)
	for _, prefix := range []string{"ses_", "conv_", "chat_", "thread_"} {
		rest, ok := strings.CutPrefix(low, prefix)
		if !ok {
			continue
		}
		if len(rest) < 6 {
			return false
		}
		for i := range len(rest) {
			if rest[i] >= '0' && rest[i] <= '9' {
				return true
			}
		}
		return false
	}
	return false
}

var compoundRecallKnownExts = map[string]bool{
	"go": true, "mod": true, "sum": true,
	"py": true, "pyi": true,
	"ts": true, "tsx": true, "js": true, "jsx": true, "mjs": true, "cjs": true,
	"rs": true, "c": true, "h": true, "cc": true, "cpp": true, "hpp": true,
	"java": true, "kt": true, "kts": true, "rb": true, "php": true, "cs": true,
	"swift": true, "scala": true, "sh": true, "bash": true, "zsh": true, "fish": true,
	"sql": true, "md": true, "mdx": true, "txt": true,
	"json": true, "jsonc": true, "yaml": true, "yml": true, "toml": true,
	"xml": true, "html": true, "css": true, "scss": true, "proto": true,
	"lock": true, "cfg": true, "ini": true, "conf": true, "tf": true, "hcl": true,
}

// decomposeCompoundRecallQuery breaks a compound identifier or path into
// lowercase sub-tokens for zero-hit recall fallback, returning "" when no
// compound split occurred or the token count falls outside [2, 6].
func decomposeCompoundRecallQuery(q string) string {
	fields := strings.Fields(strings.TrimSpace(q))
	if len(fields) == 0 {
		return ""
	}
	var tokens []string
	seen := make(map[string]bool, 6)
	didSplit := false
	for _, f := range fields {
		parts := splitCompoundRecallToken(f)
		if len(parts) > 1 {
			didSplit = true
		}
		for _, p := range parts {
			low := strings.ToLower(p)
			if len(low) < 3 || query.IsStopWord(low) || !isAlnumToken(low) || seen[low] {
				continue
			}
			seen[low] = true
			tokens = append(tokens, low)
		}
	}
	if !didSplit || len(tokens) < 2 || len(tokens) > 6 {
		return ""
	}
	out := strings.Join(tokens, " ")
	norm := strings.ToLower(strings.Join(fields, " "))
	if out == norm {
		return ""
	}
	return out
}

func splitCompoundRecallToken(raw string) []string {
	trimmed := stripKnownFileExtension(raw)
	pieces := strings.FieldsFunc(trimmed, isCompoundRecallSeparator)
	out := make([]string, 0, len(pieces))
	for _, piece := range pieces {
		out = append(out, splitASCIIIdentifierWords(piece)...)
	}
	return out
}

func stripKnownFileExtension(raw string) string {
	dot := strings.LastIndexByte(raw, '.')
	if dot <= 0 || dot == len(raw)-1 {
		return raw
	}
	if slash := strings.LastIndexAny(raw, "/\\"); slash >= dot-1 {
		return raw
	}
	if compoundRecallKnownExts[raw[dot+1:]] {
		return raw[:dot]
	}
	return raw
}

func isCompoundRecallSeparator(r rune) bool {
	switch r {
	case '_', '-', '/', '\\', '.', ':':
		return true
	}
	return false
}

func splitASCIIIdentifierWords(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	start := 0
	for i := 1; i < len(s); i++ {
		if isCamelSplitAt(s, i) {
			out = append(out, s[start:i])
			start = i
		}
	}
	return append(out, s[start:])
}

func isCamelSplitAt(s string, i int) bool {
	cur := s[i]
	if cur < 'A' || cur > 'Z' {
		return false
	}
	prev := s[i-1]
	if prev >= 'a' && prev <= 'z' {
		return true
	}
	return prev >= 'A' && prev <= 'Z' && i+1 < len(s) && s[i+1] >= 'a' && s[i+1] <= 'z'
}

func isAlnumToken(s string) bool {
	for _, r := range s {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return false
		}
	}
	return s != ""
}

func rankRecallWithOptionsBatch(dir, q, harness, project string, window int, loneWord bool) (rankedRecall, func(), error) {
	o := search.Options{Query: nfcfold.Compose(q), Harness: harness, All: true, RecallWorn: usage.WornSessionsForQuery(dir, q), Window: window, Activation: policy.ActivationMCP, LoneWord: loneWord}
	cov, err := index.EnsureForSearchCoverage(dir, o, mcpProgress())
	if err != nil {
		return rankedRecall{}, func() {}, err
	}
	stopBatch := index.EnterReadOnlyBatch()
	if cov.Stale && !warmupRunning(dir) {
		// A store rewrote itself (cline, cursor); rebuilding inline would
		// blow the client's tool timeout, so refresh detached and serve the
		// current index with an honest note. Not while a build runs: the
		// sentinel dedups for ten minutes, a version rebuild can outlast that,
		// and a second build over one index is the thing to avoid.
		requestWarmup(dir)
	}
	// An agent names the project by the directory it works in, often a git
	// worktree no recorded session carries in its path. A directory on this
	// machine scopes the way the cwd does: every worktree of the repo, matched
	// by the rule the hooks use.
	cwd := howCwd()
	if cwd != "" && !orientClientAllowsCWD(policy.Load(), cwd) {
		cwd = ""
	}

	var pathScope []string
	var explicitScope QueryScope
	var explicitScopeCWD string
	hasExplicitScope := false
	if strings.TrimSpace(project) != "" {
		explicitScope, _ = resolveQueryScope(QueryScopeInput{
			IndexDir:           dir,
			CWD:                cwd,
			Project:            project,
			IncludeLiveLineage: true,
			Activation:         policy.ActivationMCP,
		})
		hasExplicitScope = true
		explicitScopeCWD = cwd
		if explicitScope.ProjectDir != "" {
			pathScope = explicitScope.Projects
		}
	}
	var live map[string]bool
	var scope []string
	added := ""
	switch {
	case len(pathScope) > 0:
		explicitScope.ApplyToSearch(&o)
		live = explicitScope.ExcludeIDs
	case strings.TrimSpace(project) != "":
		// Named by the caller: a filter, the way the tool describes it. It was
		// accepted and then ignored.
		explicitScope.ApplyToSearch(&o)
		live = explicitScope.ExcludeIDs
	default:
		// The project the agent is working in answers first. The prompt hook
		// ranks inside it and recall ranked the whole machine, so the same
		// question found the decision through the hook and buried it here: on a
		// stand with ~1800 real sessions behind one project, the session that
		// answered sat at 20-39 for the queries agents sent, or outside the
		// candidates altogether. The rest of the machine follows.
		poolScope, _ := resolveQueryScope(QueryScopeInput{
			IndexDir:           dir,
			CWD:                cwd,
			RespectGlobalEnv:   true,
			IncludeLiveLineage: true,
			Activation:         policy.ActivationMCP,
		})
		live = poolScope.ExcludeIDs
		o.ExcludeSessions, o.ExcludeUpTo, o.ExcludeFrom = poolScope.ExcludeIDs, poolScope.ExcludeUpTo, poolScope.ExcludeFrom
		scope = poolScope.Projects
		o.PoolScope = scope
	}
	result, o2, hits, policyHidden, err := recallRankWithLive(dir, q, o, live, true)
	if err != nil {
		stopBatch()
		return rankedRecall{}, func() {}, err
	}
	// Matching sessions ranking never read count toward the total all the
	// same (#5467).
	unread, about := app.UnreadSessions(result.Unread), app.UnreadEstimated(result.Unread)
	if len(pathScope) > 0 {
		hits = inProjectHits(hits, pathScope)
	}
	if len(scope) > 0 {
		po := o
		po.Projects, po.PoolScope = scope, nil
		// The project falls back to one word of two only where the machine
		// did too: otherwise its guess would replace the machine's answer.
		po.LoneWord = o.LoneWord && (len(hits) == 0 || dropsAWord(result.Variants))
		// Every rung above the ranked tier came back empty for the whole
		// machine, so it does for the project: start where that ended.
		po.FellThrough = result.Fell
		// Cut from the machine's search when that one read everything the
		// project's would: a second search of a word most sessions hold
		// cost as much again (#5486). And not run at all where no session
		// is the project's, which used to walk every rung of the ladder to
		// find nothing.
		var pr index.SearchResult
		var po2 search.Options
		var ph []search.Hit
		var phidden int
		var perr error
		if cut, ok := index.ScopedFrom(result, scope); ok {
			pr, po2, ph, phidden, perr = recallRankFromWithLive(dir, q, po, cut, live, true)
		} else if index.AnyInScope(dir, scope) {
			pr, po2, ph, phidden, perr = recallRankWithLive(dir, q, po, live, true)
		}
		// The index filter matches names as substrings; kept are the
		// sessions the hooks call this project's, by the same rule, so a
		// directory that merely shares the name does not lead (#2333).
		ph = inProjectHits(ph, scope)
		// Even when another project matches the words better: there the
		// words are someone else's PR or pool, here they are the decision
		// this repository lives by, which is why the hook ranks inside the
		// project only. The rest of the machine follows only from the same
		// tier, so the lines above the page describe all of it.
		if perr == nil && len(ph) > 0 {
			rest := hitsNotIn(hits, ph)
			if result.Tier != pr.Tier {
				rest = nil
			}
			// What the two runs left unread: the machine's figure covers
			// the project's sessions too, so the larger of the two.
			if rest == nil {
				unread, about = app.UnreadSessions(pr.Unread), app.UnreadEstimated(pr.Unread)
			} else {
				unread = max(app.UnreadSessions(pr.Unread), unread+len(hits)-len(ph)-len(rest))
				about = about || app.UnreadEstimated(pr.Unread)
			}
			result, o2, policyHidden = pr, po2, phidden
			// The machine's best answer keeps a place, from the same tier only,
			// for the same reason.
			machine := hits
			hits = slices.Concat(ph, rest)
			if rest != nil {
				before := hits
				hits = withMachineBest(hits, machine, ph)
				// It only ever changes the second place.
				if len(hits) > 1 && (len(before) < 2 || hitKey(hits[1]) != hitKey(before[1])) {
					added = hitKey(hits[1])
				}
			}
		}
	}
	o = o2
	// A fork quoting the turns its source holds said everything twice, the
	// same as on the search screen (#5320, #5335).
	hits = dropCopiedHits(dir, hits)
	hits = collapseRedundantAgentHits(dir, hits)
	hits = diversifyUncoveredTerms(hits, quoteLoosenedQuery(q, result.Tier), result.TermIDF, added)
	return rankedRecall{
		result:           result,
		o:                o,
		hits:             hits,
		policyHidden:     policyHidden,
		unread:           unread,
		about:            about,
		cov:              cov,
		explicitScope:    explicitScope,
		explicitScopeCWD: explicitScopeCWD,
		hasExplicitScope: hasExplicitScope,
		added:            added,
	}, stopBatch, nil
}

// recallPage writes one page of ranked hits, already cut to the page.
func recallPage(dir, q string, budget, offset, limit, total, demoted int, about bool, result index.SearchResult, o search.Options, hits []search.Hit, twins map[string][]string, cov index.Coverage, added string) (string, int, int64, []string, []string) {
	// Counted on the page rather than taken from the result: the strict head
	// is small but the trust policy can withhold part of it and paging can
	// leave the rest behind, and a line counting sessions the reader cannot
	// see is worse than no line (#3815).
	strictShown := 0
	for _, h := range hits {
		if h.Strict {
			strictShown++
		}
	}
	var b strings.Builder
	served, pageFull := 0, false
	qRel := quoteLoosenedQuery(q, result.Tier)
	// One answer for both lines: the lead and the count used to be able to
	// disagree, and a page that says "the first one names what you asked"
	// above "none about it" is worse than either alone (#2827).
	namesTheAsked := result.Tier == search.TierRelevance && len(hits) > 0 &&
		sessionNamesTheAsked(hits[0].Session, qRel, result.TermIDF)
	if cov.Stale {
		fmt.Fprintln(&b, "("+coverageLine(cov)+")")
	}
	// Whether the question named something the store does not hold. The word
	// forms line already says which word was dropped; what it did not say is
	// that dropping the subject leaves an answer about the rest of the
	// sentence, which is the shape #657 measured on twenty invented subjects.
	absent := namedSomethingAbsent(result.Variants)
	// The strict head is already gone when a word was dropped — nothing holds
	// every word of a query the search could not match in full. The reading of
	// the first hit goes the same way: the word that identified the question
	// is the one that was dropped, so this page does not name what was asked.
	if absent {
		namesTheAsked = false
	}
	lone := result.LoneWord && absent
	if lone && len(hits) > loneWordPageHits {
		hits = hits[:loneWordPageHits]
	}
	// Coverage settles what the two readings above cannot: a session holding
	// most of a long query is an answer in part even when a word was dropped
	// or the query's rarest word is one nothing holds.
	lead, skipped := leadHits(hits, added)
	var cover recallCoverage
	coverDone := false
	ensureCover := func() {
		if coverDone {
			return
		}
		coverDone = true
		cover = bestCoverage(lead, qRel, result.TermIDF)
		if skipped >= 0 && cover.at >= skipped {
			cover.at++
		}
	}
	if absent || (result.Tier == search.TierRelevance && strictShown == 0 && result.Directory == "" && !namesTheAsked) {
		ensureCover()
	}
	covered := result.Tier == search.TierRelevance && strictShown == 0 && result.Directory == "" &&
		!namesTheAsked && cover.aboutIt()
	var lb strings.Builder
	namesTheAsked, nothing := writeRecallLead(&lb, result, lead, qRel, strictShown, absent, namesTheAsked, cover, covered)
	if nothing {
		ensureCover()
	}
	b.WriteString(lb.String())
	if !nothing {
		decorateRecallHits(dir, hits, o)
	} else if len(hits) > 0 {
		// The first lead keeps one excerpt, in its author's words. Scan
		// forward only if the top hit carries no non-rule excerpt, then drop
		// snippetless filler rows while preserving any cross-project rescue hit.
		for i := range hits {
			markRecallHits(dir, hits[i:i+1])
			if hitHasLeadExcerpt(hits[i]) {
				break
			}
		}
		hits = filterNothingLeads(hits, cover.terms, added)
	}
	if note := demotedNote(hits, demoted); note != "" {
		fmt.Fprintln(&b, note+" — read the order as the user's judgement, not as recency.")
	}
	// The hits are built first so the line above them can count what actually
	// went out. It used to be written ahead of the loop, which also stops on
	// the token budget: the header promised fifteen while nine arrived, and the
	// follow-up line was trimmed off the end (#1308).
	var hb strings.Builder
	headerRoom := b.Len() + recallHeaderReserve(q, result.Tier, offset, limit, total)
	if about {
		headerRoom += len("about ")
	}
	for i, h := range hits {
		switch {
		case nothing:
			writeLeadLine(&hb, h, i, cover.terms)
		case lone:
			writeLoneWordHit(&hb, h, i)
		default:
			writeRecallHitHeadBudgeted(&hb, h, i, len(hits), budget-headerRoom-hb.Len(), budget, twins)
		}
		// Under the best hit only, and only when there is budget left: the
		// excerpts say where the query words appear, which is not the same as
		// what the session concluded. An agent had to open the session to learn
		// the outcome; these are the decision-carrying lines `share` surfaces,
		// so the common case — "did we solve this before?" — is answered in the
		// recall itself. Later hits stay excerpt-only; they are candidates to
		// choose between, not answers.
		if i == 0 && !lone && !nothing {
			writeRecallConclusions(&hb, dir, q, h, o, budget, headerRoom, len(hits)-1)
		}
		served++
		if headerRoom+hb.Len() >= budget {
			pageFull = true
			break
		}
	}
	// From what was served, not from the limit: the loop also stops on the
	// token budget, and then this said "2 more" while five were left — the
	// agent asks for offset=served and the arithmetic has to hold.
	b.WriteString(recallCountLineAbout(q, result.Tier, offset, served, total, strictShown, namesTheAsked, about))
	b.WriteString(hb.String())
	// From what was served, not from the limit: the loop also stops on the
	// token budget, and then this said "2 more" while five were left — the
	// agent asks for offset=served and the arithmetic has to hold.
	out := recallPageFooter(&b, hits, result, offset, served, total, budget, pageFull, about, nothing)
	raw, ids, projects := recallServedFacts(hits, served)
	return out, served, raw, ids, projects
}

func hitHasLeadExcerpt(h search.Hit) bool {
	for _, sn := range h.Snippets {
		if !strings.HasPrefix(sn, search.UserRuleLabel) && strings.TrimSpace(sn) != "" {
			return true
		}
	}
	return false
}

func filterNothingLeads(hits []search.Hit, terms []string, added string) []search.Hit {
	if len(hits) == 0 {
		return nil
	}
	leadIdx := 0
	for i, h := range hits {
		if hitHasLeadExcerpt(h) {
			leadIdx = i
			break
		}
	}
	out := make([]search.Hit, 0, len(hits))
	out = append(out, hits[leadIdx])
	for i, h := range hits {
		if i == leadIdx {
			continue
		}
		if added != "" && hitKey(h) == added {
			out = append(out, h)
			continue
		}
		if len(terms) > 0 {
			held := sessionHolds(h.Session, terms)
			if len(held) >= 2 && 2*len(held) >= len(terms) {
				out = append(out, h)
			}
		}
	}
	return out
}
