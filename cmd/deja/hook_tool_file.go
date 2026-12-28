package main

import (
	"fmt"
	"os"
	stdpath "path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/hookengine"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/prompt"
	"github.com/vshulcz/deja-vu/internal/redact"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/utf8cut"
)

func fileHookLineOutsideWithEdit(dir, cwd, path, editText string, self func(index.SessionMeta, string) bool) string {
	return fileHookLineOutsideWithMode(dir, cwd, path, editText, false, self)
}

func fileHookLineOutsideWithMode(dir, cwd, path, editText string, readOnly bool, self func(index.SessionMeta, string) bool) string {
	if sources.IsAgentScratchPath(filepath.ToSlash(path)) {
		return ""
	}
	// FileSessions matches on the file's basename, so without scoping "main.go"
	// or "README.md" collects every project's file of that name — the line then
	// claims a history this file does not have and points `deja blame` at a
	// pile of other repos. Count only sessions in the project being worked in,
	// unless the stored path is the exact one (which cannot collide). Asked
	// for only when a session needs them: the names list the repository's
	// worktrees, which is a subprocess on every edit.
	projects := sync.OnceValue(func() []string {
		return resolveFileHookProjectNames(dir, cwd, path)
	})
	// A hook that fires unasked is the auto activation, so a session the trust
	// policy withholds must not even be counted here.
	pol := policy.Load()
	filter := newMetaFilter(pol, policy.ActivationAuto)
	var sessions int
	var last time.Time
	var inScope []index.SessionMeta
	if planIndexReady(dir) {
		for _, meta := range index.FileSessions(dir, path) {
			if !filter.allow(meta) {
				continue
			}
			if !fileMetaInScope(meta, path, nil) && !fileMetaInScope(meta, path, projects()) {
				continue
			}
			if !fileMetaMatchesRepoSubpath(meta, cwd, path) {
				continue
			}
			if self != nil && self(meta, path) {
				continue
			}
			sessions++
			inScope = append(inScope, meta)
			if meta.Updated.After(last) {
				last = meta.Updated
			}
		}
	}
	name := search.SafePath(baseName(path))
	editSymbols, fileSymbols := fileHookSymbols(cwd, path, editText)
	allSymbols := append(slices.Clone(editSymbols), fileSymbols...)
	changedSyms := changedDeclarationSymbols(cwd, path, editText)
	sigCallers := crossFileCallersLine(cwd, path, changedSyms)
	testSyms := append(slices.Clone(editSymbols), changedSyms...)
	if len(testSyms) == 0 && strings.TrimSpace(editText) != "" {
		testSyms = fileSymbols
	}
	siblingRan := siblingTestLineFor(cwd, path, testSyms)
	var personalDec string
	if !isTestFilePath(path) {
		personalDec = personalNoteDecisionForFile(path, allSymbols, projects, pol)
	}
	if sessions < toolHookMinFileSessionsWithDecision {
		var cold string
		if !isTestFilePath(path) {
			if personalDec != "" {
				cold = name + standingLabel + personalDec
			} else if planIndexReady(dir) {
				if rev, _ := fileReversalLineForWithTime(dir, cwd, path, editSymbols, fileSymbols, inScope, projects, pol, self); rev != "" {
					cold = name + revertedLabel + rev
				}
			}
		}
		tails := []string{teamFileHookTail(dir, cwd, path), sigCallers}
		if !readOnly || cold != "" || sigCallers != "" {
			tails = append(tails, siblingRan)
		}
		for _, tail := range tails {
			if tail == "" {
				continue
			}
			if cold == "" {
				cold = truncateToolLine(name+tail, toolHookMaxBytes)
			} else if len(cold)+len(tail) <= toolHookMaxBytes {
				cold += tail
			}
		}
		return cold
	}
	when := ""
	if !last.IsZero() {
		when = ", last " + last.Local().Format("2006-01-02")
	}
	// The line-safe form: the name lands inside the hook's own sentence, and a
	// newline in it would end that sentence and start one that reads as deja
	// speaking to the agent (#1863).
	head := fmt.Sprintf("%s has been worked on in %s%s", name, toolSessionCount(sessions), when)
	// The line speaks only when what it carries is about this file: a decision
	// that names it, or a command two sessions here ran on it. Read from a month
	// of real Claude Code sessions, 114 file lines and not one the agent acted
	// on: no recall or blame that followed from one, no reply that used it. 56
	// of them were the same accepted note about the repository description,
	// reached through one long session that touched every file; the
	// session-start block already carries that note as a standing decision.
	// 37 were the closing sentence of
	// the newest session ("last session on it ended") and 8 the bare `deja
	// blame` pointer, which the A/B behind this hook already found changed
	// nothing. What the same A/B found an agent reuses is the decision about the
	// file, so that is what is left.
	var dec string
	if personalDec != "" {
		dec = standingLabel + personalDec
	} else {
		dec = selectFileHookDecisionClause(dir, cwd, path, editSymbols, fileSymbols, allSymbols, inScope, projects, pol, self, nil)
	}
	co := fileHookCoChangeLineIn(cwd, path, inScope)
	if sigCallers != "" {
		if co == "" {
			co = sigCallers
		} else if len(co)+len(sigCallers) <= 140 {
			co += sigCallers
		}
	}
	ran := fileHookRanLineFor(dir, path, inScope)
	if ran == "" && (!readOnly || dec != "" || co != "") {
		ran = siblingRan
	}
	out := assembleFileHookLine(head, dec, co, ran)
	if (strings.HasPrefix(dec, breakageLabel) || strings.HasPrefix(dec, revertedLabel)) &&
		len(out)+len(recurringRuleHint) <= toolHookMaxBytes &&
		countFileBreakageReversalSessions(dir, cwd, path, inScope) >= 3 {
		out += recurringRuleHint
	}
	if teamTail := teamFileHookTail(dir, cwd, path); teamTail != "" {
		if out == "" {
			out = truncateToolLine(name+teamTail, toolHookMaxBytes)
		} else if len(out)+len(teamTail) <= toolHookMaxBytes {
			out += teamTail
		}
	}
	return out
}

const maxFileHookMemoEntries = 512

var (
	fileHookProjMemoMu sync.Mutex
	fileHookProjMemo   = map[string][]string{}
)

func clearFileHookProjMemo() {
	fileHookProjMemoMu.Lock()
	clear(fileHookProjMemo)
	fileHookProjMemoMu.Unlock()
	clearUntouchedGiveUpMemos()
}

func fileStatStamp(path string) string {
	if path == "" {
		return ""
	}
	fi, err := os.Stat(path)
	if err != nil {
		return "missing"
	}
	return strconv.FormatInt(fi.Size(), 10) + ":" + strconv.FormatInt(fi.ModTime().UnixNano(), 10)
}

func resolveFileHookProjectNames(dir, cwd, path string) []string {
	if !filepath.IsAbs(path) || cwd == "" {
		names, _ := computeFileHookProjectNames(dir, cwd, path)
		return names
	}
	cleanPath := filepath.Clean(path)
	cleanCwd := filepath.Clean(cwd)
	if cleanPath == cleanCwd {
		names, _ := computeFileHookProjectNames(dir, cwd, path)
		return names
	}
	key := sources.Home() + "\x00" + cwd + "\x00" + filepath.Dir(cleanPath) + "\x00" + fileStatStamp(filepath.Join(cwd, ".git"))
	fileHookProjMemoMu.Lock()
	if cached, ok := fileHookProjMemo[key]; ok {
		out := slices.Clone(cached)
		fileHookProjMemoMu.Unlock()
		return out
	}
	fileHookProjMemoMu.Unlock()

	names, cacheable := computeFileHookProjectNames(dir, cwd, path)
	if cacheable {
		fileHookProjMemoMu.Lock()
		if len(fileHookProjMemo) >= maxFileHookMemoEntries {
			clear(fileHookProjMemo)
		}
		fileHookProjMemo[key] = slices.Clone(names)
		fileHookProjMemoMu.Unlock()
	}
	return names
}

func computeFileHookProjectNames(dir, cwd, path string) ([]string, bool) {
	var fileRepoRoot string
	if filepath.IsAbs(path) {
		fileRepoRoot = sources.RepoRoot(filepath.Dir(filepath.Clean(path)))
	}
	if fileRepoRoot != "" {
		names := hookProjectCandidates(dir, fileRepoRoot)
		return names, len(names) > 0
	}
	names := hookProjectCandidates(dir, cwd)
	if filepath.IsAbs(path) && cwd != "" && safeScanRoot(cwd) != "" {
		names = appendSubdirProjectCandidates(names, filepath.Clean(cwd), filepath.Clean(path), fileRepoRoot)
	}
	if len(names) == 0 {
		if plain := sources.PlainProjectName(cwd); plain != "" {
			names = append(names, plain)
		}
		if path != "" {
			for _, cand := range commandProjectCandidatesIn(dir, "", path) {
				if !slices.Contains(names, cand) {
					names = append(names, cand)
				}
			}
			return names, false
		}
		return names, len(names) > 0
	}
	return names, true
}

func appendSubdirProjectCandidates(names []string, cleanCwd, cleanPath, fileRepoRoot string) []string {
	if !strings.HasPrefix(cleanPath, cleanCwd+string(filepath.Separator)) {
		return names
	}
	dirPath := filepath.Dir(cleanPath)
	for _, cand := range digest.ProjectNameCandidates(dirPath) {
		if !slices.Contains(names, cand) {
			names = append(names, cand)
		}
	}
	for cur := dirPath; strings.HasPrefix(cur, cleanCwd+string(filepath.Separator)); cur = filepath.Dir(cur) {
		if fileRepoRoot != "" && !strings.HasPrefix(cur, fileRepoRoot+string(filepath.Separator)) && cur != fileRepoRoot {
			break
		}
		base := filepath.Base(cur)
		parent := filepath.Base(filepath.Dir(cur))
		for _, cand := range []string{parent + "/" + base, base} {
			if cand != "" && !slices.Contains(names, cand) {
				names = append(names, cand)
			}
		}
	}
	return names
}

func selectFileHookDecisionClause(
	dir, cwd, path string,
	editSymbols, fileSymbols, allSymbols []string,
	inScope []index.SessionMeta,
	projects func() []string,
	pol policy.Policy,
	self func(index.SessionMeta, string) bool,
	skip map[string]bool,
) string {
	d, decAt := fileDecisionLineWithSymbolsAndTime(dir, path, editSymbols, fileSymbols, inScope)
	if d != "" && (!digest.CarriesDecision(d) || (!mentionsFile(path, d) && !mentionsAnySymbol(allSymbols, d))) {
		d = ""
	}
	rev, revAt := fileReversalLineForWithTime(dir, cwd, path, editSymbols, fileSymbols, inScope, projects, pol, self)
	preferRev := rev != "" && (d == "" ||
		(len(editSymbols) > 0 && mentionsAnySymbol(editSymbols, rev) && !mentionsAnySymbol(editSymbols, d)) ||
		(!revAt.IsZero() && (decAt.IsZero() || revAt.After(decAt))))
	switch {
	case preferRev:
		return revertedLabel + rev
	case d != "":
		// When the scanned decision sentence is the same root-cause explanation
		// mined for a named test breakage on this file, emit the breakage line so
		// the agent receives both the failing test name and the causal reason.
		if brk := fileBreakageLineForSkipping(dir, cwd, path, editSymbols, inScope, pol, skip); decisionDuplicatesBreakageWhy(d, brk) {
			return breakageLabel + brk
		}
		return modelLabel(decisionLabel, d) + d
	default:
		if brk := fileBreakageLineForSkipping(dir, cwd, path, editSymbols, inScope, pol, skip); brk != "" {
			return breakageLabel + brk
		}
		return ""
	}
}

// turn0FileGuardrail returns the highest-priority verified guardrail clause for
// path (standing rule, dead-end reversal, prior file decision, or verified test
// breakage) so Turn-0 localization and file briefs surface architectural
// constraints before planning begins.
func turn0FileGuardrail(dir, cwd, path string, inScope []index.SessionMeta, skip map[string]bool) string {
	if path == "" {
		return ""
	}
	pol := policy.Load()
	_, fileSymbols := fileHookSymbols(cwd, path, "")
	projects := sync.OnceValue(func() []string { return resolveFileHookProjectNames(dir, cwd, path) })
	self := func(m index.SessionMeta, _ string) bool {
		return skip != nil && skip[m.ID]
	}
	if !isTestFilePath(path) {
		if personalDec := personalNoteDecisionForFile(path, fileSymbols, projects, pol); personalDec != "" {
			return standingLabel + personalDec
		}
	}
	if len(inScope) < toolHookMinFileSessionsWithDecision {
		if !isTestFilePath(path) {
			if rev, _ := fileReversalLineForWithTime(dir, cwd, path, nil, fileSymbols, inScope, projects, pol, self); rev != "" {
				return revertedLabel + rev
			}
		}
		return ""
	}
	if isTestFilePath(path) {
		return ""
	}
	return selectFileHookDecisionClause(dir, cwd, path, nil, fileSymbols, fileSymbols, inScope, projects, pol, self, skip)
}

func assembleFileHookLine(head, dec, co, ran string) string {
	if dec != "" && (strings.Contains(dec, "requires updating ") || strings.Contains(dec, "edited alongside ")) {
		co = ""
	}
	if dec != "" && ran != "" && len(head)+len(dec)+len(co)+len(ran) > toolHookMaxBytes {
		for _, label := range []string{standingLabel, decisionLabel, modelOrderLabel, revertedLabel, breakageLabel} {
			if strings.HasPrefix(dec, label) {
				avail := toolHookMaxBytes - len(head) - len(co) - len(ran) - len(label)
				if avail < 90 && strings.HasPrefix(ran, " — test target: ") {
					ran = ""
					avail = toolHookMaxBytes - len(head) - len(co) - len(label)
				}
				if avail >= 90 {
					clipped := trimClippedDecision(search.SafeText(clipDecision(strings.TrimPrefix(dec, label), avail)), avail)
					if clipped != "" {
						dec = label + clipped
					}
				}
				break
			}
		}
	}
	var body string
	switch {
	case dec != "" && strings.HasPrefix(dec, standingLabel):
		body = dec
		if co != "" && len(head)+len(body)+len(co) <= toolHookMaxBytes {
			body += co
			co = ""
		}
		if ran != "" && len(head)+len(body)+len(ran) <= toolHookMaxBytes {
			body += ran
		}
	case dec != "" && strings.HasPrefix(ran, " — test target: "):
		// A static sibling-test target is synthetically reproducible at any time;
		// a file-specific prior decision from session history outranks it when
		// both do not fit.
		body = dec
		if ran != "" && len(head)+len(body)+len(ran) <= toolHookMaxBytes {
			body += ran
		}
	case ran != "":
		// A scanned conclusion does not outrank a verification command that two
		// sessions ran here and passed; when both fit, carry both.
		body = ran
		if dec != "" && len(head)+len(body)+len(dec) <= toolHookMaxBytes {
			body = dec + ran
		}
	default:
		body = dec
	}
	if body == "" {
		if co != "" {
			return head + co
		}
		return ""
	}
	out := head + body
	if co != "" && len(out)+len(co) <= toolHookMaxBytes {
		out += co
	}
	return out
}

const decisionLabel = " — prior decision: "
const revertedLabel = " — reverted approach here: "
const breakageLabel = " — past breakage here: "
const recurringRuleHint = " (recurring — run `deja rules` to promote)"

func countFileBreakageReversalSessions(dir, cwd, path string, inScope []index.SessionMeta) int {
	if len(inScope) < 3 {
		return 0
	}
	seen := map[string]bool{}
	keys := make(map[string]bool, len(inScope))
	for _, meta := range inScope {
		k := meta.Key()
		keys[k] = true
		if meta.GaveUp || meta.Lifecycle == model.LifecycleRejected {
			seen[k] = true
		}
	}
	if len(seen) >= 3 {
		return len(seen)
	}
	root := sources.RepoRoot(cwd)
	if root == "" {
		root = cwd
	}
	base := baseName(path)
	for _, p := range index.ReadFixes(dir) {
		if !keys[p.Key] || p.Edit == "" || seen[p.Key] {
			continue
		}
		if repoEntryHasFile(root, path, []string{p.Edit}) || strings.EqualFold(baseName(p.Edit), base) {
			seen[p.Key] = true
			if len(seen) >= 3 {
				return len(seen)
			}
		}
	}
	return len(seen)
}

// mentionsExplicitFile reports whether text names path directly via its full
// path or a word-bounded, non-generic basename with extension.
func mentionsExplicitFile(path, text string) bool {
	low := strings.ToLower(text)
	slashPath := strings.ToLower(strings.TrimPrefix(filepath.ToSlash(path), "./"))
	if slashPath != "" && strings.Contains(low, slashPath) {
		return true
	}
	fullBase := strings.ToLower(filepath.Base(path))
	return len(fullBase) >= 5 && strings.ContainsRune(fullBase, '.') && !hasGenericBasename(path) && mentionsUnqualifiedOrSameDirBase(path, fullBase, low)
}

func containsStemWord(low, stem string) bool {
	if stem == "" {
		return false
	}
	suffixes := [...]string{"", "s", "es", "er", "ers", "ed", "ing"}
	offset := 0
	for offset <= len(low)-len(stem) {
		idx := strings.Index(low[offset:], stem)
		if idx < 0 {
			return false
		}
		pos := offset + idx
		if pos == 0 || !isIdentByte(low[pos-1]) {
			end := pos + len(stem)
			for _, suf := range suffixes {
				tail := end + len(suf)
				if tail <= len(low) && strings.HasPrefix(low[end:], suf) && (tail == len(low) || !isIdentByte(low[tail])) {
					return true
				}
			}
		}
		offset = pos + 1
	}
	return false
}

// mentionsFile reports whether the text names the file or the directory it sits
// in. Stems count: a decision about `render.go` says "renderer", and one about
// `notes.jsonl` says "notes".
func mentionsFile(path, text string) bool {
	if mentionsExplicitFile(path, text) {
		return true
	}
	if hasGenericBasename(path) {
		return false
	}
	low := strings.ToLower(text)
	fullBase := strings.ToLower(filepath.Base(path))
	base := fullBase
	if i := strings.LastIndex(base, "."); i > 0 {
		base = base[:i]
	}
	if len(base) >= 4 && !isGenericFileStemPart(base) && containsStemWord(low, base) {
		return true
	}
	parts := strings.FieldsFunc(base, func(r rune) bool { return r == '_' || r == '-' || r == '.' })
	hasSpecificStem := false
	for _, w := range parts {
		if len(w) >= 4 && !isGenericFileStemPart(w) {
			hasSpecificStem = true
			break
		}
	}
	if !hasSpecificStem {
		dirBase := strings.ToLower(filepath.Base(filepath.Dir(path)))
		if !isGenericDirPart(dirBase) {
			parts = append(parts, dirBase)
		}
	}
	for _, w := range parts {
		if len(w) < 4 || isGenericFileStemPart(w) {
			continue
		}
		if containsStemWord(low, w) {
			return true
		}
		if strings.HasSuffix(w, "s") && len(w) >= 5 && containsStemWord(low, strings.TrimSuffix(w, "s")) {
			return true
		}
	}
	return false
}

// hasGenericBasename reports whether path has an ambiguous single-stem filename like main.go or index.html.
func hasGenericBasename(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	if i := strings.LastIndex(base, "."); i > 0 {
		base = base[:i]
	}
	base = strings.Trim(base, "_")
	for _, suf := range []string{"_test", "_spec", ".test", ".spec", "-test", "-spec"} {
		base = strings.TrimSuffix(base, suf)
	}
	parts := strings.FieldsFunc(base, func(r rune) bool { return r == '_' || r == '-' || r == '.' })
	if len(parts) >= 2 && len(base) >= 9 {
		return false
	}
	for _, w := range parts {
		if len(w) >= 4 && !isGenericFileStemPart(w) {
			return false
		}
	}
	return true
}

func mentionsUnqualifiedOrSameDirBase(path, fullBase, low string) bool {
	parent := strings.ToLower(stdpath.Base(stdpath.Dir(filepath.ToSlash(path))))
	offset := 0
	for {
		idx := strings.Index(low[offset:], fullBase)
		if idx < 0 {
			return false
		}
		pos := offset + idx
		end := pos + len(fullBase)
		if isFilePathRightBoundary(low, end) {
			if isFilePathLeftBoundary(low, pos) {
				return true
			}
			if pos > 0 && low[pos-1] == '/' && parent != "" && parent != "." && strings.HasSuffix(low[:pos], parent+"/") {
				startParent := pos - len(parent) - 1
				if isFilePathLeftBoundary(low, startParent) {
					return true
				}
			}
		}
		offset = pos + len(fullBase)
	}
}

func isFilePathLeftBoundary(low string, pos int) bool {
	if pos == 0 {
		return true
	}
	if pos >= 2 && low[pos-2:pos] == "./" && (pos == 2 || (!isIdentByte(low[pos-3]) && low[pos-3] != '.')) {
		return true
	}
	return !isIdentByte(low[pos-1]) && low[pos-1] != '.'
}

func isFilePathRightBoundary(low string, end int) bool {
	if end >= len(low) {
		return true
	}
	return !isIdentByte(low[end]) && low[end] != '.'
}

func isGenericFileStemPart(w string) bool {
	switch w {
	case "file", "files", "tool", "tools", "test", "tests", "main", "util", "utils",
		"helper", "helpers", "common", "types", "model", "models", "index", "data",
		"base", "core", "init", "spec", "specs", "session", "sessions",
		"hook", "hooks", "install", "compaction", "command", "commands",
		"place", "live", "cache", "rule", "rules", "state", "store", "scope",
		"query", "search", "build", "check", "parse", "write", "read", "clean",
		"merge", "sync", "team", "agent", "prompt", "digest", "context",
		"client", "server", "error", "errors", "status", "result", "value", "values",
		"line", "lines", "block", "blocks", "record", "records", "source", "sources",
		"option", "options", "output", "input", "format", "filter", "handle", "handler",
		"reader", "writer":
		return true
	}
	return false
}

func isGenericDirPart(w string) bool {
	switch w {
	case "deja", "cmd", "internal", "pkg", "src", "lib", "app", "docs", "guide",
		"test", "tests", "scripts", "assets", "web", "api", "cli", "server", "client":
		return true
	}
	return false
}

// standingLabel introduces a promoted note, and says what it is.
//
// A note is promoted by the user in a session, not against a file, so it is
// reached here through "a session that worked on this file said it" — which is
// not the same as "this was decided about this file". Read on a real store, the
// one accepted note on the machine arrived in front of `main.go` as "prior
// decision", where it is a rule about the repository description. The note is
// worth carrying and the ordering behind it was measured (#2495); what it must
// not do is claim to be about the file the agent is holding.
const standingLabel = " — standing decision in this project: "

type personalNoteCandidate struct {
	text string
	at   time.Time
}

func personalNoteDecisionForFile(path string, allSymbols []string, projects func() []string, pol policy.Policy) string {
	if path == "" || sources.HarnessExcluded("deja") {
		return ""
	}
	notes := cachedPersonalNotes()
	if len(notes) == 0 {
		return ""
	}
	notesPath := sources.NotesFile()
	forgotten := map[string]bool{}
	for _, key := range index.Tombstones() {
		forgotten[key] = true
	}
	var matched []personalNoteCandidate
	for _, s := range notes {
		if forgotten[s.Key()] {
			continue
		}
		notePath := s.Path
		if notePath == "" {
			notePath = notesPath
		}
		if s.Project == "" || s.Project == "notes" || pol.Ignored(notePath, s.Project) || !policyAllowsProject(pol, policy.ActivationAuto, s.Project) {
			continue
		}
		projs := projects()
		if len(projs) == 0 || !fileMetaInScope(index.SessionMeta{Project: s.Project}, "", projs) {
			continue
		}
		for _, m := range s.Messages {
			text, _ := redact.Text(strings.TrimSpace(m.Text))
			if text == "" || (!mentionsExplicitFile(path, text) && !mentionsSpecificSymbol(allSymbols, text)) {
				continue
			}
			at := m.Time
			if at.IsZero() {
				at = s.Updated
			}
			matched = append(matched, personalNoteCandidate{text: text, at: at})
		}
	}
	if len(matched) == 0 {
		return ""
	}
	slices.SortStableFunc(matched, func(a, b personalNoteCandidate) int {
		if a.at.After(b.at) {
			return -1
		}
		if b.at.After(a.at) {
			return 1
		}
		return 0
	})
	var lines []string
	seen := map[string]bool{}
	for _, c := range matched {
		line := trimTrailingFragment(search.SafeText(clipDecision(c.text, toolHookDecisionBudget)))
		if line == "" || seen[strings.ToLower(line)] {
			continue
		}
		seen[strings.ToLower(line)] = true
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return ""
	}
	out := lines[0]
	if len(lines) > 1 {
		if joined := out + "; also: " + lines[1]; len(joined) <= toolHookDecisionBudget {
			out = joined
		}
	}
	return out
}

func mentionsSpecificSymbol(symbols []string, text string) bool {
	if len(symbols) == 0 || text == "" {
		return false
	}
	var specific []string
	for _, sym := range symbols {
		s := strings.TrimSpace(sym)
		if len(s) >= 8 && hasMixedCaseOrUnderscore(s) {
			specific = append(specific, s)
		}
	}
	return mentionsAnySymbol(specific, text)
}

func repoEntryHasFile(root, path string, files []string) bool {
	if path == "" || len(files) == 0 {
		return false
	}
	slashPath := strings.TrimPrefix(filepath.ToSlash(path), "./")
	if root != "" && filepath.IsAbs(path) {
		if rel, err := filepath.Rel(root, path); err == nil && !strings.HasPrefix(rel, "..") {
			slashPath = filepath.ToSlash(rel)
		}
	}
	base := filepath.Base(slashPath)
	for _, f := range files {
		f = strings.TrimPrefix(strings.ReplaceAll(filepath.ToSlash(f), "\\", "/"), "./")
		fHasDir := strings.ContainsRune(f, '/')
		if strings.EqualFold(f, slashPath) || (!fHasDir && !hasGenericBasename(slashPath) && len(base) >= 6 && strings.EqualFold(f, base)) ||
			strings.HasSuffix(slashPath, "/"+f) || strings.HasSuffix(f, "/"+slashPath) {
			return true
		}
	}
	return false
}

// clipDecision keeps a decision line inside the same budget a scanned
// conclusion is held to, so one long note cannot take the line over.
func clipDecision(s string, budget int) string {
	return utf8cut.Bytes(s, budget)
}

func metaSession(meta index.SessionMeta) model.Session {
	return model.Session{
		Harness:       meta.Harness,
		ID:            meta.ID,
		OrigID:        meta.OrigID,
		GaveUp:        meta.GaveUp,
		Lifecycle:     meta.Lifecycle,
		LifecycleNote: meta.LifecycleNote,
		LifecycleAt:   meta.LifecycleAt,
	}
}

// decisionUsable rejects a session whose decision should not be reused: one that
// says in its own words it backed the approach out (GaveUp), and one a later
// state marked rejected, superseded or stale. Surfacing either at the point of an
// edit would push the agent to redo exactly what was undone.
func decisionUsable(s model.Session, r *lifecycleResolver) bool {
	if s.GaveUp {
		return false
	}
	state, _, _, ok := r.resolve(s)
	if !ok {
		return true
	}
	switch state {
	case model.LifecycleRejected, model.LifecycleSuperseded, model.LifecycleStale:
		return false
	}
	return true
}

// trimClippedDecision truncates s to budget and drops dangling trailing connectors before adding an ellipsis.
func trimClippedDecision(s string, budget int) string {
	s = truncateToolLine(s, budget)
	if len(s) < budget-4 {
		return s
	}
	if r := s[len(s)-1]; r == '.' || r == '!' || r == '?' {
		return s
	}
	if i := strings.LastIndexAny(s, " \t"); i > 0 {
		s = strings.TrimRight(s[:i], " \t,;:-")
	}
	for _, tail := range []string{" in this", " in", " to", " for", " with", " by", " from", " of", " and", " or", " at", " on"} {
		if strings.HasSuffix(strings.ToLower(s), tail) && len(s) > len(tail)+12 {
			s = strings.TrimRight(s[:len(s)-len(tail)], " \t,;:-")
			break
		}
	}
	return s + "…"
}

// trimTrailingFragment drops a half-word left by a byte-budget cut, so a decision
// reads as "capped retries" rather than "capped retr". Only when the text was
// actually cut (near the budget and not ending a sentence).
func trimTrailingFragment(s string) string {
	return trimClippedDecision(s, toolHookDecisionBudget)
}

// fileMetaInScope keeps a session only if it worked on this exact path (an
// absolute path cannot collide across projects) or if it belongs to the
// project being worked in now. It is what stops a same-named file in an
// unrelated repo from being counted.
func fileMetaInScope(meta index.SessionMeta, path string, projects []string) bool {
	if (filepath.IsAbs(path) || (strings.HasPrefix(path, "/") && !strings.HasPrefix(path, "//"))) && slices.Contains(meta.Touched, path) {
		return true
	}
	proj := meta.BareProject()
	for _, cand := range projects {
		if cand == "" {
			continue
		}
		// The shared rule, so this scope cannot drift from the one the session
		// start and the handoff use: a bare candidate is a suffix match only
		// for a peer's project, whose path is not this machine's. Taking it
		// for a local one answered an edit to /work/api/ledger.go with seven
		// sessions from a client's acme/api, and their decision (#2339).
		if index.ProjectInScope(meta.Project, cand) {
			return true
		}
		// The other direction: a store that records the bare project name
		// ("api") against a candidate that carries the parent ("work/api").
		if strings.HasSuffix(cand, "/"+proj) {
			return true
		}
	}
	return false
}

// fileMetaMatchesRepoSubpath reports whether meta.Touched agrees with the
// repository subpath of path so identically named files in sibling modules do
// not leak file decisions or counts across modules.
func fileMetaMatchesRepoSubpath(meta index.SessionMeta, cwd, path string) bool {
	if path == "" || len(meta.Touched) == 0 {
		return true
	}
	rel := path
	if filepath.IsAbs(path) {
		cleanPath := filepath.Clean(path)
		baseRoot := sources.RepoRoot(filepath.Dir(cleanPath))
		if baseRoot == "" && cwd != "" {
			baseRoot = filepath.Clean(cwd)
		}
		if baseRoot != "" {
			if r, err := filepath.Rel(baseRoot, cleanPath); err == nil && !strings.HasPrefix(r, "..") {
				rel = r
			}
		}
	}
	rel = strings.TrimPrefix(filepath.ToSlash(filepath.Clean(rel)), "./")
	if !strings.Contains(rel, "/") {
		return true
	}
	base := filepath.Base(rel)
	sawSameBaseWithDir := false
	sawBareBase := false
	for _, raw := range meta.Touched {
		t := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(raw)), "./")
		if t == rel || strings.HasSuffix(t, "/"+rel) || (strings.Contains(t, "/") && strings.HasSuffix(rel, "/"+t)) {
			return true
		}
		if filepath.Base(t) == base {
			if strings.Contains(t, "/") {
				sawSameBaseWithDir = true
			} else {
				sawBareBase = true
			}
		}
	}
	if sawSameBaseWithDir && !sawBareBase {
		return false
	}
	return true
}

func baseName(p string) string { return index.CrossBase(p) }

// truncateToolLine caps the line at max bytes on a rune boundary, so a
// non-ASCII filename near the limit is not split mid-rune into a U+FFFD.
func truncateToolLine(s string, limit int) string {
	return utf8cut.Bytes(s, limit)
}

// shortHash fingerprints the injected line for per-session dedupe.
func shortHash(s string) string {
	return hookengine.ShortHash(s)
}

// toolSessionCount words a count for a line read inside an action.
func toolSessionCount(n int) string {
	if n == 1 {
		return "1 session"
	}
	return fmt.Sprintf("%d sessions", n)
}

// toolCommandTerms is what the tool hook searches on for a command: its text
// with the shell noise taken off, read as a command rather than as prose.
func toolCommandTerms(cmd string) []string {
	return prompt.CommandTerms(normalizedCommandText(cmd))
}
