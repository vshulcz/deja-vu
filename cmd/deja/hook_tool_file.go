package main

import (
	"fmt"
	"os"
	stdpath "path"
	"path/filepath"
	"slices"
	"sort"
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
	var sessions int
	var last time.Time
	var inScope []index.SessionMeta
	if planIndexReady(dir) {
		for _, meta := range index.FileSessions(dir, path) {
			if !pol.Allows(policy.ActivationAuto, meta.Project) {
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
	repoDec := repoMemoryDecisionForFile(cwd, path, allSymbols, pol)
	changedSyms := changedDeclarationSymbols(cwd, path, editText)
	sigCallers := crossFileCallersLine(cwd, path, changedSyms)
	testSyms := append(slices.Clone(editSymbols), changedSyms...)
	if len(testSyms) == 0 && strings.TrimSpace(editText) != "" {
		testSyms = fileSymbols
	}
	siblingRan := siblingTestLineFor(cwd, path, testSyms)
	if sessions < toolHookMinFileSessionsWithDecision {
		var cold string
		if repoDec != "" {
			cold = name + repoDecisionLabel + repoDec
		} else if !isTestFilePath(path) && planIndexReady(dir) {
			var promoted string
			if sessions > 0 {
				promoted = promotedDecisionForFileIn(dir, path, inScope)
			}
			if promoted != "" && (mentionsFile(path, promoted) || mentionsAnySymbol(allSymbols, promoted)) {
				cold = name + standingLabel + promoted
			} else if rev, _ := fileReversalLineForWithTime(dir, cwd, path, editSymbols, fileSymbols, inScope, projects, pol, self); rev != "" {
				cold = name + revertedLabel + rev
			}
		}
		tails := []string{sigCallers}
		if !readOnly || cold != "" || sigCallers != "" {
			tails = append(tails, siblingRan)
		}
		for _, tail := range tails {
			if tail == "" {
				continue
			}
			if cold == "" {
				cold = name + tail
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
	promoted := promotedDecisionForFileIn(dir, path, inScope)
	switch {
	case promoted != "" && (mentionsFile(path, promoted) || mentionsAnySymbol(allSymbols, promoted)):
		dec = standingLabel + promoted
	case repoDec != "":
		dec = repoDecisionLabel + repoDec
	default:
		dec = selectFileHookDecisionClause(dir, cwd, path, promoted, editSymbols, fileSymbols, allSymbols, inScope, projects, pol, self)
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
	return assembleFileHookLine(head, dec, co, ran)
}

const maxFileHookMemoEntries = 512

type repoMemMemoEntry struct {
	stamp   string
	entries []sources.RepoEntry
	bad     int
}

var (
	fileHookProjMemoMu sync.Mutex
	fileHookProjMemo   = map[string][]string{}

	repoMemMemoMu sync.Mutex
	repoMemMemo   = map[string]repoMemMemoEntry{}
)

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
	if fileRepoRoot != "" && safeScanRoot(cwd) == "" {
		names := digest.ProjectNameCandidates(fileRepoRoot)
		return names, len(names) > 0
	}
	names := digest.ProjectNameCandidates(cwd)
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
	dir, cwd, path, promoted string,
	editSymbols, fileSymbols, allSymbols []string,
	inScope []index.SessionMeta,
	projects func() []string,
	pol policy.Policy,
	self func(index.SessionMeta, string) bool,
) string {
	d, decAt := fileDecisionLineWithPromotedAndTime(dir, path, editSymbols, fileSymbols, inScope, promoted, true)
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
		if brk := fileBreakageLineFor(dir, cwd, path, editSymbols, inScope, pol); decisionDuplicatesBreakageWhy(d, brk) {
			return breakageLabel + brk
		}
		if promoted == d {
			return decisionLabel + d
		}
		return modelLabel(decisionLabel, d) + d
	default:
		if brk := fileBreakageLineFor(dir, cwd, path, editSymbols, inScope, pol); brk != "" {
			return breakageLabel + brk
		}
		return ""
	}
}

// turn0FileGuardrail returns the highest-priority verified guardrail clause for
// path (standing rule, repo memory decision, dead-end reversal, prior file
// decision, or verified test breakage) so Turn-0 localization and file briefs
// surface architectural constraints before planning begins.
func turn0FileGuardrail(dir, cwd, path string, inScope []index.SessionMeta, skip map[string]bool) string {
	if path == "" {
		return ""
	}
	pol := policy.Load()
	_, fileSymbols := fileHookSymbols(cwd, path, "")
	repoDec := repoMemoryDecisionForFile(cwd, path, fileSymbols, pol)
	projects := func() []string { return digest.ProjectNameCandidates(cwd) }
	self := func(m index.SessionMeta, _ string) bool {
		return skip != nil && skip[m.ID]
	}
	if len(inScope) < toolHookMinFileSessionsWithDecision {
		if repoDec != "" {
			return repoDecisionLabel + repoDec
		}
		if !isTestFilePath(path) {
			if rev, _ := fileReversalLineForWithTime(dir, cwd, path, nil, fileSymbols, inScope, projects, pol, self); rev != "" {
				return revertedLabel + rev
			}
		}
		return ""
	}
	promoted := promotedDecisionForFileIn(dir, path, inScope)
	if promoted != "" && (mentionsFile(path, promoted) || mentionsAnySymbol(fileSymbols, promoted)) {
		return standingLabel + promoted
	}
	if repoDec != "" {
		return repoDecisionLabel + repoDec
	}
	if isTestFilePath(path) {
		return ""
	}
	d, decAt := fileDecisionLineWithPromotedAndTime(dir, path, nil, fileSymbols, inScope, promoted, true)
	if d != "" && (!digest.CarriesDecision(d) || (!mentionsFile(path, d) && !mentionsAnySymbol(fileSymbols, d))) {
		d = ""
	}
	rev, revAt := fileReversalLineForWithTime(dir, cwd, path, nil, fileSymbols, inScope, projects, pol, self)
	preferRev := rev != "" && (d == "" || (!revAt.IsZero() && (decAt.IsZero() || revAt.After(decAt))))
	if preferRev {
		return revertedLabel + rev
	}
	if d != "" {
		if brk := fileBreakageLineForSkipping(dir, cwd, path, nil, inScope, pol, skip); decisionDuplicatesBreakageWhy(d, brk) {
			return breakageLabel + brk
		} else if promoted == d {
			return decisionLabel + d
		}
		return modelLabel(decisionLabel, d) + d
	}
	if brk := fileBreakageLineForSkipping(dir, cwd, path, nil, inScope, pol, skip); brk != "" {
		return breakageLabel + brk
	}
	return ""
}

func assembleFileHookLine(head, dec, co, ran string) string {
	if dec != "" && (strings.Contains(dec, "requires updating ") || strings.Contains(dec, "edited alongside ")) {
		co = ""
	}
	if dec != "" && ran != "" && len(head)+len(dec)+len(co)+len(ran) > toolHookMaxBytes {
		for _, label := range []string{standingLabel, repoDecisionLabel, decisionLabel, modelOrderLabel, revertedLabel, breakageLabel} {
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
	case dec != "" && (strings.HasPrefix(dec, standingLabel) || strings.HasPrefix(dec, repoDecisionLabel)):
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

// mentionsFile reports whether the text names the file or the directory it sits
// in. Stems count: a decision about `render.go` says "renderer", and one about
// `notes.jsonl` says "notes".
func mentionsFile(path, text string) bool {
	low := strings.ToLower(text)
	slashPath := strings.ToLower(strings.TrimPrefix(filepath.ToSlash(path), "./"))
	if slashPath != "" && strings.Contains(low, slashPath) {
		return true
	}
	fullBase := strings.ToLower(filepath.Base(path))
	if len(fullBase) >= 5 && strings.ContainsRune(fullBase, '.') && !hasGenericBasename(path) && mentionsUnqualifiedOrSameDirBase(path, fullBase, low) {
		return true
	}
	if hasGenericBasename(path) {
		return false
	}
	base := fullBase
	if i := strings.LastIndex(base, "."); i > 0 {
		base = base[:i]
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
		if len(w) < 4 || (hasSpecificStem && isGenericFileStemPart(w)) {
			continue
		}
		if strings.Contains(low, w) {
			return true
		}
		// The plural or the agent noun: notes -> note, render -> renderer is
		// already covered by the containment above.
		if strings.HasSuffix(w, "s") && len(w) >= 5 && strings.Contains(low, strings.TrimSuffix(w, "s")) {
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
	parent := strings.ToLower(stdpath.Base(stdpath.Dir(path)))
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

func containsSlashPathToken(low, slashTarget string) bool {
	if slashTarget == "" {
		return false
	}
	offset := 0
	for {
		idx := strings.Index(low[offset:], slashTarget)
		if idx < 0 {
			return false
		}
		pos := offset + idx
		end := pos + len(slashTarget)
		leftOK := isFilePathLeftBoundary(low, pos) || low[pos-1] == '/'
		if leftOK && isFilePathRightBoundary(low, end) {
			return true
		}
		offset = pos + 1
	}
}

func isGenericFileStemPart(w string) bool {
	switch w {
	case "file", "files", "tool", "tools", "test", "tests", "main", "util", "utils",
		"helper", "helpers", "common", "types", "model", "models", "index", "data",
		"base", "core", "init", "spec", "specs", "session", "sessions",
		"hook", "hooks", "install", "compaction", "command", "commands":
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
const repoDecisionLabel = " — in " + repoFileShown + ": "

// repoMemCacheStamp returns a stat-based cache key for repo memory and live-rules inputs under root.
func repoMemCacheStamp(root string) string {
	var b strings.Builder
	b.WriteString(root)
	b.WriteByte(0)
	memPath := sources.RepoMemoryPath(root)
	b.WriteString(memPath)
	b.WriteByte('=')
	b.WriteString(fileStatStamp(memPath))
	if np := sources.RepoNotesFile(root); np != "" && np != sources.NotesFile() {
		b.WriteByte(0)
		b.WriteString(np)
		b.WriteByte('=')
		b.WriteString(fileStatStamp(np))
	}
	b.WriteByte(0)
	if liveRulesDisabled() {
		b.WriteString("live=off")
		return b.String()
	}
	b.WriteString("live=on")
	if root != "" {
		for _, lp := range []string{
			filepath.Join(root, ".deja", "live_rules.jsonl"),
			filepath.Join(root, "live_rules.jsonl"),
		} {
			b.WriteByte(0)
			b.WriteString(lp)
			b.WriteByte('=')
			b.WriteString(fileStatStamp(lp))
		}
	}
	if activeDir := getActiveDejaDir(); activeDir != "" {
		lp := filepath.Join(activeDir, "live_rules.jsonl")
		b.WriteByte(0)
		b.WriteString(lp)
		b.WriteByte('=')
		b.WriteString(fileStatStamp(lp))
	}
	return b.String()
}

func cachedRepoMemoryAndNotes(root string) ([]sources.RepoEntry, int, error) {
	stamp := repoMemCacheStamp(root)
	repoMemMemoMu.Lock()
	if e, ok := repoMemMemo[root]; ok && e.stamp == stamp {
		entries := slices.Clone(e.entries)
		bad := e.bad
		repoMemMemoMu.Unlock()
		return entries, bad, nil
	}
	repoMemMemoMu.Unlock()

	entries, bad, err := readRepoMemoryAndNotes(root)
	if err != nil {
		return entries, bad, err
	}
	repoMemMemoMu.Lock()
	if len(repoMemMemo) >= maxFileHookMemoEntries {
		clear(repoMemMemo)
	}
	repoMemMemo[root] = repoMemMemoEntry{
		stamp:   stamp,
		entries: slices.Clone(entries),
		bad:     bad,
	}
	repoMemMemoMu.Unlock()
	return entries, bad, nil
}

// repoMemoryDecisionForFile returns the highest-priority entry from the
// checkout's .deja/memory.jsonl that names this file or one of its symbols.
// Because repo memory is not linked to file-touch records in the index, matching
// requires the file's basename, its multi-segment directory path, or a declared
// symbol rather than a single parent folder name like "cmd" or "deja".
func repoMemoryDecisionForFile(cwd, path string, allSymbols []string, pol policy.Policy) string {
	probe := cwd
	if probe == "" && path != "" {
		if filepath.IsAbs(path) {
			probe = filepath.Dir(path)
		}
	}
	root := sources.RepoRoot(probe)
	if root == "" && filepath.IsAbs(path) {
		root = sources.RepoRoot(filepath.Dir(path))
	}
	if root == "" || !pol.Allows(policy.ActivationAuto, sources.RepoMemoryProject(root)) {
		return ""
	}
	entries, _, err := cachedRepoMemoryAndNotes(root)
	if err != nil || len(entries) == 0 {
		return ""
	}
	rank := map[string]int{"rule": 0, "rejected": 1, "gotcha": 2, "decision": 3}
	sort.SliceStable(entries, func(i, j int) bool {
		fi := repoEntryHasFile(root, path, entries[i].Files)
		fj := repoEntryHasFile(root, path, entries[j].Files)
		if fi != fj {
			return fi
		}
		if rank[entries[i].Kind] != rank[entries[j].Kind] {
			return rank[entries[i].Kind] < rank[entries[j].Kind]
		}
		if entries[i].Sessions != entries[j].Sessions {
			return entries[i].Sessions > entries[j].Sessions
		}
		return entries[i].Date > entries[j].Date
	})
	for _, e := range entries {
		matched := repoEntryHasFile(root, path, e.Files) ||
			(len(e.Files) == 0 && repoEntryMentionsFile(root, path, e.Text))
		if !matched && len(e.Files) == 0 {
			matched = mentionsSpecificSymbol(allSymbols, e.Text)
		}
		if matched {
			body := "[" + e.Kind + "] " + e.Text
			return trimTrailingFragment(search.SafeText(clipDecision(body, toolHookDecisionBudget)))
		}
	}
	return ""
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

func repoEntryMentionsFile(root, path, text string) bool {
	if path == "" || text == "" {
		return false
	}
	normLow := strings.ReplaceAll(strings.ToLower(text), "\\", "/")
	cleanPath := stdpath.Clean(strings.ReplaceAll(path, "\\", "/"))
	slashPath := cleanPath
	var rootBase string
	if root != "" {
		cleanRoot := stdpath.Clean(strings.ReplaceAll(root, "\\", "/"))
		if cleanRoot != "" && cleanRoot != "." {
			lowRoot := strings.ToLower(cleanRoot)
			lowPath := strings.ToLower(cleanPath)
			if strings.HasPrefix(lowPath, lowRoot+"/") {
				slashPath = cleanPath[len(cleanRoot)+1:]
			} else if filepath.IsAbs(path) {
				if rel, err := filepath.Rel(cleanRoot, cleanPath); err == nil && !strings.HasPrefix(rel, "..") && rel != "." {
					slashPath = filepath.ToSlash(rel)
				}
			}
			if cleanRoot != "/" {
				rootBase = strings.ToLower(stdpath.Base(cleanRoot))
			}
		}
	}
	base := strings.ToLower(stdpath.Base(slashPath))
	if !hasGenericBasename(slashPath) && mentionsUnqualifiedOrSameDirBase(slashPath, base, normLow) {
		return true
	}
	if len(slashPath) >= 5 && containsSlashPathToken(normLow, strings.ToLower(slashPath)) {
		return true
	}
	stem := base
	if i := strings.LastIndex(stem, "."); i > 0 {
		stem = stem[:i]
	}
	if len(stem) >= 6 && (strings.ContainsRune(stem, '_') || strings.ContainsRune(stem, '-')) && stem != rootBase && containsIdentifierWord(normLow, stem) {
		return true
	}
	return false
}

func promotedDecisionForFileIn(dir, path string, metas []index.SessionMeta) string {
	if len(metas) == 0 {
		return ""
	}
	if dir == "" {
		dir = index.DefaultDir()
	}
	want := make(map[string]bool, len(metas))
	noteKeys := make(map[string]bool, len(metas))
	for _, meta := range metas {
		want[meta.Key()] = true
		if meta.OrigID != "" {
			want[model.SessionKey(meta.Harness, meta.OrigID)] = true
		}
		for _, id := range meta.CandidatePromotedNoteIDs() {
			noteKeys[id] = true
		}
	}
	// The note's own project as well as the session it came from. The metas
	// are already scoped by the auto activation, so a note is reached only
	// through an allowed session — but the note carries a project of its own,
	// and every other reader of these notes checks it (#2506).
	pol := policy.Load()
	var found []sources.PromotedNote
	keep := func(note sources.PromotedNote) {
		if note.State != "accepted" {
			return
		}
		if note.Project != "" && !pol.Allows(policy.ActivationAuto, note.Project) {
			return
		}
		found = append(found, note)
	}
	for _, note := range cachedPromotedNotes() {
		if !want[note.Session] {
			continue
		}
		keep(note)
	}
	// And the decisions that arrived by sync. Those are not in this machine's
	// notes file at all — a promotion crosses as a session of its own, carrying
	// the state, which is how the view page reads them (#2421). It touched no
	// file, so it is never among the sessions this file has; what ties it back
	// is the id a note is built from, `deja-note-<harness>-<id>`, derived here
	// from the session rather than parsed out of the note (harness names carry
	// dashes, so the id does not invert). Without this a decision promoted on
	// one machine was a decision in search on the other and filler prose at the
	// moment of the edit (#2510).
	for _, meta := range metas {
		if meta.Lifecycle != "" {
			keep(noteFromMeta(meta))
		}
	}
	if len(noteKeys) > 0 {
		for _, note := range index.PromotedNoteMetas(dir, func(project string) bool {
			return pol.Allows(policy.ActivationAuto, project)
		}) {
			id := note.OrigID
			if id == "" {
				id = note.ID
			}
			if !noteKeys[id] {
				continue
			}
			keep(noteFromMeta(note))
		}
	}
	line := decisionLineOf(found, toolHookDecisionBudget)
	if path == "" || line == "" || mentionsFile(path, line) {
		return line
	}
	var matching []sources.PromotedNote
	for _, note := range found {
		text := strings.TrimSpace(note.Text)
		if text == "" {
			text = strings.TrimSpace(note.Title)
		}
		if mentionsFile(path, text) {
			matching = append(matching, note)
		}
	}
	return decisionLineOf(matching, toolHookDecisionBudget)
}

// decisionLineOf words what this file or command has standing, newest first.
//
// Two, when they fit. A file often has a broad rule and a narrow exception, and
// the exception is newer almost by definition — it is an exception to something
// — so showing only the newest handed the agent the half that reverses the
// rule, with nothing to say the rule existed (#2524). When the second does not
// fit, the line says one was left out rather than leaving the narrower half
// standing alone.
func decisionLineOf(notes []sources.PromotedNote, budget int) string {
	sort.SliceStable(notes, func(i, j int) bool { return notes[i].At.After(notes[j].At) })
	var lines []string
	seen := map[string]bool{}
	for _, note := range notes {
		text := strings.TrimSpace(note.Text)
		if text == "" {
			text = strings.TrimSpace(note.Title)
		}
		if text == "" {
			continue
		}
		text = trimTrailingFragment(search.SafeText(clipDecision(text, budget)))
		if text == "" || seen[strings.ToLower(text)] {
			continue
		}
		if isEphemeralCompletionReport(text) || (len([]rune(text)) >= 45 && !usableRepoCandidateLine(text)) {
			continue
		}
		seen[strings.ToLower(text)] = true
		lines = append(lines, text)
	}
	if len(lines) == 0 {
		return ""
	}
	out := lines[0]
	rest := len(lines) - 1
	if rest > 0 {
		if joined := out + "; also: " + lines[1]; len(joined) <= budget {
			out, rest = joined, rest-1
		}
	}
	if rest > 0 {
		out += fmt.Sprintf(" (+%d more standing here)", rest)
	}
	return out
}

// noteFromMeta reads the decision a session carries as a promoted note, so the
// two sources — this machine's notes file and what arrived by sync — can be
// weighed against each other by one rule.
func noteFromMeta(meta index.SessionMeta) sources.PromotedNote {
	text := meta.LifecycleNote
	if strings.TrimSpace(text) == "" {
		text = meta.Title
	}
	src, _ := meta.PromotedNoteSourceKey()
	return sources.PromotedNote{
		Project: meta.Project,
		Session: src,
		State:   meta.Lifecycle,
		Title:   meta.Title,
		Text:    text,
		At:      meta.LifecycleTime(),
	}
}

// clipDecision keeps a promoted note inside the same budget a scanned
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
	state, _, _, _, ok := r.resolve(s)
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
	if slices.Contains(meta.Touched, path) {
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
