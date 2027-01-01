package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/hookengine"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/utf8cut"
)

const (
	midSessionRefreshBytes       = 256 << 10
	midSessionRefreshTools       = 90
	midSessionRefreshFailStreak  = 3
	midSessionThrashThreshold    = 4
	midSessionMaxRules           = 3
	midSessionRefreshMaxBytes    = 768
	midSessionItemMaxRunes       = 120
	midSessionThrashItemMaxRunes = 110
	midSessionTailProbeBytes     = 512 << 10
	midSessionRecentGoalBytes    = 48 << 10
)

func currentCoordFailStreak(dir, sessionID, cwd string) int {
	if dir == "" {
		return 0
	}
	key := coordStreakStampKey(sessionID, cwd)
	if key == "" {
		return 0
	}
	return hookengine.NewCoordStore(dir).FailStreak(coordNow(), key)
}

func midSessionWorkspaceAllowed(pol policy.Policy, cwd, transcriptPath string) (string, bool) {
	rawWS := strings.TrimSpace(hookCWD(cwd))
	if rawWS != "" {
		rawWS = filepath.Clean(rawWS)
		if rawWS == "." {
			rawWS = ""
		}
	}
	ws := compactionWorkspace(cwd)
	if ws == "" && rawWS == "" {
		return "", false
	}
	if ws != "" && (!pol.Allows(policy.ActivationAuto, ws) || pol.Ignored(transcriptPath, ws)) {
		return "", false
	}
	if rawWS != "" && rawWS != ws && (!pol.Allows(policy.ActivationAuto, rawWS) || pol.Ignored(transcriptPath, rawWS)) {
		return "", false
	}
	if ws == "" {
		ws = rawWS
	}
	return ws, true
}

func stripRulePrefix(s string) string {
	s = strings.TrimSpace(s)
	for {
		lower := strings.ToLower(s)
		switch {
		case strings.HasPrefix(lower, "- rule:"):
			s = strings.TrimSpace(s[len("- rule:"):])
		case strings.HasPrefix(lower, "rule:"):
			s = strings.TrimSpace(s[len("rule:"):])
		default:
			return s
		}
	}
}

func midSessionRulesToken(rules []string) string {
	if len(rules) == 0 {
		return ""
	}
	norm := make([]string, 0, len(rules))
	for _, r := range rules {
		if t := strings.ToLower(strings.Join(strings.Fields(stripRulePrefix(r)), " ")); t != "" {
			norm = append(norm, t)
		}
	}
	if len(norm) == 0 {
		return ""
	}
	slices.Sort(norm)
	return "midrefresh:rules:" + shortHash(strings.Join(norm, "\n"))
}

func midSessionBodyToken(goal string, rules []string) string {
	g := strings.ToLower(strings.Join(strings.Fields(goal), " "))
	var parts []string
	if g != "" {
		parts = append(parts, "g:"+g)
	}
	for _, r := range rules {
		if t := strings.ToLower(strings.Join(strings.Fields(stripRulePrefix(r)), " ")); t != "" {
			parts = append(parts, "r:"+t)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "midrefresh:body:" + shortHash(strings.Join(parts, "\n"))
}

func midSessionFailBodyToken(goal string, rules []string) string {
	g := strings.ToLower(strings.Join(strings.Fields(goal), " "))
	var parts []string
	if g != "" {
		parts = append(parts, "g:"+g)
	}
	for _, r := range rules {
		if t := strings.ToLower(strings.Join(strings.Fields(stripRulePrefix(r)), " ")); t != "" {
			parts = append(parts, "r:"+t)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "midrefresh:failbody:" + shortHash(strings.Join(parts, "\n"))
}

func midSessionCompactionSeenTokens(data model.CompactionContext) []string {
	goal, rules := midSessionContextGoalAndRules(data)
	var toks []string
	if rt := midSessionRulesToken(rules); rt != "" {
		toks = append(toks, rt)
	}
	if bt := midSessionBodyToken(goal, rules); bt != "" {
		toks = append(toks, bt)
	}
	return toks
}

func maybeMidSessionRefresh(dir, cwd, sessionID, transcriptPath string, failStreak int) (string, string) {
	return maybeMidSessionRefreshForPrompt(dir, cwd, sessionID, transcriptPath, failStreak, "")
}

func maybeMidSessionRefreshForPrompt(dir, cwd, sessionID, transcriptPath string, failStreak int, currentPrompt string) (string, string) {
	out, toks := maybeMidSessionRefreshTokensForPrompt(dir, cwd, sessionID, transcriptPath, failStreak, currentPrompt)
	if out == "" || len(toks) == 0 {
		return "", ""
	}
	return out, toks[0]
}

func normalizeMidSessionText(s string) string {
	s = strings.TrimSpace(digest.StripHarnessBlocks(s))
	s = strings.TrimRight(s, "….")
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func isMidSessionPromptEcho(goal, currentPrompt string) bool {
	g := normalizeMidSessionText(goal)
	p := normalizeMidSessionText(currentPrompt)
	if g == "" || p == "" {
		return false
	}
	if g == p {
		return true
	}
	if min(len([]rune(g)), len([]rune(p))) >= 24 && (strings.HasPrefix(p, g) || strings.HasPrefix(g, p)) {
		return true
	}
	return false
}

func isGoalInRecentTranscriptTail(transcriptPath, goal string, maxBytes int64) bool {
	transcriptPath = strings.TrimSpace(transcriptPath)
	if transcriptPath == "" || maxBytes <= 0 {
		return false
	}
	g := normalizeMidSessionText(goal)
	if g == "" {
		return false
	}
	gRunes := []rune(g)
	prefix := ""
	if len(gRunes) >= 24 {
		prefix = string(gRunes[:24])
	}
	f, err := os.Open(transcriptPath)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil || fi.IsDir() || fi.Size() <= 0 {
		return false
	}
	readLen := min(fi.Size(), maxBytes)
	if fi.Size() > readLen {
		if _, serr := f.Seek(fi.Size()-readLen, io.SeekStart); serr != nil {
			return false
		}
	}
	buf, err := io.ReadAll(io.LimitReader(f, readLen))
	if err != nil || len(buf) == 0 {
		return false
	}
	lines := bytes.Split(buf, []byte("\n"))
	if fi.Size() > readLen && len(lines) > 1 {
		lines = lines[1:]
	}
	for _, line := range lines {
		if len(line) == 0 {
			continue
		}
		if !bytes.Contains(line, []byte(`"user"`)) && !bytes.Contains(line, []byte(`"USER"`)) && !bytes.Contains(line, []byte(`USER_EXPLICIT`)) && !bytes.Contains(line, []byte(`USER_INPUT`)) {
			continue
		}
		norm := strings.NewReplacer(`\n`, " ", `\r`, " ", `\t`, " ", `\"`, " ").Replace(string(line))
		norm = strings.ToLower(strings.Join(strings.Fields(norm), " "))
		if strings.Contains(norm, g) || (prefix != "" && strings.Contains(norm, prefix)) {
			return true
		}
	}
	return false
}

func maybeMidSessionRefreshTokensForPrompt(dir, cwd, sessionID, transcriptPath string, failStreak int, currentPrompt string) (string, []string) {
	sessionID = strings.TrimSpace(sessionID)
	if dir == "" || sessionID == "" || recallIsOff() || liveRulesDisabled() {
		return "", nil
	}
	pol := policy.Load()
	if _, ok := midSessionWorkspaceAllowed(pol, cwd, transcriptPath); !ok {
		return "", nil
	}
	bucket := midSessionRefreshBucket(transcriptPath, failStreak)
	if bucket == "" {
		return "", nil
	}
	seen := loadSeen(dir).injected(sessionID)
	if seen[bucket] {
		return "", nil
	}
	rules := activeMidSessionRules(dir, cwd, sessionID)
	goal, fallbackRules := activeMidSessionGoalAndRules(dir, cwd, sessionID, transcriptPath)
	if len(rules) < midSessionMaxRules && len(fallbackRules) > 0 {
		rules = mergeMidSessionRules(midSessionMaxRules, rules, fallbackRules)
	}
	if isMidSessionPromptEcho(goal, currentPrompt) {
		if len(rules) == 0 {
			return "", nil
		}
		goal = ""
	}
	if failStreak < midSessionRefreshFailStreak && len(rules) == 0 && goal != "" && isGoalInRecentTranscriptTail(transcriptPath, goal, midSessionRecentGoalBytes) {
		return "", nil
	}
	if len(rules) == 0 && goal == "" {
		return "", nil
	}
	bodyTok := midSessionBodyToken(goal, rules)
	rulesTok := midSessionRulesToken(rules)
	failBodyTok := midSessionFailBodyToken(goal, rules)
	failRulesTok := "midrefresh:failgoal:" + shortHash(goal)
	if len(rules) > 0 {
		failRulesTok = "midrefresh:failrules:" + shortHash(strings.Join(rules, "\n"))
	}
	if failStreak < midSessionRefreshFailStreak {
		if bodyTok != "" && seen[bodyTok] {
			return "", nil
		}
		if rulesTok != "" && seen[rulesTok] {
			return "", nil
		}
	} else if (failBodyTok != "" && seen[failBodyTok]) || (failRulesTok != "" && seen[failRulesTok]) {
		return "", nil
	}
	header := "Active constraints refresh:"
	if failStreak >= midSessionRefreshFailStreak {
		header = fmt.Sprintf("Active constraints refresh (fail streak %d):", failStreak)
	}
	var lines []string
	lines = append(lines, header)
	if goal != "" {
		lines = append(lines, "- Goal: "+utf8cut.WordsEllipsis(goal, midSessionItemMaxRunes, "…"))
	}
	for _, r := range rules {
		lines = append(lines, "- Rule: "+utf8cut.WordsEllipsis(stripRulePrefix(r), midSessionItemMaxRunes, "…"))
	}
	if len(lines) == 1 {
		return "", nil
	}
	out := fitMidSessionRefresh(lines, midSessionRefreshMaxBytes)
	if out == "" {
		return "", nil
	}
	toks := []string{bucket}
	if failStreak < midSessionRefreshFailStreak {
		if bodyTok != "" {
			toks = append(toks, bodyTok)
		}
		if rulesTok != "" {
			toks = append(toks, rulesTok)
		}
	} else {
		if failBodyTok != "" {
			toks = append(toks, failBodyTok)
		}
		if failRulesTok != "" {
			toks = append(toks, failRulesTok)
		}
	}
	return out, toks
}

func isAgentScratchOrBrainPath(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return true
	}
	if sources.IsAgentScratchPath(raw) {
		return true
	}
	slashed := strings.ToLower(filepath.ToSlash(filepath.Clean(raw)))
	padded := "/" + strings.TrimPrefix(slashed, "/")
	if !strings.HasSuffix(padded, "/") {
		padded += "/"
	}
	return strings.Contains(padded, "/.gemini/") || strings.Contains(padded, "/antigravity-cli/brain/") || strings.Contains(padded, "/scratch/")
}

func isThrashExcludedPath(cwd, raw string) bool {
	if isAgentScratchOrBrainPath(raw) {
		return true
	}
	clean := filepath.Clean(strings.TrimSpace(raw))
	if !filepath.IsAbs(clean) {
		slashed := path.Clean(strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/"))
		if slashed == "/tmp" || strings.HasPrefix(slashed, "/tmp/") || slashed == "/private/tmp" || strings.HasPrefix(slashed, "/private/tmp/") {
			cwdTrim := strings.TrimSpace(cwd)
			if cwdTrim == "" {
				return true
			}
			cwdSlash := path.Clean(strings.ReplaceAll(cwdTrim, "\\", "/"))
			return cwdSlash != slashed && !strings.HasPrefix(slashed, strings.TrimSuffix(cwdSlash, "/")+"/")
		}
		return false
	}
	evalExistingAncestors := func(rawPath string) string {
		cur := filepath.Clean(rawPath)
		var tail []string
		for {
			if resolved, err := filepath.EvalSymlinks(cur); err == nil {
				for _, seg := range slices.Backward(tail) {
					resolved = filepath.Join(resolved, seg)
				}
				return resolved
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				return filepath.Clean(rawPath)
			}
			tail = append(tail, filepath.Base(cur))
			cur = parent
		}
	}
	isUnder := func(path, root string) bool {
		if path == "" || root == "" {
			return false
		}
		r := evalExistingAncestors(root)
		p := evalExistingAncestors(path)
		rel, err := filepath.Rel(r, p)
		return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	for _, tmpRoot := range []string{"/tmp", "/private/tmp", os.TempDir()} {
		if tmpRoot == "" {
			continue
		}
		if isUnder(clean, tmpRoot) && (cwd == "" || !isUnder(clean, cwd)) {
			return true
		}
	}
	return false
}

func midSessionThrashLine(dir, sessionID, cwd, transcriptPath, displayPath string, count int) string {
	if count < midSessionThrashThreshold || strings.TrimSpace(displayPath) == "" || isThrashExcludedPath(cwd, displayPath) || recallIsOff() || liveRulesDisabled() {
		return ""
	}
	pol := policy.Load()
	if _, ok := midSessionWorkspaceAllowed(pol, cwd, transcriptPath); !ok {
		return ""
	}
	rules := activeMidSessionRules(dir, cwd, sessionID)
	goal, fallbackRules := activeMidSessionGoalAndRules(dir, cwd, sessionID, transcriptPath)
	if len(rules) < midSessionMaxRules && len(fallbackRules) > 0 {
		rules = mergeMidSessionRules(midSessionMaxRules, rules, fallbackRules)
	}
	lines := []string{
		fmt.Sprintf("Active constraints refresh (repeated edits (%dx) on %s — re-check constraints before patching again):", count, displayPath),
	}
	if goal != "" {
		lines = append(lines, "- Goal: "+utf8cut.WordsEllipsis(goal, midSessionThrashItemMaxRunes, "…"))
	}
	for _, r := range rules {
		lines = append(lines, "- Rule: "+utf8cut.WordsEllipsis(stripRulePrefix(r), midSessionThrashItemMaxRunes, "…"))
	}
	return fitMidSessionRefresh(lines, midSessionRefreshMaxBytes)
}

func midSessionRefreshBucket(transcriptPath string, failStreak int) string {
	if failStreak >= midSessionRefreshFailStreak {
		return fmt.Sprintf("midrefresh:fail:%d", failStreak/midSessionRefreshFailStreak)
	}
	transcriptPath = strings.TrimSpace(transcriptPath)
	if transcriptPath == "" {
		return ""
	}
	fi, err := os.Stat(transcriptPath)
	if err != nil || fi.IsDir() || fi.Size() <= 0 {
		return ""
	}
	if fi.Size() >= midSessionRefreshBytes {
		return fmt.Sprintf("midrefresh:sz:%d", fi.Size()/midSessionRefreshBytes)
	}
	if calls := countTranscriptToolCalls(transcriptPath, fi.Size()); calls >= midSessionRefreshTools {
		return fmt.Sprintf("midrefresh:tc:%d", calls/midSessionRefreshTools)
	}
	return ""
}

func countTranscriptToolCalls(path string, size int64) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer func() { _ = f.Close() }()
	readLen := min(size, midSessionTailProbeBytes)
	if size > readLen {
		if _, seekErr := f.Seek(size-readLen, io.SeekStart); seekErr != nil {
			return 0
		}
	}
	buf, err := io.ReadAll(io.LimitReader(f, readLen))
	if err != nil {
		return 0
	}
	return bytes.Count(buf, []byte(`"tool_calls"`)) + bytes.Count(buf, []byte(`"tool_use"`))
}

func activeMidSessionRules(dir, cwd, sessionID string) []string {
	pol := policy.Load()
	repoKey := liveRuleRepoKey(cwd)
	var out []string
	seen := map[string]bool{}
	for _, p := range liveRuleStorePaths(dir) {
		for _, rec := range slices.Backward(readLiveRuleRecords(p)) {
			text := stripRulePrefix(rec.Text)
			if text == "" || isMalformedStandingRuleText(text) {
				continue
			}
			if rec.Repo != "" {
				if _, ok := midSessionWorkspaceAllowed(pol, rec.Repo, ""); !ok {
					continue
				}
			}
			sameSession := sessionID != "" && rec.From == sessionID
			sameRepo := repoKey != "" && rec.Repo != "" && sameLiveRuleRepo(rec.Repo, repoKey)
			if !sameSession && !sameRepo {
				continue
			}
			norm := strings.ToLower(strings.Join(strings.Fields(text), " "))
			if seen[norm] {
				continue
			}
			seen[norm] = true
			out = append(out, strings.Join(strings.Fields(text), " "))
			if len(out) >= midSessionMaxRules {
				return out
			}
		}
	}
	return out
}

func lookupMidSessionCompaction(dir, cwd, ws, sessionID string) (string, []string, bool) {
	pol := policy.Load()
	ledger := loadSeen(dir)
	failed := ledger.injected(compactionFailureKey(sessionID))
	for _, candidateWS := range []string{ws, cwd} {
		if candidateWS != "" && pol.Allows(policy.ActivationAuto, candidateWS) {
			state, found, err := index.Compaction(dir, sessionID, candidateWS)
			if err == nil && found &&
				!pol.Ignored(state.TranscriptPath, state.Workspace) &&
				(state.Project == "" || policyAllowsProject(pol, policy.ActivationAuto, state.Project)) &&
				!failed[compactionUnavailableToken(state.Workspace)] &&
				!failed[compactionUnavailableToken(candidateWS)] {
				goal, rules := midSessionContextGoalAndRules(state.Data)
				if (!state.CapturedAt.IsZero() && time.Since(state.CapturedAt) > 6*time.Hour) ||
					(state.Revision > 1 && strings.TrimSpace(state.Data.Objective.Text) == "") {
					goal = ""
				}
				if goal != "" || len(rules) > 0 {
					return goal, rules, true
				}
			}
		}
		if candidateWS == cwd {
			break
		}
	}
	return "", nil, false
}

func activeMidSessionGoalAndRules(dir, cwd, sessionID, transcriptPath string) (string, []string) {
	pol := policy.Load()
	ws, ok := midSessionWorkspaceAllowed(pol, cwd, transcriptPath)
	if !ok {
		return "", nil
	}
	liveGoal, liveRules := readLiveMidSessionGoalAndRules(pol, ws, sessionID, transcriptPath)
	compGoal, compRules, _ := lookupMidSessionCompaction(dir, cwd, ws, sessionID)
	goal := liveGoal
	if goal == "" {
		goal = compGoal
	}
	return goal, mergeMidSessionRules(midSessionMaxRules, liveRules, compRules)
}

func readLiveMidSessionGoalAndRules(pol policy.Policy, ws, sessionID, transcriptPath string) (string, []string) {
	transcriptPath = strings.TrimSpace(transcriptPath)
	if transcriptPath == "" || pol.Ignored(transcriptPath, ws) {
		return "", nil
	}
	if msgs, ok := sources.ReadLiveTranscriptTailMessages("", transcriptPath, sessionID); ok && len(msgs) > 0 {
		tailSess := sources.ParseSwitched(model.Session{
			ID:       sessionID,
			Messages: msgs,
		})
		ctx := digest.ExtractCompactionContext(tailSess, digest.ExtractOptions{
			Workspace: ws,
		})
		return midSessionContextGoalAndRules(ctx)
	}
	if fi, err := os.Stat(transcriptPath); err != nil || fi.IsDir() || fi.Size() > midSessionTailProbeBytes {
		return "", nil
	}
	tr, trErr := sources.ReadCompactionTranscript(transcriptPath, sessionID)
	if trErr != nil || len(tr.Session.Messages) == 0 {
		return "", nil
	}
	if tr.Workspace == "" || compactionWorkspace(tr.Workspace) != ws {
		return "", nil
	}
	if tr.Session.Project != "" && !policyAllowsProject(pol, policy.ActivationAuto, tr.Session.Project) {
		return "", nil
	}
	tr.Session = sources.ParseSwitched(tr.Session)
	ctx := digest.ExtractCompactionContext(tr.Session, digest.ExtractOptions{
		Workspace:        ws,
		SkipHeadMessages: tr.SkipHeadMessages,
	})
	return midSessionContextGoalAndRules(ctx)
}

func mergeMidSessionRules(limit int, groups ...[]string) []string {
	if limit <= 0 {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, group := range groups {
		for _, r := range group {
			norm := strings.Join(strings.Fields(stripRulePrefix(r)), " ")
			if norm == "" || isMalformedStandingRuleText(norm) {
				continue
			}
			key := strings.ToLower(norm)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, norm)
			if len(out) >= limit {
				return out
			}
		}
	}
	return out
}

func midSessionContextGoalAndRules(ctx model.CompactionContext) (string, []string) {
	goal := strings.TrimSpace(ctx.Objective.Text)
	if goal == "" {
		goal = strings.TrimSpace(ctx.Goal.Text)
	}
	var rules []string
	for _, r := range ctx.Rules {
		if norm := strings.Join(strings.Fields(stripRulePrefix(r.Text)), " "); norm != "" && !isMalformedStandingRuleText(norm) {
			rules = append(rules, norm)
			if len(rules) >= midSessionMaxRules {
				break
			}
		}
	}
	return strings.Join(strings.Fields(goal), " "), rules
}

func fitMidSessionRefresh(lines []string, limit int) string {
	if len(lines) == 0 || limit <= 0 {
		return ""
	}
	var kept []string
	used := 0
	for _, line := range lines {
		need := len(line)
		if len(kept) > 0 {
			need++
		}
		if used+need > limit {
			if len(kept) == 0 {
				if cut := utf8cut.BytesEllipsis(line, limit, "…"); cut != "" {
					return cut
				}
				return utf8cut.Bytes(line, limit)
			}
			break
		}
		kept = append(kept, line)
		used += need
	}
	return strings.Join(kept, "\n")
}
