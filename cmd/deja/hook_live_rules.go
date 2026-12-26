package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/cjkfold"
	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/hookengine"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func isSubagentTranscriptPath(path string) bool {
	return hookengine.IsSubagentTranscriptPath(path)
}

func isSubagentPromptSession(dir string, input promptHookInput) bool {
	return hookengine.IsSubagentPromptSession(dir, hookengine.SubagentSessionQuery{
		SessionID:       input.SessionID,
		ParentSessionID: input.ParentSessionID,
		TranscriptPath:  input.TranscriptPath,
		Harness:         input.Harness,
	})
}

func isSubagentOrProbePrompt(text string) bool {
	return hookengine.IsSubagentOrProbePrompt(text)
}

// liveRulesDisabled reports whether live rule extraction and pinning are turned
// off via DEJA_LIVE_RULES=off/0/false/no or [hooks] live_rules = false.
func liveRulesDisabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("DEJA_LIVE_RULES"))) {
	case "0", "false", "no", "off":
		return true
	default:
		return false
	}
}

func maybePinLiveUserRule(dir, cwd, sessionID, prompt string) {
	if liveRulesDisabled() {
		return
	}
	t := strings.TrimSpace(prompt)
	if len(t) < 12 || len(t) > 1200 {
		return
	}
	if isSubagentOrProbePrompt(t) || digest.IsAgentArtifact(t) {
		return
	}
	rules := digest.ExtractStandingRules(model.Session{
		ID:       sessionID,
		Messages: []model.Message{{Role: "user", Text: t}},
	}, nil)
	if len(rules) == 0 {
		return
	}
	for _, r := range rules {
		if isMalformedStandingRuleText(r.Text) || isSubagentOrProbePrompt(r.Text) {
			continue
		}
		pinExtractedLiveRule(dir, cwd, sessionID, r.Text)
	}
}

// syncLiveSessionRules pins standing rules and turn-pair refusals across all
// harnesses (using the live transcript, in-memory messages, or harness session
// store when available) and returns the preceding assistant message text.
func syncLiveSessionRules(dir, cwd string, input promptHookInput, asked string) string {
	if liveRulesDisabled() {
		return ""
	}
	msgs, prevRules, prevAssistant := liveSessionRecentMessages(dir, cwd, input, asked)
	if isSubagentPromptSession(dir, input) || digest.IsAgentArtifact(asked) {
		return prevAssistant
	}
	if len(msgs) == 0 && len(prevRules) == 0 {
		maybePinLiveUserRule(dir, cwd, input.SessionID, asked)
		return prevAssistant
	}
	filtered := make([]model.Message, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == "user" && (isSubagentOrProbePrompt(m.Text) || digest.IsAgentArtifact(m.Text)) {
			continue
		}
		filtered = append(filtered, m)
	}
	rules := digest.ExtractStandingRules(model.Session{
		ID:       input.SessionID,
		Harness:  input.Harness,
		Messages: filtered,
	}, prevRules)
	for _, r := range rules {
		if isMalformedStandingRuleText(r.Text) || isSubagentOrProbePrompt(r.Text) {
			continue
		}
		ctxTerms := turnPairContextTerms(filtered, r.Text)
		pinExtractedLiveRule(dir, cwd, input.SessionID, r.Text, ctxTerms...)
	}
	return prevAssistant
}

func liveSessionRecentMessages(dir, cwd string, input promptHookInput, asked string) ([]model.Message, []model.ContextFact, string) {
	var msgs []model.Message
	var prevRules []model.ContextFact
	ws := compactionWorkspace(cwd)
	if input.SessionID != "" {
		for _, candidateWS := range []string{cwd, sources.Home()} {
			if candidateWS == "" {
				continue
			}
			if state, found, err := index.Compaction(dir, input.SessionID, compactionWorkspace(candidateWS)); err == nil && found {
				prevRules = append(prevRules, state.Data.Rules...)
				if state.Data.Goal.Text != "" {
					msgs = append(msgs, model.Message{Role: "user", Text: state.Data.Goal.Text})
				}
				if state.Data.Objective.Text != "" {
					msgs = append(msgs, model.Message{Role: "user", Text: state.Data.Objective.Text})
				}
				break
			}
		}
	}
	msgs = append(msgs, readLiveHookTranscriptMessages(dir, input, cwd, ws)...)
	t := strings.TrimSpace(asked)
	if t != "" {
		if len(msgs) == 0 || msgs[len(msgs)-1].Role != "user" || strings.TrimSpace(msgs[len(msgs)-1].Text) != t {
			msgs = append(msgs, model.Message{Role: "user", Text: t})
		}
	}
	prevAssistant := ""
	for _, m := range slices.Backward(msgs) {
		if m.Role == "assistant" && strings.TrimSpace(m.Text) != "" {
			prevAssistant = m.Text
			break
		}
	}
	return msgs, prevRules, prevAssistant
}

// readLiveHookTranscriptMessages is the tail of the live session, for the
// rules it set. A host that names no transcript (Codex may send a null
// transcript_path) is looked up where the index last saw the session, and no
// further: finding it by id means listing the harness's whole store, which on
// a large store and a busy disk took the prompt hook's whole deadline before a
// byte was read (#6162). A session too new for the index goes without this
// optional context until it is indexed; PreCompact still searches the store.
func readLiveHookTranscriptMessages(dir string, input promptHookInput, cwd, ws string) []model.Message {
	if input.TranscriptPath == "" && len(input.Messages) == 0 && input.Harness == "" && input.SessionID == "" {
		return nil
	}
	resolvedPath := input.TranscriptPath
	if resolvedPath == "" && len(input.Messages) == 0 && input.Harness != "mcode" {
		resolvedPath = indexedTranscriptPath(dir, input.Harness, input.SessionID)
	}
	if resolvedPath != "" {
		if msgs, ok := sources.ReadLiveTranscriptTailMessages(input.Harness, resolvedPath, input.SessionID); ok && len(msgs) > 0 {
			if len(msgs) > 24 {
				msgs = msgs[len(msgs)-24:]
			}
			return msgs
		}
	}
	pre := precompactHookInput{
		SessionID:      input.SessionID,
		TranscriptPath: resolvedPath,
		CWD:            cwd,
		Harness:        input.Harness,
		Messages:       input.Messages,
		noStoreScan:    true,
	}
	tr, reason, _ := compactionSource(pre, ws)
	if reason == "" && len(tr.Session.Messages) > 0 {
		tail := tr.Session.Messages
		if len(tail) > 24 {
			tail = tail[len(tail)-24:]
		}
		var out []model.Message
		for _, m := range tail {
			if (m.Role == "user" || m.Role == "assistant") && strings.TrimSpace(m.Text) != "" {
				out = append(out, model.Message{Role: m.Role, Text: m.Text})
			}
		}
		return out
	}
	var out []model.Message
	if input.TranscriptPath != "" {
		out = append(out, parseGenericTranscriptTail(input.TranscriptPath)...)
	}
	if len(input.Messages) > 0 {
		out = append(out, parseGenericHookMessages(input.Messages)...)
	}
	return out
}

// indexedTranscriptPath is the file the index read harness's session id from,
// or "" when the index has no such session or the file is no longer one of
// that harness's transcripts. It reads the manifest, never the store.
func indexedTranscriptPath(dir, harness, id string) string {
	if harness == "" || id == "" {
		return ""
	}
	meta, ok := index.MetaForKey(dir, model.SessionKey(harness, id))
	if !ok || meta.Path == "" || sources.CompactionTranscriptHarness(meta.Path) != harness {
		return ""
	}
	if info, err := os.Stat(meta.Path); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return meta.Path
}

func parseGenericTranscriptTail(path string) []model.Message {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		return nil
	}
	const maxTail = 256 << 10
	offset := int64(0)
	if fi.Size() > maxTail {
		offset = fi.Size() - maxTail
	}
	if offset > 0 {
		if _, seekErr := f.Seek(offset, io.SeekStart); seekErr != nil {
			return nil
		}
	}
	b, err := io.ReadAll(io.LimitReader(f, maxTail))
	if err != nil {
		return nil
	}
	var out []model.Message
	for line := range bytes.SplitSeq(b, []byte{'\n'}) {
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}
		var row struct {
			Type    string         `json:"type"`
			Role    string         `json:"role"`
			Content hookPromptText `json:"content"`
			Text    string         `json:"text"`
			Message struct {
				Role    string         `json:"role"`
				Content hookPromptText `json:"content"`
				Text    string         `json:"text"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &row) != nil {
			continue
		}
		role := firstNonEmpty(row.Message.Role, row.Role, row.Type)
		if role != "user" && role != "assistant" {
			continue
		}
		txt := firstNonEmpty(
			strings.TrimSpace(string(row.Message.Content)),
			strings.TrimSpace(row.Message.Text),
			strings.TrimSpace(string(row.Content)),
			strings.TrimSpace(row.Text),
		)
		if txt != "" {
			out = append(out, model.Message{Role: role, Text: txt})
		}
	}
	if len(out) > 24 {
		out = out[len(out)-24:]
	}
	return out
}

func parseGenericHookMessages(raw json.RawMessage) []model.Message {
	var rows []struct {
		Role    string         `json:"role"`
		Content hookPromptText `json:"content"`
		Text    string         `json:"text"`
	}
	if json.Unmarshal(raw, &rows) != nil {
		return nil
	}
	var out []model.Message
	for _, r := range rows {
		if r.Role != "user" && r.Role != "assistant" {
			continue
		}
		txt := strings.TrimSpace(string(r.Content))
		if txt == "" {
			txt = strings.TrimSpace(r.Text)
		}
		if txt != "" {
			out = append(out, model.Message{Role: r.Role, Text: txt})
		}
	}
	if len(out) > 24 {
		out = out[len(out)-24:]
	}
	return out
}

func pinExtractedLiveRule(dir, cwd, sessionID, ruleText string, extraSyms ...string) {
	if liveRulesDisabled() {
		return
	}
	ruleText = strings.TrimSpace(ruleText)
	if ruleText == "" {
		return
	}
	paths, syms := extractLiveRulePathsAndSymbols(cwd, ruleText)
	if len(paths) == 0 && len(syms) == 0 {
		return
	}
	seenSym := map[string]bool{}
	for _, s := range syms {
		seenSym[strings.ToLower(s)] = true
	}
	for _, s := range extraSyms {
		s = strings.TrimSpace(s)
		low := strings.ToLower(s)
		if len(s) >= 3 && !seenSym[low] && !isCommonKeyword(low) && len(syms) < 12 {
			seenSym[low] = true
			syms = append(syms, s)
		}
	}
	from := "live-session"
	if strings.TrimSpace(sessionID) != "" {
		from = strings.TrimSpace(sessionID)
	}
	entry := sources.RepoEntry{
		ID:    sources.RepoEntryID("rule", ruleText),
		Kind:  "rule",
		Text:  ruleText,
		Files: paths,
		Date:  time.Now().UTC().Format("2006-01-02"),
		From:  from,
	}
	effDir := dir
	if effDir == "" {
		effDir = index.DefaultDir()
	}
	if effDir != "" {
		appendLiveRuleWithRepo(filepath.Join(effDir, "live_rules.jsonl"), entry, syms, liveRuleRepoKeyForPaths(cwd, paths))
	}
}

func syncAntigravitySessionRules(dir, cwd, conversationID string, steps []transcriptStep) {
	if liveRulesDisabled() {
		return
	}
	if dir != "" && conversationID != "" {
		st := loadCoordState(dir)
		if sess := st.Sessions[conversationID]; sess != nil && sess.ParentID != "" {
			return
		}
	}
	var msgs []model.Message
	var prevRules []model.ContextFact
	if conversationID != "" {
		for _, ws := range []string{cwd, sources.Home()} {
			if ws == "" {
				continue
			}
			if state, found, err := index.Compaction(dir, conversationID, compactionWorkspace(ws)); err == nil && found {
				prevRules = append(prevRules, state.Data.Rules...)
				if state.Data.Goal.Text != "" {
					msgs = append(msgs, model.Message{Role: "user", Text: state.Data.Goal.Text})
				}
				if state.Data.Objective.Text != "" {
					msgs = append(msgs, model.Message{Role: "user", Text: state.Data.Objective.Text})
				}
				break
			}
		}
	}
	for _, st := range slices.Backward(steps) {
		switch st.Type {
		case "PLANNER_RESPONSE":
			if strings.TrimSpace(st.Content) != "" {
				msgs = append(msgs, model.Message{Role: "assistant", Text: st.Content})
			}
		case "USER_INPUT":
			if q := userRequestText(st.Content); q != "" && !isSubagentOrProbePrompt(q) && !digest.IsAgentArtifact(q) {
				msgs = append(msgs, model.Message{Role: "user", Text: q})
			}
		}
	}
	if len(msgs) == 0 && len(prevRules) == 0 {
		return
	}
	rules := digest.ExtractStandingRules(model.Session{
		ID:       conversationID,
		Harness:  "antigravity",
		Messages: msgs,
	}, prevRules)
	for _, r := range rules {
		if isMalformedStandingRuleText(r.Text) || isSubagentOrProbePrompt(r.Text) {
			continue
		}
		ctxTerms := turnPairContextTerms(msgs, r.Text)
		pinExtractedLiveRule(dir, cwd, conversationID, r.Text, ctxTerms...)
	}
}

// turnPairContextTerms extracts the co-occurring content terms from the
// (assistant proposal, user refusal/rule) turn pair that produced ruleText, so
// future prompts mentioning the surrounding topic match even when the user's
// refusal did not repeat the assistant's technical vocabulary.
func turnPairContextTerms(msgs []model.Message, ruleText string) []string {
	body := ruleText
	var out []string
	if idx := strings.Index(ruleText, ": "); idx > 0 && strings.HasPrefix(ruleText, "Do not suggest ") {
		target := strings.TrimSpace(strings.TrimPrefix(ruleText[:idx], "Do not suggest "))
		appendTarget := func(v string) {
			out = append(out, v)
		}
		extractDoNotSuggestTarget(target, appendTarget, appendTarget)
		body = strings.TrimSpace(ruleText[idx+2:])
	}
	prevAssistant := ""
	for _, m := range msgs {
		if m.Role == "assistant" {
			prevAssistant = m.Text
			continue
		}
		if m.Role == "user" && body != "" && strings.Contains(m.Text, body) {
			_, backtickSyms := extractLiveRulePathsAndSymbols("", prevAssistant+" "+m.Text)
			out = append(out, backtickSyms...)
			return out
		}
	}
	return out
}

func isTechnicalRuleSymbol(tok string) bool {
	tok = strings.TrimSpace(tok)
	if len(tok) < 2 || strings.ContainsAny(tok, " \t\n") {
		return false
	}
	low := strings.ToLower(tok)
	if isCommonKeyword(low) {
		return false
	}
	return strings.HasPrefix(tok, "-") ||
		strings.ContainsAny(tok, "/._:") ||
		hasMixedCaseOrUnderscore(tok)
}

func isEphemeralRuleTarget(files []string, text, asked string) bool {
	isScratchPath := func(p string) bool {
		slash := filepath.ToSlash(strings.ToLower(strings.TrimSpace(p)))
		if slash == "" {
			return false
		}
		if strings.HasPrefix(slash, "/tmp/") || strings.HasPrefix(slash, "/private/tmp/") || strings.HasPrefix(slash, "/var/folders/") {
			return true
		}
		return sources.IsAgentScratchPath(p)
	}
	if len(files) > 0 {
		allScratch := true
		for _, f := range files {
			if strings.TrimSpace(f) != "" && !isScratchPath(f) {
				allScratch = false
				break
			}
		}
		if allScratch && !commandTouchesRepoEntryFiles(asked, files) {
			return true
		}
	}
	lowText := strings.ToLower(text)
	lowAsked := strings.ToLower(asked)
	if (strings.Contains(lowText, "/tmp/") || strings.Contains(lowText, "/private/tmp/")) &&
		!strings.Contains(lowAsked, "/tmp/") && !strings.Contains(lowAsked, "/private/tmp/") {
		return true
	}
	return false
}

// liveRuleDiscourseWords filters non-topical conversational acknowledgments that
// grammar stopwords do not cover, avoiding unanchored prevAssistant misfires.
var liveRuleDiscourseWords = map[string]bool{
	"okay": true, "sure": true, "fine": true, "good": true, "sounds": true,
	"keep": true, "going": true, "continue": true, "proceed": true,
	"please": true, "thanks": true, "thank": true, "step": true, "steps": true,
	"ahead": true,
	"понял": true, "продолжаем": true, "хорошо": true, "понятно": true,
	"ладно": true, "дальше": true,
}

func containsUnspacedScript(s string) bool {
	for _, r := range s {
		if cjkfold.Unspaced(r) {
			return true
		}
	}
	return false
}

func scriptTokenClass(r rune) int {
	if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
		return 0
	}
	switch {
	case unicode.In(r, unicode.Han):
		return 1
	case unicode.In(r, unicode.Katakana) || r == 'ー' || r == 'ｰ':
		return 2
	case unicode.In(r, unicode.Hiragana):
		return 3
	case unicode.In(r, unicode.Hangul):
		return 4
	case cjkfold.Unspaced(r):
		return 5
	default:
		return 6
	}
}

func ruleTopicWords(s string) []string {
	folded := cjkfold.String(s)
	var words []string
	seen := map[string]bool{}
	addTok := func(w string) {
		if w == "" || seen[w] {
			return
		}
		seen[w] = true
		words = append(words, w)
	}

	var cur []rune
	curClass := 0
	flush := func() {
		if len(cur) == 0 {
			return
		}
		cls := curClass
		raw := string(cur)
		cur = cur[:0]
		curClass = 0

		if cls == 6 {
			w := strings.ToLower(raw)
			if utf8.RuneCountInString(w) >= 3 && !query.IsStopWord(w) && !liveRuleDiscourseWords[w] {
				addTok(w)
			}
			return
		}
		if cls == 3 {
			return
		}
		rc := utf8.RuneCountInString(raw)
		if rc >= 2 && rc <= 8 && !query.CJKFunctionBigram(raw) {
			addTok(raw)
		}
		if cls == 1 && rc >= 3 {
			for _, bg := range cjkfold.Bigrams(raw) {
				if !query.CJKFunctionBigram(bg) {
					addTok(bg)
				}
			}
		}
	}

	for _, r := range folded {
		cls := scriptTokenClass(r)
		if cls == 0 {
			flush()
			continue
		}
		if cls != curClass && len(cur) > 0 {
			flush()
		}
		curClass = cls
		cur = append(cur, unicode.ToLower(r))
	}
	flush()
	for _, comp := range query.CJKTechnicalCompounds(folded) {
		addTok(comp)
	}
	return words
}

func rulePromptSharesTopic(asked, text string, symbols, files []string) bool {
	aWords := ruleTopicWords(asked)
	if len(aWords) == 0 {
		return false
	}
	targetWords := ruleTopicWords(text + " " + strings.Join(symbols, " ") + " " + strings.Join(files, " "))
	if len(targetWords) == 0 {
		return false
	}
	tSet := make(map[string]bool, len(targetWords))
	for _, w := range targetWords {
		tSet[w] = true
	}
	for _, aw := range aWords {
		if tSet[aw] {
			return true
		}
		if !containsUnspacedScript(aw) {
			ar := []rune(aw)
			if len(ar) >= 5 {
				pfx := string(ar[:5])
				for _, tw := range targetWords {
					if strings.HasPrefix(tw, pfx) {
						return true
					}
				}
			}
		}
	}
	return false
}

func liveRuleStorePaths(dir string) []string {
	effDir := dir
	if effDir == "" {
		effDir = index.DefaultDir()
	}
	if effDir == "" {
		return nil
	}
	return []string{filepath.Join(effDir, "live_rules.jsonl")}
}

func formatStandingRuleLine(e sources.RepoEntry) string {
	prov := ""
	if from := strings.TrimSpace(e.From); from != "" && !strings.HasPrefix(from, "deja:") {
		prov = " (deja:" + shortID(from) + ")"
	}
	return "User standing rule (do not violate or re-suggest): " + search.SafeText(clipDecision(e.Text, 240)) + prov
}

func spawnFileMatchedLiveRulesBlock(dir, cwd, sessionID, text string) string {
	if liveRulesDisabled() || strings.TrimSpace(cwd) == "" || strings.TrimSpace(text) == "" {
		return ""
	}
	askedPaths, _ := extractLiveRulePathsAndSymbols(cwd, text)
	if len(askedPaths) == 0 {
		return ""
	}
	paths := liveRuleStorePaths(dir)
	repoKey := liveRuleRepoKeyForPaths(cwd, askedPaths)
	seenID := map[string]bool{}
	seenLine := map[string]bool{}
	var lines []string
	for _, p := range paths {
		for _, rec := range slices.Backward(readLiveRuleRecords(p)) {
			e := rec.RepoEntry
			if e.Text == "" || (e.ID != "" && seenID[e.ID]) || isMalformedStandingRuleText(e.Text) {
				continue
			}
			isSameSession := sessionID != "" && e.From == sessionID
			isSameRepo := repoKey != "" && rec.Repo != "" && sameLiveRuleRepo(rec.Repo, repoKey)
			if !isSameSession && !isSameRepo {
				continue
			}
			if e.ID != "" {
				seenID[e.ID] = true
			}
			if isEphemeralRuleTarget(e.Files, e.Text, text) {
				continue
			}
			if len(e.Files) == 0 || !commandTouchesRepoEntryFiles(text, e.Files) {
				continue
			}
			line := formatStandingRuleLine(e)
			if seenLine[line] {
				continue
			}
			seenLine[line] = true
			lines = append(lines, line)
			if len(lines) >= 2 {
				return strings.Join(lines, "\n")
			}
		}
	}
	return strings.Join(lines, "\n")
}

func sessionStandingRuleLine(dir, cwd, sessionID, asked string, seen map[string]bool, prevAssistant ...string) (string, string) {
	if liveRulesDisabled() {
		return "", ""
	}
	paths := liveRuleStorePaths(dir)
	askedPaths, _ := extractLiveRulePathsAndSymbols(cwd, asked)
	repoKey := liveRuleRepoKeyForPaths(cwd, askedPaths)
	prevAsst := ""
	if len(prevAssistant) > 0 {
		prevAsst = strings.TrimSpace(prevAssistant[0])
	}
	seenID := map[string]bool{}
	for _, p := range paths {
		for _, rec := range slices.Backward(readLiveRuleRecords(p)) {
			e := rec.RepoEntry
			if e.Text == "" || isMalformedStandingRuleText(e.Text) {
				continue
			}
			isSameSession := sessionID != "" && e.From == sessionID
			isSameRepo := repoKey != "" && rec.Repo != "" && sameLiveRuleRepo(rec.Repo, repoKey)
			if !isSameSession && !isSameRepo {
				continue
			}
			if seenID[e.ID] {
				continue
			}
			seenID[e.ID] = true
			if isEphemeralRuleTarget(e.Files, e.Text, asked) {
				continue
			}
			topicMatch := repoEntryMentionsCommand(asked, e.Text) ||
				commandTouchesRepoEntryFiles(asked, e.Files) ||
				mentionsAnySymbol(rec.Symbols, asked)
			if !topicMatch && len(askedPaths) == 0 && prevAsst != "" {
				// Only allow prevAssistant to bridge an unanchored follow-up when either:
				// (a) the prompt itself shares a topic stem with the rule, or
				// (b) it is an explicit "Do not suggest <X>" refusal whose target is mentioned in prevAssistant.
				if rulePromptSharesTopic(asked, e.Text, rec.Symbols, e.Files) || strings.HasPrefix(e.Text, "Do not suggest ") {
					topicMatch = repoEntryMentionsCommand(prevAsst, e.Text) ||
						mentionsAnySymbol(rec.Symbols, prevAsst)
				}
			}
			if !topicMatch && isSameSession && len(e.Files) == 0 && len(askedPaths) == 0 && strings.HasPrefix(e.Text, "Do not suggest ") {
				topicMatch = standingRuleTopicOverlap(e.Text, rec.Symbols, asked)
			}
			if !topicMatch {
				continue
			}
			tok := "srule:" + shortHash(e.Text+"|"+asked)
			if seen != nil && seen[tok] {
				continue
			}
			return formatStandingRuleLine(e), tok
		}
	}
	return "", ""
}

var (
	compactTopicMarkers = []string{
		"compact", "context", "token", "quota", "budget", "limit", "compaction",
		"компакт", "контекст", "токен", "лимит", "квот", "эконом",
		"上下文", "压缩", "圧縮", "额度", "トークン", "コンテキスト", "節約", "コンパクト",
	}
	standingTopicStopword = map[string]bool{
		"the": true, "and": true, "for": true, "that": true, "this": true,
		"with": true, "from": true, "not": true, "suggest": true, "have": true,
		"will": true, "what": true, "how": true, "why": true, "going": true,
		"down": true, "into": true, "over": true, "under": true, "back": true,
		"just": true, "only": true, "also": true, "very": true, "even": true,
		"more": true, "most": true, "than": true, "then": true, "when": true,
		"where": true, "here": true, "there": true, "some": true, "such": true,
		"each": true, "been": true, "were": true, "your": true, "they": true,
		"them": true, "does": true,
		"как": true, "что": true, "это": true, "для": true, "или": true,
		"нет": true, "не": true, "надо": true, "буду": true, "нужно": true,
		"тут": true, "там": true, "уже": true, "еще": true, "ещё": true,
		"она": true, "они": true, "итак": true, "все": true, "всё": true,
		"давай": true, "дальше": true, "план": true, "есть": true, "быть": true,
	}
)

func standingRuleTopicOverlap(ruleText string, symbols []string, asked string) bool {
	rest := strings.TrimPrefix(ruleText, "Do not suggest ")
	subj, body, _ := strings.Cut(rest, ":")
	askedLow := strings.ToLower(asked)
	subjLow := strings.ToLower(strings.TrimSpace(subj))
	if subjLow != "" {
		if strings.Contains(askedLow, subjLow) {
			return true
		}
		if bare := strings.TrimLeft(subjLow, "/-"); len([]rune(bare)) >= 4 && strings.Contains(askedLow, bare) {
			return true
		}
	}
	if subjLow == "/compact" || strings.Contains(subjLow, "compact") {
		for _, m := range compactTopicMarkers {
			if strings.Contains(askedLow, m) {
				return true
			}
		}
	}
	ruleSrc := subj + " " + body + " " + strings.Join(symbols, " ")
	for _, cjkRun := range cjkTopicRuns(ruleSrc) {
		if strings.Contains(askedLow, cjkRun) {
			return true
		}
	}
	ruleWords := topicContentWords(ruleSrc)
	askedWords := topicContentWords(askedLow)
	if len(ruleWords) == 0 || len(askedWords) == 0 {
		return false
	}
	askedSet := make(map[string]bool, len(askedWords))
	for _, w := range askedWords {
		askedSet[w] = true
	}
	for _, rw := range ruleWords {
		rr := []rune(rw)
		if len(rr) < 4 {
			continue
		}
		if askedSet[rw] {
			return true
		}
		if len(rr) < 6 {
			continue
		}
		for _, aw := range askedWords {
			ar := []rune(aw)
			if len(ar) >= 6 && slices.Equal(rr[:5], ar[:5]) {
				return true
			}
		}
	}
	return false
}

func topicContentWords(s string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		w := strings.ToLower(cur.String())
		cur.Reset()
		if standingTopicStopword[w] {
			return
		}
		for _, r := range w {
			if unicode.IsLetter(r) {
				out = append(out, w)
				return
			}
		}
	}
	for _, r := range s {
		if (unicode.IsLetter(r) && !unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana)) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func cjkTopicRuns(s string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) >= 2 {
			out = append(out, string(cur))
		}
		cur = cur[:0]
	}
	for _, r := range strings.ToLower(s) {
		if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana) {
			cur = append(cur, r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

// isMalformedStandingRuleText reports whether a standing rule is empty,
// conversational refusal/hedging, or has a punctuation-only or non-actionable target.
func isMalformedStandingRuleText(text string) bool {
	s := strings.TrimSpace(text)
	if s == "" {
		return true
	}
	countLetters := func(v string) int {
		n := 0
		for _, r := range v {
			if unicode.IsLetter(r) {
				n++
			}
		}
		return n
	}
	low := strings.NewReplacer("\u2019", "'", "\u2018", "'").Replace(strings.ToLower(s))
	if isConversationalRefusalOrFiller(low) || digest.IsStandingRuleNoise(s) || digest.IsStandingRuleNoise(stripRulePrefix(s)) {
		return true
	}
	if rest, ok := strings.CutPrefix(s, "Do not suggest "); ok {
		subj, body, hasColon := strings.Cut(rest, ":")
		if hasColon && (countLetters(subj) < 2 || countLetters(body) < 2 || digest.IsBareRefusalBody(body) || isNonActionableRuleTarget(subj)) {
			return true
		}
		if !hasColon && (countLetters(rest) < 2 || isNonActionableRuleTarget(rest)) {
			return true
		}
	}
	for _, prefix := range []string{"do not suggest ", "do not use ", "do not ", "don't use ", "don't ", "never use ", "never ", "always use ", "always ", "avoid "} {
		if rest, ok := strings.CutPrefix(low, prefix); ok {
			return countLetters(rest) < 2 || isNonActionableDeicticAction(rest)
		}
	}
	return countLetters(s) < 3
}

func extractDoNotSuggestTarget(target string, addPath, addSym func(string)) {
	if isTechnicalRuleSymbol(target) {
		addSym(target)
		if bare := strings.TrimLeft(target, "-/"); len(bare) >= 2 && isTechnicalRuleSymbol(bare) {
			addSym(bare)
		}
		return
	}
	if !strings.Contains(target, " ") {
		return
	}
	for i, rawTok := range strings.Fields(target) {
		tok := strings.Trim(rawTok, "`'\".,;()[]{}")
		if tok == "" {
			continue
		}
		switch {
		case isCodeFilePath(tok):
			addPath(tok)
		case strings.HasPrefix(tok, "-"):
			if len(tok) >= 3 && isTechnicalRuleSymbol(tok) {
				addSym(tok)
			}
		case isTechnicalRuleSymbol(tok):
			addSym(tok)
		case i <= 1 && len(tok) >= 3 && !isCommonKeyword(strings.ToLower(tok)) && latinWord(tok):
			addSym(tok)
		}
	}
}

func isConversationalRefusalOrFiller(low string) bool {
	for _, p := range []string{
		"i can't ", "i cannot ", "i'm unable ", "i am unable ",
		"i'm sorry", "i am sorry", "sorry,", "sorry ",
		"apologies", "i apologize",
		"as an ai", "as a language model",
		"would you like ", "do you want me to ", "should i ", "let me know if ",
		"never mind", "nevermind",
		"no, don't", "no, do not", "no dont", "no do not",
	} {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	return false
}

func isNonActionableRuleTarget(subj string) bool {
	clean := strings.Trim(strings.ToLower(strings.TrimSpace(subj)), ".,:;!?\"'`")
	switch clean {
	case "that", "this", "it", "them", "those", "these", "something", "anything", "nothing", "everything", "someone", "anyone", "none", "again", "anymore":
		return true
	}
	return false
}

func isNonActionableDeicticAction(rest string) bool {
	clean := strings.Trim(strings.TrimSpace(rest), ".,:;!?\"'`")
	switch clean {
	case "that", "this", "it", "that again", "it again",
		"do that", "do that again", "do it", "do it again", "do this",
		"try that", "try that again", "try it",
		"repeat that", "say that", "write that",
		"mind", "mind that", "mind, cancel that":
		return true
	}
	return false
}

func extractLiveRulePathsAndSymbols(cwd, text string) ([]string, []string) {
	var paths, syms []string
	seenPath := map[string]bool{}
	seenSym := map[string]bool{}
	addPath := func(p string) {
		cp := filepath.ToSlash(filepath.Clean(strings.TrimSpace(p)))
		if cp != "" && cp != "." && !seenPath[cp] {
			seenPath[cp] = true
			paths = append(paths, cp)
		}
	}
	addSym := func(s string) {
		cs := strings.TrimSpace(s)
		if cs != "" && !seenSym[cs] {
			seenSym[cs] = true
			syms = append(syms, cs)
		}
	}
	if idx := strings.Index(text, ": "); idx > 0 && strings.HasPrefix(text, "Do not suggest ") {
		target := strings.TrimSpace(strings.TrimPrefix(text[:idx], "Do not suggest "))
		extractDoNotSuggestTarget(target, addPath, addSym)
	}

	// 1. Backtick extraction
	s := text
	for {
		_, rest, ok := strings.Cut(s, "`")
		if !ok {
			break
		}
		item, after, ok := strings.Cut(rest, "`")
		if !ok {
			break
		}
		s = after
		if isCodeFilePath(item) {
			addPath(item)
		} else if len(item) >= 2 && !strings.Contains(item, " ") &&
			((strings.HasPrefix(item, "/") && !strings.Contains(item[1:], "/")) || !strings.Contains(item, "/")) {
			addSym(item)
		}
	}

	// 2. Word tokens for file names or paths (splitting also on CJK script transitions).
	root := sources.RepoRoot(cwd)
	if root == "" {
		root = cwd
	}
	checkPathCand := func(raw string) {
		wClean := strings.Trim(raw, "`'\".,;()[]{}")
		if wClean == "" {
			return
		}
		if isCodeFilePath(wClean) {
			addPath(wClean)
			return
		}
		for _, base := range []string{cwd, root} {
			p := filepath.Join(base, wClean)
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				addPath(wClean)
				break
			}
		}
	}
	words := strings.FieldsFunc(text, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == ',' || r == ';' || r == ':' || r == '(' || r == ')'
	})
	for _, w := range words {
		checkPathCand(w)
	}
	// Also split unspaced script boundaries so CJK prompts around ASCII paths
	// (e.g. "检查pkg/auth/verifier.go里的超时") isolate the file path cleanly.
	var seg strings.Builder
	for _, r := range text {
		if unicode.IsSpace(r) || cjkfold.Unspaced(r) || strings.ContainsRune(",;()[]{}\"'`<>!?，。；：、（）「」『』【】", r) {
			if seg.Len() > 0 {
				checkPathCand(seg.String())
				seg.Reset()
			}
			continue
		}
		seg.WriteRune(r)
	}
	if seg.Len() > 0 {
		checkPathCand(seg.String())
	}
	return paths, syms
}

func isCodeFilePath(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" || strings.ContainsAny(p, " \t\r\n") {
		return false
	}
	low := strings.ToLower(p)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") ||
		strings.HasPrefix(low, "file://") || strings.Contains(p, "...") {
		return false
	}
	exts := []string{
		".go", ".ts", ".tsx", ".js", ".jsx", ".py", ".rs", ".json", ".jsonl",
		".yaml", ".yml", ".toml", ".md", ".sh", ".bash", ".zsh", ".c", ".h",
		".cc", ".cpp", ".hpp", ".html", ".css", ".scss", ".sql", ".proto",
		".mod", ".sum", ".lock", ".txt",
	}
	base := filepath.Base(low)
	for _, ext := range exts {
		if strings.HasSuffix(low, ext) && len(base) > len(ext) && !strings.HasSuffix(low, "."+ext) {
			return true
		}
	}
	switch base {
	case "makefile", "dockerfile", "jenkinsfile", "brewfile", "procfile", "justfile", "rakefile":
		return true
	}
	if !strings.Contains(p, "/") {
		return false
	}
	if strings.HasPrefix(p, "/") && !strings.Contains(p[1:], "/") {
		return false
	}
	return looksLikeStructuredRepoPath(p)
}

func looksLikeStructuredRepoPath(p string) bool {
	slash := filepath.ToSlash(p)
	if proseSlashPair[strings.ToLower(slash)] {
		return false
	}
	hasRelativePrefix := strings.HasPrefix(slash, "./") || strings.HasPrefix(slash, "../")
	hasAbsPrefix := strings.HasPrefix(slash, "/")
	trimmed := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(slash, "./"), "../"), "/")
	segs := strings.Split(trimmed, "/")
	if len(segs) < 2 {
		return false
	}
	allDigits := true
	hasIdentifierHint := false
	allShortAcronym := true
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
		segHasUpper, segHasLower, segHasDigit := false, false, false
		for _, r := range seg {
			if r > 127 {
				return false
			}
			switch {
			case r >= 'A' && r <= 'Z':
				segHasUpper = true
			case r >= 'a' && r <= 'z':
				segHasLower = true
			case r >= '0' && r <= '9':
				segHasDigit = true
			case r == '_' || r == '-' || r == '.':
				hasIdentifierHint = true
			default:
				return false
			}
		}
		if segHasLower || !segHasDigit {
			allDigits = false
		}
		if segHasLower && segHasUpper {
			hasIdentifierHint = true
		}
		if len(seg) > 5 || segHasLower {
			allShortAcronym = false
		}
	}
	if allDigits || allShortAcronym {
		return false
	}
	if hasRelativePrefix || hasAbsPrefix || hasIdentifierHint || len(segs) >= 3 {
		return true
	}
	return commonCodeDirRoots[strings.ToLower(segs[0])]
}

var proseSlashPair = map[string]bool{
	"yes/no": true, "true/false": true, "read/write": true, "and/or": true,
	"or/and": true, "on/off": true, "in/out": true, "before/after": true,
	"old/new": true, "src/dst": true, "min/max": true, "left/right": true,
	"top/bottom": true, "start/end": true, "up/down": true, "hooks/mcp": true,
	"cli/mcp": true, "mcp/cli": true,
}

var commonCodeDirRoots = map[string]bool{
	"cmd": true, "internal": true, "pkg": true, "src": true, "lib": true,
	"app": true, "apps": true, "api": true, "web": true, "docs": true,
	"doc": true, "scripts": true, "script": true, "test": true, "tests": true,
	"bin": true, "config": true, "configs": true, "deploy": true, "infra": true,
	"tools": true, "tool": true, "examples": true, "testdata": true, "assets": true,
	"ui": true, "server": true, "client": true, "core": true, "common": true,
	"shared": true, "utils": true, "util": true, "models": true, "model": true,
	"handlers": true, "services": true, "store": true, "stores": true,
}

var (
	activeDejaDirMu sync.RWMutex
	activeDejaDir   string
)

func setActiveDejaDir(dir string) {
	activeDejaDirMu.Lock()
	defer activeDejaDirMu.Unlock()
	activeDejaDir = dir
}

func getActiveDejaDir() string {
	activeDejaDirMu.RLock()
	defer activeDejaDirMu.RUnlock()
	return activeDejaDir
}

func inferRepoKind(text string) string {
	if _, ok := index.GiveUpLine(text); ok {
		return "rejected"
	}
	low := " " + strings.ToLower(strings.TrimSpace(stripQuotedAndCodeSpans(text))) + " "
	for _, kw := range []string{
		" rejected ", " reverted ", " dropped ", " abandoned ",
		" отказались ", " отбросили ", " откатили ", " не подошёл ", " не подошел ",
	} {
		if strings.Contains(low, kw) {
			return "rejected"
		}
	}
	for _, kw := range []string{
		" never ", " do not ", " don't ", " must not ", " cannot ", " can't ",
		" deadlock", " gotcha", " caveat", " breaks ", " fails when ", " fails if ",
		" никогда ", " нельзя ", " не надо ", " не запускать ", " ломает ", " падает при ",
	} {
		if strings.Contains(low, kw) {
			return "gotcha"
		}
	}
	return "decision"
}

func stripQuotedAndCodeSpans(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	n := len(s)
	for i := 0; i < n; {
		r, sz := utf8.DecodeRuneInString(s[i:])
		var closeSeq string
		switch r {
		case '`':
			closeSeq = "`"
		case '"':
			closeSeq = `"`
		case '«':
			closeSeq = "»"
		case '“':
			closeSeq = "”"
		}
		if closeSeq != "" {
			lineEnd := n
			if nl := strings.IndexByte(s[i+sz:], '\n'); nl >= 0 {
				lineEnd = i + sz + nl
			}
			if end := strings.Index(s[i+sz:lineEnd], closeSeq); end >= 0 && end <= 200 {
				b.WriteByte(' ')
				i = i + sz + end + len(closeSeq)
				continue
			}
		}
		b.WriteString(s[i : i+sz])
		i += sz
	}
	return b.String()
}

type liveRuleRecord struct {
	sources.RepoEntry
	Symbols []string
	Repo    string
}

func liveRuleRepoKey(cwd string) string {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return ""
	}
	root := strings.TrimSpace(sources.RepoRoot(cwd))
	if root == "" {
		if safeScanRoot(cwd) == "" {
			return ""
		}
		root = cwd
	}
	cleaned := filepath.Clean(root)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil && resolved != "" {
		return filepath.Clean(resolved)
	}
	return cleaned
}

func liveRuleRepoKeyForPaths(cwd string, paths []string) string {
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		var abs string
		switch {
		case filepath.IsAbs(p):
			abs = filepath.Clean(p)
		case cwd != "":
			abs = filepath.Clean(filepath.Join(cwd, filepath.FromSlash(p)))
		default:
			continue
		}
		if root := strings.TrimSpace(sources.RepoRoot(filepath.Dir(abs))); root != "" {
			return liveRuleRepoKey(root)
		}
	}
	return liveRuleRepoKey(cwd)
}

func sameLiveRuleRepo(a, b string) bool {
	a = strings.TrimSpace(a)
	b = strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if ca == cb {
		return true
	}
	if ra, err := filepath.EvalSymlinks(ca); err == nil && ra != "" {
		ca = filepath.Clean(ra)
	}
	if rb, err := filepath.EvalSymlinks(cb); err == nil && rb != "" {
		cb = filepath.Clean(rb)
	}
	return ca == cb
}

func readLiveRulesFile(p string) []sources.RepoEntry {
	recs := readLiveRuleRecords(p)
	out := make([]sources.RepoEntry, 0, len(recs))
	for _, r := range recs {
		out = append(out, r.RepoEntry)
	}
	return out
}

func readLiveRuleRecords(p string) []liveRuleRecord {
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var out []liveRuleRecord
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var r struct {
			ID      string   `json:"id"`
			Kind    string   `json:"kind"`
			Text    string   `json:"text"`
			Files   []string `json:"files"`
			Paths   []string `json:"paths"`
			Symbols []string `json:"symbols"`
			Date    string   `json:"date"`
			From    string   `json:"from"`
			Repo    string   `json:"repo"`
		}
		if json.Unmarshal(line, &r) != nil {
			continue
		}
		if r.Kind == "" {
			r.Kind = "rule"
		}
		if r.Text == "" {
			continue
		}
		files := r.Files
		if len(files) == 0 {
			files = r.Paths
		}
		var cleanSyms []string
		for _, s := range r.Symbols {
			s = strings.TrimSpace(s)
			if isTechnicalRuleSymbol(s) || (len(s) >= 3 && !isCommonKeyword(strings.ToLower(s)) && latinWord(s)) {
				cleanSyms = append(cleanSyms, s)
			}
		}
		if len(files) == 0 && len(cleanSyms) == 0 {
			continue
		}
		out = append(out, liveRuleRecord{
			RepoEntry: sources.RepoEntry{
				ID:    r.ID,
				Kind:  r.Kind,
				Text:  r.Text,
				Files: files,
				Date:  r.Date,
				From:  r.From,
			},
			Symbols: cleanSyms,
			Repo:    r.Repo,
		})
	}
	return dedupeLiveRuleRecords(out)
}

func dedupeLiveRuleRecords(in []liveRuleRecord) []liveRuleRecord {
	if len(in) <= 1 {
		return in
	}
	// Walk newest-to-oldest so the newest wording wins while preserving order.
	keptRev := make([]liveRuleRecord, 0, len(in))
	for _, cand := range slices.Backward(in) {
		dup := false
		for _, prev := range keptRev {
			if liveRuleDuplicate(cand, prev) {
				dup = true
				break
			}
		}
		if !dup {
			keptRev = append(keptRev, cand)
		}
	}
	out := make([]liveRuleRecord, len(keptRev))
	for i, r := range keptRev {
		out[len(keptRev)-1-i] = r
	}
	return out
}

func liveRuleDuplicate(a, b liveRuleRecord) bool {
	if (a.Repo == "") != (b.Repo == "") || (a.Repo != "" && !sameLiveRuleRepo(a.Repo, b.Repo)) {
		return false
	}
	if a.ID != "" && a.ID == b.ID {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(a.Text), strings.TrimSpace(b.Text)) {
		return true
	}
	ca := canonicalRuleText(a.Text)
	cb := canonicalRuleText(b.Text)
	if ca == "" || cb == "" {
		return false
	}
	if ca == cb {
		return true
	}
	if a.Kind != b.Kind || !liveRuleScopeOverlaps(a, b) {
		return false
	}
	tokA, negA := ruleIntentTokens(ca)
	tokB, negB := ruleIntentTokens(cb)
	if negA != negB || len(tokA) < 3 || len(tokB) < 3 {
		return false
	}
	inter := 0
	for t := range tokA {
		if tokB[t] {
			inter++
		}
	}
	union := len(tokA) + len(tokB) - inter
	if union == 0 {
		return false
	}
	if float64(inter)/float64(union) >= 0.75 {
		return true
	}
	return inter >= 4 && float64(inter)/float64(max(len(tokA), len(tokB))) >= 0.65
}

func liveRuleScopeOverlaps(a, b liveRuleRecord) bool {
	if len(a.Files) == 0 && len(b.Files) == 0 && len(a.Symbols) == 0 && len(b.Symbols) == 0 {
		return true
	}
	for _, fa := range a.Files {
		for _, fb := range b.Files {
			if strings.EqualFold(fa, fb) {
				return true
			}
		}
	}
	for _, sa := range a.Symbols {
		for _, sb := range b.Symbols {
			if strings.EqualFold(sa, sb) {
				return true
			}
		}
	}
	return len(a.Files) == 0 && len(b.Files) == 0
}

func canonicalRuleText(text string) string {
	s := strings.TrimSpace(text)
	for {
		trimmed := strings.TrimLeft(s, "-*+• \t")
		if trimmed == s {
			break
		}
		s = trimmed
	}
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := true
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '/' || r == '.' {
			b.WriteRune(r)
			lastSpace = false
		} else if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func ruleIntentTokens(canonical string) (map[string]bool, bool) {
	tokens := map[string]bool{}
	hasNeg := false
	for tok := range strings.FieldsSeq(canonical) {
		tok = strings.Trim(tok, "._-/")
		if tok == "" {
			continue
		}
		switch tok {
		case "not", "never", "avoid", "dont", "don't", "mustn't", "не", "нельзя", "никогда", "запрещено":
			hasNeg = true
			tokens[tok] = true
			continue
		case "a", "an", "the", "to", "in", "for", "of", "on", "is", "are", "be", "with", "use", "using", "do", "always", "please", "и", "в", "на", "по", "для":
			continue
		}
		if utf8.RuneCountInString(tok) >= 2 {
			tokens[tok] = true
		}
	}
	return tokens, hasNeg
}

func appendLiveRule(targetPath string, entry sources.RepoEntry, syms []string) {
	appendLiveRuleWithRepo(targetPath, entry, syms, "")
}

func appendLiveRuleWithRepo(targetPath string, entry sources.RepoEntry, syms []string, repo string) {
	if targetPath == "" || entry.Text == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return
	}
	incoming := liveRuleRecord{RepoEntry: entry, Symbols: syms, Repo: repo}
	existing := readLiveRuleRecords(targetPath)
	var kept []liveRuleRecord
	for _, e := range existing {
		if !liveRuleDuplicate(e, incoming) {
			kept = append(kept, e)
		}
	}
	kept = append(kept, incoming)
	const maxRulesPerScope = 5
	bySession := make(map[string]int)
	byRepo := make(map[string]int)
	var capped []liveRuleRecord
	for _, e := range slices.Backward(kept) {
		if e.From != "" && bySession[e.From] >= maxRulesPerScope {
			continue
		}
		if e.Repo != "" && byRepo[e.Repo] >= maxRulesPerScope {
			continue
		}
		if e.From != "" {
			bySession[e.From]++
		}
		if e.Repo != "" {
			byRepo[e.Repo]++
		}
		capped = append(capped, e)
		if len(capped) >= 20 {
			break
		}
	}
	slices.Reverse(capped)
	kept = capped
	var b bytes.Buffer
	for _, e := range kept {
		data := struct {
			ID      string   `json:"id"`
			Kind    string   `json:"kind"`
			Text    string   `json:"text"`
			Files   []string `json:"files,omitempty"`
			Symbols []string `json:"symbols,omitempty"`
			Date    string   `json:"date"`
			From    string   `json:"from,omitempty"`
			Repo    string   `json:"repo,omitempty"`
		}{
			ID:      e.ID,
			Kind:    e.Kind,
			Text:    e.Text,
			Files:   e.Files,
			Symbols: e.Symbols,
			Date:    e.Date,
			From:    e.From,
			Repo:    e.Repo,
		}
		raw, err := json.Marshal(data)
		if err == nil {
			b.Write(raw)
			b.WriteByte('\n')
		}
	}
	perm := os.FileMode(0o644)
	if atomicfile.SharedGroup(targetPath) {
		perm = 0o660
	}
	_ = atomicfile.Write(targetPath, b.Bytes(), perm)
}
