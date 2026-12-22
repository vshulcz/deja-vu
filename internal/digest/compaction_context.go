package digest

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/cjkfold"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/redact"
	"github.com/vshulcz/deja-vu/internal/sources"
)

const (
	defaultContextRecords = 64
	defaultContextText    = 32 << 10
	defaultContextItems   = 8
	maxContextBytes       = 24 << 10
	defaultRenderBudget   = 6 << 10
	contextFactBytes      = 512
	contextObjectiveBytes = 1024
	// The hook's targeted transcript reader is capped at 4 MiB. Keep the same
	// ceiling here so a direct caller cannot turn "find the last user request"
	// into an unbounded walk through an enormous session.
	maxContextScanBytes = 4 << 20
)

// ExtractOptions bounds the normalized transcript window examined at a
// compaction. Zero values select the conservative defaults; callers may lower
// them but cannot make an unbounded extractor.
type ExtractOptions struct {
	MaxRecords   int
	MaxTextBytes int
	MaxItems     int
	Workspace    string
	// SkipHeadMessages skips leading messages parsed from a byte-0 header before
	// extracting the tail window, objective, or session goal.
	SkipHeadMessages int
}

func (o ExtractOptions) normalized() ExtractOptions {
	if o.MaxRecords <= 0 || o.MaxRecords > defaultContextRecords {
		o.MaxRecords = defaultContextRecords
	}
	if o.MaxTextBytes <= 0 || o.MaxTextBytes > defaultContextText {
		o.MaxTextBytes = defaultContextText
	}
	if o.MaxItems <= 0 || o.MaxItems > defaultContextItems {
		o.MaxItems = defaultContextItems
	}
	return o
}

// ExtractCompactionContext derives bounded, structured state from a session's
// normalized transcript records. It never calls a model, reads a transcript,
// or infers a passed test/open task from prose. The caller supplies repository
// freshness separately because inspecting a repository is a hook concern, not
// a property of the transcript.
func ExtractCompactionContext(s model.Session, opts ExtractOptions) model.CompactionContext {
	opts = opts.normalized()
	tail := s
	headClipped := false
	if opts.SkipHeadMessages > 0 {
		headClipped = len(s.Messages) > 0
		if opts.SkipHeadMessages < len(s.Messages) {
			tail.Messages = s.Messages[opts.SkipHeadMessages:]
		} else {
			tail.Messages = nil
		}
	}
	tail.Messages = withoutTrailingHostSummary(tail.Messages)
	window, clipped := contextWindow(tail.Messages, opts)
	c := model.CompactionContext{Truncated: clipped || headClipped}
	c.Objective = contextObjective(tail, window)
	if goal := sessionGoal(tail); goal.Text != "" && !sameRequest(goal.Text, c.Objective.Text) {
		c.Goal = goal
	}
	c.Rules = ExtractStandingRules(s, nil)
	c.Modified = extractModifiedFiles(tail, opts.MaxItems, opts.Workspace)
	verdicts := runOutputVerdicts(tail.Messages)
	afterSwitch := commandRunsAfterRefSwitch(window, opts.Workspace)

	for i, m := range slices.Backward(window) {
		ref := contextRef(s, m)
		switch m.Role {
		case "assistant":
			if IsAgentArtifact(m.Text) {
				continue
			}
			// The open items are taken out of the text the conclusion is built
			// from: one turn often states both — "Fixed and the suite is green.
			// Осталось: сбросить счётчик …" — and the packet printed that
			// sentence twice, once as a gap and once inside the conclusion, out
			// of a budget that drops items to fit.
			open := explicitOpenItems(m.Text, ref)
			if CarriesDecision(m.Text) {
				text := contextProse(withoutOpenLines(m.Text, open), contextFactBytes)
				if text != "" && !hasFact(c.Conclusions, text) {
					if len(c.Conclusions) == opts.MaxItems {
						c.Truncated = true
					} else {
						c.Conclusions = append(c.Conclusions, model.ContextFact{Text: text, Provenance: ref})
					}
				}
			}
			for _, item := range open {
				switch {
				case item.Kind == "gap":
					if len(c.Gaps) == opts.MaxItems {
						c.Truncated = true
					} else if !hasOpenItem(c.Gaps, item.Text) {
						c.Gaps = append(c.Gaps, item.ContextOpenItem)
					}
				case len(c.Conflicts) == opts.MaxItems:
					c.Truncated = true
				case !hasOpenItem(c.Conflicts, item.Text):
					c.Conflicts = append(c.Conflicts, item.ContextOpenItem)
				}
			}
		case sources.RoleCommand:
			if !isVerificationCommand(m.Text) {
				continue
			}
			command := contextCommand(m.Text)
			branch := strings.TrimSpace(m.Branch)
			afterRef := branch == "" && afterSwitch[i]
			if command == "" || hasTestRun(c.Tests, command, branch, afterRef) {
				continue
			}
			if len(c.Tests) == opts.MaxItems {
				c.Truncated = true
				continue
			}
			c.Tests = append(c.Tests, model.ContextTest{
				Command:        command,
				Outcome:        outcomeWithOutput(commandOutcome(m.Text), verdicts, m),
				Branch:         branch,
				AfterRefSwitch: afterRef,
				Provenance:     ref,
			})
		}
	}

	// Entries were selected from newest to oldest. Presenting them in transcript
	// order lets a resumed agent see the progression without treating the first
	// retained item as the current state.
	reverseFacts(c.Conclusions)
	reverseTests(c.Tests)
	reverseOpenItems(c.Gaps)
	reverseOpenItems(c.Conflicts)
	c.DeadEnds = extractDeadEnds(s, window, verdicts, min(opts.MaxItems, maxDeadEndItems))
	c = RedactCompactionContext(c)
	rebuildSources(&c)
	return boundCompactionContext(c)
}

func contextWindow(messages []model.Message, opts ExtractOptions) ([]model.Message, bool) {
	var reverse []model.Message
	keptBytes, scannedBytes := 0, 0
	truncated := false
	for _, m := range slices.Backward(messages) {
		if isHostSummary(m) {
			break
		}

		scannedBytes += len(m.Text)
		if scannedBytes > maxContextScanBytes {
			return reverseMessages(reverse), true
		}
		if len(m.Text) > opts.MaxTextBytes {
			truncated = true
			continue
		}
		// Tool output, paths and edits can account for almost every record in a
		// real transcript. They are not candidates for the structured packet, so
		// they do not crowd an earlier objective or a recorded verification out of
		// the bounded window.
		if !contextCandidate(m) {
			continue
		}
		if keptBytes+len(m.Text) > opts.MaxTextBytes {
			truncated = true
			continue
		}
		if len(reverse) == opts.MaxRecords {
			truncated = true
			continue
		}
		reverse = append(reverse, m)
		keptBytes += len(m.Text)
	}
	return reverseMessages(reverse), truncated
}

func contextCandidate(m model.Message) bool {
	return m.Role == "user" || m.Role == "assistant" || m.Role == sources.RoleCommand
}

func reverseMessages(in []model.Message) []model.Message {
	out := make([]model.Message, len(in))
	for i := range in {
		out[len(in)-1-i] = in[i]
	}
	return out
}

func summaryObjective(s model.Session, m model.Message, fallbackRule model.ContextFact) model.ContextFact {
	if fallbackRule.Text != "" {
		return fallbackRule
	}
	if text := contextProse(compactionIntent(m.Text), contextObjectiveBytes); text != "" {
		return model.ContextFact{Text: text, Provenance: contextRef(s, m)}
	}
	return model.ContextFact{}
}

func contextObjective(s model.Session, window []model.Message) model.ContextFact {
	var fallbackRule model.ContextFact
	for _, m := range slices.Backward(window) {
		if isHostSummary(m) {
			return summaryObjective(s, m, fallbackRule)
		}
		if m.Role != "user" || IsAgentArtifact(m.Text) {
			continue
		}
		raw := unwrapHandoffPrompt(m.Text, false)
		text := contextProse(raw, contextObjectiveBytes)
		if text != "" && !trivialContinuation(text) && !notARequest(raw) {
			if onlyStandingRules(raw) {
				if fallbackRule.Text == "" {
					fallbackRule = model.ContextFact{Text: text, Provenance: contextRef(s, m)}
				}
				continue
			}
			return model.ContextFact{Text: text, Provenance: contextRef(s, m)}
		}
	}
	// A command/tool-heavy tail can legitimately contain more than the packet's
	// 64 retained records. Keep walking the already-bounded session for the
	// newest substantive user objective rather than letting a tool stream erase
	// the task being resumed.
	scanned := 0
	for _, m := range slices.Backward(s.Messages) {
		if isHostSummary(m) {
			return summaryObjective(s, m, fallbackRule)
		}
		if m.Role != "user" || IsAgentArtifact(m.Text) {
			continue
		}
		scanned += len(m.Text)
		if scanned > maxContextScanBytes {
			break
		}
		raw := unwrapHandoffPrompt(m.Text, false)
		text := contextProse(raw, contextObjectiveBytes)
		if text != "" && !trivialContinuation(text) && !notARequest(raw) {
			if onlyStandingRules(raw) {
				if fallbackRule.Text == "" {
					fallbackRule = model.ContextFact{Text: text, Provenance: contextRef(s, m)}
				}
				continue
			}
			return model.ContextFact{Text: text, Provenance: contextRef(s, m)}
		}
	}
	if fallbackRule.Text != "" {
		return fallbackRule
	}
	// The first user record after a host compaction is its summary, not a
	// statement from the user. Its bounded primary intent is still the only
	// honest objective when the retained tail contains only "continue".
	for _, m := range slices.Backward(s.Messages) {
		if !isHostSummary(m) {
			continue
		}
		if text := contextProse(compactionIntent(m.Text), contextObjectiveBytes); text != "" {
			return model.ContextFact{Text: text, Provenance: contextRef(s, m)}
		}
		break
	}
	return model.ContextFact{}
}

// IsTrivialContinuation reports whether text consists solely of bare
// continuation nudges ("continue", "продолжай", "ок и давай дальше", "继续").
func IsTrivialContinuation(text string) bool {
	return trivialContinuation(text)
}

// trivialContinuation reports whether a user turn is a way of saying "carry on"
// rather than the task being resumed.
//
// The list it held was English and exact, so a reader who types "продолжай" —
// the commonest turn on the machine this was measured on — became the packet's
// objective, which is the first line a resuming agent reads. nudgeWords covers
// the same idea in the languages a real store holds.
//
// Only the nudge words themselves, not worthAsAsk: that helper also applies a
// minimum length, which is right for picking a handover ask and wrong here —
// "Repair the parser." is eighteen runes and is the task.
func trivialContinuation(text string) bool {
	text = strings.TrimSpace(strings.Join(strings.Fields(text), " "))
	if text == "" {
		return true
	}
	if carriesTechnicalEntity(text) {
		return false
	}
	// Punctuation between the words too: "thanks, continue" and "ага, давай" are
	// the same turn as without the comma.
	low := cjkfold.String(strings.ToLower(strings.Trim(text, " .,!?:;。，！？：；、…")))
	low = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		switch r {
		case ',', ';', '.', '!', '?', ':', '。', '，', '！', '？', '：', '；', '、', '…':
			return ' '
		}
		return r
	}, low)), " ")
	// "ok go on", "да давай дальше": nudges all the way down, and nothing else.
	// Bounding by length instead let a new instruction through as a nudge — and
	// "давай <do X>" is how an instruction is usually given on this store:
	// measured against this rule, "давай починим экспортер", "ok cap the retries
	// at three", "continue with the parser fix", "yes revert it" and "go fix the
	// pool" all read as "carry on", so the packet kept naming the task the reader
	// had just replaced.
	return onlyNudges(low)
}

// continuationWords are the closed-class acknowledgement + continuation tokens
// across EN, RU, ZH, and JA. Any combination of these tokens with zero
// technical entities or content words is a pure continuation nudge.
var continuationWords = append(append([]string{}, nudgeWords...),
	"y", "proceed", "please", "please continue", "continue please", "please do it",
	"keep going", "keep moving", "looks good", "sounds good", "let's continue", "lets continue",
	"let's go", "lets go", "awesome", "great", "nice", "cool", "perfect", "fine", "alright", "yeah", "yep",
	"and", "then", "also", "now",
	"делаем", "делай", "погнали", "жги", "шагаем", "шагаем дальше", "отлично", "супер", "круто", "класс", "норм",
	"ладно", "хорошо", "понял", "принято", "продолжи", "действуй", "приступай", "вперед", "вперёд",
	"и", "а", "ну", "же", "уже", "еще", "ещё", "тогда", "теперь", "сейчас", "после чего",
	"太好了", "不错", "棒", "往下", "往下走", "接着弄", "继续吧", "那", "那么", "吧",
	"はい", "ええ", "うん", "いい", "いいね", "いい感じ", "よし", "了解", "わかった", "オッケー", "ありがとう",
	"続けて", "進めて", "進んで", "やって", "ください", "そのまま", "次", "どうぞ")

// onlyNudges reports whether the turn is made of nudge words and nothing else.
// Longest match first, so "давай дальше" is one nudge rather than "давай" plus a
// word it does not know.
func onlyNudges(low string) bool {
	for low != "" {
		best := ""
		for _, rawNudge := range continuationWords {
			nudge := cjkfold.String(rawNudge)
			if len(nudge) <= len(best) {
				continue
			}
			if low == nudge || strings.HasPrefix(low, nudge+" ") ||
				(hasCJKOrKana(nudge) && strings.HasPrefix(low, nudge)) {
				best = nudge
			}
		}
		if best == "" {
			return false
		}
		low = strings.TrimSpace(strings.TrimPrefix(low, best))
	}
	return true
}

func hasCJKOrKana(s string) bool {
	if cjkfold.HasCJK(s) {
		return true
	}
	for _, r := range s {
		if (r >= 0x3040 && r <= 0x30FF) || (r >= 0xAC00 && r <= 0xD7AF) {
			return true
		}
	}
	return false
}

func contextRef(s model.Session, m model.Message) model.ContextRef {
	return model.ContextRef{SessionID: s.ID, Harness: s.Harness, Role: m.Role, At: m.Time}
}

func contextProse(text string, limit int) string {
	text, _ = redact.Text(text)
	text = MessageText(text)
	return limitContextText(text, limit)
}

func contextCommand(text string) string {
	text, _ = redact.Text(text)
	text = strings.TrimSpace(redact.SafeForDisplay(text))
	return limitContextText(text, contextFactBytes)
}

func limitContextText(text string, limit int) string {
	text = strings.TrimSpace(text)
	if len(text) <= limit {
		return text
	}
	if limit <= len(cutMark) {
		return ""
	}
	return strings.TrimSpace(UTF8SafeCut(text, limit-len(cutMark))) + cutMark
}

type classifiedOpenItem struct {
	model.ContextOpenItem
	Kind string
}

// withoutOpenLines is the message without the lines that became open items, so a
// turn that states a conclusion and what is left over is charged once for each.
func withoutOpenLines(text string, open []classifiedOpenItem) string {
	if len(open) == 0 {
		return text
	}
	drop := make(map[string]bool, len(open))
	for _, item := range open {
		drop[item.Text] = true
	}
	var kept []string
	for line := range strings.SplitSeq(text, "\n") {
		if drop[contextProse(line, contextFactBytes)] {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

func explicitOpenItems(text string, ref model.ContextRef) []classifiedOpenItem {
	var out []classifiedOpenItem
	for line := range strings.SplitSeq(text, "\n") {
		line = contextProse(line, contextFactBytes)
		if line == "" {
			continue
		}
		low := cjkfold.String(strings.ToLower(line))
		kind := ""
		switch {
		case hasAnyLabel(low, gapLabels):
			kind = "gap"
		case hasAnyLabel(low, conflictLabels):
			kind = "conflict"
		}
		if kind != "" {
			out = append(out, classifiedOpenItem{ContextOpenItem: model.ContextOpenItem{Text: line, Provenance: ref}, Kind: kind})
		}
	}
	return out
}

// gapLabels are the ways a turn says what is still to be done, at the start of
// the line where the shape is unambiguous.
//
// The list was gap/unverified/missing/blocked, and nobody writes those: measured
// over 72137 assistant lines on a real store, that shape appeared once. The words
// below, in the same line-initial shape, appear 28 times and every one of the
// fourteen sampled was genuinely an open item ("Осталось: **страница сравнения**
// …", "Что осталось: две дальние формулировки"). The shape is what keeps this
// precise — "осталось" in the middle of a sentence is usually "12 of 17 jobs are
// left", which is not an open item at all.
var gapLabels = []string{
	"gap", "unverified", "missing", "blocked",
	"still open", "open question", "open questions", "open item", "open items",
	"what's left", "whats left", "left to do", "not done", "not verified", "todo",
	"осталось", "что осталось", "остаётся", "остается", "остался",
	"открытый вопрос", "открытые вопросы", "не сделал", "чего не сделал",
	"не доделал", "не проверено",
	"待办", "还剩", "剩下", "未完成", "未验证", "遗留问题", "开放问题", "待解决",
}

var conflictLabels = []string{
	"conflict", "disagreement", "contradiction", "конфликт", "противоречие",
	"冲突", "矛盾", "分歧",
}

func hasAnyLabel(line string, labels []string) bool {
	for _, label := range labels {
		if hasLabel(line, label) {
			return true
		}
	}
	return false
}

// hasLabel reports whether the line opens with this label. The dash forms are
// how the same thing is written in prose — "**Открытый вопрос — OpenClaw плагин
// …**" — and the bold markers are stripped rather than spelled into every label.
func hasLabel(line, label string) bool {
	line = strings.TrimLeft(line, "-*#> \t")
	line = strings.TrimPrefix(line, "**")
	if !strings.HasPrefix(line, label) {
		return false
	}
	rest := strings.TrimPrefix(strings.TrimPrefix(line, label), "**")
	rest = strings.TrimLeft(rest, " ")
	for _, sep := range []string{":", "：", "—", "-", "–"} {
		if strings.HasPrefix(rest, sep) {
			return true
		}
	}
	return false
}

func hasFact(facts []model.ContextFact, text string) bool {
	for _, fact := range facts {
		if normalizedContextText(fact.Text) == normalizedContextText(text) {
			return true
		}
	}
	return false
}

func hasOpenItem(items []model.ContextOpenItem, text string) bool {
	for _, item := range items {
		if normalizedContextText(item.Text) == normalizedContextText(text) {
			return true
		}
	}
	return false
}

func hasTest(tests []model.ContextTest, command string) bool {
	for _, test := range tests {
		if normalizedContextText(test.Command) == normalizedContextText(command) {
			return true
		}
	}
	return false
}

func hasTestRun(tests []model.ContextTest, command, branch string, afterRefSwitch bool) bool {
	norm := normalizedContextText(command)
	for _, test := range tests {
		if normalizedContextText(test.Command) == norm &&
			test.Branch == branch &&
			test.AfterRefSwitch == afterRefSwitch {
			return true
		}
	}
	return false
}

func commandRunsAfterRefSwitch(window []model.Message, workspace string) []bool {
	out := make([]bool, len(window))
	switched := false
	for i, m := range window {
		if m.Role != sources.RoleCommand {
			continue
		}
		if strings.TrimSpace(m.Branch) != "" {
			switched = false
			continue
		}
		switch sources.ClassifyRefSwitchInDir(rawCommandText(m.Text), workspace) {
		case sources.RefSwitchCompound:
			switched = true
			continue
		case sources.RefSwitchStandalone:
			if commandOutcome(m.Text) != "failed" {
				switched = true
			}
			continue
		case sources.RefSwitchNone:
		}
		if switched {
			out[i] = true
		}
	}
	return out
}

func rawCommandText(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = strings.TrimPrefix(line, "$ ")
	if loc := commandExitRE.FindStringIndex(line); loc != nil {
		line = strings.TrimSpace(line[:loc[0]])
	}
	return strings.TrimSpace(line)
}

func normalizedContextText(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}

func reverseFacts(items []model.ContextFact)         { slices.Reverse(items) }
func reverseTests(items []model.ContextTest)         { slices.Reverse(items) }
func reverseOpenItems(items []model.ContextOpenItem) { slices.Reverse(items) }

// extractModifiedFiles collects the files modified by edit/write records in
// the session (in transcript order, newest set capped at maxItems) so a
// resumed agent after compaction sees which files were already updated without
// re-reading each one to check.
func extractModifiedFiles(s model.Session, maxItems int, workspace string) []model.ContextFact {
	if maxItems <= 0 {
		maxItems = defaultContextItems
	}
	var rev []model.ContextFact
	scanned := 0
	for _, m := range slices.Backward(s.Messages) {
		scanned += len(m.Text)
		if scanned > maxContextScanBytes {
			break
		}
		if m.Role != sources.RoleEdit && m.Role != sources.RoleWrote {
			continue
		}
		path, _, _ := strings.Cut(m.Text, "\n")
		path = strings.TrimSpace(path)
		if path == "" || len(path) > 200 || strings.ContainsAny(stripDriveLetterPrefix(path), " \t\"'`$(){}[]=;:,*") {
			continue
		}
		norm := normalizeModifiedFilePath(path, workspace)
		if norm == "" || hasFact(rev, norm) {
			continue
		}
		rev = append(rev, model.ContextFact{Text: norm, Provenance: contextRef(s, m)})
		if len(rev) >= maxItems {
			break
		}
	}
	reverseFacts(rev)
	return rev
}

func normalizeModifiedFilePath(path, workspace string) string {
	collapsed := collapseWorktreeFilePath(path)
	if workspace == "" {
		return collapsed
	}
	var bases []string
	addBase := func(b string) {
		b = strings.TrimSpace(b)
		if b == "" {
			return
		}
		if !slices.Contains(bases, b) {
			bases = append(bases, b)
		}
		if noPriv := strings.TrimPrefix(b, "/private"); noPriv != b && !slices.Contains(bases, noPriv) {
			bases = append(bases, noPriv)
		}
	}
	addBase(workspace)
	addBase(collapseWorktreeFilePath(workspace))
	if root := sources.RepoRoot(workspace); root != "" {
		addBase(root)
	}
	candidates := []string{collapsed}
	if collapsed != path {
		candidates = append(candidates, path)
	}
	for _, cand := range candidates {
		noPrivCand := strings.TrimPrefix(cand, "/private")
		for _, base := range bases {
			for _, c := range []string{cand, noPrivCand} {
				if rel, ok := relUnderWorkspaceBase(base, c); ok {
					return rel
				}
			}
		}
	}
	for _, cand := range candidates {
		if rel := resolveForeignWorktreeFileSuffix(cand, bases); rel != "" {
			return rel
		}
	}
	return collapsed
}

func collapseWorktreeFilePath(p string) string {
	collapsed := sources.CollapseWorktreePath(p)
	slash := filepath.ToSlash(collapsed)
	if before, rest, ok := strings.Cut(slash, "/.git/worktrees/"); ok {
		if _, after, ok := strings.Cut(rest, "/"); ok && after != "" {
			return before + "/" + after
		}
	}
	return collapsed
}

func relUnderWorkspaceBase(base, target string) (string, bool) {
	cleanBase := filepath.Clean(filepath.FromSlash(strings.ReplaceAll(base, `\`, "/")))
	cleanTarget := filepath.Clean(filepath.FromSlash(strings.ReplaceAll(target, `\`, "/")))
	if cleanBase == "" || cleanTarget == "" {
		return "", false
	}
	rel, err := filepath.Rel(cleanBase, cleanTarget)
	if err != nil {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	if rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return rel, true
}

func resolveForeignWorktreeFileSuffix(p string, bases []string) string {
	slash := strings.ReplaceAll(strings.TrimSpace(p), `\`, "/")
	stripped := stripDriveLetterPrefix(slash)
	low := strings.ToLower(stripped)
	if !strings.HasPrefix(low, "/tmp/") && !strings.HasPrefix(low, "/private/tmp/") && !strings.Contains(low, "/worktrees/") {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(stripped, "/"), "/")
	for _, base := range bases {
		for i := 1; i < len(parts); i++ {
			rel := strings.Join(parts[i:], "/")
			if rel == "" {
				continue
			}
			if _, err := os.Stat(filepath.Join(base, filepath.FromSlash(rel))); err == nil {
				return rel
			}
		}
	}
	return ""
}

func stripDriveLetterPrefix(p string) string {
	if len(p) >= 3 && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) && p[1] == ':' && (p[2] == '/' || p[2] == '\\') {
		return p[2:]
	}
	return p
}

func isVerificationCommand(command string) bool {
	low := strings.ToLower(command)
	for _, marker := range []string{
		"go test", "go vet", "pytest", "cargo test", "cargo check", "swift test",
		"npm test", "pnpm test", "yarn test", "npm run check", "pnpm check", "yarn check",
		"vitest", "jest", "rspec", "mvn test", "gradlew test", "make test", "make check",
		"golangci-lint", "verify-fast", "./scripts/verify", "scripts/verify",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

var commandExitRE = regexp.MustCompile(`(?:→|->)\s*exit\s+([0-9]+)\b`)

func commandOutcome(command string) string {
	m := commandExitRE.FindStringSubmatch(command)
	if len(m) != 2 {
		return "recorded"
	}
	if m[1] == "0" {
		return "passed"
	}
	return "failed"
}

// outcomeWithOutput settles a "recorded" run from the output that followed
// it. Claude transcripts carry no exit code for a failed command, so a run
// whose output ended in `--- FAIL` was labelled "recorded" next to the later
// runs that passed. The runner's own verdict line is the evidence; output with
// no such line leaves the run as recorded.
func outcomeWithOutput(outcome string, verdicts map[string]string, m model.Message) string {
	if outcome != "recorded" {
		return outcome
	}
	if v := verdicts[runKey(m)]; v != "" {
		return v
	}
	return outcome
}

func runKey(m model.Message) string { return m.Time.String() + "|" + m.Text }

// runOutputVerdicts reads the verdict of the output that directly follows each
// verification command without an exit code. The packet's window leaves tool
// output out, so this reads the whole transcript once.
func runOutputVerdicts(messages []model.Message) map[string]string {
	out := map[string]string{}
	for i, m := range messages {
		if m.Role != sources.RoleCommand || commandOutcome(m.Text) != "recorded" || !isVerificationCommand(m.Text) {
			continue
		}
		if i+1 < len(messages) && messages[i+1].Role == sources.RoleToolOutput {
			if v := sources.RunOutputVerdict(messages[i+1].Text); v != "" {
				out[runKey(m)] = v
			}
		}
	}
	return out
}

const maxDeadEndItems = 4

var deadEndRejectRE = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:wrong|revert|reverted|rollback|discard|discarded|abort|aborted|dead end|don'?t use|do not use|stop using|skip that|drop that|rejected|отмени|откати|откатил|откатили|отброси|отказал|тупик|не надо|не так|не то|убери|не используй)(?:$|[^\p{L}])`)

func extractDeadEnds(s model.Session, window []model.Message, verdicts map[string]string, maxItems int) []model.ContextFact {
	if maxItems <= 0 {
		return nil
	}
	passedCmd := map[string]bool{}
	for _, m := range window {
		if m.Role != sources.RoleCommand {
			continue
		}
		if outcomeWithOutput(commandOutcome(m.Text), verdicts, m) == "passed" {
			passedCmd[normalizedContextText(rawCommandText(m.Text))] = true
		}
	}
	var rev []model.ContextFact
	for _, m := range slices.Backward(window) {
		if len(rev) >= maxItems {
			break
		}
		ref := contextRef(s, m)
		switch m.Role {
		case sources.RoleCommand:
			if outcomeWithOutput(commandOutcome(m.Text), verdicts, m) != "failed" {
				continue
			}
			norm := normalizedContextText(rawCommandText(m.Text))
			if norm == "" || passedCmd[norm] {
				continue
			}
			text := "Failed: " + contextCommand(m.Text)
			if text == "Failed: " || hasFact(rev, text) {
				continue
			}
			rev = append(rev, model.ContextFact{Text: text, Provenance: ref})
		case "user":
			if IsAgentArtifact(m.Text) {
				continue
			}
			raw := unwrapHandoffPrompt(m.Text, false)
			if notARequest(raw) || trivialContinuation(raw) || onlyStandingRules(raw) {
				continue
			}
			trimmed := strings.TrimSpace(raw)
			if carryCritiqueRE.MatchString(trimmed) || strings.HasPrefix(trimmed, "|") {
				continue
			}
			if !deadEndRejectRE.MatchString(trimmed) {
				continue
			}
			text := contextProse(trimmed, 240)
			if utf8.RuneCountInString(text) < 12 || hasFact(rev, text) {
				continue
			}
			rev = append(rev, model.ContextFact{Text: text, Provenance: ref})
		}
	}
	reverseFacts(rev)
	return rev
}

// DetectEpochReset reports whether a long session has shifted to a new task
// epoch relative to prevGoal (either >=24h gap since prevGoal or a substantive
// same-script request sharing zero technical tokens with prevGoal and
// prevModified).
func DetectEpochReset(prevGoal model.ContextFact, prevModified []model.ContextFact, tail model.Session) bool {
	if strings.TrimSpace(prevGoal.Text) == "" {
		return false
	}
	var latestText string
	var latestAt time.Time
	for _, m := range slices.Backward(tail.Messages) {
		if isHostSummary(m) {
			break
		}
		if m.Role != "user" || IsAgentArtifact(m.Text) {
			continue
		}
		raw := unwrapHandoffPrompt(m.Text, false)
		text := contextProse(raw, contextObjectiveBytes)
		if text == "" || trivialContinuation(text) || notARequest(raw) || onlyStandingRules(raw) {
			continue
		}
		latestText = text
		latestAt = m.Time
		break
	}
	if latestText == "" {
		return false
	}
	if !prevGoal.Provenance.At.IsZero() && !latestAt.IsZero() && latestAt.Sub(prevGoal.Provenance.At) >= 24*time.Hour {
		return true
	}
	if utf8.RuneCountInString(latestText) < 24 {
		return false
	}
	if !sharesPrimaryScript(prevGoal.Text, latestText) {
		return false
	}
	anchors := epochTokens(prevGoal.Text)
	for _, f := range prevModified {
		for tok := range epochTokens(f.Text) {
			anchors[tok] = true
		}
	}
	reqToks := epochTokens(latestText)
	if len(anchors) == 0 || len(reqToks) == 0 {
		return false
	}
	for tok := range reqToks {
		if anchors[tok] {
			return false
		}
	}
	return true
}

func sharesPrimaryScript(a, b string) bool {
	sa, sb := primaryScript(a), primaryScript(b)
	return sa != "" && sa == sb
}

func primaryScript(s string) string {
	latin, cyr, other := 0, 0, 0
	for _, r := range s {
		if !unicode.IsLetter(r) {
			continue
		}
		switch {
		case unicode.In(r, unicode.Latin):
			latin++
		case unicode.In(r, unicode.Cyrillic):
			cyr++
		default:
			other++
		}
	}
	switch {
	case latin >= cyr && latin >= other && latin > 0:
		return "latin"
	case cyr > latin && cyr >= other:
		return "cyrillic"
	case other > 0:
		return "other"
	default:
		return ""
	}
}

func epochTokens(text string) map[string]bool {
	out := map[string]bool{}
	var buf strings.Builder
	flush := func() {
		if buf.Len() == 0 {
			return
		}
		tok := strings.ToLower(buf.String())
		buf.Reset()
		if utf8.RuneCountInString(tok) < 4 || isEpochStopWord(tok) {
			return
		}
		out[tok] = true
	}
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			buf.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func isEpochStopWord(tok string) bool {
	switch tok {
	case "this", "that", "with", "from", "have", "what", "when", "where", "which",
		"will", "would", "could", "should", "about", "into", "your", "they", "them",
		"then", "than", "also", "just", "more", "some", "make", "need", "want",
		"please", "here", "there", "been", "were", "does", "done", "next", "now",
		"этот", "этого", "этой", "этом", "если", "того", "чтоб", "чтобы", "меня",
		"тебе", "надо", "нужно", "может", "можно", "давай", "сделай", "сделать",
		"просто", "сейчас", "пока", "после", "перед", "очень", "только", "через",
		"еще", "ещё", "будет", "будем", "было", "были", "есть", "здесь", "там":
		return true
	}
	return false
}
