package digest

import (
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// isHostSummary reports whether a message is the summary a harness wrote of the
// turns it compacted away: filed under the summary role by the parsers that
// know the record, or under the user role by an index built before they did.
func isHostSummary(m model.Message) bool {
	return m.Role == sources.RoleSummary ||
		(m.Role == "user" && IsCompactionSummary(strings.TrimSpace(m.Text)))
}

func isCompactionSegmentTurn(m model.Message) bool {
	switch m.Role {
	case "user", "assistant":
		return !IsAgentArtifact(m.Text)
	case sources.RoleCommand, sources.RoleEdit, sources.RoleWrote:
		return true
	default:
		return false
	}
}

// WithoutTrailingHostSummary drops host compaction summaries appended at the
// end of messages when they close a non-empty segment of turns or actions.
// Harnesses that append their compaction entry before the capture hook runs
// (Pi, OpenClaw, Senpi, GJC, Prime) end the transcript with RoleSummary; that
// entry closes the segment being captured rather than opening a new one.
func WithoutTrailingHostSummary(messages []model.Message) []model.Message {
	end := len(messages)
	for end > 0 && isHostSummary(messages[end-1]) {
		end--
	}
	if end == 0 || end == len(messages) {
		return messages
	}
	for i := end - 1; i >= 0; i-- {
		if isHostSummary(messages[i]) {
			return messages
		}
		if isCompactionSegmentTurn(messages[i]) {
			return messages[:end]
		}
	}
	return messages
}

func withoutTrailingHostSummary(messages []model.Message) []model.Message {
	return WithoutTrailingHostSummary(messages)
}

// The "keep until closed" list: what a host's compaction summary tends to drop,
// taken from the transcript without a model and carried from one compaction to
// the next until the transcript closes it. Measured on 189 real compactions:
// 55 of 60 sampled lines were right (92%); of the open #N items the summaries
// dropped and GitHub still had open, the list kept 56 of 75; the rendered list
// had a median of 273 tokens, p90 484.
const (
	carryAwaiting = "awaiting"
	carryOpen     = "open"
	carryVerdictK = "verdict"
	carryRecheck  = "recheck"

	carryMaxAwaiting = 3
	carryMaxRecheck  = 3
	carryMaxVerdicts = 4
	carryMaxLines    = 12
	// An open #N or a recheck not touched for two compactions is more often
	// stale than open: of the carried #N lines, 36% were already closed on
	// GitHub, against 23% of fresh ones.
	carryMaxAge = 2
	// The text of one line: 400 runes of Cyrillic fit, so a fresh line and the
	// same line carried from the last compaction still compare equal.
	carryTextBytes  = 1600
	carryRenderRune = 200
	carryHeader     = "Keep until closed (carried across compactions)"
)

var (
	carryCloseCmdRE       = regexp.MustCompile(`\bgh\s+(?:pr\s+merge|issue\s+close|pr\s+close)(?:\s|$)`)
	carryCloseAPIMergeRE  = regexp.MustCompile(`\bgh\s+api\b.*?/pulls/(\d{1,6})/merge\b`)
	carryForLoopRE        = regexp.MustCompile(`^\s*for\s+([A-Za-z_][A-Za-z0-9_]*)\s+in\s+([^;]+)`)
	carryHashRefRE        = regexp.MustCompile(`(?:[\w.-]+/[\w.-]+)?#(\d{1,6})$`)
	carryURLRefRE         = regexp.MustCompile(`/(?:pull|issues)/(\d{1,6})(?:$|[/\s?#;"')])`)
	carryBareNumRE        = regexp.MustCompile(`^\d{2,6}$`)
	carryUserNumRE        = regexp.MustCompile(`(?:^|[^\p{N}/.])#?(\d{3,6})(?:$|[^\p{N}/.%])`)
	carryUserCloseRE      = regexp.MustCompile(`(?i)` + carryLB + `(смержил\p{L}*|вмержил\p{L}*|смерджил\p{L}*|влил\p{L}*|закрыл\p{L}*|merged|closed)` + carryRB)
	carryWaitMeRE         = regexp.MustCompile(`(?i)(мерж|мердж|merge|апрув|approv|добро|отмашк|твоего|твоё|твое|на тебя|за тобой)`)
	carryCIWaitRE         = regexp.MustCompile(`(?i)(` + carryLB + `(ci|чек\p{L}*|зелён\p{L}*|зелен\p{L}*|сборк\p{L}*|джоб\p{L}*)` + carryRB + `|\b(checks?|build|jobs?)\b)`)
	carryLinksRE          = regexp.MustCompile(`(?:closes|closed|fixes|fixed|resolves|resolved|закрывает|закрыл\p{L}*|чинит|починил\p{L}*|исправляет|исправил\p{L}*)\s+(?:(?:issue|ишью|задач\p{L}*)\s+)?#(\d{2,6})`)
	carryLongWordRE       = regexp.MustCompile(`[\p{L}\p{N}_]{6,}`)
	carryToolOutputFailRE = regexp.MustCompile(`(?im)(?:^|\b)(?:exit(?:_code)?\s*[:=]\s*[1-9]\d*\b|graphql:\s+\S|http\s+[45]\d\d\b|pull request .* is not mergeable\b|failed to (?:merge|close|delete|run)\b)`)
	carrySpaces           = strings.NewReplacer(" ", " ", " ", " ")
)

func isFailedCarryToolOutput(text string) bool {
	return sources.RunOutputVerdict(text) == "failed" ||
		extractAsyncExitVerdictFromOutput(text) == "failed" ||
		carryToolOutputFailRE.MatchString(text)
}

var carryCloseValueFlags = map[string]bool{
	"-b": true, "--body": true, "-F": true, "--body-file": true,
	"-c": true, "--comment": true, "-r": true, "--reason": true,
	"-R": true, "--repo": true, "-t": true, "--subject": true,
	"--author-email": true, "--match-head-commit": true, "--hostname": true,
}

type carryEvent struct {
	kind   byte // 'u' user, 'a' assistant, 't' command
	text   string
	failed bool
}

type carryItem struct {
	kind string
	ns   []int
	text string
	j    int
	age  int
}

const maxCarryScanTurns = 2048

// ExtractCarry builds this compaction's list from the messages since the last
// one and the list the last one left. The segment starts after the newest
// compaction summary within the same 4 MiB scan the packet uses; a transcript
// read without that boundary is judged whole.
func ExtractCarry(messages []model.Message, prev []model.ContextCarry) []model.ContextCarry {
	messages = withoutTrailingHostSummary(messages)
	var ev []carryEvent
	scanned := 0
	turns := 0
	nextOutFailed := false
	for _, m := range slices.Backward(messages) {
		scanned += len(m.Text)
		if scanned > maxContextScanBytes || turns >= maxCarryScanTurns {
			break
		}
		turns++
		text := strings.TrimSpace(m.Text)
		if isHostSummary(m) {
			break
		}
		if m.Role == sources.RoleToolOutput {
			if isFailedCarryToolOutput(m.Text) {
				nextOutFailed = true
			}
			continue
		}
		var kind byte
		failed := false
		switch {
		case m.Role == "assistant":
			kind = 'a'
			nextOutFailed = false
		case m.Role == sources.RoleCommand:
			kind = 't'
			failed = commandOutcome(m.Text) == "failed" || nextOutFailed
			nextOutFailed = false
		case m.Role == "user" && !IsAgentArtifact(text):
			kind = 'u'
			nextOutFailed = false
		default:
			nextOutFailed = false
			continue
		}
		ev = append(ev, carryEvent{kind: kind, text: carrySpaces.Replace(m.Text), failed: failed})
	}
	slices.Reverse(ev)
	return carryBuild(ev, prev)
}

func splitCarryShellClauses(line string) []string {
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
	for i := 0; i < len(line); i++ {
		ch := line[i]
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
		if (ch == '&' && i+1 < len(line) && line[i+1] == '&') || (ch == '|' && i+1 < len(line) && line[i+1] == '|') {
			flush()
			i++
			continue
		}
		if ch == ';' || ch == '|' {
			flush()
			continue
		}
		cur.WriteByte(ch)
	}
	flush()
	return out
}

func carryClosedNumsFromCommandLine(line string) []int {
	if commandOutcome(line) == "failed" {
		return nil
	}
	var out []int
	forVars := map[string][]int{}
	for _, clause := range splitCarryShellClauses(line) {
		low := strings.ToLower(strings.TrimSpace(clause))
		if strings.HasPrefix(low, "echo ") {
			continue
		}
		if fm := carryForLoopRE.FindStringSubmatch(clause); len(fm) == 3 {
			var nums []int
			for tok := range strings.FieldsSeq(fm[2]) {
				clean := strings.Trim(tok, "\"'`,;)")
				if carryBareNumRE.MatchString(clean) {
					nums = append(nums, atoiCarry(clean))
				}
			}
			if len(nums) > 0 {
				forVars[fm[1]] = nums
			}
			continue
		}
		if apiMatches := carryCloseAPIMergeRE.FindAllStringSubmatch(clause, -1); len(apiMatches) > 0 {
			for _, am := range apiMatches {
				out = append(out, atoiCarry(am[1]))
			}
			continue
		}
		loc := carryCloseCmdRE.FindStringIndex(clause)
		if loc == nil {
			continue
		}
		fields := strings.Fields(clause[loc[1]:])
		skipNext := false
		for _, tok := range fields {
			if skipNext {
				skipNext = false
				continue
			}
			if strings.HasPrefix(tok, "-") {
				if !strings.Contains(tok, "=") && carryCloseValueFlags[tok] {
					skipNext = true
				}
				continue
			}
			clean := strings.Trim(tok, "\"'`,;()[]")
			if clean == "" {
				continue
			}
			if name, ok := strings.CutPrefix(clean, "$"); ok {
				name = strings.TrimSuffix(strings.TrimPrefix(name, "{"), "}")
				out = append(out, forVars[name]...)
				continue
			}
			if um := carryURLRefRE.FindStringSubmatch(clean); len(um) == 2 {
				out = append(out, atoiCarry(um[1]))
				continue
			}
			if hm := carryHashRefRE.FindStringSubmatch(clean); len(hm) == 2 {
				out = append(out, atoiCarry(hm[1]))
				continue
			}
			if carryBareNumRE.MatchString(clean) {
				out = append(out, atoiCarry(clean))
			}
		}
	}
	return out
}

func carryBuild(ev []carryEvent, prev []model.ContextCarry) []model.ContextCarry {
	lastU := -1
	closedMax := map[int]int{}
	closeAt := func(n, j int) {
		if cur, ok := closedMax[n]; !ok || j > cur {
			closedMax[n] = j
		}
	}
	closedBy := map[int]int{} // issue -> the PR it was opened with
	texts := make([]string, 0, len(ev))
	maxUserMerged := -1
	for j, e := range ev {
		texts = append(texts, strings.ToLower(e.text))
		if e.kind != 't' {
			maps.Copy(closedBy, carryIssuePRPairs(carryBNorm(e.text)))
		}
		if e.kind == 't' {
			if e.failed {
				continue
			}
			for line := range strings.SplitSeq(e.text, "\n") {
				for _, n := range carryClosedNumsFromCommandLine(line) {
					closeAt(n, j)
				}
			}
			continue
		}
		if e.kind == 'u' {
			lastU = j
			if carryUserCloseRE.MatchString(e.text) {
				ns := carryUserNumRE.FindAllStringSubmatch(e.text, -1)
				for _, m := range ns {
					closeAt(atoiCarry(m[1]), j)
				}
				if len(ns) == 0 && j > maxUserMerged {
					maxUserMerged = j
				}
			}
		}
		for _, s := range carryUnits(e.text, true) { // status tables often sit in code blocks
			norm := carryBNorm(s)
			maps.Copy(closedBy, carryIssuePRPairs(norm))
			for _, st := range carryBState(norm) {
				if st.closed {
					closeAt(st.n, j)
				}
			}
		}
	}
	// "Fixes #12" on a line whose PR is closed closes #12 with it.
	carryCloseLinked(texts, closedMax)
	// The pairing a carried line was opened with holds after the compaction too.
	for _, p := range prev {
		for issue, pr := range carryIssuePRPairs(carryBNorm(p.Text)) {
			if _, ok := closedBy[issue]; !ok {
				closedBy[issue] = pr
			}
		}
	}
	for issue, pr := range closedBy {
		if end, ok := closedMax[pr]; ok {
			closeAt(issue, end)
		}
	}
	closedAfter := func(n, j int) bool {
		end, ok := closedMax[n]
		return ok && end > j
	}
	mergedAfter := func(j int) bool {
		return maxUserMerged > j
	}

	items := carryForward(prev, lastU >= 0, closedMax, texts, maxUserMerged >= 0)
	items = carryFreshItems(ev, items, lastU, closedAfter, mergedAfter)
	return carryAssemble(items)
}

// carryCloseLinked closes the issues a line links to when a number on that
// line is closed.
func carryCloseLinked(texts []string, closedMax map[int]int) {
	const maxLineMatches = 32
	for _, low := range texts {
		// Matched on the lowered text with a case-sensitive pattern: the
		// case-folding one was half the extractor's time on 189 real segments.
		if !carryHasLinkWord(low) {
			continue
		}
		for line := range strings.SplitSeq(low, "\n") {
			lm := carryLinksRE.FindAllStringSubmatch(line, maxLineMatches)
			if len(lm) == 0 {
				continue
			}
			linked := make([]int, 0, len(lm))
			linkedSet := make(map[int]bool, len(lm))
			for _, m := range lm {
				n := atoiCarry(m[1])
				if !linkedSet[n] {
					linkedSet[n] = true
					linked = append(linked, n)
				}
			}
			best := -1
			for _, m := range carryNumRE.FindAllStringSubmatch(line, maxLineMatches) {
				a := atoiCarry(m[1])
				if linkedSet[a] {
					continue
				}
				if end, ok := closedMax[a]; ok && end > best {
					best = end
				}
			}
			if best >= 0 {
				for _, b := range linked {
					if cur, ok := closedMax[b]; !ok || best > cur {
						closedMax[b] = best
					}
				}
			}
		}
	}
}

// carryFreshItems adds what each assistant unit of this segment left open,
// waiting or to recheck.
func carryFreshItems(ev []carryEvent, items []carryItem, lastU int, closedAfter func(n, j int) bool, mergedAfter func(j int) bool) []carryItem {
	for j, e := range ev {
		if e.kind != 'a' || IsWaitStatusTurn(e.text) {
			continue
		}
		for _, s := range carryUnits(e.text, false) {
			text := ""
			add := func(kind string, ns []int) {
				if text == "" {
					text = limitContextText(redactContextText(s), carryTextBytes)
				}
				items = append(items, carryItem{kind: kind, ns: ns, text: text, j: j})
			}
			if j > lastU && carryAsk(s) {
				add(carryAwaiting, nil)
			}
			var ns []int
			for _, st := range carryBState(carryBNorm(s)) {
				if !st.closed && !closedAfter(st.n, j) {
					ns = append(ns, st.n)
				}
			}
			if len(ns) > 0 && carryWaitMeRE.MatchString(s) && mergedAfter(j) {
				ns = nil // "PR #420 ждёт твоего мержа", then the user said "merged"
			}
			if len(ns) > 0 {
				add(carryOpen, ns)
			}
			if carryVerdict(s) {
				add(carryVerdictK, nil)
			}
			if carryDeferred(s) && !IsWaitStatusTurn(s) && !carryRecheckResolvedAfter(s, j, ev, closedAfter, mergedAfter) {
				add(carryRecheck, nil)
			}
		}
	}
	return items
}

func carryRecheckResolvedAfter(s string, j int, ev []carryEvent, closedAfter func(n, j int) bool, mergedAfter func(j int) bool) bool {
	if ms := carryNumRE.FindAllStringSubmatch(s, -1); len(ms) > 0 {
		allClosed := true
		for _, m := range ms {
			n := atoiCarry(m[1])
			if !closedAfter(n, j) && (!carryWaitMeRE.MatchString(s) || !mergedAfter(j)) {
				allClosed = false
				break
			}
		}
		if allClosed {
			return true
		}
	}
	stems := carryRecheckStems(s)
	if len(stems) == 0 {
		return false
	}
	need := max(1, (len(stems)*2+2)/3)
	for k := j + 1; k < len(ev); k++ {
		if ev[k].kind != 'a' {
			continue
		}
		for _, unit := range carryUnits(ev[k].text, false) {
			if carryDeferred(unit) || !carryResolvedCueRE.MatchString(unit) {
				continue
			}
			low := strings.ToLower(carryPlain(unit))
			hits := 0
			for _, st := range stems {
				if strings.Contains(low, st) {
					hits++
				}
			}
			if hits >= need {
				return true
			}
		}
	}
	return false
}

func carryRecheckStems(s string) []string {
	plain := carryPlain(s)
	plain = carryDVerbRE.ReplaceAllString(plain, " ")
	plain = carryDTimeRE.ReplaceAllString(plain, " ")
	seen := map[string]bool{}
	var stems []string
	for _, w := range carryTopicWordRE.FindAllString(plain, -1) {
		low := strings.ToLower(w)
		if carryFillerRE.MatchString(low) {
			continue
		}
		st := carryTopicStem(low)
		if st != "" && !seen[st] {
			seen[st] = true
			stems = append(stems, st)
		}
	}
	return stems
}

func carryTopicStem(w string) string {
	rs := []rune(w)
	if len(rs) < 4 {
		return ""
	}
	if (rs[0] >= 'а' && rs[0] <= 'я') || rs[0] == 'ё' {
		if len(rs) >= 6 {
			return string(rs[:len(rs)-2])
		}
		return string(rs[:len(rs)-1])
	}
	for _, suf := range []string{"ing", "ed", "es", "s"} {
		if strings.HasSuffix(w, suf) && len(w)-len(suf) >= 4 {
			return w[:len(w)-len(suf)]
		}
	}
	return w
}

func carryHasLinkWord(low string) bool {
	for _, w := range []string{"closes", "closed", "fixes", "fixed", "resolves", "resolved", "закрывает", "закрыл", "чинит", "починил", "исправляет", "исправил"} {
		if strings.Contains(low, w) {
			return true
		}
	}
	return false
}

// carryForward keeps what the last compaction listed and this segment did not
// close. Carried lines sort before every fresh one.
func carryForward(prev []model.ContextCarry, hasUser bool, closedMax map[int]int, texts []string, userMerged bool) []carryItem {
	items := make([]carryItem, 0, len(prev))
	for _, p := range prev {
		it := carryItem{kind: p.Kind, text: p.Text, j: -1, age: p.Age + 1}
		switch p.Kind {
		case carryAwaiting:
			if hasUser { // the user has spoken since the question
				continue
			}
		case carryOpen:
			for k := range strings.SplitSeq(p.Key, ",") {
				if n, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(k), "#")); err == nil {
					if _, isClosed := closedMax[n]; !isClosed {
						it.ns = append(it.ns, n)
					}
				}
			}
			if len(it.ns) == 0 || it.age > carryMaxAge || carryCIWaitRE.MatchString(p.Text) || (userMerged && carryWaitMeRE.MatchString(p.Text)) {
				continue
			}
		case carryRecheck:
			if it.age > carryMaxAge || carryCIWaitRE.MatchString(p.Text) || carryShortDRE.MatchString(carryPlain(p.Text)) || carryMentioned(p.Text, texts) {
				continue
			}
		case carryVerdictK:
		default:
			continue
		}
		items = append(items, it)
	}
	return items
}

// carryMentioned reports a recheck the segment already came back to: its #N
// appears anywhere, or most of its long words appear in one message.
func carryMentioned(text string, texts []string) bool {
	ms := carryNumRE.FindAllStringSubmatch(text, -1)
	ns := make([]string, 0, len(ms))
	for _, m := range ms {
		ns = append(ns, m[1])
	}
	words := map[string]bool{}
	for _, w := range carryLongWordRE.FindAllString(carryPlain(text), -1) {
		words[strings.ToLower(w)] = true
	}
	need := max(3, len(words)*2/3)
	for _, t := range texts {
		if len(ns) > 0 {
			for _, n := range ns {
				if strings.Contains(t, "#"+n) || strings.Contains(t, " "+n) {
					return true
				}
			}
			continue
		}
		if len(words) < 3 {
			continue
		}
		hit := 0
		for w := range words {
			if strings.Contains(t, w) {
				hit++
			}
		}
		if hit >= need {
			return true
		}
	}
	return false
}

// carryAssemble keeps the newest line per #N, one line per text, and orders the
// list awaiting, open, recheck, verdict under the caps.
func carryAssemble(items []carryItem) []model.ContextCarry {
	newestB := map[int]int{}
	for i, it := range items {
		for _, n := range it.ns {
			newestB[n] = i
		}
	}
	keepB := map[int]bool{}
	for _, i := range newestB {
		keepB[i] = true
	}
	type key struct{ kind, text string }
	at := map[key]int{}
	var kept []carryItem
	for i, it := range items {
		if it.kind == carryOpen && !keepB[i] {
			continue
		}
		k := key{it.kind, it.text}
		if pos, ok := at[k]; ok { // a fresh line replaces the same line carried
			kept[pos] = it
			continue
		}
		at[k] = len(kept)
		kept = append(kept, it)
	}
	sort.SliceStable(kept, func(a, b int) bool { return kept[a].j > kept[b].j })
	pick := func(kind string, limit int) []carryItem {
		var out []carryItem
		for _, it := range kept {
			if it.kind == kind && (limit <= 0 || len(out) < limit) {
				out = append(out, it)
			}
		}
		return out
	}
	var order []carryItem
	order = append(order, pick(carryAwaiting, carryMaxAwaiting)...)
	order = append(order, pick(carryOpen, 0)...)
	order = append(order, pick(carryRecheck, carryMaxRecheck)...)
	order = append(order, pick(carryVerdictK, carryMaxVerdicts)...)
	if len(order) > carryMaxLines {
		order = order[:carryMaxLines]
	}
	var out []model.ContextCarry //nolint:prealloc // nothing carried stays nil
	for _, it := range order {
		c := model.ContextCarry{Kind: it.kind, Text: it.text, Age: it.age, Key: normalizedContextText(it.text)}
		if it.kind == carryOpen {
			keys := make([]string, len(it.ns))
			for i, n := range it.ns {
				keys[i] = "#" + strconv.Itoa(n)
			}
			c.Key = strings.Join(keys, ",")
		}
		out = append(out, c)
	}
	return out
}

var carryLabels = map[string]string{
	carryAwaiting: "awaiting you", carryOpen: "open", carryVerdictK: "verdict", carryRecheck: "recheck",
}

// carryLine is one rendered line, cut to 200 runes. An open line whose number
// fell past the cut gets it in front, since the number is what it is for.
func carryLine(c model.ContextCarry) string {
	label, ok := carryLabels[c.Kind]
	if !ok || strings.TrimSpace(c.Text) == "" {
		return ""
	}
	text := c.Text
	if utf8.RuneCountInString(text) > carryRenderRune {
		text = string([]rune(text)[:carryRenderRune]) + "…"
	}
	if c.Kind == carryOpen {
		var missing []string
		for k := range strings.SplitSeq(c.Key, ",") {
			if k != "" && !strings.Contains(text, k) {
				missing = append(missing, k)
			}
		}
		if len(missing) > 0 {
			text = strings.Join(missing, " ") + " " + text
		}
	}
	return "- [" + label + "] " + text + "\n"
}

// carrySharePercent is the most of a rendered packet the carried list may take.
const carrySharePercent = 40

func addCarrySection(b *strings.Builder, omitted *bool, limit int, items []model.ContextCarry) {
	var lines []string
	for _, c := range items {
		if line := carryLine(c); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return
	}
	// Printed first, so without a share of its own a long list would take the
	// objective and the conclusions with it: at p90 it is ~2.4 KB of Cyrillic
	// against a 4 KB recovery packet.
	if share := b.Len() + limit*carrySharePercent/100; share < limit {
		limit = share
	}
	if b.Len()+len("\n"+carryHeader+"\n") > limit {
		*omitted = true
		return
	}
	b.WriteString("\n" + carryHeader + "\n")
	for _, line := range lines {
		if b.Len()+len(line) > limit {
			*omitted = true
			return
		}
		b.WriteString(line)
	}
}
