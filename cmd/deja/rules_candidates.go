package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/vshulcz/deja-vu/internal/cjkfold"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// `deja rules candidates` lists the turns where the user corrected an agent, for
// the user's own agent to group into standing rules. deja does not group them
// itself: the same rule comes back in different words each time ("dig deeper",
// "search wider", "don't settle"), and three lexical groupings over one
// machine's 236 candidates put 0 real rules in their top 10. A frontier model
// given the same list blind put 10 real rules in its top 10 and found 6 of the
// 7 a person had grouped by hand, citing real candidates (#4086 follow-up). So
// the detector ships here and the grouping is the skill's job.

// rulesSkillSection is appended to both skills. The grouping instruction is
// the one the measurement gave the model; the stop before writing is the point,
// because a wrong rule would then sit in every agent's context in every session.
const rulesSkillSection = `## Rules the user keeps repeating

When the user asks you to find or suggest their standing rules — the things they keep having to tell their agents:

1. Run ` + "`deja rules candidates`" + ` (` + "`--since 90d`" + ` for recent ones). It lists numbered ` + "`#n`" + ` rows across tools on this machine: ` + "`rule`" + ` (user correction), ` + "`gotcha`" + ` (recurring error), and ` + "`fix`" + ` (previous workaround). It writes nothing.
2. Group only ` + "`rule`" + ` rows (` + "`kind: rule`" + ` in JSON, ` + "`user:`" + ` in text) into preferences the user would want applied in every future session. Require corrections from at least two different sessions. You may mention ` + "`gotcha`" + ` and ` + "`fix`" + ` rows as project evidence, but never propose them as lines for ` + "`rules.md`" + ` (for recurring project ` + "`gotcha`" + ` and ` + "`fix`" + ` rows, suggest ` + "`AGENTS.md`" + `, ` + "`CODING_STANDARDS.md`" + `, or a regression test instead). Ignore one-off corrections about a specific task. For each rule give one imperative sentence, the ` + "`#n`" + ` that state it, and how many distinct sessions. At most 15, most recurring first.
3. Show the list and stop. Write nothing until the user picks.
4. After the user picks, show the exact lines you will append to the rules file ` + "`deja rules`" + ` names and wait for a yes to those exact lines before appending them or running ` + "`deja rules sync`" + `, which copies the file into every installed agent's global rules file.

This takes a strong model: on one machine's 236 candidates a frontier model found the user's recurring rules with real citations, and a 9B local model invented candidate numbers. On a small model, say so rather than guess.`

// correctionRU and correctionEN are the markers the measurement ran with. A
// match only makes a turn a candidate: of 60 hand-labelled ones, 23% were a
// standing rule, which is why nothing here is ever applied without the user.
var (
	correctionRU        = `(^нет[,.!\s]|(^|\s)(не так|я же (говорил|просил|сказал|писал)|не надо|зачем ты|^стоп|стоп[,.!]|ты (опять|снова)|неправильно|я не просил|не нужно|никогда не|больше не (делай|пиши|надо)|перестань|хватит|сколько раз|^не то[,.!\s]|это не то\b|почему ты|не делай))`
	correctionEN        = `(^no[,.!\s]|\bwrong\b|\bdon'?t\b|\bi said\b|\bi told you\b|\binstead\b|not what i|\bwhy did you\b|^stop\b|\bnever\b|you should(n'?t| not)|\bi asked\b)`
	correctionCJK       = `(?:绝对不要|千万不要|永远不要|不要再|请勿|别再|不要直接|必须始终|总是要|不是我要的|我说过|絶対に.{0,12}ないで|しないでください|やめてください|使わないで|実行しないで|常に.{0,12}して|절대.{0,16}마세요|하지\s*마세요|사용하지\s*마세요|실행하지\s*마세요|반드시.{0,16}해야|항상.{0,12}하세요)`
	correctionRe        = regexp.MustCompile(`(?i)` + correctionRU + `|` + correctionEN + `|` + correctionCJK)
	numberedListReplyRe = regexp.MustCompile(`(?i)^\s*1[.)]\s*(да|нет|yes|no)\b`)
	// pseudoUserRe is text a harness files under the user's role without the
	// user having typed it: system reminders and other tagged blocks, skill
	// bodies, compaction summaries, interrupt notices, hook output.
	pseudoUserRe = regexp.MustCompile(`(?i)^\s*(<|\[Request interrupted|Caveat:|This session is being continued|Base directory for this skill|Stop hook|\[SYSTEM|# |You are |Your directive|Continue the conversation|Summary:)`)
)

const (
	// A correction is said near the start of a turn; a long paste that
	// happens to contain "don't" further down is not one.
	candidateScanRunes = 400
	candidateMaxRunes  = 1500
	candidateQuote     = 300
	candidateBefore    = 150
)

type candidateCitation struct {
	Harness   string `json:"harness"`
	Session   string `json:"session"`
	SessionID string `json:"session_id"`
}

type ruleCandidate struct {
	N              int                 `json:"n"`
	Kind           string              `json:"kind"`
	Harness        string              `json:"harness"`
	Date           string              `json:"date"`
	Session        string              `json:"session"`
	SessionID      string              `json:"session_id"`
	Project        string              `json:"project,omitempty"`
	Correction     string              `json:"correction"`
	AgentBefore    string              `json:"agent_before"`
	Error          string              `json:"error,omitempty"`
	Command        string              `json:"command,omitempty"`
	Failed         string              `json:"failed,omitempty"`
	Target         string              `json:"target,omitempty"`
	Files          []string            `json:"files,omitempty"`
	DraftRule      string              `json:"draft_rule,omitempty"`
	SessionCount   int                 `json:"session_count,omitempty"`
	Sessions       []candidateCitation `json:"sessions,omitempty"`
	time           time.Time
	lineageKey     string
	fullCorrection string
	meta           index.SessionMeta
}

func operationalCandidate(kind, line string, when time.Time, metas []index.SessionMeta) ruleCandidate {
	c := ruleCandidate{
		Kind:         kind,
		Date:         when.Local().Format("2006-01-02"),
		Project:      search.SafeLine(metas[0].Project),
		Error:        search.SafeLine(squeezeTrim(line, candidateQuote)),
		SessionCount: len(metas),
		Sessions:     make([]candidateCitation, 0, len(metas)),
		time:         when,
	}
	for _, m := range metas {
		if m.Project != metas[0].Project {
			c.Project = ""
		}
		c.Sessions = append(c.Sessions, candidateCitation{
			Harness:   search.SafeLine(m.Harness),
			Session:   search.SafeLine(shortID(m.ID)),
			SessionID: search.SafeLine(m.ID),
		})
	}
	first := c.Sessions[0]
	c.Harness, c.Session, c.SessionID = first.Harness, first.Session, first.SessionID
	return c
}

func runRulesCandidates(dir string, w io.Writer, args []string) error {
	asJSON := false
	limit := 0
	var since time.Duration
	var project string
	args = splitKnownValueFlags(args, "--project", "--limit", "--since")
	for i := 0; i < len(args); i++ {
		if err := retiredFlagError("rules candidates", args[i]); err != nil {
			return err
		}
		switch args[i] {
		case "--json":
			asJSON = true
		case "--project":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return errors.New("rules candidates: --project needs value")
			}
			i++
			project = strings.TrimSpace(args[i])
		case "--limit":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return errors.New("rules candidates: --limit needs value")
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n <= 0 {
				return fmt.Errorf("rules candidates: --limit wants a positive number, got %q", args[i])
			}
			limit = n
		case "--since":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return errors.New("rules candidates: --since needs value")
			}
			i++
			d, err := parseDur(args[i])
			if err != nil {
				return err
			}
			since = d
		default:
			return unknownFlag("rules candidates", args[i], []string{"--json", "--limit", "--since", "--project"})
		}
	}
	var scope []string
	if project != "" {
		scope = []string{project}
	}
	if err := index.Ensure(dir, "", false, os.Stderr); err != nil {
		return ensureError(dir, err)
	}
	cands, stands, err := collectRuleCandidates(dir, since, limit, scope)
	if err != nil {
		return err
	}
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		if cands == nil {
			cands = []ruleCandidate{}
		}
		return enc.Encode(cands)
	}
	if len(cands) == 0 {
		const empty = "no corrections found and no recurring gotchas or fixes"
		if line, ok := emptyStoreLine(dir, empty); ok {
			fmt.Fprintln(w, line)
			return nil
		}
		// Which window was searched, so an empty answer is not read as "you
		// never corrected an agent".
		if since > 0 {
			fmt.Fprintln(w, fitLine(w, fmt.Sprintf(empty+" in the last %s%s%s", sinceArg(args), skippedStandsNote(stands), newestSessionNote(dir, "rules candidates", since))))
			return nil
		}
		n, _ := index.SessionCount(dir)
		fmt.Fprintln(w, fitLine(w, fmt.Sprintf(empty+" in the %d indexed session%s%s", n, pluralS(n), skippedStandsNote(stands))))
		return nil
	}
	for i, c := range cands {
		if i > 0 {
			fmt.Fprintln(w)
		}
		if c.Kind != "rule" {
			fmt.Fprintf(w, "#%d %s %s", c.N, c.Kind, c.Date)
			if c.Project != "" {
				fmt.Fprintf(w, " %s", c.Project)
			}
			fmt.Fprintf(w, " (%d sessions)", c.SessionCount)
			for _, ref := range c.Sessions {
				fmt.Fprintf(w, " deja:%s", ref.Session)
			}
			fmt.Fprintf(w, "\nerror: %s\n", c.Error)
			if c.Failed != "" {
				fmt.Fprintf(w, "failed: %s\n", c.Failed)
			}
			if c.Command != "" {
				fmt.Fprintf(w, "previous workaround: %s\n", c.Command)
			}
			if len(c.Files) > 0 {
				fmt.Fprintf(w, "files: %s\n", strings.Join(c.Files, ", "))
			}
			if c.Target != "" {
				fmt.Fprintf(w, "target: %s\n", c.Target)
			}
			if c.DraftRule != "" {
				fmt.Fprintf(w, "draft: %s\n", c.DraftRule)
			}
			continue
		}
		fmt.Fprintf(w, "#%d %s %s deja:%s\nuser: %s\nbefore it, the agent: %s\n", c.N, c.Harness, c.Date, c.Session, c.Correction, c.AgentBefore)
		if c.SessionCount >= 3 {
			refs := make([]string, 0, len(c.Sessions))
			for _, ref := range c.Sessions {
				refs = append(refs, "deja:"+ref.Session)
			}
			fmt.Fprintf(w, "sessions: %d (%s)\n", c.SessionCount, strings.Join(refs, " "))
			if c.Target != "" {
				fmt.Fprintf(w, "target: %s\n", c.Target)
			}
			if c.DraftRule != "" {
				fmt.Fprintf(w, "draft: %s\n", c.DraftRule)
			}
		}
	}
	return nil
}

// collectRuleCandidates walks every session's user, assistant, command and edit
// records in the order they alternated and keeps a user turn that corrects what
// the agent just did. It merges those turns with recurring operational evidence
// before keeping the newest limit rows. Zero means no limit or cutoff.
func collectRuleCandidates(dir string, since time.Duration, limit int, scope []string) ([]ruleCandidate, int, error) {
	type state struct {
		seenUser, afterTurn bool
		lastAgent           string
	}
	pol := policy.Load()
	filter := newMetaFilter(pol, policy.ActivationSearch)
	eligible := func(meta index.SessionMeta) bool {
		return candidateSessionWith(meta, filter) && (len(scope) == 0 || howProjectMatches(meta.Project, scope))
	}
	allMetas, _ := index.AllMetaShared(dir)
	metaByKey := make(map[string]index.SessionMeta, len(allMetas))
	for _, m := range allMetas {
		metaByKey[m.Key()] = m
	}
	states := map[string]*state{}
	openingByKey := map[string]string{}
	var cutoff time.Time
	if since > 0 {
		cutoff = time.Now().Add(-since)
	}
	var out []ruleCandidate
	stands := 0
	standKeys := map[string]bool{}
	err := index.EachRecordInRolesWhere(dir, []string{"user", "assistant", "command", index.RoleEdit}, func(meta index.SessionMeta) bool {
		cand := eligible(meta)
		if !cand && candidateVisible(meta, filter) && (throwawayPath(meta.Path) || throwawayPath(meta.Project)) {
			key := meta.Key()
			if !standKeys[key] {
				standKeys[key] = true
				stands++
			}
		}
		return cand
	}, func(meta index.SessionMeta, r index.Record) {
		st := states[r.Key]
		if st == nil {
			st = &state{}
			states[r.Key] = st
		}
		if r.Role != "user" {
			st.afterTurn = true
			if r.Role == "assistant" {
				st.lastAgent = r.Text
			} else {
				st.lastAgent = r.Role + ": " + r.Text
			}
			return
		}
		x := strings.TrimSpace(r.Text)
		if x == "" || strings.HasPrefix(x, "!") || pseudoUserRe.MatchString(x) {
			return
		}
		if r.Time.IsZero() {
			r.Time = meta.Updated
		}
		if !st.seenUser {
			openingByKey[r.Key] = strings.ToLower(strings.Join(strings.Fields(x), " "))
		}
		// The first thing the user says opens the session; it can say "don't"
		// without correcting anything, because nothing has been done yet.
		if st.seenUser && st.afterTurn && isCorrection(x) && (cutoff.IsZero() || !r.Time.Before(cutoff)) {
			out = append(out, ruleCandidate{
				Kind:      "rule",
				Harness:   meta.Harness,
				Date:      r.Time.Local().Format("2006-01-02"),
				Session:   search.SafeLine(shortID(meta.ID)),
				SessionID: search.SafeLine(meta.ID),
				Project:   search.SafeLine(meta.Project),
				// Text a transcript supplied, printed on a terminal and handed
				// to an agent as JSON: an escape byte or a bidi override in it
				// would reach either one (#3616).
				Correction:     search.SafeLine(squeezeTrim(x, candidateQuote)),
				AgentBefore:    search.SafeLine(squeezeTrim(st.lastAgent, candidateBefore)),
				time:           r.Time,
				fullCorrection: strings.ToLower(strings.Join(strings.Fields(x), " ")),
				meta:           meta,
			})
		}
		st.seenUser, st.afterTurn = true, false
	})
	if err != nil {
		return nil, 0, err
	}
	for i := range out {
		out[i].lineageKey = candidateLineageKey(out[i].meta, metaByKey, openingByKey)
	}
	before := func(i, j int) bool {
		if !out[i].time.Equal(out[j].time) {
			return out[i].time.Before(out[j].time)
		}
		if out[i].SessionID != out[j].SessionID {
			return out[i].SessionID < out[j].SessionID
		}
		if out[i].Harness != out[j].Harness {
			return out[i].Harness < out[j].Harness
		}
		return out[i].Kind < out[j].Kind
	}
	sort.SliceStable(out, before)
	out = dedupeCandidates(out)
	out = clusterRecurringRuleCandidates(out)
	walls := index.OpenFrictionWhere(dir, func(meta index.SessionMeta) bool {
		return !meta.Updated.Before(cutoff) && eligible(meta)
	})
	for _, wall := range walls {
		c := operationalCandidate("gotcha", wall.Text, wall.Last, wall.Sessions)
		enrichOperationalCandidate(&c, wall.Sessions)
		out = append(out, c)
	}
	for _, fix := range index.RecurringFixes(dir, cutoff, eligible) {
		p := fix.Pair
		c := operationalCandidate("fix", p.Error, p.When, fix.Sessions)
		c.Command = search.SafeCommand(index.BareCommand(p.Command))
		c.Failed = search.SafeCommand(index.BareCommand(p.Failed))
		enrichOperationalCandidate(&c, fix.Sessions)
		out = append(out, c)
	}
	out = append(out, collectExperienceBugClusters(dir, cutoff, eligible, out)...)
	sort.SliceStable(out, before)
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	for i := range out {
		out[i].N = i + 1
	}
	return out, stands, nil
}

// skippedStandsNote names the sessions the empty answer set aside as test
// stands: a stand under /tmp holding plain corrections answered "no
// corrections found" and nothing said why.
func skippedStandsNote(stands int) string {
	if stands == 0 {
		return ""
	}
	return fmt.Sprintf(" — %d session%s run from a temporary directory left out as test runs", stands, pluralS(stands))
}

func isCorrection(x string) bool {
	r := []rune(strings.TrimSpace(x))
	minLen := 12
	if containsUnspacedScript(x) {
		minLen = 10
	}
	if len(r) < minLen || len(r) >= candidateMaxRunes {
		return false
	}
	head := cjkfold.String(firstRunes(x, candidateScanRunes))
	if numberedListReplyRe.MatchString(head) {
		return false
	}
	return correctionRe.MatchString(head)
}

// candidateSession drops sessions whose corrections are not the user's: a
// spawned agent's turns are its parent's words, and a session run from a
// temporary directory is a test stand or a benchmark, which is where most of
// the measured noise came from. Trust policy, harness exclusion, project
// exclusion, and ignore rules stay enforced here as on every other search
// surface.
func candidateSession(meta index.SessionMeta, pol policy.Policy) bool {
	return candidateSessionWith(meta, newMetaFilter(pol, policy.ActivationSearch))
}

func candidateVisible(meta index.SessionMeta, filter metaFilter) bool {
	if meta.Kind != "" || sources.IsSubagentPath(meta.Path) {
		return false
	}
	return filter.allow(meta) && !sources.ExcludedProject(meta.Project)
}

func candidateSessionWith(meta index.SessionMeta, filter metaFilter) bool {
	if !candidateVisible(meta, filter) {
		return false
	}
	return !slices.ContainsFunc([]string{meta.Path, meta.Project}, throwawayPath)
}

// candidateTempRoots is a variable so a test, whose fixtures necessarily live
// in a temporary directory, can say which roots count as a stand.
var candidateTempRoots = func() []string { return []string{os.TempDir(), "/tmp", "/private/tmp"} }

func throwawayPath(p string) bool {
	if p == "" {
		return false
	}
	s := filepath.ToSlash(p)
	// Claude Code files a session under its cwd with every separator turned
	// into a dash, so a stand in /tmp shows up as a "-tmp-" or "-private-tmp-"
	// directory rather than under /tmp itself.
	if strings.Contains(s, "deja-bench") || strings.Contains(s, "/-private-tmp") || strings.Contains(s, "/-tmp-") {
		return true
	}
	for _, root := range candidateTempRoots() {
		root = strings.TrimSuffix(filepath.ToSlash(root), "/")
		if root != "" && (s == root || strings.HasPrefix(s, root+"/")) {
			return true
		}
	}
	return false
}

func candidateLineageKey(meta index.SessionMeta, byKey map[string]index.SessionMeta, openingByKey map[string]string) string {
	cur := meta
	seen := map[string]bool{cur.Key(): true}
	for {
		var nextKey string
		if cur.Kind == "fork" && cur.Parent != "" {
			nextKey = model.SessionKey(cur.Harness, cur.Parent)
		} else if cur.OrigID != "" {
			nextKey = cur.OrigKey()
		}
		if nextKey == "" || seen[nextKey] {
			break
		}
		parent, ok := byKey[nextKey]
		if !ok {
			return nextKey
		}
		seen[nextKey] = true
		cur = parent
	}
	if op := openingByKey[cur.Key()]; op != "" {
		return "open:" + strings.ToLower(strings.TrimSpace(cur.Project)) + "\x00" + op
	}
	if cur.Opening != 0 {
		return "o" + strconv.FormatUint(cur.Opening, 16)
	}
	return cur.Key()
}

func dedupeCandidates(in []ruleCandidate) []ruleCandidate {
	seen := map[string]bool{}
	out := in[:0]
	for _, c := range in {
		lineage := c.lineageKey
		if lineage == "" {
			lineage = model.SessionKey(c.Harness, c.SessionID)
		}
		corr := c.fullCorrection
		if corr == "" {
			corr = strings.ToLower(strings.Join(strings.Fields(c.Correction), " "))
		}
		before := strings.ToLower(strings.Join(strings.Fields(c.AgentBefore), " "))
		k := lineage + "\x00" + corr + "\x00" + before
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, c)
	}
	return out
}

var ruleCorrectionPrefixes = []string{
	"no, ",
	"no: ",
	"no - ",
	"нет, ",
	"нет: ",
	"не так, ",
	"не надо, ",
	"stop, ",
	"wrong, ",
	"я же говорил, ",
	"я же просил, ",
	"я же сказал, ",
	"i said ",
	"i told you ",
	"please ",
}

var ruleCorrectionStopwords = map[string]bool{
	"the": true, "a": true, "an": true, "to": true, "of": true,
	"in": true, "on": true, "at": true, "for": true, "is": true,
	"it": true, "this": true, "that": true, "you": true, "your": true,
	"please": true,
	"и":      true, "в": true, "на": true, "с": true, "к": true,
	"у": true, "о": true, "по": true, "из": true, "за": true,
	"что": true, "это": true, "мы": true, "ты": true, "вы": true,
}

func ruleCorrectionFingerprint(s string) string {
	low := strings.ToLower(s)
	parts := strings.FieldsFunc(low, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	seen := make(map[string]bool, len(parts))
	toks := make([]string, 0, len(parts))
	for _, p := range parts {
		if len([]rune(p)) < 2 || ruleCorrectionStopwords[p] || seen[p] {
			continue
		}
		seen[p] = true
		toks = append(toks, p)
	}
	if len(toks) < 3 {
		return ""
	}
	sort.Strings(toks)
	return strings.Join(toks, " ")
}

func normalizeRuleCorrectionDraft(text string) (draft string, fp string) {
	s := strings.Join(strings.Fields(text), " ")
	for {
		low := strings.ToLower(s)
		stripped := false
		for _, pfx := range ruleCorrectionPrefixes {
			if strings.HasPrefix(low, pfx) {
				s = strings.TrimLeft(s[len(pfx):], " ,:-—")
				stripped = true
				break
			}
		}
		if !stripped {
			break
		}
	}
	s = strings.TrimLeft(s, " ,:-—")
	fp = ruleCorrectionFingerprint(s)
	if s != "" && s[0] >= 'a' && s[0] <= 'z' {
		s = string(rune(s[0]-'a'+'A')) + s[1:]
	}
	return search.SafeLine(squeezeTrim(s, candidateQuote)), fp
}

func clusterRecurringRuleCandidates(in []ruleCandidate) []ruleCandidate {
	type ruleGroup struct {
		indices   []int
		lineages  map[string]bool
		newestIdx int
	}
	groups := map[string]*ruleGroup{}
	indexGroup := make([]string, len(in))
	for i, c := range in {
		if c.Kind != "rule" {
			continue
		}
		_, fp := normalizeRuleCorrectionDraft(firstNonEmpty(c.fullCorrection, c.Correction))
		if fp == "" {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(c.Project)) + "\x00" + fp
		indexGroup[i] = key
		g := groups[key]
		if g == nil {
			g = &ruleGroup{
				lineages:  map[string]bool{},
				newestIdx: i,
			}
			groups[key] = g
		}
		g.indices = append(g.indices, i)
		lineage := c.lineageKey
		if lineage == "" {
			lineage = model.SessionKey(c.Harness, c.SessionID)
		}
		if lineage != "" {
			g.lineages[lineage] = true
		}
		cur := in[g.newestIdx]
		if c.time.After(cur.time) || (c.time.Equal(cur.time) && c.SessionID > cur.SessionID) {
			g.newestIdx = i
		}
	}
	out := make([]ruleCandidate, 0, len(in))
	for i, c := range in {
		key := indexGroup[i]
		if key == "" {
			out = append(out, c)
			continue
		}
		g := groups[key]
		if len(g.lineages) < 3 {
			out = append(out, c)
			continue
		}
		if i != g.newestIdx {
			continue
		}
		rep := c
		rep.Kind = "rule"
		rep.SessionCount = len(g.lineages)
		members := make([]ruleCandidate, 0, len(g.indices))
		for _, idx := range g.indices {
			members = append(members, in[idx])
		}
		sort.SliceStable(members, func(a, b int) bool {
			if !members[a].time.Equal(members[b].time) {
				return members[a].time.After(members[b].time)
			}
			return members[a].SessionID < members[b].SessionID
		})
		seenSess := map[string]bool{}
		seenMeta := map[string]bool{}
		var metas []index.SessionMeta
		for _, m := range members {
			skey := model.SessionKey(m.Harness, m.SessionID)
			if skey != "" && !seenSess[skey] && len(rep.Sessions) < 5 {
				seenSess[skey] = true
				rep.Sessions = append(rep.Sessions, candidateCitation{
					Harness:   search.SafeLine(m.Harness),
					Session:   search.SafeLine(m.Session),
					SessionID: search.SafeLine(m.SessionID),
				})
			}
			mk := m.meta.Key()
			if mk != "" && !seenMeta[mk] {
				seenMeta[mk] = true
				metas = append(metas, m.meta)
			}
		}
		root := candidateRepoRoot(metas)
		if files := recurringCandidateFiles(metas, root); len(files) > 0 {
			clean := make([]string, 0, len(files))
			for _, f := range files {
				if s := search.SafeLine(f); s != "" {
					clean = append(clean, s)
				}
			}
			rep.Files = clean
		}
		rep.Target = candidateTarget(rep.Project, root, rep.Files)
		if rep.Target == "" {
			if rep.Project != "" {
				rep.Target = "AGENTS.md"
			} else {
				rep.Target = "rules"
			}
		}
		rep.DraftRule, _ = normalizeRuleCorrectionDraft(firstNonEmpty(rep.fullCorrection, rep.Correction))
		out = append(out, rep)
	}
	return out
}

// squeezeTrim folds runs of whitespace to one space and cuts to n runes, marking
// the cut.
func squeezeTrim(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimRight(string(r[:n-1]), " ") + "…"
}

func firstRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func candidateRepoRoot(metas []index.SessionMeta) string {
	for _, m := range metas {
		for _, p := range m.Touched {
			p = strings.TrimSpace(p)
			if p == "" || !filepath.IsAbs(p) {
				continue
			}
			if r := sources.RepoRoot(p); r != "" {
				return r
			}
			dir := filepath.Dir(p)
			for range 8 {
				for _, name := range []string{"CODING_STANDARDS.md", "AGENTS.md"} {
					if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
						return dir
					}
				}
				parent := filepath.Dir(dir)
				if parent == dir {
					break
				}
				dir = parent
			}
		}
	}
	return ""
}

func normalizeCandidateFile(raw, root string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if root != "" && filepath.IsAbs(p) {
		if rel, err := filepath.Rel(root, p); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(p)
}

func recurringCandidateFiles(metas []index.SessionMeta, root string) []string {
	counts := map[string]int{}
	for _, m := range metas {
		seen := map[string]bool{}
		for _, raw := range m.Touched {
			p := normalizeCandidateFile(raw, root)
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			counts[p]++
		}
	}
	var out []string
	for p, n := range counts {
		if n >= 2 {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if counts[out[i]] != counts[out[j]] {
			return counts[out[i]] > counts[out[j]]
		}
		return out[i] < out[j]
	})
	if len(out) > 3 {
		out = out[:3]
	}
	return out
}

func hasCandidateCodeFile(files []string) bool {
	for _, f := range files {
		switch strings.ToLower(filepath.Ext(f)) {
		case ".go", ".rs", ".py", ".ts", ".tsx", ".js", ".jsx", ".java", ".kt", ".c", ".cc", ".cpp", ".h", ".rb", ".sh", ".sql":
			return true
		}
	}
	return false
}

func candidateTarget(project, root string, files []string) string {
	if project == "" {
		return ""
	}
	if root != "" {
		if _, err := os.Stat(filepath.Join(root, "CODING_STANDARDS.md")); err == nil {
			return "CODING_STANDARDS.md"
		}
	}
	if hasCandidateCodeFile(files) {
		return "AGENTS.md + regression test"
	}
	return "AGENTS.md"
}

func enrichOperationalCandidate(c *ruleCandidate, metas []index.SessionMeta) {
	root := candidateRepoRoot(metas)
	if files := recurringCandidateFiles(metas, root); len(files) > 0 {
		clean := make([]string, 0, len(files))
		for _, f := range files {
			if s := search.SafeLine(f); s != "" {
				clean = append(clean, s)
			}
		}
		c.Files = clean
	}
	c.Target = candidateTarget(c.Project, root, c.Files)
	var draft string
	switch c.Kind {
	case "fix":
		switch {
		case c.Failed != "" && c.Command != "":
			draft = fmt.Sprintf("Prefer %s over %s to avoid: %s", c.Command, c.Failed, c.Error)
		case c.Command != "":
			draft = fmt.Sprintf("Use %s when encountering: %s", c.Command, c.Error)
		default:
			draft = "Prevent recurring failure: " + c.Error
		}
	case "gotcha":
		draft = "Prevent recurring failure: " + c.Error
	}
	if draft != "" {
		c.DraftRule = search.SafeLine(squeezeTrim(draft, candidateQuote))
	}
}

func candidateAlreadyCovered(existing []ruleCandidate, project, subject string) bool {
	sub := strings.ToLower(strings.TrimSpace(subject))
	if sub == "" {
		return true
	}
	for _, c := range existing {
		if c.Kind != "gotcha" && c.Kind != "fix" {
			continue
		}
		if !strings.EqualFold(c.Project, project) {
			continue
		}
		hay := strings.ToLower(c.Error + " " + c.Failed + " " + c.Command)
		if strings.Contains(hay, sub) {
			return true
		}
	}
	return false
}

func collectExperienceBugClusters(dir string, cutoff time.Time, eligible func(index.SessionMeta) bool, existing []ruleCandidate) []ruleCandidate {
	metas, err := index.AllMetaShared(dir)
	if err != nil {
		return nil
	}
	byKey := make(map[string]index.SessionMeta, len(metas))
	byProj := map[string][]index.SessionMeta{}
	projNames := map[string]string{}
	for _, m := range metas {
		if !eligible(m) {
			continue
		}
		if !cutoff.IsZero() && m.Updated.Before(cutoff) {
			continue
		}
		byKey[m.Key()] = m
		p := strings.TrimSpace(m.Project)
		if p == "" {
			continue
		}
		pk := strings.ToLower(p)
		byProj[pk] = append(byProj[pk], m)
		if projNames[pk] == "" {
			projNames[pk] = p
		}
	}
	projKeys := make([]string, 0, len(byProj))
	for pk, ms := range byProj {
		if len(ms) >= 2 {
			projKeys = append(projKeys, pk)
		}
	}
	sort.Strings(projKeys)
	if len(projKeys) == 0 {
		return nil
	}
	projList := make([]string, 0, len(projKeys))
	for _, pk := range projKeys {
		projList = append(projList, projNames[pk])
	}
	byProjItems, err := index.ProjectExperienceByProjectSince(dir, projList, cutoff, eligible)
	if err != nil {
		return nil
	}

	var out []ruleCandidate
	for _, pk := range projKeys {
		proj := projNames[pk]
		items := byProjItems[pk]
		for _, it := range items {
			if it.Kind != index.ExperienceAbandoned || it.Sessions < 2 {
				continue
			}
			if !strings.EqualFold(strings.TrimSpace(it.Project), proj) {
				continue
			}
			if candidateAlreadyCovered(existing, proj, it.Subject) {
				continue
			}
			var matched []index.SessionMeta
			for _, k := range it.SessionKeys {
				m, ok := byKey[k]
				if !ok || !strings.EqualFold(strings.TrimSpace(m.Project), proj) {
					continue
				}
				if !cutoff.IsZero() && m.Updated.Before(cutoff) {
					continue
				}
				matched = append(matched, m)
			}
			if len(matched) < 2 {
				continue
			}
			sort.Slice(matched, func(i, j int) bool {
				if !matched[i].Updated.Equal(matched[j].Updated) {
					return matched[i].Updated.After(matched[j].Updated)
				}
				return matched[i].ID < matched[j].ID
			})
			label := it.Display
			if label == "" {
				label = it.Subject
			}
			line := "repeatedly abandoned " + label
			if it.Why != "" {
				line += " — " + it.Why
			}
			c := operationalCandidate("bug-cluster", line, matched[0].Updated, matched)
			enrichOperationalCandidate(&c, matched)
			if len(c.Files) == 0 && len(it.Files) > 0 {
				root := candidateRepoRoot(matched)
				for _, raw := range it.Files {
					if len(c.Files) >= 3 {
						break
					}
					if f := search.SafeLine(normalizeCandidateFile(raw, root)); f != "" {
						c.Files = append(c.Files, f)
					}
				}
				c.Target = candidateTarget(c.Project, root, c.Files)
			}
			draft := "Do not reintroduce " + label
			if it.Replacement != "" {
				draft += "; use " + it.Replacement + " instead"
			}
			if it.Why != "" {
				draft += " (" + it.Why + ")"
			}
			c.DraftRule = search.SafeLine(squeezeTrim(draft, candidateQuote))
			out = append(out, c)
		}
	}
	return out
}
