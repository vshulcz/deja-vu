package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
)

type fileHookSymbolsCacheKey struct {
	path  string
	mtime int64
	size  int64
}

const fileHookSymbolsMemoMax = 2048

var (
	fileHookSymbolsMemoMu sync.Mutex
	fileHookSymbolsMemo   = map[fileHookSymbolsCacheKey][]string{}
)

// fileHookSymbols extracts candidate symbol names from the edit text and from
// top-level declarations in the target file on disk (when readable).
func fileHookSymbols(cwd, path, editText string) ([]string, []string) {
	var editSyms []string
	seenEdit := map[string]bool{}
	addEdit := func(sym string) {
		low := strings.ToLower(sym)
		if len(low) < 4 || seenEdit[low] || isCommonKeyword(low) {
			return
		}
		seenEdit[low] = true
		editSyms = append(editSyms, sym)
	}
	for _, sym := range declaredSymbolsInText(editText) {
		addEdit(sym)
	}
	for _, tok := range identifierTokens(editText) {
		if hasMixedCaseOrUnderscore(tok) {
			addEdit(tok)
		}
	}

	diskPath := path
	if diskPath != "" && !filepath.IsAbs(diskPath) && cwd != "" {
		diskPath = filepath.Join(cwd, diskPath)
	}
	if diskPath == "" || policy.SourceHintsOff() {
		return editSyms, nil
	}
	info, err := os.Stat(diskPath)
	if err != nil || info.IsDir() || info.Size() > 2<<20 {
		return editSyms, nil
	}
	key := fileHookSymbolsCacheKey{
		path:  filepath.Clean(diskPath),
		mtime: info.ModTime().UnixNano(),
		size:  info.Size(),
	}
	if editText == "" {
		fileHookSymbolsMemoMu.Lock()
		cached, hit := fileHookSymbolsMemo[key]
		fileHookSymbolsMemoMu.Unlock()
		if hit {
			return editSyms, slices.Clone(cached)
		}
	}
	raw, err := os.ReadFile(diskPath)
	if err != nil {
		return editSyms, nil
	}
	content := string(raw)
	var fileSyms []string
	seenFile := map[string]bool{}
	for _, sym := range declaredSymbolsInText(content) {
		low := strings.ToLower(sym)
		if len(low) >= 4 && !seenFile[low] && !isCommonKeyword(low) {
			seenFile[low] = true
			fileSyms = append(fileSyms, sym)
		}
	}
	fileHookSymbolsMemoMu.Lock()
	if len(fileHookSymbolsMemo) >= fileHookSymbolsMemoMax {
		clear(fileHookSymbolsMemo)
	}
	fileHookSymbolsMemo[key] = slices.Clone(fileSyms)
	fileHookSymbolsMemoMu.Unlock()
	if editText != "" {
		if enc := enclosingSymbolForSnippet(content, editText); enc != "" {
			addEdit(enc)
		}
	}
	return editSyms, fileSyms
}

var declKeywords = []string{
	"func ", "type ", "async def ", "def ", "class ",
	"export default function ", "export async function ", "export function ",
	"export class ", "export interface ", "export type ",
	"async function ", "function ", "interface ",
	"pub async fn ", "pub fn ", "async fn ", "fn ",
	"pub struct ", "struct ", "pub enum ", "enum ", "pub trait ", "trait ",
}

func startsWithDeclKeyword(s string) bool {
	for _, kw := range declKeywords {
		if strings.HasPrefix(s, kw) {
			return true
		}
	}
	return false
}

func isDiffMetaLine(s string) bool {
	return strings.HasPrefix(s, "+++") || strings.HasPrefix(s, "---") || strings.HasPrefix(s, "@@")
}

func stripSingleDiffPrefix(line string) string {
	if isDiffMetaLine(line) {
		return ""
	}
	if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "++") {
		return line[1:]
	}
	if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "--") {
		return line[1:]
	}
	return line
}

func stripInlineDeclComment(s string) string {
	var quote byte
	escaped := false
	for i := range len(s) {
		c := s[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' && quote != '`' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' || c == '`' {
			quote = c
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '/' {
			return strings.TrimSpace(s[:i])
		}
		if c == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			return strings.TrimSpace(s[:i])
		}
	}
	return strings.TrimSpace(s)
}

func parenDelta(s string) int {
	delta := 0
	var quote byte
	escaped := false
	for i := range len(s) {
		c := s[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' && quote != '`' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' || c == '`' {
			quote = c
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '/' {
			break
		}
		if c == '#' && (i == 0 || s[i-1] == ' ' || s[i-1] == '\t') {
			break
		}
		switch c {
		case '(':
			delta++
		case ')':
			delta--
		}
	}
	return delta
}

func declHeaderTerminated(s string) bool {
	return strings.HasSuffix(s, "{") ||
		strings.HasSuffix(s, ":") ||
		strings.HasSuffix(s, ";") ||
		strings.HasSuffix(s, "=>")
}

func declReturnStarts(s string) bool {
	return strings.HasPrefix(s, "->") ||
		strings.HasPrefix(s, ":") ||
		strings.HasPrefix(s, "where ") ||
		strings.HasPrefix(s, "{") ||
		strings.HasPrefix(s, "=>")
}

func normalizeCollapsedDecl(s string) string {
	joined := strings.Join(strings.Fields(s), " ")
	joined = strings.ReplaceAll(joined, "( ", "(")
	joined = strings.ReplaceAll(joined, " )", ")")
	joined = strings.ReplaceAll(joined, ",)", ")")
	return joined
}

func collapseDeclarationWindow(lines []string, startIdx int) (string, int) {
	return collapseParenWindow(lines, startIdx, true, true)
}

func collapseMemberLineWindow(lines []string, startIdx int) (string, int) {
	return collapseParenWindow(lines, startIdx, false, false)
}

func collapseParenWindow(lines []string, startIdx int, requireKeyword, stripDiff bool) (string, int) {
	if startIdx < 0 || startIdx >= len(lines) {
		return "", startIdx
	}
	rawFirst := lines[startIdx]
	if stripDiff && isDiffMetaLine(rawFirst) {
		return "", startIdx
	}
	if stripDiff {
		rawFirst = stripSingleDiffPrefix(rawFirst)
	}
	trimmed := strings.TrimSpace(rawFirst)
	if trimmed == "" || (requireKeyword && !startsWithDeclKeyword(trimmed)) {
		return "", startIdx
	}
	first := stripInlineDeclComment(trimmed)
	if first == "" {
		return "", startIdx
	}
	balance := parenDelta(first)
	if balance <= 0 {
		return first, startIdx
	}
	var b strings.Builder
	b.WriteString(first)
	endIdx := startIdx
	limit := min(len(lines)-1, startIdx+8)
	for j := startIdx + 1; j <= limit; j++ {
		rawLine := lines[j]
		if stripDiff && isDiffMetaLine(rawLine) {
			break
		}
		if stripDiff {
			rawLine = stripSingleDiffPrefix(rawLine)
		}
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			break
		}
		cleaned := stripInlineDeclComment(trimmed)
		if cleaned == "" {
			endIdx = j
			continue
		}
		if balance <= 0 {
			if declHeaderTerminated(strings.TrimSpace(b.String())) || !declReturnStarts(cleaned) {
				break
			}
		}
		b.WriteByte(' ')
		b.WriteString(cleaned)
		balance += parenDelta(cleaned)
		endIdx = j
		if balance <= 0 && declHeaderTerminated(strings.TrimSpace(b.String())) {
			break
		}
	}
	return normalizeCollapsedDecl(b.String()), endIdx
}

func cleanMemberSig(sig string) string {
	if idx := declBodyBraceIndex(sig); idx > 0 {
		sig = strings.TrimSpace(sig[:idx])
	}
	return clipDeclSignature(normalizeCollapsedDecl(sig))
}

const maxDeclSigRunes = 180

func clipDeclSignature(sig string) string {
	if len(sig) <= maxDeclSigRunes {
		return sig
	}
	runes := []rune(sig)
	if len(runes) <= maxDeclSigRunes {
		return sig
	}
	return string(runes[:maxDeclSigRunes-3]) + "..."
}

func collectDeclaredSigs(text string) ([]string, map[string]string, map[string]string) {
	if text == "" {
		return nil, nil, nil
	}
	var order []string
	firstSigs := map[string]string{}
	lastSigs := map[string]string{}
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		collapsed, endIdx := collapseDeclarationWindow(lines, i)
		if collapsed == "" {
			continue
		}
		if id, sig := parseDeclarationLine(collapsed); id != "" && sig != "" {
			if _, exists := lastSigs[id]; !exists {
				order = append(order, id)
				firstSigs[id] = sig
			}
			lastSigs[id] = sig
			i = endIdx
		}
	}
	return order, firstSigs, lastSigs
}

func splitDiffViews(text string) (string, string, bool) {
	lines := strings.Split(text, "\n")
	hasDiff := false
	beforeLines := make([]string, 0, len(lines))
	afterLines := make([]string, 0, len(lines))
	for _, line := range lines {
		if isDiffMetaLine(line) {
			hasDiff = true
			continue
		}
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "++") {
			hasDiff = true
			afterLines = append(afterLines, line[1:])
			continue
		}
		if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "--") {
			hasDiff = true
			beforeLines = append(beforeLines, line[1:])
			continue
		}
		beforeLines = append(beforeLines, line)
		afterLines = append(afterLines, line)
	}
	if !hasDiff {
		return text, text, false
	}
	return strings.Join(beforeLines, "\n"), strings.Join(afterLines, "\n"), true
}

func declaredSymbolsInText(text string) []string {
	if text == "" {
		return nil
	}
	var out []string
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		collapsed, endIdx := collapseDeclarationWindow(lines, i)
		if collapsed == "" {
			continue
		}
		if id, _ := parseDeclarationLine(collapsed); id != "" {
			out = append(out, id)
			i = endIdx
		}
	}
	return out
}

func declBodyBraceIndex(sig string) int {
	parenDepth := 0
	var quote byte
	escaped := false
	for i := range len(sig) {
		c := sig[i]
		if quote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' && quote != '`' {
				escaped = true
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' || c == '`' {
			quote = c
			continue
		}
		switch c {
		case '(':
			parenDepth++
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
		case '{':
			if parenDepth == 0 {
				return i
			}
		}
	}
	return -1
}

func parseDeclarationLine(line string) (string, string) {
	if isDiffMetaLine(line) {
		return "", ""
	}
	s := strings.TrimSpace(stripSingleDiffPrefix(line))
	if s == "" || strings.HasPrefix(s, "//") || strings.HasPrefix(s, "#") || strings.HasPrefix(s, "/*") || strings.HasPrefix(s, "*") {
		return "", ""
	}
	for _, kw := range declKeywords {
		if strings.HasPrefix(s, kw) {
			rest := strings.TrimSpace(s[len(kw):])
			if kw == "func " && strings.HasPrefix(rest, "(") {
				if closeIdx := strings.IndexByte(rest, ')'); closeIdx >= 0 {
					rest = strings.TrimSpace(rest[closeIdx+1:])
				} else {
					break
				}
			}
			if id := leadingIdent(rest); len(id) >= 4 {
				sig := s
				if idx := declBodyBraceIndex(sig); idx >= 0 {
					sig = strings.TrimSpace(sig[:idx])
				}
				return id, normalizeCollapsedDecl(sig)
			}
			break
		}
	}
	return "", ""
}

// changedDeclarationSymbols returns declared symbols in editText whose
// signature line differs between the before/after snippets in editText or
// differs from the declaration currently on disk in path.
func changedDeclarationSymbols(cwd, path, editText string) []string {
	if path == "" || editText == "" {
		return nil
	}
	beforeView, afterView, hasDiff := splitDiffViews(editText)
	afterOrder, firstSigs, editSigs := collectDeclaredSigs(afterView)
	_, _, beforeSigs := collectDeclaredSigs(beforeView)
	if len(afterOrder) == 0 {
		return nil
	}
	diskSigs := map[string]string{}
	diskPath := path
	if !filepath.IsAbs(diskPath) && cwd != "" {
		diskPath = filepath.Join(cwd, diskPath)
	}
	if raw, err := os.ReadFile(diskPath); err == nil && len(raw) <= 2<<20 {
		_, _, diskSigs = collectDeclaredSigs(string(raw))
	}
	var changed []string
	for _, id := range afterOrder {
		if firstSigs[id] != editSigs[id] {
			changed = append(changed, id)
			continue
		}
		if hasDiff {
			if beforeSig, ok := beforeSigs[id]; ok && beforeSig != editSigs[id] {
				changed = append(changed, id)
				continue
			}
		}
		if diskSig, ok := diskSigs[id]; ok && diskSig != editSigs[id] {
			changed = append(changed, id)
		}
	}
	return changed
}

// crossFileCallersLine scans sibling and repository source files for external
// call sites when an edit modifies an existing function or type signature.
func crossFileCallersLine(cwd, path string, syms []string) string {
	if policy.SourceHintsOff() || path == "" || len(syms) == 0 {
		return ""
	}
	diskPath := path
	if !filepath.IsAbs(diskPath) && cwd != "" {
		diskPath = filepath.Join(cwd, diskPath)
	}
	cleanTarget := filepath.Clean(diskPath)
	ext := strings.ToLower(filepath.Ext(cleanTarget))
	if ext == "" {
		return ""
	}
	pkgDir := filepath.Dir(cleanTarget)
	scanRoot := sources.RepoRoot(pkgDir)
	if scanRoot == "" && cwd != "" {
		scanRoot = sources.RepoRoot(cwd)
	}
	if scanRoot == "" {
		scanRoot = cwd
	}
	if scanRoot == "" {
		scanRoot = pkgDir
	}

	candidates := collectCallerCandidates(scanRoot, pkgDir, cleanTarget, ext)
	pkgBase := strings.ToLower(filepath.Base(pkgDir))
	for _, sym := range syms {
		lowSym := strings.ToLower(sym)
		if len(lowSym) < 4 {
			continue
		}
		var callers []string
		for _, cand := range candidates {
			needle := lowSym
			if filepath.Dir(cand) != pkgDir && ext == ".go" && pkgBase != "" && pkgBase != "." {
				needle = pkgBase + "." + lowSym
			}
			lineNo := firstCallLineInFile(cand, sym, needle)
			if lineNo <= 0 {
				continue
			}
			rel := filepath.Base(cand)
			if r, err := filepath.Rel(scanRoot, cand); err == nil && !strings.HasPrefix(r, "..") {
				rel = filepath.ToSlash(r)
			}
			callers = append(callers, fmt.Sprintf("%s:%d", search.SafePath(rel), lineNo))
			if len(callers) >= 3 {
				break
			}
		}
		if len(callers) == 0 && cleanTarget != "" {
			lineNo := firstCallLineInFile(cleanTarget, sym, lowSym)
			if lineNo > 0 {
				rel := filepath.Base(cleanTarget)
				if r, err := filepath.Rel(scanRoot, cleanTarget); err == nil && !strings.HasPrefix(r, "..") {
					rel = filepath.ToSlash(r)
				}
				callers = append(callers, fmt.Sprintf("%s:%d", search.SafePath(rel), lineNo))
			}
		}
		if len(callers) > 0 {
			return fmt.Sprintf(" — callers of %s: %s", search.SafeLine(sym), strings.Join(callers, ", "))
		}
	}
	return ""
}

func collectCallerCandidates(scanRoot, pkgDir, cleanTarget, ext string) []string {
	var candidates []string
	seenFile := map[string]bool{cleanTarget: true}
	addCand := func(p string) {
		cp := filepath.Clean(p)
		if seenFile[cp] || strings.ToLower(filepath.Ext(cp)) != ext {
			return
		}
		base := strings.ToLower(filepath.Base(cp))
		if strings.HasSuffix(base, "_test.go") || strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") {
			return
		}
		seenFile[cp] = true
		candidates = append(candidates, cp)
	}
	if entries, err := os.ReadDir(pkgDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				addCand(filepath.Join(pkgDir, e.Name()))
			}
		}
	}
	if scanRoot != "" && len(candidates) < 150 {
		root := safeScanRoot(scanRoot)
		cleanScan := filepath.Clean(scanRoot)
		for _, slash := range hookCachedRepoFiles(root) {
			if len(candidates) >= 150 {
				break
			}
			if hasPathSegment(slash, "testdata") {
				continue
			}
			p := filepath.Join(root, filepath.FromSlash(slash))
			if root != cleanScan {
				if r, err := filepath.Rel(cleanScan, p); err != nil || strings.HasPrefix(r, "..") {
					continue
				}
			}
			addCand(p)
		}
	}
	return candidates
}

func firstCallLineInFile(cand, sym, needle string) int {
	raw, err := os.ReadFile(cand)
	if err != nil || len(raw) > 256<<10 {
		return 0
	}
	content := string(raw)
	if !strings.Contains(strings.ToLower(content), needle) {
		return 0
	}
	lineNo := 0
	for line := range strings.SplitSeq(content, "\n") {
		lineNo++
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "/*") || strings.HasPrefix(trimmed, "*") {
			continue
		}
		if id, _ := parseDeclarationLine(trimmed); strings.EqualFold(id, sym) {
			continue
		}
		if containsIdentifierWord(strings.ToLower(trimmed), needle) {
			return lineNo
		}
	}
	return 0
}

// findSymbolDeclarationInRepo locates the non-test source file, 1-based line
// number, and declaration signature for sym inside the repository at cwd.
func findSymbolDeclarationInRepo(cwd, sym string) (string, int, string) {
	lowSym := strings.ToLower(strings.TrimSpace(sym))
	if cwd == "" || len(lowSym) < 4 || policy.SourceHintsOff() {
		return "", 0, ""
	}
	var alreadyIndexed map[string]bool
	if idx := hookRepoSymbolMap("", cwd); idx.numFiles > 0 || idx.capped {
		if loc, ok := idx.firstDecl[lowSym]; ok {
			return loc.rel, loc.line, loc.sig
		}
		if !idx.capped {
			return "", 0, ""
		}
		alreadyIndexed = make(map[string]bool, len(idx.files))
		for _, f := range idx.files {
			alreadyIndexed[filepath.ToSlash(f.rel)] = true
		}
	}
	scanRoot := safeScanRoot(cwd)
	if scanRoot == "" {
		return "", 0, ""
	}
	maxFile := maxRepoSymbolFileBytes
	if maxFile <= 0 {
		maxFile = 256 << 10
	}
	var files []string
	for _, slash := range hookCachedRepoFiles(scanRoot) {
		if len(files) >= 2000 {
			break
		}
		if hasPathSegment(slash, "testdata") {
			continue
		}
		base := strings.ToLower(filepath.Base(slash))
		if strings.HasSuffix(base, "_test.go") || strings.Contains(base, ".test.") || strings.Contains(base, ".spec.") {
			continue
		}
		switch strings.ToLower(filepath.Ext(base)) {
		case ".go", ".py", ".ts", ".tsx", ".js", ".jsx", ".rs":
			p := filepath.Join(scanRoot, filepath.FromSlash(slash))
			if len(alreadyIndexed) > 0 {
				if alreadyIndexed[slash] {
					continue
				}
				if r, err := filepath.Rel(cwd, p); err == nil && !strings.HasPrefix(r, "..") && alreadyIndexed[filepath.ToSlash(r)] {
					continue
				}
			}
			files = append(files, p)
		}
	}
	const (
		directMaxBytes int64 = 16 << 20
		directBudget         = 500 * time.Millisecond
	)
	var bytesRead int64
	var filesRead int
	scanStart := time.Now()
	for _, cand := range files {
		if filesRead >= 32 && time.Since(scanStart) >= directBudget {
			break
		}
		if info, err := os.Stat(cand); err == nil && info.Size() > maxFile {
			continue
		}
		raw, err := os.ReadFile(cand)
		if err != nil || int64(len(raw)) > maxFile {
			continue
		}
		bytesRead += int64(len(raw))
		filesRead++
		if bytesRead > directMaxBytes {
			break
		}
		content := string(raw)
		if !strings.Contains(strings.ToLower(content), lowSym) {
			continue
		}
		lines := strings.Split(content, "\n")
		for i := 0; i < len(lines); i++ {
			collapsed, endIdx := collapseDeclarationWindow(lines, i)
			if collapsed == "" {
				continue
			}
			if id, sig := parseDeclarationLine(collapsed); strings.EqualFold(id, sym) && sig != "" {
				rel := filepath.Base(cand)
				if r, err := filepath.Rel(scanRoot, cand); err == nil && !strings.HasPrefix(r, "..") {
					rel = filepath.ToSlash(r)
				}
				return rel, i + 1, clipDeclSignature(sig)
			}
			if endIdx > i {
				i = endIdx
			}
		}
	}
	return "", 0, ""
}

// testAssertionLiteralLine warns when an edit replaces or removes a string
// literal that a sibling test file asserts on.
func testAssertionLiteralLine(cwd, path, oldStr, newStr string) string {
	if policy.SourceHintsOff() || path == "" || oldStr == "" || newStr == "" || oldStr == newStr {
		return ""
	}
	if isTestFilePath(path) {
		return ""
	}
	removedLits := removedStringLiterals(oldStr, newStr)
	if len(removedLits) == 0 {
		return ""
	}
	diskPath := path
	if !filepath.IsAbs(diskPath) && cwd != "" {
		diskPath = filepath.Join(cwd, diskPath)
	}
	pkgDir := filepath.Dir(diskPath)
	entries, err := os.ReadDir(pkgDir)
	if err != nil {
		return ""
	}
	stem := strings.ToLower(strings.TrimSuffix(filepath.Base(diskPath), filepath.Ext(diskPath)))
	var testFiles []string
	for _, e := range entries {
		if e.IsDir() || !isSiblingTestFileCandidate(e.Name()) {
			continue
		}
		low := strings.ToLower(e.Name())
		if strings.Contains(low, stem) {
			testFiles = append([]string{e.Name()}, testFiles...)
		} else {
			testFiles = append(testFiles, e.Name())
		}
	}
	if len(testFiles) > 2000 {
		testFiles = testFiles[:2000]
	}
	for _, tf := range testFiles {
		raw, err := os.ReadFile(filepath.Join(pkgDir, tf))
		if err != nil || len(raw) > 512<<10 {
			continue
		}
		content := string(raw)
		for _, lit := range removedLits {
			if !strings.Contains(content, lit) {
				continue
			}
			curTest := ""
			lineNo := 0
			for line := range strings.SplitSeq(content, "\n") {
				lineNo++
				trimmed := strings.TrimSpace(line)
				if h := testHeaderName(trimmed); h != "" {
					curTest = h
					continue
				}
				if curTest != "" && strings.Contains(trimmed, lit) {
					return fmt.Sprintf(" — test assertion in %s:%d (%s) checks %s",
						search.SafePath(tf), lineNo, search.SafeLine(curTest), search.SafeLine(lit))
				}
			}
		}
	}
	return ""
}

func removedStringLiterals(oldStr, newStr string) []string {
	var removed []string
	seen := map[string]bool{}
	for _, quote := range []byte{'"', '\''} {
		s := oldStr
		for {
			idx := strings.IndexByte(s, quote)
			if idx < 0 {
				break
			}
			rest := s[idx+1:]
			end := strings.IndexByte(rest, quote)
			if end < 0 {
				break
			}
			inner := rest[:end]
			s = rest[end+1:]
			lit := string(quote) + inner + string(quote)
			if len(inner) < 4 || len(inner) > 60 || strings.ContainsAny(inner, "\n\r\t\\") || seen[lit] {
				continue
			}
			seen[lit] = true
			if !strings.Contains(newStr, lit) && !strings.Contains(newStr, inner) {
				removed = append(removed, lit)
			}
		}
	}
	return removed
}

// testHeaderName extracts the test identifier across Go, Python, Rust, and TS/JS.
func testHeaderName(trimmed string) string {
	if strings.HasPrefix(trimmed, "func Test") {
		id := leadingIdent(strings.TrimPrefix(trimmed, "func "))
		if strings.HasPrefix(id, "Test") {
			return id
		}
	}
	if strings.HasPrefix(trimmed, "def test_") {
		rest := strings.TrimPrefix(trimmed, "def ")
		idx := strings.IndexAny(rest, "(: \t")
		if idx > 0 {
			return rest[:idx]
		}
		return rest
	}
	for _, fnPrefix := range []string{"fn test_", "pub fn test_", "pub(crate) fn test_"} {
		if strings.HasPrefix(trimmed, fnPrefix) {
			if _, rest, ok := strings.Cut(trimmed, "fn "); ok {
				ident := leadingIdent(rest)
				if strings.HasPrefix(ident, "test_") {
					return ident
				}
			}
		}
	}
	for _, itPrefix := range []string{"it(", "test(", "it.only(", "it.skip(", "test.only(", "test.skip("} {
		if rest, ok := strings.CutPrefix(trimmed, itPrefix); ok {
			if len(rest) > 0 && (rest[0] == '"' || rest[0] == '\'' || rest[0] == '`') {
				quote := rest[0]
				rest = rest[1:]
				if end := strings.IndexByte(rest, quote); end >= 0 {
					return rest[:end]
				}
			}
		}
	}
	return ""
}

func isTestFilePath(path string) bool {
	low := strings.ToLower(filepath.Base(path))
	if strings.HasSuffix(low, "_test.go") || strings.HasSuffix(low, "_test.rs") {
		return true
	}
	if strings.HasPrefix(low, "test_") || strings.HasSuffix(low, "_test.py") {
		return true
	}
	if (strings.Contains(low, ".test.") || strings.Contains(low, ".spec.")) &&
		(strings.HasSuffix(low, ".ts") || strings.HasSuffix(low, ".tsx") || strings.HasSuffix(low, ".js") || strings.HasSuffix(low, ".jsx")) {
		return true
	}
	return false
}

func isSiblingTestFileCandidate(name string) bool {
	low := strings.ToLower(name)
	if strings.HasSuffix(low, "_test.go") || strings.HasSuffix(low, "_test.rs") {
		return true
	}
	if (strings.HasPrefix(low, "test_") && strings.HasSuffix(low, ".py")) || strings.HasSuffix(low, "_test.py") {
		return true
	}
	if (strings.Contains(low, ".test.") || strings.Contains(low, ".spec.")) &&
		(strings.HasSuffix(low, ".ts") || strings.HasSuffix(low, ".tsx") || strings.HasSuffix(low, ".js") || strings.HasSuffix(low, ".jsx")) {
		return true
	}
	return false
}

func enclosingSymbolForSnippet(fileContent, editText string) string {
	for line := range strings.SplitSeq(editText, "\n") {
		probe := strings.TrimSpace(strings.TrimLeft(line, "+- "))
		if len(probe) < 12 || strings.HasPrefix(probe, "//") || strings.HasPrefix(probe, "#") || strings.HasPrefix(probe, "***") || strings.HasPrefix(probe, "@@") {
			continue
		}
		before, _, ok := strings.Cut(fileContent, probe)
		if !ok {
			continue
		}
		decls := declaredSymbolsInText(before)
		if len(decls) > 0 {
			return decls[len(decls)-1]
		}
	}
	return ""
}

func leadingIdent(s string) string {
	var b strings.Builder
	for i, r := range s {
		if i == 0 && !unicode.IsLetter(r) && r != '_' {
			return ""
		}
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

func identifierTokens(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	})
}

func hasMixedCaseOrUnderscore(s string) bool {
	if len(s) < 5 {
		return false
	}
	if strings.ContainsRune(s, '_') {
		return true
	}
	hasUpper, hasLower := false, false
	for _, r := range s {
		if unicode.IsUpper(r) {
			hasUpper = true
		} else if unicode.IsLower(r) {
			hasLower = true
		}
		if hasUpper && hasLower {
			return true
		}
	}
	return false
}

func isSymbolLikeCaseOrUnderscore(s string) bool {
	if len(s) < 5 {
		return false
	}
	if strings.ContainsRune(s, '_') {
		return true
	}
	seenLower, internalUpper, upperCount := false, false, 0
	for _, r := range s {
		if unicode.IsUpper(r) {
			upperCount++
			if seenLower {
				internalUpper = true
			}
		} else if unicode.IsLower(r) {
			seenLower = true
		}
	}
	// Accept camelCase (parseLine), PascalCase (ParseLine), or ACRONYMPrefix (MCPServer),
	// while rejecting plain Titlecase English sentence starters ("Change", "Corpus", "Report").
	return seenLower && (internalUpper || upperCount >= 2)
}

func isCommonKeyword(low string) bool {
	switch low {
	case "func", "type", "struct", "interface", "return", "string", "error", "bool",
		"true", "false", "context", "class", "async", "function", "export", "const",
		"import", "package", "default", "switch", "case", "break", "continue",
		"main", "test", "file", "path", "name", "text", "line", "data", "list",
		"item", "info", "user", "time", "read", "write", "open", "close", "count",
		"index", "model", "agent", "check", "build", "entry", "state", "value",
		"store", "lines", "files", "names", "paths", "items", "users", "tests",
		"event", "input", "query", "scope", "token", "usage", "match", "parse", "print":
		return true
	}
	return false
}

func mentionsAnySymbol(symbols []string, text string) bool {
	if len(symbols) == 0 || text == "" {
		return false
	}
	low := strings.ToLower(text)
	for _, sym := range symbols {
		w := strings.ToLower(strings.TrimSpace(sym))
		if len(w) < 4 {
			continue
		}
		if containsIdentifierWord(low, w) {
			return true
		}
	}
	return false
}

func containsIdentifierWord(lowText, lowSym string) bool {
	start := 0
	for {
		idx := strings.Index(lowText[start:], lowSym)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(lowSym)
		leftOK := pos == 0 || !isIdentByte(lowText[pos-1])
		rightOK := end == len(lowText) || !isIdentByte(lowText[end])
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
}

func isIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '-' || b == '/'
}
