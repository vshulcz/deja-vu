package team

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/utf8cut"
)

const (
	maxAutopilotEventsPerSession = 3
	maxAutopilotRepoFiles        = 6
	maxAutopilotCommands         = 5
)

var (
	reNonZeroExit = regexp.MustCompile(`(?i)(?:\bexit(?:ed)?(?:\s+(?:status|code))?\s*[:=]?\s*([1-9][0-9]*)\b|\[\s*exit\s+([1-9][0-9]*)\s*\])`)
	reErrFallback = regexp.MustCompile(`(?i)(?:^FAIL\b|\bFAIL\s+\S+|\bpanic:|\b(?:fatal|error|exception|traceback|assertionerror|typeerror|syntaxerror|referenceerror)\b[:\s]|\.(?:go|py|ts|tsx|js|jsx|rs|java|rb|c|cpp|h):\d+(?::\d+)?:|\bERR!)`)
	reSuccessCue  = regexp.MustCompile(`(?i)(?:^ok\s+\S+|\b(?:passed|all tests pass|0 errors|succeeded|green|PASS)\b|\bexit(?:\s+(?:status|code))?\s*[:=]?\s*0\b)`)
	reGotchaCue   = regexp.MustCompile(`(?i)(?:^(?:gotcha|caveat|pitfall|workaround|warning|important|known issue|trap)\s*:|\b(?:must not|do not use|never call|fails when|watch out for|known pitfall|requires .{3,60} before)\b)`)
	reDecisionCue = regexp.MustCompile(`(?i)(?:^(?:decision|architecture)\s*:|\b(?:we decided to|decided to|we chose|chose .{3,60} (?:over|instead of)|rejected .{3,60} in favor of|switched from .{3,60} to|standardized on)\b)`)
	reHandoffCue  = regexp.MustCompile(`(?i)(?:^(?:handoff|next steps?|remaining|todo|follow[- ]?up)\s*:|\b(?:left to do|blocked on|still failing|remaining work|next step is)\b)`)
	reRepoToken   = regexp.MustCompile(`([A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.@-]+)+(?:\.[A-Za-z0-9]+)?)`)
)

// ExtractAutopilotEvents structurally mines verified/actionable team knowledge candidates
// from a session without touching raw user prompts (`RoleUser` or `Typed`).
func ExtractAutopilotEvents(s model.Session, repoRoot string, errorLineFn func(string) string) []Event {
	if len(s.Messages) == 0 {
		return nil
	}
	if s.Harness == model.NotesHarness || model.IsImportedProject(s.Project) || strings.TrimSpace(s.From) != "" {
		return nil
	}

	ts := autopilotSessionTS(s)
	resolver := newAutopilotPathResolver(repoRoot)
	repoFiles := collectAutopilotFilesWithResolver(s, resolver)
	commands := collectAutopilotCommands(s)

	var out []Event
	seen := make(map[string]bool)
	addEvent := func(ev Event) {
		if len(out) >= maxAutopilotEventsPerSession {
			return
		}
		ev.Summary = singleLineSummary(ev.Summary)
		if ev.Summary == "" {
			return
		}
		ev.Body = truncateBodyBytes(strings.TrimSpace(ev.Body), MaxBodyBytes)
		ev.V = SchemaVersion
		ev.Op = OpUpsert
		ev.Status = StatusUnverified
		if ev.TS == "" {
			ev.TS = ts
		}
		if ev.Kind == KindHandoff && ev.TTLDays <= 0 {
			ev.TTLDays = DefaultHandoffTTLDays
		}
		key := ev.Kind + "\x00" + ev.TopicKey + "\x00" + strings.ToLower(ev.Summary)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, ev)
	}
	emit := func(ev Event) bool {
		addEvent(ev)
		return len(out) < maxAutopilotEventsPerSession
	}

	_, unresolvedErr, unresolvedFiles, unresolvedCmds := extractAutopilotFixesWithResolver(s, resolver, repoFiles, errorLineFn, emit)
	if len(out) < maxAutopilotEventsPerSession {
		extractAutopilotDecisionsWithResolver(s, resolver, repoFiles, commands, emit)
	}
	if len(out) < maxAutopilotEventsPerSession {
		extractAutopilotGotchasWithResolver(s, resolver, repoFiles, commands, emit)
	}
	if len(out) < maxAutopilotEventsPerSession {
		if h, ok := extractAutopilotHandoff(s, repoFiles, commands, unresolvedErr, unresolvedFiles, unresolvedCmds); ok {
			addEvent(h)
		}
	}
	return out
}

func isAutopilotUserRole(role string) bool {
	r := strings.ToLower(strings.TrimSpace(role))
	return r == model.RoleUser || r == "human"
}

func autopilotSessionTS(s model.Session) string {
	if !s.Updated.IsZero() {
		return s.Updated.UTC().Format(time.RFC3339)
	}
	for _, m := range slices.Backward(s.Messages) {
		if !m.Time.IsZero() {
			return m.Time.UTC().Format(time.RFC3339)
		}
	}
	if !s.Started.IsZero() {
		return s.Started.UTC().Format(time.RFC3339)
	}
	return ""
}

type indexedErrLine struct {
	idx  int
	line string
}

func precomputeAutopilotErrorScan(msgs []model.Message, errorLineFn func(string) string) ([]string, []indexedErrLine) {
	n := len(msgs)
	errLines := make([]string, n)
	for idx := range n {
		if !isAutopilotUserRole(msgs[idx].Role) {
			errLines[idx] = detectAutopilotErrorLine(msgs[idx].Text, errorLineFn)
		}
	}
	// hasLaterPass does not depend on the error string, so it is true iff k < lastPassIdx.
	lastPassIdx := findLastAutopilotPass(msgs, errLines)
	var tailErrs []indexedErrLine
	for k := max(0, lastPassIdx); k < n; k++ {
		if !isAutopilotUserRole(msgs[k].Role) && errLines[k] != "" {
			tailErrs = append(tailErrs, indexedErrLine{idx: k, line: errLines[k]})
		}
	}
	return errLines, tailErrs
}

func findLastAutopilotPass(msgs []model.Message, errLines []string) int {
	for m, msg := range slices.Backward(msgs) {
		if isAutopilotUserRole(msg.Role) {
			continue
		}
		if msg.Role == model.RoleCommand && !hasNextToolErrorCached(msgs, errLines, m) {
			return m
		}
		if errLines[m] == "" && reSuccessCue.MatchString(msg.Text) {
			return m
		}
	}
	return -1
}

func errorRecurredInTail(errLine string, limit int, tailErrs []indexedErrLine) bool {
	for _, te := range tailErrs {
		if te.idx >= limit && sameErrorStem(errLine, te.line) {
			return true
		}
	}
	return false
}

func extractAutopilotFixes(s model.Session, repoRoot string, repoFiles []FileRef, errorLineFn func(string) string) (fixes []Event, unresolvedErr string, unresolvedFiles []FileRef, unresolvedCmds []string) {
	return extractAutopilotFixesWithResolver(s, newAutopilotPathResolver(repoRoot), repoFiles, errorLineFn, nil)
}

func extractAutopilotFixesWithResolver(s model.Session, resolver *autopilotPathResolver, repoFiles []FileRef, errorLineFn func(string) string, emit func(Event) bool) (fixes []Event, unresolvedErr string, unresolvedFiles []FileRef, unresolvedCmds []string) {
	n := len(s.Messages)
	errLines, tailErrs := precomputeAutopilotErrorScan(s.Messages, errorLineFn)
	filePaths := make([][]FileRef, n)
	filePathsDone := make([]bool, n)
	inlinePaths := make([][]FileRef, n)
	inlinePathsDone := make([]bool, n)

	for i := range n {
		msg := s.Messages[i]
		if isAutopilotUserRole(msg.Role) {
			continue
		}
		errLine := errLines[i]
		if errLine == "" {
			continue
		}

		var failedCmd string
		if msg.Role == model.RoleCommand {
			failedCmd = cleanSingleCommand(msg.Text)
		} else if i > 0 && !isAutopilotUserRole(s.Messages[i-1].Role) && s.Messages[i-1].Role == model.RoleCommand {
			failedCmd = cleanSingleCommand(s.Messages[i-1].Text)
		}

		var edited []FileRef
		var verifyCmd string
		var fixNote string
		resolved := false
		recurredAfter := false

		limit := min(n, i+15)
		for j := i + 1; j < limit; j++ {
			m2 := s.Messages[j]
			if isAutopilotUserRole(m2.Role) {
				continue
			}
			if isFileActivityRole(m2.Role) {
				if !filePathsDone[j] {
					filePaths[j] = resolver.extractPaths(m2.Text, 0)
					filePathsDone[j] = true
				}
				edited = appendUniqueFileRefs(edited, filePaths[j]...)
				continue
			}
			laterErr := errLines[j]
			if m2.Role == model.RoleCommand {
				cmd := cleanSingleCommand(m2.Text)
				if laterErr != "" {
					recurredAfter = true
					resolved = false
					verifyCmd = ""
					continue
				}
				if cmd != "" {
					verifyCmd = cmd
					if !hasNextToolErrorCached(s.Messages, errLines, j) {
						resolved = true
						recurredAfter = false
					}
				}
				continue
			}
			if laterErr != "" {
				recurredAfter = true
				resolved = false
				continue
			}
			if reSuccessCue.MatchString(m2.Text) {
				if verifyCmd == "" && len(edited) == 0 && failedCmd != "" {
					verifyCmd = failedCmd
				}
				resolved = true
				recurredAfter = false
			}
			if m2.Role == model.RoleAssistant || m2.Role == model.RoleSummary {
				if fixNote == "" {
					fixNote = cleanTechnicalSentence(m2.Text)
				}
				if !inlinePathsDone[j] {
					inlinePaths[j] = resolver.extractInline(m2.Text)
					inlinePathsDone[j] = true
				}
				edited = appendUniqueFileRefs(edited, inlinePaths[j]...)
			}
		}

		// Confirm the same error did not come back unresolved later in the session.
		if resolved && !recurredAfter && errorRecurredInTail(errLine, limit, tailErrs) {
			resolved = false
		}

		files := edited
		if len(files) == 0 {
			files = appendUniqueFileRefs(nil, resolver.extractInline(errLine)...)
		}
		if len(files) == 0 && len(repoFiles) > 0 {
			files = repoFiles[:min(len(repoFiles), 3)]
		}

		var cmds []string
		if verifyCmd != "" {
			cmds = appendUniqueCmd(cmds, verifyCmd)
		}
		if failedCmd != "" && failedCmd != verifyCmd {
			cmds = appendUniqueCmd(cmds, failedCmd)
		}

		if resolved && (len(files) > 0 || verifyCmd != "" || fixNote != "") {
			summary := buildFixSummary(errLine, verifyCmd, fixNote, files)
			body := buildFixBody(errLine, fixNote, verifyCmd, files)
			topic := deriveTopicKey("fix", files, errLine)
			ev := Event{
				Kind:     KindFix,
				TopicKey: topic,
				Summary:  summary,
				Body:     body,
				Files:    capFileRefs(files, 6),
				Commands: cmds,
			}
			unresolvedErr = ""
			unresolvedFiles = nil
			unresolvedCmds = nil
			if emit != nil {
				if !emit(ev) {
					return fixes, unresolvedErr, unresolvedFiles, unresolvedCmds
				}
			} else {
				fixes = append(fixes, ev)
			}
			continue
		}

		unresolvedErr = errLine
		unresolvedFiles = files
		unresolvedCmds = cmds
	}
	return fixes, unresolvedErr, unresolvedFiles, unresolvedCmds
}

func extractAutopilotGotchasWithResolver(s model.Session, resolver *autopilotPathResolver, repoFiles []FileRef, commands []string, emit func(Event) bool) {
	for _, msg := range s.Messages {
		if isAutopilotUserRole(msg.Role) {
			continue
		}
		if msg.Role != model.RoleAssistant && msg.Role != model.RoleSummary && msg.Role != model.RoleToolOutput {
			continue
		}
		for rawLine := range strings.SplitSeq(msg.Text, "\n") {
			line := trimBulletPrefix(rawLine)
			if len(line) < 16 || !reGotchaCue.MatchString(line) {
				continue
			}
			lineFiles := resolver.extractInline(line)
			files := mergePreferredFiles(lineFiles, repoFiles, 5)
			if len(files) == 0 && len(commands) == 0 {
				continue
			}
			summary := stripLabelPrefix(line, "gotcha:", "caveat:", "pitfall:", "workaround:", "important:", "warning:", "known issue:", "trap:")
			if summary == "" {
				summary = line
			}
			body := "## Gotcha\n" + summary + "\n"
			if ctx := cleanParagraphExcept(msg.Text, rawLine); ctx != "" && ctx != summary {
				body += "\n## Context\n" + ctx + "\n"
			}
			ev := Event{
				Kind:     KindGotcha,
				TopicKey: deriveTopicKey("gotcha", files, summary),
				Summary:  summary,
				Body:     body,
				Files:    files,
				Commands: capStrings(commands, 3),
			}
			if !emit(ev) {
				return
			}
			break
		}
	}
}

func extractAutopilotDecisionsWithResolver(s model.Session, resolver *autopilotPathResolver, repoFiles []FileRef, commands []string, emit func(Event) bool) {
	emittedDecision := false
	for _, msg := range s.Messages {
		if isAutopilotUserRole(msg.Role) {
			continue
		}
		if msg.Role != model.RoleAssistant && msg.Role != model.RoleSummary {
			continue
		}
		for rawLine := range strings.SplitSeq(msg.Text, "\n") {
			line := trimBulletPrefix(rawLine)
			if len(line) < 18 || !reDecisionCue.MatchString(line) {
				continue
			}
			lineFiles := resolver.extractInline(line)
			files := mergePreferredFiles(lineFiles, repoFiles, 5)
			summary := stripLabelPrefix(line, "decision:", "architecture:")
			if summary == "" {
				summary = line
			}
			body := "## Decision\n" + summary + "\n"
			if ctx := cleanParagraphExcept(msg.Text, rawLine); ctx != "" && ctx != summary {
				body += "\n## Rationale\n" + ctx + "\n"
			}
			ev := Event{
				Kind:     KindDecision,
				TopicKey: deriveTopicKey("decision", files, summary),
				Summary:  summary,
				Body:     body,
				Files:    files,
				Commands: capStrings(commands, 2),
			}
			emittedDecision = true
			if !emit(ev) {
				return
			}
			break
		}
	}
	if !emittedDecision && s.GaveUp && len(repoFiles) > 0 {
		note := lastAssistantSentence(s)
		if note != "" {
			files := capFileRefs(repoFiles, 5)
			emit(Event{
				Kind:     KindDecision,
				TopicKey: deriveTopicKey("decision", files, note),
				Summary:  "Abandoned path: " + note,
				Body:     "## Context\nAttempted change across " + joinFilePaths(files) + " was backed out.\n\n## Outcome\n" + note + "\n",
				Files:    files,
				Commands: capStrings(commands, 2),
			})
		}
	}
}

func extractAutopilotHandoff(s model.Session, repoFiles []FileRef, commands []string, unresolvedErr string, unresolvedFiles []FileRef, unresolvedCmds []string) (Event, bool) {
	if len(repoFiles) == 0 && len(commands) == 0 {
		return Event{}, false
	}
	var nextNote string
	for _, msg := range slices.Backward(s.Messages) {
		if isAutopilotUserRole(msg.Role) {
			continue
		}
		if msg.Role != model.RoleAssistant && msg.Role != model.RoleSummary {
			continue
		}
		for rawLine := range strings.SplitSeq(msg.Text, "\n") {
			line := trimBulletPrefix(rawLine)
			if len(line) >= 12 && reHandoffCue.MatchString(line) {
				nextNote = stripLabelPrefix(line, "handoff:", "next step:", "next steps:", "remaining:", "todo:", "follow-up:", "follow up:")
				if nextNote == "" {
					nextNote = line
				}
				break
			}
		}
		if nextNote != "" {
			break
		}
	}
	if unresolvedErr == "" && nextNote == "" {
		return Event{}, false
	}

	files := mergePreferredFiles(unresolvedFiles, repoFiles, 5)
	cmds := append([]string{}, unresolvedCmds...)
	for _, c := range commands {
		cmds = appendUniqueCmd(cmds, c)
	}
	cmds = capStrings(cmds, 3)

	var summary string
	switch {
	case nextNote != "" && unresolvedErr != "":
		summary = "Handoff: " + nextNote + " (unresolved: " + unresolvedErr + ")"
	case unresolvedErr != "":
		summary = "Unresolved failure: " + unresolvedErr
		if len(files) > 0 {
			summary += " in " + files[0].Path
		}
	default:
		summary = "Handoff: " + nextNote
	}

	var b strings.Builder
	if len(files) > 0 {
		b.WriteString("## Modified Files\n")
		b.WriteString(joinFilePaths(files))
		b.WriteString("\n\n")
	}
	if unresolvedErr != "" {
		b.WriteString("## Open Failure\n")
		b.WriteString(unresolvedErr)
		b.WriteString("\n\n")
	}
	if nextNote != "" {
		b.WriteString("## Next Step\n")
		b.WriteString(nextNote)
		b.WriteString("\n")
	}
	return Event{
		Kind:     KindHandoff,
		TopicKey: deriveTopicKey("handoff", files, summary),
		Summary:  summary,
		Body:     b.String(),
		Files:    files,
		Commands: cmds,
		TTLDays:  DefaultHandoffTTLDays,
	}, true
}

func collectAutopilotFilesWithResolver(s model.Session, resolver *autopilotPathResolver) []FileRef {
	out := make([]FileRef, 0, maxAutopilotRepoFiles)
	seen := make(map[string]struct{}, maxAutopilotRepoFiles)
	add := func(refs ...FileRef) bool {
		for _, f := range refs {
			if f.Path == "" {
				continue
			}
			if _, ok := seen[f.Path]; ok {
				continue
			}
			seen[f.Path] = struct{}{}
			out = append(out, f)
			if len(out) >= maxAutopilotRepoFiles {
				return true
			}
		}
		return false
	}
	for _, touched := range s.Touched {
		if add(resolver.normalize(touched)...) {
			return out
		}
	}
	for _, msg := range s.Messages {
		if isAutopilotUserRole(msg.Role) || !isFileActivityRole(msg.Role) {
			continue
		}
		// Pass maxAutopilotRepoFiles (not remaining) so duplicates already in seen
		// cannot truncate unseen paths later in the same message.
		if add(resolver.extractPaths(msg.Text, maxAutopilotRepoFiles)...) {
			return out
		}
	}
	return out
}

func collectAutopilotCommands(s model.Session) []string {
	out := make([]string, 0, maxAutopilotCommands)
	for _, msg := range s.Messages {
		if isAutopilotUserRole(msg.Role) || msg.Role != model.RoleCommand {
			continue
		}
		if cmd := cleanSingleCommand(msg.Text); cmd != "" {
			out = appendUniqueCmd(out, cmd)
			if len(out) >= maxAutopilotCommands {
				return out
			}
		}
	}
	return out
}

func isFileActivityRole(role string) bool {
	return role == model.RoleEdit || role == model.RoleWrote || role == model.RoleFiles
}

func detectAutopilotErrorLine(text string, errorLineFn func(string) string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	if errorLineFn != nil {
		if line := strings.TrimSpace(errorLineFn(trimmed)); line != "" {
			return line
		}
	}
	for raw := range strings.SplitSeq(trimmed, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if reErrFallback.MatchString(line) || reNonZeroExit.MatchString(line) {
			if len(line) > 200 {
				line = truncateRunes(line, 200)
			}
			return line
		}
	}
	return ""
}

func hasNextToolError(msgs []model.Message, cmdIdx int, errorLineFn func(string) string) bool {
	for k := cmdIdx + 1; k < len(msgs) && k <= cmdIdx+2; k++ {
		if isAutopilotUserRole(msgs[k].Role) {
			continue
		}
		if msgs[k].Role == model.RoleCommand {
			return false
		}
		if detectAutopilotErrorLine(msgs[k].Text, errorLineFn) != "" {
			return true
		}
	}
	return false
}

func hasNextToolErrorCached(msgs []model.Message, errLines []string, cmdIdx int) bool {
	for k := cmdIdx + 1; k < len(msgs) && k <= cmdIdx+2; k++ {
		if isAutopilotUserRole(msgs[k].Role) {
			continue
		}
		if msgs[k].Role == model.RoleCommand {
			return false
		}
		if errLines[k] != "" {
			return true
		}
	}
	return false
}

func hasLaterPass(msgs []model.Message, start int, errorLineFn func(string) string) bool {
	for k := start + 1; k < len(msgs); k++ {
		if isAutopilotUserRole(msgs[k].Role) {
			continue
		}
		if msgs[k].Role == model.RoleCommand && !hasNextToolError(msgs, k, errorLineFn) {
			return true
		}
		if reSuccessCue.MatchString(msgs[k].Text) && detectAutopilotErrorLine(msgs[k].Text, errorLineFn) == "" {
			return true
		}
	}
	return false
}

func sameErrorStem(a, b string) bool {
	na := strings.ToLower(strings.TrimSpace(a))
	nb := strings.ToLower(strings.TrimSpace(b))
	if na == "" || nb == "" {
		return false
	}
	return na == nb || strings.Contains(na, nb) || strings.Contains(nb, na)
}

type autopilotPathResolver struct {
	repoRoot  string
	canonOnce bool
	canonRoot string
	normCache map[string][]FileRef
	statCache map[string]bool
}

func newAutopilotPathResolver(repoRoot string) *autopilotPathResolver {
	clean := strings.TrimSpace(repoRoot)
	var statCache map[string]bool
	if clean != "" {
		statCache = make(map[string]bool)
	}
	return &autopilotPathResolver{
		repoRoot:  clean,
		normCache: make(map[string][]FileRef),
		statCache: statCache,
	}
}

func (r *autopilotPathResolver) canonicalRoot() string {
	if !r.canonOnce {
		r.canonRoot = canonicalRepoPath(r.repoRoot)
		r.canonOnce = true
	}
	return r.canonRoot
}

func (r *autopilotPathResolver) normalize(raw string) []FileRef {
	if cached, ok := r.normCache[raw]; ok {
		return cached
	}
	refs := normalizeRepoFileRefWithCanon(raw, r.repoRoot, r.canonicalRoot)
	r.normCache[raw] = refs
	return refs
}

func (r *autopilotPathResolver) extractPaths(text string, limit int) []FileRef {
	var out []FileRef
	for rawLine := range strings.SplitSeq(text, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		for _, prefix := range []string{"wrote ", "edited ", "edit ", "modified ", "updated ", "- "} {
			if len(line) > len(prefix) && strings.EqualFold(line[:len(prefix)], prefix) {
				line = strings.TrimSpace(line[len(prefix):])
				break
			}
		}
		if f := strings.Fields(line); len(f) > 0 {
			out = appendUniqueFileRefs(out, r.normalize(f[0])...)
			if limit > 0 && len(out) >= limit {
				return out
			}
		}
	}
	return out
}

func (r *autopilotPathResolver) extractInline(text string) []FileRef {
	var out []FileRef
	for _, m := range reRepoToken.FindAllString(text, -1) {
		for _, f := range r.normalize(m) {
			if isLikelyInlineRepoFileCached(f.Path, r.repoRoot, r.statCache) {
				out = appendUniqueFileRefs(out, f)
			}
		}
	}
	return out
}

func extractPathsFromText(text, repoRoot string) []FileRef {
	return newAutopilotPathResolver(repoRoot).extractPaths(text, 0)
}

func extractInlineRepoPaths(text, repoRoot string) []FileRef {
	return newAutopilotPathResolver(repoRoot).extractInline(text)
}

func isLikelyInlineRepoFileCached(slash, repoRoot string, statCache map[string]bool) bool {
	if repoRoot != "" {
		if statCache != nil {
			if ok, cached := statCache[slash]; cached {
				return ok
			}
		}
		if info, err := os.Stat(filepath.Join(repoRoot, filepath.FromSlash(slash))); err == nil {
			ok := !info.IsDir()
			if statCache != nil {
				statCache[slash] = ok
			}
			return ok
		}
	}
	firstSeg, _, _ := strings.Cut(slash, "/")
	if strings.Contains(firstSeg, ".") && !strings.HasPrefix(firstSeg, ".") {
		if repoRoot != "" && statCache != nil {
			statCache[slash] = false
		}
		return false
	}
	ok := filepath.Ext(slash) != ""
	if repoRoot != "" && statCache != nil {
		statCache[slash] = ok
	}
	return ok
}

func relWithinRoot(root, target string) (string, bool) {
	cleanRoot := filepath.Clean(strings.TrimSpace(root))
	cleanTarget := filepath.Clean(strings.TrimSpace(target))
	if cleanRoot == "" || cleanTarget == "" {
		return "", false
	}
	rel, err := filepath.Rel(cleanRoot, cleanTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return rel, true
}

func normalizeRepoFileRef(raw, repoRoot string) []FileRef {
	return normalizeRepoFileRefWithCanon(raw, repoRoot, nil)
}

func normalizeRepoFileRefWithCanon(raw, repoRoot string, canonRootFn func() string) []FileRef {
	p := strings.TrimSpace(raw)
	p = strings.TrimRight(p, ".,;:!?")
	p = strings.Trim(p, `"'`+"`()[]{}<>,;:")
	p = strings.TrimRight(p, ".,;:!?")
	if strings.HasPrefix(p, "file://localhost/") {
		p = strings.TrimPrefix(p, "file://localhost")
	} else {
		p = strings.TrimPrefix(p, "file://")
	}
	if len(p) >= 4 && p[0] == '/' && looksLikeWindowsDrive(p[1:]) {
		p = p[1:]
	}
	for {
		idx := strings.LastIndexByte(p, ':')
		if idx <= 1 {
			break
		}
		if _, err := strconvAtoiAll(p[idx+1:]); err != nil {
			break
		}
		p = p[:idx]
	}
	if p == "" || strings.HasPrefix(p, "http://") || strings.HasPrefix(p, "https://") {
		return nil
	}
	p = filepath.Clean(p)
	if filepath.IsAbs(p) || looksLikeWindowsDrive(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, string(filepath.Separator)) {
		if strings.TrimSpace(repoRoot) == "" {
			return nil
		}
		if rel, ok := relWithinRoot(repoRoot, p); ok {
			p = rel
		} else {
			canonRoot := ""
			if canonRootFn != nil {
				canonRoot = canonRootFn()
			} else {
				canonRoot = canonicalRepoPath(repoRoot)
			}
			if rel, ok := relWithinRoot(canonRoot, canonicalRepoPath(p)); ok {
				p = rel
			} else {
				return nil
			}
		}
	}
	slash := strings.TrimPrefix(filepath.ToSlash(p), "./")
	if slash == "" || slash == "." || slash == ".." || strings.HasPrefix(slash, "../") || strings.HasPrefix(slash, "/") || strings.HasPrefix(slash, "~") || looksLikeWindowsDrive(slash) {
		return nil
	}
	if isIgnoredAutopilotPath(slash) {
		return nil
	}
	return []FileRef{{Path: slash}}
}

func strconvAtoiAll(s string) (int, error) {
	if s == "" {
		return 0, errNotInt
	}
	v := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0, errNotInt
		}
		v = v*10 + int(r-'0')
	}
	return v, nil
}

var errNotInt = &strconvError{}

type strconvError struct{}

func (*strconvError) Error() string { return "not an integer" }

func isIgnoredAutopilotPath(slash string) bool {
	lower := strings.ToLower(slash)
	for _, prefix := range []string{".git/", ".claude/", ".codex/", ".gemini/", ".cursor/", ".aider"} {
		if strings.HasPrefix(lower, prefix) || strings.Contains(lower, "/"+prefix) {
			return true
		}
	}
	return false
}

func containsFileRef(list []FileRef, path string) bool {
	for _, existing := range list {
		if existing.Path == path {
			return true
		}
	}
	return false
}

func appendUniqueFileRefs(dst []FileRef, add ...FileRef) []FileRef {
	if len(add) == 0 {
		return dst
	}
	if len(dst)+len(add) <= 16 {
		for _, f := range add {
			if f.Path == "" || containsFileRef(dst, f.Path) {
				continue
			}
			dst = append(dst, f)
		}
		return dst
	}
	seen := make(map[string]struct{}, len(dst)+len(add))
	for _, existing := range dst {
		if existing.Path != "" {
			seen[existing.Path] = struct{}{}
		}
	}
	for _, f := range add {
		if f.Path == "" {
			continue
		}
		if _, ok := seen[f.Path]; ok {
			continue
		}
		seen[f.Path] = struct{}{}
		dst = append(dst, f)
	}
	return dst
}

func mergePreferredFiles(primary, fallback []FileRef, maxCount int) []FileRef {
	if maxCount <= 0 {
		out := appendUniqueFileRefs(nil, primary...)
		return appendUniqueFileRefs(out, fallback...)
	}
	out := make([]FileRef, 0, maxCount)
	for _, list := range [][]FileRef{primary, fallback} {
		for _, f := range list {
			if f.Path == "" || containsFileRef(out, f.Path) {
				continue
			}
			out = append(out, f)
			if len(out) >= maxCount {
				return out
			}
		}
	}
	return out
}

func capFileRefs(files []FileRef, maxCount int) []FileRef {
	if maxCount > 0 && len(files) > maxCount {
		return files[:maxCount]
	}
	return files
}

func joinFilePaths(files []FileRef) string {
	paths := make([]string, 0, len(files))
	for _, f := range files {
		if f.Path != "" {
			paths = append(paths, f.Path)
		}
	}
	return strings.Join(paths, ", ")
}

func cleanSingleCommand(text string) string {
	for raw := range strings.SplitSeq(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if len(line) > 160 {
			return truncateRunes(line, 160)
		}
		return line
	}
	return ""
}

func appendUniqueCmd(cmds []string, cmd string) []string {
	c := strings.TrimSpace(cmd)
	if c == "" || slices.Contains(cmds, c) {
		return cmds
	}
	return append(cmds, c)
}

func capStrings(in []string, maxCount int) []string {
	if maxCount > 0 && len(in) > maxCount {
		return in[:maxCount]
	}
	return in
}

func cleanTechnicalSentence(text string) string {
	for raw := range strings.SplitSeq(text, "\n") {
		line := trimBulletPrefix(raw)
		if len(line) < 12 {
			continue
		}
		if len(line) > 180 {
			return truncateRunes(line, 180)
		}
		return line
	}
	return ""
}

func lastAssistantSentence(s model.Session) string {
	for _, m := range slices.Backward(s.Messages) {
		if isAutopilotUserRole(m.Role) || (m.Role != model.RoleAssistant && m.Role != model.RoleSummary) {
			continue
		}
		if sent := cleanTechnicalSentence(m.Text); sent != "" {
			return sent
		}
	}
	return ""
}

func cleanParagraphExcept(full, excludeRaw string) string {
	var kept []string
	ex := strings.TrimSpace(excludeRaw)
	for raw := range strings.SplitSeq(full, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || line == ex {
			continue
		}
		kept = append(kept, line)
		if len(kept) >= 4 {
			break
		}
	}
	return strings.Join(kept, "\n")
}

func trimBulletPrefix(line string) string {
	s := strings.TrimSpace(line)
	for _, prefix := range []string{"- ", "* ", "• "} {
		if strings.HasPrefix(s, prefix) {
			s = strings.TrimSpace(s[len(prefix):])
			break
		}
	}
	s = strings.TrimPrefix(s, "**")
	return strings.TrimSpace(s)
}

func stripLabelPrefix(line string, labels ...string) string {
	lower := strings.ToLower(line)
	for _, lbl := range labels {
		if strings.HasPrefix(lower, lbl) {
			rest := strings.TrimSpace(line[len(lbl):])
			rest = strings.TrimPrefix(rest, "**")
			return strings.TrimSpace(rest)
		}
	}
	return ""
}

func buildFixSummary(errLine, verifyCmd, fixNote string, files []FileRef) string {
	shortErr := truncateRunes(errLine, 90)
	switch {
	case fixNote != "":
		return "Fix: " + truncateRunes(fixNote, 120) + " (" + shortErr + ")"
	case len(files) > 0 && verifyCmd != "":
		return "Fix " + shortErr + " in " + files[0].Path + " (verified via `" + verifyCmd + "`)"
	case verifyCmd != "":
		return "Fix " + shortErr + " via `" + verifyCmd + "`"
	case len(files) > 0:
		return "Fix " + shortErr + " in " + files[0].Path
	default:
		return "Fix " + shortErr
	}
}

func buildFixBody(errLine, fixNote, verifyCmd string, files []FileRef) string {
	var b strings.Builder
	b.WriteString("## Error\n")
	b.WriteString(errLine)
	b.WriteString("\n\n## Fix\n")
	if fixNote != "" {
		b.WriteString(fixNote)
		b.WriteByte('\n')
	}
	if len(files) > 0 {
		b.WriteString("Files: ")
		b.WriteString(joinFilePaths(files))
		b.WriteByte('\n')
	}
	if verifyCmd != "" {
		b.WriteString("\n## Verification\nCommand: `")
		b.WriteString(verifyCmd)
		b.WriteString("`\n")
	}
	return b.String()
}

func deriveTopicKey(kind string, files []FileRef, text string) string {
	var slug string
	if len(files) > 0 {
		p := strings.TrimSuffix(files[0].Path, filepath.Ext(files[0].Path))
		slug = sanitizeTopicSlug(p)
	}
	if slug == "" {
		slug = sanitizeTopicSlug(truncateRunes(text, 40))
	}
	if slug == "" {
		return kind
	}
	return kind + "/" + slug
}

func sanitizeTopicSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	lastSep := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastSep = false
		case r == '/' || r == '-' || r == '_':
			if b.Len() > 0 && !lastSep {
				b.WriteRune(r)
				lastSep = true
			}
		default:
			if b.Len() > 0 && !lastSep {
				b.WriteByte('-')
				lastSep = true
			}
		}
		if b.Len() >= 48 {
			break
		}
	}
	return strings.Trim(b.String(), "-/_")
}

func singleLineSummary(s string) string {
	clean := strings.Join(strings.Fields(s), " ")
	return truncateRunes(clean, MaxSummaryRunes)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return s
	}
	if maxRunes <= 3 {
		return utf8cut.Runes(s, maxRunes)
	}
	return utf8cut.RunesEllipsis(s, maxRunes, "...")
}

func truncateBodyBytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	return strings.TrimSpace(utf8cut.Bytes(s, maxBytes))
}
