package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/hookengine"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/redact"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/usage"
)

const (
	branchContinuityMaxBytes = 380
	branchContinuityMaxAge   = 72 * time.Hour
	branchCandidateScanLimit = 6
	branchTailMessages       = 150
)

var bareContinuationPrefixes = map[string]bool{
	"ok": true, "okay": true, "please": true, "pls": true, "yes": true, "yeah": true, "alright": true,
	"lets": true, "let's": true,
	"ну": true, "ок": true, "окей": true, "да": true, "ага": true, "давай": true, "давайте": true, "пожалуйста": true,
}

var bareContinuationPhrases = map[string]bool{
	"continue": true, "continue working": true, "continue work": true, "continue this": true,
	"resume": true, "resume working": true, "resume work": true, "resume this": true,
	"carry on": true, "go on": true, "go ahead": true, "keep going": true, "move on": true,
	"proceed": true, "next": true, "next step": true,
	"pick up": true, "pick up where we left off": true, "where we left off": true,
	"what next": true, "what is next": true, "whats next": true, "what's next": true,
	"продолжай": true, "продолжи": true, "продолжим": true, "продолжить": true,
	"продолжай работу": true, "продолжим работу": true, "продолжить работу": true,
	"продолжай дальше": true, "продолжай с того места": true, "с того места": true,
	"дальше": true, "что дальше": true, "погнали": true, "погнали дальше": true,
	"поехали": true, "поехали дальше": true, "пошли дальше": true,
	"идем дальше": true, "идём дальше": true, "давай дальше": true, "давай продолжим": true,
	"подхвати": true, "подхватывай": true, "подхватить": true,
}

// currentFeatureBranch resolves the active non-trunk git branch name for cwd
// using pure Go HEAD inspection, returning empty on trunk or detached HEAD.
func currentFeatureBranch(cwd string) string {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return ""
	}
	_, gitDir := resolveCoordGitWorktree(cwd)
	if gitDir == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return ""
	}
	head := strings.TrimSpace(string(raw))
	const refPrefix = "ref: refs/heads/"
	if !strings.HasPrefix(head, refPrefix) {
		return ""
	}
	branch := strings.TrimSpace(strings.TrimPrefix(head, refPrefix))
	if branch == "" || isTrunkBranch(branch) {
		return ""
	}
	return branch
}

func isTrunkBranch(branch string) bool {
	switch strings.ToLower(strings.TrimSpace(branch)) {
	case "", "main", "master", "develop", "trunk", "head":
		return true
	default:
		return false
	}
}

func isBareContinuationPrompt(asked string) bool {
	asked = strings.TrimSpace(asked)
	if asked == "" || len(asked) > 80 {
		return false
	}
	if strings.ContainsAny(asked, "/\\`_=\n\r\t") {
		return false
	}
	for _, r := range asked {
		if unicode.IsDigit(r) {
			return false
		}
	}
	rawWords := strings.Fields(strings.ToLower(asked))
	if len(rawWords) == 0 || len(rawWords) > 7 {
		return false
	}
	words := make([]string, 0, len(rawWords))
	for _, w := range rawWords {
		w = strings.Trim(w, ".,!?;:…—–-\"'()[]{}")
		if w != "" {
			words = append(words, w)
		}
	}
	if len(words) == 0 {
		return false
	}
	for len(words) > 1 && bareContinuationPrefixes[words[0]] {
		if bareContinuationPhrases[strings.Join(words, " ")] {
			return true
		}
		words = words[1:]
	}
	return bareContinuationPhrases[strings.Join(words, " ")]
}

func sessionReceivedStartDigest(dir, sessionID string) bool {
	sessionID = strings.TrimSpace(sessionID)
	if dir == "" || sessionID == "" {
		return false
	}
	if sessionHadDigest(dir, sessionID) {
		return true
	}
	return len(alreadyInjected(dir, sessionStartKeyPrefix+sessionID)) > 0
}

func loadBranchContinuityCandidates(dir, cwd string) []model.Session {
	candidates := hookProjectCandidates(dir, cwd)
	if dir == "" || len(candidates) == 0 {
		return nil
	}
	recent, err := index.RecentProjectsUnderTail(dir, candidates, cwd, branchCandidateScanLimit+4, branchTailMessages)
	if err != nil || len(recent) == 0 {
		return nil
	}
	return recent
}

func resolveBranchRepoRoots(cwd string) (wtRoot, mainRoot string) {
	wt, gd := resolveCoordGitWorktree(cwd)
	wtRoot = strings.TrimRight(filepath.ToSlash(wt), "/")
	if gd == "" {
		return wtRoot, wtRoot
	}
	if data, err := os.ReadFile(filepath.Join(gd, "commondir")); err == nil {
		if rel := strings.TrimSpace(string(data)); rel != "" {
			if commonDir := coordCanonicalPath(gd, rel); commonDir != "" && strings.EqualFold(filepath.Base(commonDir), ".git") {
				mainRoot = strings.TrimRight(filepath.ToSlash(filepath.Dir(commonDir)), "/")
			}
		}
	}
	if mainRoot == "" {
		if strings.EqualFold(filepath.Base(gd), ".git") {
			mainRoot = strings.TrimRight(filepath.ToSlash(filepath.Dir(gd)), "/")
		} else {
			mainRoot = wtRoot
		}
	}
	return wtRoot, mainRoot
}

func branchProjectBaseNames(cwd, wtRoot, mainRoot string) []string {
	var out []string
	seen := make(map[string]bool)
	addBase := func(raw string) {
		raw = strings.TrimSpace(filepath.ToSlash(raw))
		if raw == "" {
			return
		}
		base := filepath.Base(raw)
		if base == "" || base == "." || base == "/" {
			return
		}
		low := strings.ToLower(base)
		if !seen[low] {
			seen[low] = true
			out = append(out, base)
		}
	}
	for _, c := range digest.ProjectNameCandidates(cwd) {
		addBase(c)
	}
	addBase(wtRoot)
	addBase(mainRoot)
	return out
}

func isExternalStateOrTempPath(slashPath string) bool {
	if slashPath == "" {
		return false
	}
	if sources.IsAgentScratchPath(slashPath) {
		return true
	}
	low := strings.ToLower(slashPath)
	for _, prefix := range []string{"/tmp/", "/private/tmp/", "/var/folders/", "/private/var/folders/"} {
		if strings.HasPrefix(low, prefix) {
			return true
		}
	}
	for _, seg := range []string{
		"/.local/", "/.cache/", "/agent-jobs/", "/appdata/local/temp/",
		"/.gemini/", "/.claude/", "/.codex/", "/.cursor/", "/.aider",
	} {
		if strings.Contains(low, seg) {
			return true
		}
	}
	return strings.HasSuffix(low, ".log") || strings.HasSuffix(low, ".output")
}

func isWindowsDrivePath(p string) bool {
	if len(p) < 3 {
		return false
	}
	c := p[0]
	return ((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) && p[1] == ':' && (p[2] == '/' || p[2] == '\\')
}

func validBranchRelPath(rel string) bool {
	rel = strings.TrimPrefix(strings.TrimSpace(rel), "./")
	if rel == "" || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || strings.Contains(rel, "/../") {
		return false
	}
	if strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "~") || strings.Contains(rel, "://") || isWindowsDrivePath(rel) || strings.Contains(rel, "\\") {
		return false
	}
	if filepath.IsAbs(filepath.FromSlash(rel)) {
		return false
	}
	low := strings.ToLower(rel)
	if low == ".git" || strings.HasPrefix(low, ".git/") || strings.Contains(low, "/.git/") {
		return false
	}
	if strings.HasPrefix(low, "node_modules/") || strings.Contains(low, "/node_modules/") {
		return false
	}
	if strings.HasPrefix(low, "tmp/") || isExternalStateOrTempPath("/"+rel) {
		return false
	}
	return strings.Contains(rel, "/") || strings.Contains(rel, ".")
}

func stripRepoRootPrefix(slashPath, wtRoot, mainRoot string) (string, bool) {
	if slashPath == "" {
		return "", false
	}
	for _, root := range []string{wtRoot, mainRoot} {
		if root == "" {
			continue
		}
		prefix := root + "/"
		if rel, ok := strings.CutPrefix(slashPath, prefix); ok && validBranchRelPath(rel) {
			return rel, true
		}
	}
	return "", false
}

func cleanBranchRepoFile(rawPath, wtRoot, mainRoot string, projBases []string) string {
	p := strings.TrimRight(strings.Trim(strings.TrimSpace(rawPath), "\"'`"), ",;:)")
	if p == "" || strings.Contains(p, "://") {
		return ""
	}
	pSlash := strings.ReplaceAll(p, "\\", "/")
	rawSlash := filepath.ToSlash(filepath.Clean(filepath.FromSlash(pSlash)))
	if rawSlash == "" || rawSlash == "." {
		return ""
	}
	var canonSlash string
	if filepath.IsAbs(filepath.FromSlash(p)) {
		if c := coordCanonicalPath("", p); c != "" {
			canonSlash = filepath.ToSlash(c)
		}
	}
	// Strip worktree/main root prefix BEFORE filtering .gemini / /var/folders so
	// repo files inside scratch worktrees or t.TempDir test repos remain valid.
	if rel, ok := stripRepoRootPrefix(canonSlash, wtRoot, mainRoot); ok {
		return rel
	}
	if rel, ok := stripRepoRootPrefix(rawSlash, wtRoot, mainRoot); ok {
		return rel
	}
	if isExternalStateOrTempPath(rawSlash) || (canonSlash != "" && isExternalStateOrTempPath(canonSlash)) {
		return ""
	}

	if filepath.IsAbs(filepath.FromSlash(p)) || isWindowsDrivePath(rawSlash) || strings.HasPrefix(rawSlash, "/") || strings.HasPrefix(rawSlash, "~") {
		collapsed := filepath.ToSlash(sources.CollapseWorktreePath(rawSlash))
		if rel, ok := stripRepoRootPrefix(collapsed, wtRoot, mainRoot); ok {
			return rel
		}
		if isExternalStateOrTempPath(collapsed) {
			return ""
		}
		low := strings.ToLower(collapsed)
		bestIdx := -1
		bestNeedleLen := 0
		for _, base := range projBases {
			needle := "/" + strings.ToLower(base) + "/"
			if idx := strings.LastIndex(low, needle); idx >= 0 && idx > bestIdx {
				bestIdx = idx
				bestNeedleLen = len(needle)
			}
		}
		if bestIdx >= 0 {
			rel := collapsed[bestIdx+bestNeedleLen:]
			if validBranchRelPath(rel) {
				return rel
			}
		}
		return ""
	}

	rel := strings.TrimPrefix(rawSlash, "./")
	if strings.HasPrefix(strings.ToLower(rel), "tmp/") {
		return ""
	}
	if sep := strings.IndexByte(rel, '/'); sep > 0 {
		firstSeg := rel[:sep]
		rest := rel[sep+1:]
		for _, base := range projBases {
			if strings.EqualFold(firstSeg, base) {
				if wtRoot == "" {
					rel = rest
				} else if _, statErr := os.Stat(filepath.Join(filepath.FromSlash(wtRoot), filepath.FromSlash(rel))); statErr != nil {
					rel = rest
				}
				break
			}
		}
	}
	if validBranchRelPath(rel) {
		return rel
	}
	return ""
}

func branchRepoFilesWithRoots(s model.Session, resumeFiles []string, wtRoot, mainRoot string, projBases []string) []string {
	var out []string
	seen := make(map[string]bool, 4)
	addRaw := func(raw string) {
		if len(out) >= 3 {
			return
		}
		rel := cleanBranchRepoFile(raw, wtRoot, mainRoot, projBases)
		if rel == "" || seen[rel] {
			return
		}
		seen[rel] = true
		out = append(out, rel)
	}
	addTokens := func(text string) {
		for tok := range strings.FieldsSeq(text) {
			if len(out) >= 3 {
				return
			}
			addRaw(tok)
		}
	}

	for i := len(s.Messages) - 1; i >= 0 && len(out) < 3; i-- {
		m := s.Messages[i]
		if m.Role != sources.RoleEdit && m.Role != sources.RoleWrote {
			continue
		}
		line := strings.TrimSpace(m.Text)
		if nl := strings.IndexByte(line, '\n'); nl >= 0 {
			line = line[:nl]
		}
		addTokens(line)
	}
	for _, f := range resumeFiles {
		if len(out) >= 3 {
			break
		}
		addRaw(f)
	}
	for i := len(s.Messages) - 1; i >= 0 && len(out) < 3; i-- {
		m := s.Messages[i]
		if m.Role != sources.RoleFiles {
			continue
		}
		addTokens(m.Text)
	}
	for i := len(s.Touched) - 1; i >= 0 && len(out) < 3; i-- {
		addRaw(s.Touched[i])
	}
	if len(out) == 0 {
		return nil
	}
	return safePaths(out)
}

func sessionBranchAffinity(s model.Session, branch string) (matches, conflicts bool) {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return false, false
	}
	hasBranchMeta := false
	for _, m := range s.Messages {
		if mb := strings.TrimSpace(m.Branch); mb != "" {
			hasBranchMeta = true
			if strings.EqualFold(mb, branch) {
				matches = true
			}
		}
	}
	if matches {
		return true, false
	}
	if hasBranchMeta {
		return false, true
	}
	if len(branch) >= 4 {
		lowBranch := strings.ToLower(branch)
		for _, m := range s.Messages {
			if strings.Contains(strings.ToLower(m.Text), lowBranch) {
				return true, false
			}
		}
	}
	return false, false
}

func selectBranchContinuityFromSessions(cwd string, recent []model.Session, excludeIDs ...string) (model.Session, digest.Resume, bool) {
	return selectBranchContinuityForBranch(cwd, "", recent, excludeIDs...)
}

func selectBranchContinuityForBranch(cwd, branch string, recent []model.Session, excludeIDs ...string) (model.Session, digest.Resume, bool) {
	if len(recent) == 0 {
		return model.Session{}, digest.Resume{}, false
	}
	excluded := make(map[string]bool, len(excludeIDs))
	for _, id := range excludeIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		excluded[id] = true
		if short := digest.Short(id); short != "" {
			excluded[short] = true
		}
	}
	wtRoot, mainRoot := resolveBranchRepoRoots(cwd)
	projBases := branchProjectBaseNames(cwd, wtRoot, mainRoot)
	pol := policy.Load()
	cutoff := time.Now().Add(-branchContinuityMaxAge)
	var matchFallback, neutralBest, fallback *model.Session
	var matchFallbackResume, neutralBestResume, fallbackResume digest.Resume
	checked := 0
	for _, s := range recent {
		if s.ID == "" || excluded[s.ID] || excluded[digest.Short(s.ID)] {
			continue
		}
		if s.Updated.IsZero() || s.Updated.Before(cutoff) {
			continue
		}
		if !isHandoverSession(s) || strings.HasPrefix(s.ID, model.RepoOriginPrefix) {
			continue
		}
		if pol.Ignored(s.Path, s.Project) || !pol.Allows(policy.ActivationAuto, s.Project) || !pol.AllowsClientProject(activeClientForPolicy(), s.Project) {
			continue
		}
		matches, conflicts := sessionBranchAffinity(s, branch)
		if conflicts {
			continue
		}
		r := digest.ResumeFrom(s, index.LooksLikeError)
		r.Files = branchRepoFilesWithRoots(s, r.Files, wtRoot, mainRoot, projBases)
		if wipFacts(r) >= 2 {
			if branch == "" || matches {
				return s, r, true
			}
			if neutralBest == nil {
				copyS := s
				neutralBest = &copyS
				neutralBestResume = r
			}
		} else if !r.Empty() {
			if matches && matchFallback == nil {
				copyS := s
				matchFallback = &copyS
				matchFallbackResume = r
			} else if fallback == nil {
				copyS := s
				fallback = &copyS
				fallbackResume = r
			}
		}
		checked++
		if checked >= branchCandidateScanLimit {
			break
		}
	}
	if matchFallback != nil {
		return *matchFallback, matchFallbackResume, true
	}
	if neutralBest != nil {
		return *neutralBest, neutralBestResume, true
	}
	if fallback != nil {
		return *fallback, fallbackResume, true
	}
	return model.Session{}, digest.Resume{}, false
}

func selectBranchContinuitySession(dir, cwd string, excludeIDs ...string) (model.Session, digest.Resume, bool) {
	return selectBranchContinuityForBranch(cwd, currentFeatureBranch(cwd), loadBranchContinuityCandidates(dir, cwd), excludeIDs...)
}

func safeBranchLine(l string) string {
	redacted, _ := redact.Text(l)
	return safeWIPLine(stripBidiAndInvisible(redacted))
}

func branchAgeLabel(s model.Session) string {
	if s.Updated.IsZero() {
		return "unknown age"
	}
	return humanAge(time.Since(s.Updated))
}

func formatBranchContinuityBlock(cwd, branch string, recent []model.Session, excludeIDs ...string) string {
	if branch == "" {
		return ""
	}
	src, r, ok := selectBranchContinuityForBranch(cwd, branch, recent, excludeIDs...)
	if !ok {
		return ""
	}
	displayBranch := clipUTF8Bytes(branch, 72)
	if len(displayBranch) < len(branch) {
		displayBranch += "..."
	}
	hdr := fmt.Sprintf("branch continuity [%s] (%s, %s) (deja:%s)", displayBranch, src.Harness, branchAgeLabel(src), digest.Short(src.ID))

	var details []string
	if dec := safeBranchLine(r.Decision); dec != "" {
		details = append(details, "- state: "+dec)
	}
	if files := r.Files; len(files) > 0 {
		if len(files) > 3 {
			files = files[:3]
		}
		details = append(details, "- files: "+strings.Join(files, ", "))
	}
	if cmd := safeBranchLine(r.Command); cmd != "" {
		status := "ok"
		if r.Failed {
			status = "failed"
		}
		details = append(details, fmt.Sprintf("- last cmd (%s): %s", status, cmd))
	}
	if len(details) == 0 {
		if ask := safeBranchLine(r.Asked); ask != "" {
			details = append(details, "- ask: "+ask)
		}
	}
	if len(details) == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString(clipUTF8Bytes(hdr, branchContinuityMaxBytes))
	added := 0
	for _, line := range details {
		remain := branchContinuityMaxBytes - b.Len() - 1
		if remain < 24 && added > 0 {
			break
		}
		if remain <= 0 {
			break
		}
		if len(line) > remain {
			if remain >= 20 {
				line = clipUTF8Bytes(line, remain-3) + "..."
			} else {
				line = clipUTF8Bytes(line, remain)
			}
		}
		if line == "" {
			break
		}
		b.WriteByte('\n')
		b.WriteString(line)
		added++
	}
	if added == 0 {
		return ""
	}
	return b.String()
}

func joinBranchAndRadar(text, bb, rb string) string {
	if bb != "" {
		if text == "" {
			text = bb
		} else {
			text = strings.TrimRight(text, "\n") + "\n\n" + bb
		}
		if rb != "" {
			return strings.TrimRight(text, "\n") + "\n\n" + rb
		}
		return strings.TrimRight(text, "\n") + "\n"
	}
	if rb != "" {
		return joinBlocks(text, rb)
	}
	return text
}

func emitBranchContinuationHandoff(dir string, input promptHookInput, asked, cwd string, plain bool, stdout io.Writer) bool {
	if dir == "" || !isBareContinuationPrompt(asked) {
		return false
	}
	if isSpawnedReader(input.SessionID) || !firstPromptOf(dir, input.SessionID) {
		return false
	}
	if sessionReceivedStartDigest(dir, input.SessionID) {
		return false
	}
	branch := currentFeatureBranch(cwd)
	if branch == "" {
		return false
	}
	self := askerLineageForHarness(dir, input.SessionID, input.TranscriptPath, input.Harness, input.ParentSessionID)
	exclude := make([]string, 0, len(self)+1)
	if input.SessionID != "" {
		exclude = append(exclude, input.SessionID)
	}
	for id := range self {
		exclude = append(exclude, id)
	}
	src, _, found := selectBranchContinuitySession(dir, cwd, exclude...)
	if !found {
		return false
	}
	key := "handoff:" + src.ID
	if alreadyInjected(dir, input.SessionID)[hookseenKey(key)] {
		return false
	}
	if full, ok, err := sessionForPromptHandoff(dir, src); err == nil && ok {
		src = full
	}
	age := branchAgeLabel(src)
	body := "deja: continuing branch " + branch + " from " + src.Harness + " session " + digest.Short(src.ID) +
		" (" + age + "); its state, packaged so this session can continue it:\n\n" +
		handoffPrompt(digest.Handoff(src, handoffPromptBudget))
	if input.SessionID != "" && key != "" && !hookengine.NewLedger(dir).ClaimOnce(input.SessionID, hookseenKey(key)) {
		return false
	}
	usage.RecordDigestFrom(dir, usage.KindHandoff, frameRecall(body), input.SessionID, 1,
		rawSize([]model.Session{src}), nil, sessionProjects([]model.Session{src}), sessionIDs([]model.Session{src}))
	receipt := fitNote(fmt.Sprintf("deja — branch %s handed off %s session %s (%s)", branch, src.Harness, digest.Short(src.ID), age))
	emitHandoffResponse(stdout, plain, body, receipt)
	return true
}

func hookGateFor(cwd string) string {
	g := hookGate()
	if b := currentFeatureBranch(cwd); b != "" {
		g += "|branch=" + b
	}
	return g
}
