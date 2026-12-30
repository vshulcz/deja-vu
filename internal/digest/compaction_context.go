package digest

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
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
	// OutputVerdict optionally extends sources.RunOutputVerdict for tool output
	// following a verification command (for example using index.FrictionLine).
	OutputVerdict func(output string) string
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
	asyncRuns := resolveAsyncRunnerCommands(tail.Messages)
	verdicts := runOutputVerdicts(tail.Messages, opts.OutputVerdict)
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
			effectiveCmd := m.Text
			outcome := outcomeWithOutput(commandOutcome(m.Text), verdicts, m)
			if ar, ok := asyncRuns[runKey(m)]; ok {
				effectiveCmd = ar.innerCmd
				outcome = ar.outcome
			} else if !isVerificationCommand(m.Text) {
				continue
			}
			command := contextCommand(effectiveCmd)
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
				Outcome:        outcome,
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
	c.DeadEnds = extractDeadEnds(s, window, verdicts, asyncRuns, min(opts.MaxItems, maxDeadEndItems))
	c.Checkpoint = extractCheckpoint(s, tail.Messages, opts.Workspace, c.Modified, c.Gaps, c.Conflicts, verdicts, asyncRuns, opts.MaxItems)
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
		if norm == "" || sources.IsAgentScratchPath(norm) || isExternalTempScratchPath(norm, workspace) || hasFact(rev, norm) {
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

func isExternalTempScratchPath(norm, workspace string) bool {
	if workspace == "" || norm == "" {
		return false
	}
	slash := strings.ReplaceAll(strings.TrimSpace(norm), "\\", "/")
	stripped := stripDriveLetterPrefix(slash)
	if !strings.HasPrefix(stripped, "/") && !filepath.IsAbs(norm) {
		return false
	}
	low := strings.ToLower(stripped)
	for _, prefix := range []string{"/tmp/", "/private/tmp/", "/var/folders/", "/private/var/folders/"} {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	if strings.Contains(low, "/appdata/local/temp/") {
		return true
	}
	tmpSlash := stripDriveLetterPrefix(strings.ReplaceAll(strings.TrimSpace(os.TempDir()), `\`, "/"))
	tmpDir := strings.ToLower(strings.TrimRight(tmpSlash, "/"))
	return tmpDir != "" && strings.HasPrefix(low, tmpDir+"/")
}

func isVerificationCommand(command string) bool {
	return isVerificationCommandDepth(command, 0)
}

func isVerificationCommandDepth(command string, depth int) bool {
	cleaned := stripVerificationPromptAndExit(command)
	if cleaned == "" {
		return false
	}
	for _, seg := range splitShellSegments(cleaned) {
		words := stripShellWrappers(tokenizeShellSegment(seg))
		if len(words) == 0 {
			continue
		}
		rawHead := strings.ToLower(words[0])
		if strings.HasPrefix(rawHead, "./scripts/verify") || strings.HasPrefix(rawHead, "scripts/verify") {
			return true
		}
		bin := strings.ToLower(pathBaseAnySlash(words[0]))
		if bin == "verify-fast" {
			return true
		}
		if (bin == "sh" || bin == "bash" || bin == "zsh") && len(words) >= 2 {
			if depth < 2 {
				for i := 1; i < len(words)-1; i++ {
					w := words[i]
					if w == "--" {
						break
					}
					if strings.HasPrefix(w, "-") && !strings.HasPrefix(w, "--") && strings.HasSuffix(w, "c") {
						if isVerificationCommandDepth(words[i+1], depth+1) {
							return true
						}
						break
					}
				}
			}
			if bin == "sh" || bin == "bash" {
				arg1 := strings.ToLower(words[1])
				if strings.HasPrefix(arg1, "./scripts/verify") || strings.HasPrefix(arg1, "scripts/verify") {
					return true
				}
			}
			continue
		}
		if matchVerificationHead(bin, words[1:]) {
			return true
		}
	}
	return false
}

func stripVerificationPromptAndExit(command string) string {
	lines := strings.Split(strings.TrimSpace(command), "\n")
	if len(lines) == 0 {
		return ""
	}
	lines[0] = strings.TrimPrefix(strings.TrimSpace(lines[0]), "$ ")
	last := len(lines) - 1
	if loc := commandExitRE.FindStringIndex(lines[last]); loc != nil {
		lines[last] = strings.TrimSpace(lines[last][:loc[0]])
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func splitShellSegments(s string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if seg := strings.TrimSpace(cur.String()); seg != "" {
			out = append(out, seg)
		}
		cur.Reset()
	}
	var quote byte
	escaped := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if quote == '\'' {
			cur.WriteByte(ch)
			if ch == '\'' {
				quote = 0
			}
			continue
		}
		if ch == '\\' {
			cur.WriteByte(ch)
			escaped = true
			continue
		}
		if quote != 0 {
			cur.WriteByte(ch)
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' || ch == '`' {
			quote = ch
			cur.WriteByte(ch)
			continue
		}
		if ch == '\n' || ch == ';' || ch == '|' {
			flush()
			if ch == '|' && i+1 < len(s) && s[i+1] == '|' {
				i++
			}
			continue
		}
		if ch == '&' && i+1 < len(s) && s[i+1] == '&' {
			flush()
			i++
			continue
		}
		cur.WriteByte(ch)
	}
	flush()
	return out
}

func tokenizeShellSegment(seg string) []string {
	var words []string
	var cur strings.Builder
	inWord := false
	var quote byte
	escaped := false
	flush := func() {
		if inWord {
			words = append(words, cur.String())
			cur.Reset()
			inWord = false
		}
	}
	for i := range len(seg) {
		ch := seg[i]
		if escaped {
			cur.WriteByte(ch)
			inWord = true
			escaped = false
			continue
		}
		if quote == '\'' {
			if ch == '\'' {
				quote = 0
			} else {
				cur.WriteByte(ch)
			}
			continue
		}
		if ch == '\\' {
			escaped = true
			inWord = true
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			} else {
				cur.WriteByte(ch)
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
			inWord = true
			continue
		}
		if ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n' {
			flush()
			continue
		}
		cur.WriteByte(ch)
		inWord = true
	}
	flush()
	return words
}

func isEnvAssignment(tok string) bool {
	name, _, ok := strings.Cut(tok, "=")
	if !ok || name == "" {
		return false
	}
	for i := range len(name) {
		ch := name[i]
		isLetter := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || ch == '_'
		isDigit := ch >= '0' && ch <= '9'
		if i == 0 && !isLetter {
			return false
		}
		if !isLetter && !isDigit {
			return false
		}
	}
	return true
}

func pathBaseAnySlash(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[i+1:]
	}
	return p
}

func stripWrapperOptions(words []string, valueFlags map[string]bool, skipEnv, dropPositional, stopOnQuery bool) ([]string, bool) {
	for len(words) > 0 {
		w := words[0]
		if w == "--" {
			words = words[1:]
			break
		}
		if stopOnQuery && (w == "-v" || w == "-V") {
			return nil, false
		}
		if valueFlags[w] {
			if len(words) < 2 {
				return nil, false
			}
			words = words[2:]
			continue
		}
		if strings.HasPrefix(w, "-") || (skipEnv && isEnvAssignment(w)) {
			words = words[1:]
			continue
		}
		break
	}
	if dropPositional && len(words) > 0 {
		words = words[1:]
	}
	return words, true
}

func stripShellWrappers(words []string) []string {
	envFlags := map[string]bool{"-u": true, "-C": true, "-S": true}
	niceFlags := map[string]bool{"-n": true}
	timeoutFlags := map[string]bool{"-k": true, "-s": true, "--kill-after": true, "--signal": true}
	stdbufFlags := map[string]bool{"-i": true, "-o": true, "-e": true}
	for len(words) > 0 {
		if isEnvAssignment(words[0]) {
			words = words[1:]
			continue
		}
		base := strings.ToLower(pathBaseAnySlash(words[0]))
		var ok bool
		switch base {
		case "env":
			words, ok = stripWrapperOptions(words[1:], envFlags, true, false, false)
		case "time":
			words, ok = stripWrapperOptions(words[1:], nil, false, false, false)
		case "nice":
			words, ok = stripWrapperOptions(words[1:], niceFlags, false, false, false)
		case "nohup", "exec", "setsid":
			words, ok = words[1:], true
		case "command":
			words, ok = stripWrapperOptions(words[1:], nil, false, false, true)
		case "timeout":
			words, ok = stripWrapperOptions(words[1:], timeoutFlags, false, true, false)
		case "stdbuf":
			words, ok = stripWrapperOptions(words[1:], stdbufFlags, false, false, false)
		default:
			return words
		}
		if !ok {
			return nil
		}
	}
	return nil
}

func firstPositionalArg(args []string, valueFlags map[string]bool) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			return ""
		}
		if valueFlags[a] {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		return strings.ToLower(a)
	}
	return ""
}

func hasVerificationGoal(args []string, valueFlags map[string]bool, skipProp, skipEnv bool, match func(string) bool) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if valueFlags[a] {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") || (skipProp && strings.Contains(a, "=")) || (skipEnv && isEnvAssignment(a)) {
			continue
		}
		if match(strings.ToLower(a)) {
			return true
		}
	}
	return false
}

func matchNodeTestCommand(args []string) bool {
	var pos []string
	valueFlags := map[string]bool{"-C": true, "--prefix": true, "--dir": true, "--cwd": true, "-F": true, "--filter": true}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if valueFlags[a] {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		pos = append(pos, strings.ToLower(a))
		if len(pos) >= 2 {
			break
		}
	}
	if len(pos) == 0 {
		return false
	}
	return pos[0] == "test" || pos[0] == "check" || (pos[0] == "run" && len(pos) >= 2 && (pos[1] == "test" || pos[1] == "check"))
}

func matchManagedTestRunner(bin string, args []string) bool {
	switch bin {
	case "python", "python3":
		for i := range len(args) - 1 {
			if args[i] == "-m" {
				mod := strings.ToLower(args[i+1])
				return mod == "pytest" || mod == "unittest"
			}
		}
	case "uv", "poetry", "pdm", "pipenv":
		for i := range len(args) - 1 {
			if strings.EqualFold(args[i], "run") {
				sub := stripShellWrappers(args[i+1:])
				return len(sub) > 0 && strings.ToLower(pathBaseAnySlash(sub[0])) == "pytest"
			}
		}
	case "bundle":
		for i := range len(args) - 1 {
			if strings.EqualFold(args[i], "exec") {
				sub := strings.ToLower(pathBaseAnySlash(args[i+1]))
				if sub == "rspec" {
					return true
				}
				if sub == "rake" && i+2 < len(args) {
					task := strings.ToLower(args[i+2])
					return task == "test" || task == "spec"
				}
				return false
			}
		}
	}
	return false
}

func matchVerificationHead(bin string, args []string) bool {
	switch bin {
	case "pytest", "py.test", "vitest", "jest", "rspec", "golangci-lint", "ctest", "tox", "nox":
		return true
	case "go":
		sub := firstPositionalArg(args, map[string]bool{"-C": true})
		return sub == "test" || sub == "vet"
	case "cargo":
		sub := firstPositionalArg(args, map[string]bool{"-C": true, "--manifest-path": true, "--target-dir": true, "--config": true})
		return sub == "test" || sub == "check" || sub == "nextest" || sub == "clippy"
	case "swift", "dotnet":
		return firstPositionalArg(args, nil) == "test"
	case "mvn", "mvnw":
		return hasVerificationGoal(args, map[string]bool{"-f": true, "-pl": true, "-s": true, "-P": true, "-T": true}, true, false, func(low string) bool {
			return low == "test" || low == "verify"
		})
	case "gradle", "gradlew":
		return hasVerificationGoal(args, map[string]bool{"-p": true, "--project-dir": true, "-b": true, "-c": true}, false, false, func(low string) bool {
			return low == "test" || low == "check" || strings.HasSuffix(low, ":test") || strings.HasSuffix(low, ":check")
		})
	case "make", "gmake":
		return hasVerificationGoal(args, map[string]bool{"-C": true, "-f": true, "-I": true, "-j": true, "-l": true, "-o": true, "-W": true}, false, true, func(low string) bool {
			return low == "test" || low == "check" || low == "verify"
		})
	case "npm", "pnpm", "yarn", "bun":
		return matchNodeTestCommand(args)
	case "npx", "bunx":
		sub := firstPositionalArg(args, map[string]bool{"-p": true, "--package": true})
		return sub == "vitest" || sub == "jest" || sub == "pytest"
	default:
		return matchManagedTestRunner(bin, args)
	}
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

// runOutputVerdicts reads the verdict of contiguous tool output records that
// directly follow each verification command without an exit code. The packet's
// window leaves tool output out, so this reads the whole transcript once.
func runOutputVerdicts(messages []model.Message, extraVerdict func(string) string) map[string]string {
	out := map[string]string{}
	for i, m := range messages {
		if m.Role != sources.RoleCommand || commandOutcome(m.Text) != "recorded" || !isVerificationCommand(m.Text) {
			continue
		}
		verdict := ""
		for j := i + 1; j < len(messages) && messages[j].Role == sources.RoleToolOutput; j++ {
			v := sources.RunOutputVerdict(messages[j].Text)
			if extraVerdict != nil {
				if ev := extraVerdict(messages[j].Text); ev == "failed" {
					v = "failed"
				} else if v == "" && ev == "passed" {
					v = "passed"
				}
			}
			if v == "failed" {
				verdict = "failed"
			} else if v == "passed" && verdict != "failed" {
				verdict = "passed"
			}
		}
		if verdict != "" {
			out[runKey(m)] = verdict
		}
	}
	return out
}

const maxDeadEndItems = 4

var deadEndRejectRE = regexp.MustCompile(`(?i)(?:^|[^\p{L}])(?:wrong|revert|reverted|rollback|discard|discarded|abort|aborted|dead end|don'?t use|do not use|stop using|skip that|drop that|rejected|отмени|откати|откатил|откатили|отброси|отказал|тупик|не надо|не так|не то|убери|не используй)(?:$|[^\p{L}])`)

type asyncRunInfo struct {
	innerCmd string
	outcome  string
}

var (
	asyncJobIDTokenRE     = regexp.MustCompile(`^[A-Za-z0-9_-]{6,64}$`)
	asyncJobIDOutKVRE     = regexp.MustCompile(`(?i)\bJOB_ID=([A-Za-z0-9_-]{6,64})\b`)
	asyncJobIDOutJSONRE   = regexp.MustCompile(`(?i)"job_id"\s*:\s*"([A-Za-z0-9_-]{6,64})"`)
	asyncStatusRunningRE  = regexp.MustCompile(`(?i)"status"\s*:\s*"running"|\bSTATUS=running\b`)
	asyncStatusExitedRE   = regexp.MustCompile(`(?i)"status"\s*:\s*"(?:exited|done|completed|failed)"`)
	asyncExitCodeJSONRE   = regexp.MustCompile(`(?i)"exit_code"\s*:\s*(-?[0-9]+)`)
	asyncExitCodeLineKVRE = regexp.MustCompile(`(?m)^EXIT_CODE=(-?[0-9]+)\b`)
)

func isPythonBin(tok string) bool {
	base := strings.ToLower(pathBaseAnySlash(tok))
	return base == "python" || base == "python3" || strings.HasPrefix(base, "python3.")
}

func stripLeadingShellSetup(s string) string {
	s = strings.TrimSpace(s)
	for s != "" {
		clauses := splitTopLevelAnd(s)
		if len(clauses) < 2 {
			return s
		}
		head := strings.TrimSpace(clauses[0])
		if strings.HasPrefix(head, "cd ") || strings.HasPrefix(head, "export ") {
			s = strings.TrimSpace(strings.Join(clauses[1:], " && "))
			continue
		}
		return s
	}
	return s
}

func splitTopLevelAnd(s string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	escaped := false
	flush := func() {
		if seg := strings.TrimSpace(cur.String()); seg != "" {
			out = append(out, seg)
		}
		cur.Reset()
	}
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if escaped {
			cur.WriteByte(ch)
			escaped = false
			continue
		}
		if quote == '\'' {
			cur.WriteByte(ch)
			if ch == '\'' {
				quote = 0
			}
			continue
		}
		if ch == '\\' {
			cur.WriteByte(ch)
			escaped = true
			continue
		}
		if quote != 0 {
			cur.WriteByte(ch)
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' || ch == '`' {
			quote = ch
			cur.WriteByte(ch)
			continue
		}
		if ch == '&' && i+1 < len(s) && s[i+1] == '&' {
			flush()
			i++
			continue
		}
		cur.WriteByte(ch)
	}
	flush()
	return out
}

func splitUnquotedDashDash(s string) (prefix, rest string, ok bool) {
	var quote byte
	escaped := false
	for i := range len(s) {
		ch := s[i]
		if escaped {
			escaped = false
			continue
		}
		if quote == '\'' {
			if ch == '\'' {
				quote = 0
			}
			continue
		}
		if ch == '\\' {
			escaped = true
			continue
		}
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' || ch == '`' {
			quote = ch
			continue
		}
		if ch == '-' && i+1 < len(s) && s[i+1] == '-' {
			leftSpace := i > 0 && (s[i-1] == ' ' || s[i-1] == '\t')
			rightSpace := i+2 < len(s) && (s[i+2] == ' ' || s[i+2] == '\t')
			if leftSpace && rightSpace {
				return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+2:]), true
			}
		}
	}
	return "", "", false
}

func unwrapAsyncRunnerSpawn(cmd string) (string, bool) {
	s := stripLeadingShellSetup(stripVerificationPromptAndExit(cmd))
	prefix, inner, ok := splitUnquotedDashDash(s)
	if !ok || inner == "" {
		return "", false
	}
	words := stripShellWrappers(tokenizeShellSegment(prefix))
	if len(words) < 2 {
		return "", false
	}
	idx := 0
	if isPythonBin(words[idx]) {
		idx++
	}
	if idx+1 >= len(words) || !strings.HasSuffix(strings.ToLower(words[idx]), ".py") || words[idx+1] != "run" {
		return "", false
	}
	if !isVerificationCommand(inner) {
		return "", false
	}
	return inner, true
}

func parseAsyncRunnerWaitCmd(cmd string) (string, bool) {
	s := stripLeadingShellSetup(stripVerificationPromptAndExit(cmd))
	words := stripShellWrappers(tokenizeShellSegment(s))
	if len(words) < 3 {
		return "", false
	}
	idx := 0
	if isPythonBin(words[idx]) {
		idx++
	}
	if idx+2 >= len(words) || !strings.HasSuffix(strings.ToLower(words[idx]), ".py") {
		return "", false
	}
	sub := words[idx+1]
	if sub != "wait" && sub != "status" {
		return "", false
	}
	for _, tok := range words[idx+2:] {
		if strings.HasPrefix(tok, "-") {
			continue
		}
		if asyncJobIDTokenRE.MatchString(tok) {
			return tok, true
		}
	}
	return "", false
}

func extractAsyncJobIDFromOutput(text string) string {
	if m := asyncJobIDOutJSONRE.FindStringSubmatch(text); len(m) == 2 {
		return m[1]
	}
	if m := asyncJobIDOutKVRE.FindStringSubmatch(text); len(m) == 2 {
		return m[1]
	}
	return ""
}

func extractAsyncExitVerdictFromOutput(text string) string {
	hasRunning := asyncStatusRunningRE.MatchString(text)
	hasExited := asyncStatusExitedRE.MatchString(text)
	if hasRunning && !hasExited {
		return ""
	}
	var codeStr string
	if m := asyncExitCodeJSONRE.FindStringSubmatch(text); len(m) == 2 {
		codeStr = m[1]
	} else if m := asyncExitCodeLineKVRE.FindStringSubmatch(text); len(m) == 2 {
		codeStr = m[1]
	} else {
		return ""
	}
	code, err := strconv.Atoi(codeStr)
	if err != nil {
		return ""
	}
	if code == 0 {
		return "passed"
	}
	return "failed"
}

func resolveAsyncRunnerCommands(messages []model.Message) map[string]asyncRunInfo {
	out := map[string]asyncRunInfo{}
	byJobID := map[string][]string{}
	for i, m := range messages {
		if m.Role != sources.RoleCommand {
			continue
		}
		inner, ok := unwrapAsyncRunnerSpawn(m.Text)
		if !ok {
			continue
		}
		outcome := "recorded"
		if commandOutcome(m.Text) == "failed" {
			outcome = "failed"
		}
		jobID := ""
		for j := i + 1; j < len(messages) && messages[j].Role == sources.RoleToolOutput; j++ {
			if jobID == "" {
				jobID = extractAsyncJobIDFromOutput(messages[j].Text)
			}
			if outcome != "failed" {
				if v := extractAsyncExitVerdictFromOutput(messages[j].Text); v != "" {
					outcome = v
				}
			}
		}
		rk := runKey(m)
		out[rk] = asyncRunInfo{innerCmd: inner, outcome: outcome}
		if jobID != "" {
			byJobID[jobID] = append(byJobID[jobID], rk)
		}
	}
	if len(byJobID) == 0 {
		return out
	}
	for i, m := range messages {
		if m.Role != sources.RoleCommand {
			continue
		}
		jobID, ok := parseAsyncRunnerWaitCmd(m.Text)
		if !ok {
			continue
		}
		rks := byJobID[jobID]
		if len(rks) == 0 {
			continue
		}
		verdict := ""
		for j := i + 1; j < len(messages) && messages[j].Role == sources.RoleToolOutput; j++ {
			if v := extractAsyncExitVerdictFromOutput(messages[j].Text); v != "" {
				verdict = v
			}
		}
		if verdict == "" {
			continue
		}
		for _, rk := range rks {
			info := out[rk]
			info.outcome = verdict
			out[rk] = info
		}
	}
	return out
}

func isSetupShellClause(clause string) bool {
	low := strings.ToLower(strings.TrimSpace(clause))
	return strings.HasPrefix(low, "cd ") ||
		strings.HasPrefix(low, "export ") ||
		strings.HasPrefix(low, "mkdir ") ||
		strings.HasPrefix(low, "rm -f ") ||
		strings.HasPrefix(low, "rm -rf ")
}

func isCheckoutBeforeMergeOrPull(clause string, rest []string) bool {
	low := strings.ToLower(strings.TrimSpace(clause))
	if !strings.HasPrefix(low, "git checkout ") && !strings.HasPrefix(low, "git switch ") {
		return false
	}
	for _, r := range rest {
		rlow := strings.ToLower(strings.TrimSpace(r))
		if strings.HasPrefix(rlow, "git merge") || strings.HasPrefix(rlow, "git pull") {
			return true
		}
	}
	return false
}

func isEchoStatusClause(clause string) bool {
	trimmed := strings.TrimSpace(clause)
	if strings.ContainsRune(trimmed, '>') {
		return false
	}
	low := strings.ToLower(trimmed)
	return low == "echo" || strings.HasPrefix(low, "echo ")
}

func actionableAndClauses(rawCmd string) []string {
	parts := splitTopLevelAnd(rawCmd)
	var nonSetup []string
	var core []string
	for i, p := range parts {
		if isSetupShellClause(p) || isCheckoutBeforeMergeOrPull(p, parts[i+1:]) {
			continue
		}
		norm := normalizedContextText(p)
		if norm == "" {
			continue
		}
		nonSetup = append(nonSetup, norm)
		if !isReadOnlyOrPollingCommand(p) && !isEchoStatusClause(p) {
			core = append(core, norm)
		}
	}
	if len(core) > 0 {
		return core
	}
	return nonSetup
}

func parseGoTestArgs(normClause string) (hasRun bool, pkgs []string, ok bool) {
	words := stripShellWrappers(tokenizeShellSegment(normClause))
	if len(words) < 2 || strings.ToLower(pathBaseAnySlash(words[0])) != "go" || words[1] != "test" {
		return false, nil, false
	}
	valueFlags := map[string]bool{
		"-run": true, "-skip": true, "-timeout": true, "-count": true,
		"-parallel": true, "-cpu": true, "-bench": true, "-benchtime": true,
		"-fuzz": true, "-fuzztime": true, "-coverpkg": true, "-coverprofile": true,
		"-covermode": true, "-tags": true, "-gcflags": true, "-ldflags": true,
		"-mod": true, "-o": true, "-exec": true,
	}
	for i := 2; i < len(words); i++ {
		w := words[i]
		if w == "-args" {
			break
		}
		if w == "|" {
			break
		}
		if strings.HasPrefix(w, "-run=") {
			hasRun = true
			continue
		}
		if w == "-run" {
			hasRun = true
			i++
			continue
		}
		if valueFlags[w] {
			i++
			continue
		}
		if strings.HasPrefix(w, "-") {
			continue
		}
		pkgs = append(pkgs, w)
	}
	if len(pkgs) == 0 {
		pkgs = []string{"."}
	}
	return hasRun, pkgs, true
}

func goTestPkgCovers(passedPkg, failedPkg string) bool {
	if passedPkg == failedPkg {
		return true
	}
	if passedPkg == "./..." {
		return strings.HasPrefix(failedPkg, "./") || failedPkg == "."
	}
	if prefix, ok := strings.CutSuffix(passedPkg, "/..."); ok {
		return failedPkg == prefix || strings.HasPrefix(failedPkg, prefix+"/")
	}
	return false
}

func goTestBroaderPassSupersedes(failedClause, passedClause string) bool {
	fRun, fPkgs, fOK := parseGoTestArgs(failedClause)
	pRun, pPkgs, pOK := parseGoTestArgs(passedClause)
	if !fOK || !pOK || !fRun || pRun {
		return false
	}
	for _, fp := range fPkgs {
		covered := false
		for _, pp := range pPkgs {
			if goTestPkgCovers(pp, fp) {
				covered = true
				break
			}
		}
		if !covered {
			return false
		}
	}
	return true
}

type passedCmdEntry struct {
	idx     int
	norm    string
	clauses []string
}

func collectPassedCmdEntries(messages []model.Message, verdicts map[string]string, asyncRuns map[string]asyncRunInfo) []passedCmdEntry {
	var passedEntries []passedCmdEntry
	for i, m := range messages {
		if m.Role != sources.RoleCommand {
			continue
		}
		effectiveCmd := m.Text
		outcome := outcomeWithOutput(commandOutcome(m.Text), verdicts, m)
		if ar, ok := asyncRuns[runKey(m)]; ok {
			effectiveCmd = ar.innerCmd
			outcome = ar.outcome
		}
		if outcome == "passed" {
			rawCmd := rawCommandText(effectiveCmd)
			norm := normalizedContextText(rawCmd)
			if norm != "" {
				passedEntries = append(passedEntries, passedCmdEntry{
					idx:     i,
					norm:    norm,
					clauses: actionableAndClauses(rawCmd),
				})
			}
		}
	}
	return passedEntries
}

func isDeadEndResolvedBy(failIdx int, norm string, clauses []string, passedEntries []passedCmdEntry) bool {
	for _, p := range passedEntries {
		if p.idx > failIdx && p.norm == norm {
			return true
		}
	}
	if len(clauses) == 0 {
		return false
	}
	for _, fc := range clauses {
		matched := false
		for _, p := range passedEntries {
			if p.idx <= failIdx {
				continue
			}
			if p.norm == fc || goTestBroaderPassSupersedes(fc, p.norm) {
				matched = true
				break
			}
			for _, pc := range p.clauses {
				if pc == fc || goTestBroaderPassSupersedes(fc, pc) {
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func extractDeadEnds(s model.Session, window []model.Message, verdicts map[string]string, asyncRuns map[string]asyncRunInfo, maxItems int) []model.ContextFact {
	if maxItems <= 0 {
		return nil
	}
	passedEntries := collectPassedCmdEntries(window, verdicts, asyncRuns)
	var rev []model.ContextFact
	for i, m := range slices.Backward(window) {
		if len(rev) >= maxItems {
			break
		}
		ref := contextRef(s, m)
		switch m.Role {
		case sources.RoleCommand:
			effectiveCmd := m.Text
			outcome := outcomeWithOutput(commandOutcome(m.Text), verdicts, m)
			if ar, ok := asyncRuns[runKey(m)]; ok {
				effectiveCmd = ar.innerCmd
				outcome = ar.outcome
			}
			if outcome != "failed" {
				continue
			}
			rawCmd := rawCommandText(effectiveCmd)
			if isReadOnlyOrPollingCommand(rawCmd) {
				continue
			}
			norm := normalizedContextText(rawCmd)
			if norm == "" || isDeadEndResolvedBy(i, norm, actionableAndClauses(rawCmd), passedEntries) {
				continue
			}
			text := "Failed: " + contextCommand(effectiveCmd)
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

// isReadOnlyOrPollingCommand reports whether cmd only inspects status or polls
// CI/processes and therefore should not be preserved as a failed dead end.
func isReadOnlyOrPollingCommand(cmd string) bool {
	s := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(cmd), "$ "))
	if i := strings.Index(s, " → exit "); i > 0 {
		s = s[:i]
	}
	if i := strings.Index(s, " -> exit "); i > 0 {
		s = s[:i]
	}
	// Inspect the final segment after cd ... && wrappers.
	for {
		parts := strings.SplitN(s, "&&", 2)
		if len(parts) != 2 {
			break
		}
		head := strings.TrimSpace(parts[0])
		if strings.HasPrefix(head, "cd ") || strings.HasPrefix(head, "export ") {
			s = strings.TrimSpace(parts[1])
			continue
		}
		break
	}
	fields := strings.Fields(strings.ToLower(s))
	for len(fields) > 0 {
		tok := fields[0]
		if tok == "nohup" || tok == "env" || tok == "time" || (strings.Contains(tok, "=") && !strings.HasPrefix(tok, "-")) {
			fields = fields[1:]
			continue
		}
		break
	}
	if len(fields) == 0 {
		return false
	}
	if _, ok := parseAsyncRunnerWaitCmd(s); ok {
		return true
	}
	switch fields[0] {
	case "ps", "pgrep", "lsof", "ls", "cat", "head", "tail", "stat", "wc", "which", "sleep":
		return true
	case "command":
		return len(fields) >= 2 && fields[1] == "-v"
	case "gh":
		if len(fields) >= 2 && fields[1] == "api" {
			return true
		}
		if len(fields) >= 3 && fields[1] == "pr" {
			switch fields[2] {
			case "checks", "view", "status", "list":
				return true
			}
		}
		if len(fields) >= 3 && fields[1] == "run" {
			switch fields[2] {
			case "view", "list", "watch":
				return true
			}
		}
		if len(fields) >= 3 && fields[1] == "issue" {
			switch fields[2] {
			case "view", "list":
				return true
			}
		}
	case "git":
		if len(fields) >= 2 {
			switch fields[1] {
			case "status", "diff", "log", "show", "branch", "rev-parse":
				return true
			case "stash":
				return len(fields) >= 3 && fields[2] == "list"
			}
		}
	}
	return false
}

func deadEndCommandKey(text string) (string, bool) {
	raw, ok := strings.CutPrefix(strings.TrimSpace(text), "Failed: ")
	if !ok {
		return "", false
	}
	cmd := rawCommandText(raw)
	if i := strings.Index(cmd, " — "); i > 0 {
		cmd = cmd[:i]
	}
	norm := normalizedContextText(cmd)
	return norm, norm != ""
}

// MergeDeadEnds carries unresolved dead ends from the previous compaction into
// the current epoch, dropping read-only polling commands and any command
// resolved by a passing command or async runner in tail.
func MergeDeadEnds(prev, cur []model.ContextFact, tail model.Session) []model.ContextFact {
	verdicts := runOutputVerdicts(tail.Messages, nil)
	asyncRuns := resolveAsyncRunnerCommands(tail.Messages)
	passedEntries := collectPassedCmdEntries(tail.Messages, verdicts, asyncRuns)
	curCmds := map[string]bool{}
	var filteredCur []model.ContextFact
	for _, f := range cur {
		if key, isCmd := deadEndCommandKey(f.Text); isCmd {
			if isReadOnlyOrPollingCommand(key) || isDeadEndResolvedBy(-1, key, actionableAndClauses(key), passedEntries) {
				continue
			}
			curCmds[key] = true
		}
		if !hasFact(filteredCur, f.Text) {
			filteredCur = append(filteredCur, f)
		}
	}
	var keptPrev []model.ContextFact
	for _, f := range prev {
		if key, isCmd := deadEndCommandKey(f.Text); isCmd {
			if isReadOnlyOrPollingCommand(key) || isDeadEndResolvedBy(-1, key, actionableAndClauses(key), passedEntries) || curCmds[key] {
				continue
			}
		}
		if !hasFact(filteredCur, f.Text) && !hasFact(keptPrev, f.Text) {
			keptPrev = append(keptPrev, f)
		}
	}
	merged := make([]model.ContextFact, 0, len(keptPrev)+len(filteredCur))
	merged = append(merged, keptPrev...)
	merged = append(merged, filteredCur...)
	if len(merged) > maxDeadEndItems {
		merged = merged[len(merged)-maxDeadEndItems:]
	}
	return merged
}

// DetectEpochReset reports whether a long session has shifted to a new task
// epoch relative to prevGoal (>=24h gap, same-script zero-overlap shift, or a
// cross-script switch carrying an explicit switch cue or conflicting
// script-neutral technical anchors).
func DetectEpochReset(prevGoal model.ContextFact, prevModified []model.ContextFact, tail model.Session) bool {
	if strings.TrimSpace(prevGoal.Text) == "" {
		return false
	}
	tail.Messages = WithoutTrailingHostSummary(tail.Messages)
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
	prevNeutral := scriptNeutralAnchors(prevGoal.Text)
	for _, f := range prevModified {
		for tok := range scriptNeutralAnchors(f.Text) {
			prevNeutral[tok] = true
		}
	}
	reqNeutral := scriptNeutralAnchors(latestText)
	neutralOverlap := mapsOverlap(prevNeutral, reqNeutral)
	explicitCue := hasExplicitEpochSwitchCue(latestText)

	if !sharesPrimaryScript(prevGoal.Text, latestText) {
		if explicitCue && !neutralOverlap {
			return true
		}
		if len(reqNeutral) > 0 && len(prevNeutral) > 0 && !neutralOverlap {
			return true
		}
		return false
	}
	if explicitCue && len(reqNeutral) > 0 && len(prevNeutral) > 0 && !neutralOverlap {
		return true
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
	return !mapsOverlap(anchors, reqToks)
}

func mapsOverlap(a, b map[string]bool) bool {
	for tok := range b {
		if a[tok] {
			return true
		}
	}
	return false
}

func hasExplicitEpochSwitchCue(text string) bool {
	low := strings.ToLower(cjkfold.String(text))
	for _, cue := range []string{
		"теперь давай", "займемся", "займёмся", "переключ",
		"другая задача", "другой вопрос", "к другой теме", "новую задачу",
		"switch to", "next task", "another task", "new task",
		"moving on", "move on to", "now let's", "let's move to",
	} {
		if strings.Contains(low, cue) {
			return true
		}
	}
	if strings.Contains(low, "следующ") {
		for _, noun := range []string{"задач", "этап", "пункт", "шаг", "трек", "тем"} {
			if strings.Contains(low, noun) {
				return true
			}
		}
	}
	return false
}

var (
	epochIssueRE    = regexp.MustCompile(`#[0-9]{2,}\b`)
	epochFlagRE     = regexp.MustCompile(`(?:^|[\s"'(\[])(--[a-zA-Z0-9][a-zA-Z0-9_-]*)`)
	epochFilePathRE = regexp.MustCompile(`[A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)+|\b[A-Za-z0-9_-]+\.(?:go|rs|ts|tsx|js|jsx|py|rb|java|kt|cs|cpp|c|h|hpp|sql|json|ya?ml|toml|sh|md|proto)\b`)
	epochIdentRE    = regexp.MustCompile(`\b(?:[a-z]+_[a-z0-9_]+|[a-z]+-[a-z0-9-]+|[a-z]{2,}[A-Z][A-Za-z0-9]*|[A-Za-z]+[0-9]+[A-Za-z0-9]*)\b`)
	epochLatinRE    = regexp.MustCompile(`\b[a-zA-Z]{4,}\b`)
)

// scriptNeutralAnchors collects path/file stems, issue IDs, flags, code
// identifiers, and embedded Latin identifiers (when text is non-Latin).
func scriptNeutralAnchors(text string) map[string]bool {
	out := map[string]bool{}
	for _, m := range epochIssueRE.FindAllString(text, -1) {
		out[strings.ToLower(m)] = true
	}
	for _, m := range epochFlagRE.FindAllStringSubmatch(text, -1) {
		out[strings.ToLower(m[1])] = true
	}
	for _, m := range epochFilePathRE.FindAllString(text, -1) {
		low := strings.ToLower(m)
		out[low] = true
		base := strings.ToLower(filepath.Base(low))
		if base != "" && base != "." {
			out[base] = true
			if stem, _, ok := strings.Cut(base, "."); ok && utf8.RuneCountInString(stem) >= 4 && !isEpochStopWord(stem) {
				out[stem] = true
			}
		}
	}
	for _, m := range epochIdentRE.FindAllString(text, -1) {
		low := strings.ToLower(m)
		if !isEpochStopWord(low) {
			out[low] = true
		}
	}
	if primaryScript(text) != "latin" {
		for _, m := range epochLatinRE.FindAllString(text, -1) {
			low := strings.ToLower(m)
			if !isEpochStopWord(low) {
				out[low] = true
			}
		}
	}
	return out
}

// extractCheckpoint classifies modified files against verification command
// positions and records open gaps/conflicts.
func extractCheckpoint(s model.Session, messages []model.Message, workspace string, modified []model.ContextFact, gaps, conflicts []model.ContextOpenItem, verdicts map[string]string, asyncRuns map[string]asyncRunInfo, maxItems int) []model.ContextCheckpoint {
	if maxItems <= 0 {
		maxItems = defaultContextItems
	}
	capItems := max(maxItems, 6)
	curEpoch := 0
	curBranch := ""
	lastExplicitSwitchIdx := -1
	msgEpoch := make([]int, len(messages))
	for i, m := range messages {
		if b := strings.TrimSpace(m.Branch); b != "" {
			if curBranch != "" && b != curBranch {
				curEpoch++
			}
			curBranch = b
		}
		msgEpoch[i] = curEpoch
		if m.Role == sources.RoleCommand {
			sw := sources.ClassifyRefSwitchInDir(rawCommandText(m.Text), workspace)
			if sw == sources.RefSwitchCompound || (sw == sources.RefSwitchStandalone && outcomeWithOutput(commandOutcome(m.Text), verdicts, m) != "failed") {
				curEpoch++
				curBranch = ""
				lastExplicitSwitchIdx = i
				if sw == sources.RefSwitchCompound {
					msgEpoch[i] = curEpoch
				}
			}
		}
	}
	finalEpoch := curEpoch
	lastEditIdx := map[string]int{}
	lastEditRef := map[string]model.ContextRef{}
	lastPassIdx := -1
	lastPassCmd := ""
	lastPassRef := model.ContextRef{}
	lastFailIdx := -1
	lastFailCmd := ""
	for i, m := range messages {
		switch m.Role {
		case sources.RoleEdit, sources.RoleWrote:
			path, _, _ := strings.Cut(m.Text, "\n")
			path = strings.TrimSpace(path)
			if path == "" || len(path) > 200 || strings.ContainsAny(stripDriveLetterPrefix(path), " \t\"'`$(){}[]=;:,*") {
				continue
			}
			norm := normalizeModifiedFilePath(path, workspace)
			if norm != "" && !sources.IsAgentScratchPath(norm) && !isExternalTempScratchPath(norm, workspace) {
				lastEditIdx[norm] = i
				lastEditRef[norm] = contextRef(s, m)
			}
		case sources.RoleCommand:
			if msgEpoch[i] != finalEpoch {
				continue
			}
			effectiveCmd := m.Text
			outcome := outcomeWithOutput(commandOutcome(m.Text), verdicts, m)
			if ar, ok := asyncRuns[runKey(m)]; ok {
				effectiveCmd = ar.innerCmd
				outcome = ar.outcome
			} else if !isVerificationCommand(m.Text) {
				continue
			}
			switch outcome {
			case "passed":
				lastPassIdx = i
				lastPassCmd = contextCommand(effectiveCmd)
				lastPassRef = contextRef(s, m)
			case "failed":
				lastFailIdx = i
				lastFailCmd = contextCommand(effectiveCmd)
			}
		}
	}
	latestGreen := lastPassIdx >= 0 && lastPassIdx > lastFailIdx
	var verified, inFlight []string
	var inFlightRef model.ContextRef
	for _, mod := range modified {
		idx, ok := lastEditIdx[mod.Text]
		if !ok {
			inFlight = append(inFlight, mod.Text)
			if inFlightRef.SessionID == "" {
				inFlightRef = mod.Provenance
			}
			continue
		}
		if latestGreen && idx > lastExplicitSwitchIdx && idx < lastPassIdx {
			verified = append(verified, mod.Text)
		} else {
			inFlight = append(inFlight, mod.Text)
			inFlightRef = lastEditRef[mod.Text]
		}
	}
	var out []model.ContextCheckpoint
	if len(verified) > 0 {
		out = append(out, model.ContextCheckpoint{
			Status:     "verified",
			Text:       strings.Join(verified, ", "),
			Evidence:   "verified by " + lastPassCmd,
			Provenance: lastPassRef,
		})
	}
	if len(inFlight) > 0 {
		ev := "edited without passing verification yet"
		if lastFailIdx > lastPassIdx && lastFailCmd != "" {
			ev = "latest check failed: " + lastFailCmd
		} else if lastPassIdx >= 0 {
			ev = "edited since last passing test"
		}
		out = append(out, model.ContextCheckpoint{
			Status:     "in_flight",
			Text:       strings.Join(inFlight, ", "),
			Evidence:   ev,
			Provenance: inFlightRef,
		})
	}
	for _, item := range gaps {
		if len(out) >= capItems {
			break
		}
		out = append(out, model.ContextCheckpoint{
			Status:     "open",
			Text:       item.Text,
			Provenance: item.Provenance,
		})
	}
	for _, item := range conflicts {
		if len(out) >= capItems {
			break
		}
		out = append(out, model.ContextCheckpoint{
			Status:     "open",
			Text:       item.Text,
			Provenance: item.Provenance,
		})
	}
	return out
}

// ReconcileCheckpointCommitted moves clean paths already committed in git HEAD
// from an "in_flight" checkpoint entry into a "verified" entry.
func ReconcileCheckpointCommitted(data *model.CompactionContext, committed map[string]bool) {
	if data == nil || len(committed) == 0 {
		return
	}
	inFlightIdx := -1
	verifiedIdx := -1
	for i, cp := range data.Checkpoint {
		switch cp.Status {
		case "in_flight":
			if inFlightIdx < 0 {
				inFlightIdx = i
			}
		case "verified":
			if verifiedIdx < 0 {
				verifiedIdx = i
			}
		}
	}
	if inFlightIdx < 0 {
		return
	}
	cp := data.Checkpoint[inFlightIdx]
	var stillInFlight, newlyCommitted []string
	for part := range strings.SplitSeq(cp.Text, ", ") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		if committed[p] {
			newlyCommitted = append(newlyCommitted, p)
		} else {
			stillInFlight = append(stillInFlight, p)
		}
	}
	if len(newlyCommitted) == 0 {
		return
	}
	if verifiedIdx >= 0 {
		existing := strings.Split(data.Checkpoint[verifiedIdx].Text, ", ")
		seen := make(map[string]bool)
		var merged []string
		for _, list := range [][]string{existing, newlyCommitted} {
			for _, part := range list {
				p := strings.TrimSpace(part)
				if p == "" || seen[p] {
					continue
				}
				seen[p] = true
				merged = append(merged, p)
			}
		}
		data.Checkpoint[verifiedIdx].Text = strings.Join(merged, ", ")
	} else {
		entry := model.ContextCheckpoint{
			Status:     "verified",
			Text:       strings.Join(newlyCommitted, ", "),
			Evidence:   "committed in git HEAD",
			Provenance: cp.Provenance,
		}
		data.Checkpoint = append([]model.ContextCheckpoint{entry}, data.Checkpoint...)
		inFlightIdx++
	}
	if len(stillInFlight) == 0 {
		data.Checkpoint = append(data.Checkpoint[:inFlightIdx], data.Checkpoint[inFlightIdx+1:]...)
	} else {
		data.Checkpoint[inFlightIdx].Text = strings.Join(stillInFlight, ", ")
	}
}

// SyncCheckpointCarry appends unclosed carry items ("open", "recheck",
// "awaiting") into c.Checkpoint as open checkpoint items without duplicates.
func SyncCheckpointCarry(c *model.CompactionContext) {
	if c == nil || len(c.Carry) == 0 {
		return
	}
	const maxCheckpointItems = 8
	seen := map[string]bool{}
	for _, cp := range c.Checkpoint {
		seen[normalizedContextText(cp.Text)] = true
	}
	for _, item := range c.Carry {
		if len(c.Checkpoint) >= maxCheckpointItems {
			break
		}
		switch item.Kind {
		case "open", "recheck", "awaiting":
		default:
			continue
		}
		key := normalizedContextText(item.Text)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		c.Checkpoint = append(c.Checkpoint, model.ContextCheckpoint{
			Status:   "open",
			Text:     item.Text,
			Evidence: "carry:" + item.Kind,
		})
	}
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
		"task", "tasks", "work", "code", "file", "files", "repo", "project",
		"branch", "commit", "commits", "pull", "merge", "issue", "issues",
		"test", "tests", "testing", "check", "checks", "build", "release",
		"spec", "plan", "step", "steps", "look", "review", "audit",
		"change", "changes", "update", "clean", "deja", "index",
		"этот", "этого", "этой", "этом", "если", "того", "чтоб", "чтобы", "меня",
		"тебе", "надо", "нужно", "может", "можно", "давай", "делай", "делать",
		"делаем", "делаешь", "сделай", "сделал", "сделать", "задача", "задачи",
		"задачу", "задачей", "задач", "работа", "работать", "работу", "файл",
		"файлы", "файлов", "ветка", "ветку", "коммит", "релиз", "тест", "тесты",
		"тестов", "индекс", "проверка", "проверить", "спека", "спеке", "спеку",
		"план", "этап", "этапы", "шаги", "пункт", "пункты", "кода", "коде",
		"репо", "проект", "проекте", "дальше", "теперь", "потом", "вообще",
		"хорошо", "отлично", "критика", "критику", "ревью", "аудит",
		"следующей", "следующая", "проработал", "проработать",
		"просто", "сейчас", "пока", "после", "перед", "очень", "только", "через",
		"еще", "ещё", "будет", "будем", "было", "были", "есть", "здесь":
		return true
	}
	return false
}
