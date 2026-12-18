package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
)

// failingTestSourceLine extracts the exact failing source line from a test file
// cited in test failure output across Go, Python, TS/JS, and Rust so the agent
// sees the failing assertion immediately without a Read round-trip.
func failingTestSourceLine(cwd, output string, pol policy.Policy) string {
	if cwd == "" || output == "" || pol.SourceHintsDisabled() || policy.SourceHintsOff() || !pol.Allows(policy.ActivationAuto, "") {
		return ""
	}
	if !strings.Contains(output, "FAIL") && !strings.Contains(output, "AssertionError") && !strings.Contains(output, "panicked at ") && !strings.Contains(output, "Traceback (most recent call last):") {
		return ""
	}
	targets := extractFailingTestTargets(output)
	if len(targets) == 0 {
		return ""
	}
	scanRoot := safeScanRoot(cwd)
	if scanRoot == "" {
		return ""
	}
	tree := hookRepoTree("", scanRoot)
	for _, target := range targets {
		if line := resolveFailingTargetSnippet(scanRoot, tree, target); line != "" {
			return line
		}
	}
	return ""
}

type failingTestTarget struct {
	filePart string
	lineNo   int
	testName string
}

func extractFailingTestTargets(output string) []failingTestTarget {
	var targets []failingTestTarget
	seen := map[string]bool{}
	addTarget := func(filePart string, lineNo int, testName string) {
		key := fmt.Sprintf("%s:%d", filePart, lineNo)
		if !seen[key] {
			seen[key] = true
			targets = append(targets, failingTestTarget{filePart: filePart, lineNo: lineNo, testName: testName})
		}
	}
	if strings.Contains(output, "panicked at ") {
		if filePart, lineNo, testName := parseRustPanicTarget(output); filePart != "" && lineNo > 0 {
			addTarget(filePart, lineNo, testName)
		}
	}
	for tok := range strings.FieldsSeq(output) {
		tok = strings.Trim(tok, "\"'`(),;!?[]{}<>❯")
		if tok == "at" || tok == "" {
			continue
		}
		colon1 := strings.IndexByte(tok, ':')
		if colon1 <= 0 {
			continue
		}
		filePart := tok[:colon1]
		if !isFailingTestFileToken(filePart) {
			continue
		}
		rest := tok[colon1+1:]
		if colon2 := strings.IndexByte(rest, ':'); colon2 >= 0 {
			rest = rest[:colon2]
		}
		lineNo, err := strconv.Atoi(rest)
		if err == nil && lineNo > 0 {
			addTarget(filePart, lineNo, "")
		}
	}
	if len(targets) == 0 && strings.Contains(output, "Traceback (most recent call last):") {
		var pyFrames []failingTestTarget
		for line := range strings.SplitSeq(output, "\n") {
			trimmed := strings.TrimSpace(line)
			if !strings.HasPrefix(trimmed, `File "`) {
				continue
			}
			rest := strings.TrimPrefix(trimmed, `File "`)
			qIdx := strings.IndexByte(rest, '"')
			if qIdx <= 0 {
				continue
			}
			filePart := rest[:qIdx]
			slashPath := strings.ToLower(strings.ReplaceAll(filePart, `\`, "/"))
			if strings.HasPrefix(filePart, "<") || strings.Contains(slashPath, "site-packages") ||
				strings.Contains(slashPath, "/venv/") || strings.Contains(slashPath, "/.venv/") ||
				strings.Contains(slashPath, "/lib/python") {
				continue
			}
			afterQuote := rest[qIdx+1:]
			_, afterLine, ok := strings.Cut(afterQuote, ", line ")
			if !ok {
				continue
			}
			numStr := strings.TrimSpace(afterLine)
			if comma := strings.IndexAny(numStr, ", "); comma >= 0 {
				numStr = numStr[:comma]
			}
			if lineNo, err := strconv.Atoi(numStr); err == nil && lineNo > 0 {
				pyFrames = append(pyFrames, failingTestTarget{filePart: filePart, lineNo: lineNo})
			}
		}
		for _, f := range slices.Backward(pyFrames) {
			targets = append(targets, f)
		}
	}
	return targets
}

func parseRustPanicTarget(output string) (string, int, string) {
	for line := range strings.SplitSeq(output, "\n") {
		idx := strings.Index(line, "panicked at ")
		if idx < 0 {
			continue
		}
		testName := ""
		if tStart := strings.Index(line, "thread '"); tStart >= 0 && tStart < idx {
			tRest := line[tStart+len("thread '"):]
			if tName, _, ok := strings.Cut(tRest, "'"); ok {
				testName = tName
				if colonColon := strings.LastIndex(testName, "::"); colonColon >= 0 {
					testName = testName[colonColon+2:]
				}
			}
		}
		rest := strings.TrimSpace(line[idx+len("panicked at "):])
		rest = strings.Trim(rest, "\"'`(),;!?[]{}<>")
		colon1 := strings.IndexByte(rest, ':')
		if colon1 <= 0 {
			continue
		}
		filePart := rest[:colon1]
		if !strings.HasSuffix(strings.ToLower(filePart), ".rs") {
			continue
		}
		numPart := rest[colon1+1:]
		if colon2 := strings.IndexByte(numPart, ':'); colon2 >= 0 {
			numPart = numPart[:colon2]
		}
		lineNo, err := strconv.Atoi(numPart)
		if err == nil && lineNo > 0 {
			return filePart, lineNo, testName
		}
	}
	return "", 0, ""
}

func isFailingTestFileToken(filePart string) bool {
	lowFile := strings.ToLower(filePart)
	if strings.HasSuffix(lowFile, "_test.go") || strings.HasSuffix(lowFile, "_test.rs") {
		return true
	}
	if strings.HasSuffix(lowFile, ".py") && (strings.Contains(lowFile, "test_") || strings.Contains(lowFile, "_test.py")) {
		return true
	}
	if (strings.Contains(lowFile, ".test.") || strings.Contains(lowFile, ".spec.")) &&
		(strings.HasSuffix(lowFile, ".ts") || strings.HasSuffix(lowFile, ".tsx") || strings.HasSuffix(lowFile, ".js") || strings.HasSuffix(lowFile, ".jsx")) {
		return true
	}
	return false
}

func relativizeToScanRoot(scanRoot, diskPath, fallback string) string {
	relIfUnder := func(root, target string) string {
		r, err := filepath.Rel(root, target)
		if err != nil {
			return ""
		}
		slashR := filepath.ToSlash(r)
		if slashR == ".." || strings.HasPrefix(slashR, "../") {
			return ""
		}
		return slashR
	}
	if r := relIfUnder(scanRoot, diskPath); r != "" {
		return r
	}
	canonRoot, err1 := filepath.EvalSymlinks(scanRoot)
	canonDisk, err2 := filepath.EvalSymlinks(diskPath)
	if err1 == nil && err2 == nil {
		if r := relIfUnder(canonRoot, canonDisk); r != "" {
			return r
		}
	}
	return fallback
}

func resolveSourceTargetPath(scanRoot string, tree repoFileTree, filePart string) (diskPath, rel string) {
	rawTrim := strings.TrimSpace(filePart)
	rel = filepath.ToSlash(rawTrim)
	for strings.HasPrefix(rel, "./") {
		rel = rel[2:]
	}
	if resolved := tree.resolveRel(rel); resolved != "" {
		rel = resolved
	}
	diskPath = rel
	if !filepath.IsAbs(diskPath) {
		diskPath = filepath.Join(scanRoot, filepath.FromSlash(diskPath))
	}
	if !fileThere(diskPath) && !strings.ContainsAny(rawTrim, `/\`) {
		diskPath, rel = locateFailingFileInScanRoot(scanRoot, rawTrim, diskPath, rel)
	}
	if filepath.IsAbs(diskPath) || filepath.IsAbs(rel) {
		rel = relativizeToScanRoot(scanRoot, diskPath, rel)
	}
	rel = filepath.ToSlash(rel)
	return diskPath, rel
}

func resolveFailingTargetSnippet(scanRoot string, tree repoFileTree, target failingTestTarget) string {
	diskPath, rel := resolveSourceTargetPath(scanRoot, tree, target.filePart)
	raw, err := os.ReadFile(diskPath)
	if err != nil || len(raw) > 512<<10 {
		return ""
	}
	lines := strings.Split(string(raw), "\n")
	if target.lineNo > len(lines) {
		return ""
	}
	srcLine := strings.TrimSpace(lines[target.lineNo-1])
	if srcLine == "" {
		return ""
	}
	curTest := target.testName
	if curTest == "" {
		for i := target.lineNo - 1; i >= 0; i-- {
			trimmed := strings.TrimSpace(lines[i])
			if h := testHeaderName(trimmed); h != "" {
				curTest = h
				break
			}
		}
	}
	var base string
	if curTest != "" {
		base = fmt.Sprintf("failing test line — %s:%d (%s): %s",
			search.SafePath(rel), target.lineNo, search.SafeLine(curTest),
			clipDecision(search.SafeText(srcLine), 140))
	} else {
		base = fmt.Sprintf("failing test line — %s:%d: %s",
			search.SafePath(rel), target.lineNo, clipDecision(search.SafeText(srcLine), 140))
	}
	if sut := findFailingTestSUTTarget(scanRoot, lines, target.lineNo); sut != "" {
		return base + " | target: " + sut
	}
	return base
}

func findFailingTestSUTTarget(scanRoot string, lines []string, targetLineNo int) string {
	rel, declLine, sig := resolveCallFromSourceWindow(scanRoot, lines, targetLineNo, true, true)
	if rel == "" || sig == "" {
		return ""
	}
	return fmt.Sprintf("%s:%d: %s",
		search.SafePath(rel), declLine, clipDecision(search.SafeText(sig), 110))
}

func locateFailingFileInScanRoot(scanRoot, filePart, defaultDisk, defaultRel string) (string, string) {
	if policy.SourceHintsOff() || scanRoot == "" {
		return defaultDisk, defaultRel
	}
	root := safeScanRoot(scanRoot)
	if root == "" {
		return defaultDisk, defaultRel
	}
	cleanScan := filepath.Clean(scanRoot)
	for _, slash := range hookCachedRepoFiles(root) {
		if !strings.EqualFold(filepath.Base(slash), filePart) {
			continue
		}
		abs := filepath.Join(root, filepath.FromSlash(slash))
		r, rErr := filepath.Rel(cleanScan, abs)
		if rErr != nil || strings.HasPrefix(r, "..") {
			continue
		}
		return abs, filepath.ToSlash(r)
	}
	return defaultDisk, defaultRel
}

// compilerSymbolSignatureLine inspects compiler or test failure output for
// symbol-mismatch errors (undefined symbol, wrong argument count/types) and
// resolves the symbol's live declaration signature in the repository.
func compilerSymbolSignatureLine(cwd, output string, pol policy.Policy) string {
	if cwd == "" || output == "" || pol.SourceHintsDisabled() || policy.SourceHintsOff() || !pol.Allows(policy.ActivationAuto, "") {
		return ""
	}
	if line := attributeErrorSignatureLine(cwd, output); line != "" {
		return line
	}
	markers := []string{
		"not enough arguments in call to ",
		"too many arguments in call to ",
		"in argument to ",
		" variables but ",
		" variable but ",
		" return values of ",
		"undefined: ",
		"has no field or method ",
		"cannot import name '",
		"NameError: name '",
		"Cannot find name '",
		"has no exported member '",
		"cannot find function `",
		"cannot find value `",
		"cannot find struct `",
		"TypeError: ",
	}
	var fallbackSym, fallbackMod string
	for line := range strings.SplitSeq(output, "\n") {
		trimmed := strings.TrimSpace(line)
		for _, m := range markers {
			_, after, ok := strings.Cut(trimmed, m)
			if !ok {
				continue
			}
			cand := strings.TrimSpace(after)
			if idx := strings.IndexAny(cand, " \t'\"`();,"); idx > 0 {
				cand = cand[:idx]
			}
			cand = strings.TrimRight(cand, ":")
			var qual string
			if sep := strings.LastIndex(cand, "::"); sep > 0 && sep+2 < len(cand) {
				qual = cleanRustTypeIdent(cand[:sep])
				cand = cand[sep+2:]
			} else if dot := strings.LastIndexByte(cand, '.'); dot >= 0 && dot+1 < len(cand) {
				qual = lastDotIdent(cand[:dot])
				cand = cand[dot+1:]
			}
			sym := leadingIdent(cand)
			if len(sym) < 3 || (qual == "" && len(sym) < 4) {
				continue
			}
			if qual != "" {
				if rel, lineNo, sig := findQualifiedMemberSignatureInRepo(cwd, qual, sym); rel != "" && sig != "" {
					return formatSymbolSignatureLine(rel, lineNo, sig)
				}
			}
			if len(sym) >= 4 {
				if rel, lineNo, sig := findSymbolDeclarationInRepo(cwd, sym); rel != "" && sig != "" {
					return formatSymbolSignatureLine(rel, lineNo, sig)
				}
			}
			if qual != "" && len(sym) >= 5 && !isCommonTrivialMethod(sym) {
				if rel, lineNo, sig := findTSMethodByNameInRepo(cwd, sym, true); rel != "" && sig != "" {
					return formatSymbolSignatureLine(rel, lineNo, sig)
				}
			}
			if fallbackSym == "" && len(sym) >= 4 && isNearMissMarker(m) {
				fallbackSym = sym
				fallbackMod = extractModuleHintFromErrorLine(trimmed)
			}
		}
	}
	if fallbackSym == "" {
		if line := callErrorSourceSignatureLine(cwd, output); line != "" {
			return line
		}
	}
	if fallbackSym != "" {
		return nearMissSymbolSignatureLine(cwd, fallbackSym, fallbackMod)
	}
	return ""
}

func formatSymbolSignatureLine(rel string, lineNo int, sig string) string {
	return fmt.Sprintf("symbol signature in repo — %s:%d: %s",
		search.SafePath(rel), lineNo, clipDecision(search.SafeText(sig), 160))
}

func lastDotIdent(prefix string) string {
	if dot := strings.LastIndexByte(prefix, '.'); dot >= 0 && dot+1 < len(prefix) {
		prefix = prefix[dot+1:]
	}
	return leadingIdent(strings.TrimSpace(prefix))
}

func findQualifiedMemberSignatureInRepo(cwd, qualifier, member string) (string, int, string) {
	if policy.SourceHintsOff() || cwd == "" || len(qualifier) < 2 || len(member) < 2 {
		return "", 0, ""
	}
	for _, isMod := range []bool{false, true} {
		_, _, members := collectTypeMembersInRepo(cwd, qualifier, isMod)
		for _, m := range members {
			if m.name == member && m.sig != "" {
				return m.rel, m.lineNo, m.sig
			}
		}
	}
	return "", 0, ""
}

func findTSMethodByNameInRepo(cwd, member string, excludeTestFiles bool) (string, int, string) {
	if policy.SourceHintsOff() {
		return "", 0, ""
	}
	scanRoot := safeScanRoot(cwd)
	if scanRoot == "" || len(member) < 4 {
		return "", 0, ""
	}
	type tsScanFile struct {
		abs string
		rel string
	}
	var files []tsScanFile
	for _, rel := range hookCachedRepoFiles(scanRoot) {
		if len(files) >= 300 {
			break
		}
		ext := strings.ToLower(filepath.Ext(rel))
		switch ext {
		case ".ts", ".tsx", ".js", ".jsx", ".mjs":
		default:
			continue
		}
		if excludeTestFiles && isTestFilePath(rel) {
			continue
		}
		files = append(files, tsScanFile{
			abs: filepath.Join(scanRoot, filepath.FromSlash(rel)),
			rel: rel,
		})
	}
	for _, f := range files {
		raw, err := os.ReadFile(f.abs)
		if err != nil || len(raw) > 256<<10 {
			continue
		}
		content := string(raw)
		if !strings.Contains(content, member) {
			continue
		}
		_, _, ms := parseTSTypeMembers(f.rel, "*", content)
		for _, m := range ms {
			if m.name == member && m.sig != "" {
				return m.rel, m.lineNo, m.sig
			}
		}
	}
	return "", 0, ""
}

type callCandidate struct {
	qualifier string
	name      string
}

// underTest is set when the window is a failing test's and the call wanted is
// the code under test, rather than one a compiler error already pinned down.
func resolveCallFromSourceWindow(scanRoot string, lines []string, lineNo int, excludeTestFiles, underTest bool) (string, int, string) {
	if scanRoot == "" || lineNo < 1 || lineNo > len(lines) {
		return "", 0, ""
	}
	low := max(0, lineNo-6)
	for idx := lineNo - 1; idx >= low; idx-- {
		trimmed := strings.TrimSpace(lines[idx])
		if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if idx < lineNo-1 && (testHeaderName(trimmed) != "" || startsWithDeclKeyword(trimmed)) {
			break
		}
		for _, cand := range extractCallCandidates(lines[idx]) {
			if rel, declLine, sig := resolveCallCandidateInRepo(scanRoot, cand, excludeTestFiles, underTest); rel != "" && sig != "" {
				return rel, declLine, sig
			}
		}
	}
	return "", 0, ""
}

func resolveCallCandidateInRepo(cwd string, cand callCandidate, excludeTestFiles, underTest bool) (string, int, string) {
	if cand.qualifier != "" {
		if rel, lineNo, sig := findQualifiedMemberSignatureInRepo(cwd, cand.qualifier, cand.name); rel != "" && sig != "" {
			if !excludeTestFiles || !isTestFilePath(rel) {
				return rel, lineNo, sig
			}
		}
	}
	// This lookup goes by bare name, in an index that folds case and holds
	// methods as well as functions. After a compiler error that is evidence
	// enough: the compiler matched the call to a method of that name. Picking
	// the code under test from a failing test's lines has no such evidence,
	// and a receiver the lookup above could not place (`out.String()` on a
	// bytes.Buffer) or the test's own closure (`read()`) came back as some
	// unrelated type's String or Read. There a bare call may only resolve to
	// a function spelled the same way.
	if len(cand.name) >= 4 && (!underTest || cand.qualifier == "") {
		if rel, lineNo, sig := findSymbolDeclarationInRepo(cwd, cand.name); rel != "" && sig != "" && (!underTest || declaresFunction(sig, cand.name)) {
			if !excludeTestFiles || !isTestFilePath(rel) {
				return rel, lineNo, sig
			}
		}
	}
	if cand.qualifier != "" && len(cand.name) >= 5 && !isCommonTrivialMethod(cand.name) {
		if rel, lineNo, sig := findTSMethodByNameInRepo(cwd, cand.name, excludeTestFiles); rel != "" && sig != "" {
			return rel, lineNo, sig
		}
	}
	return "", 0, ""
}

// declaresFunction reports whether sig declares name itself, as a function
// rather than a Go method.
func declaresFunction(sig, name string) bool {
	id, _ := parseDeclarationLine(sig)
	return id == name && !strings.HasPrefix(strings.TrimSpace(sig), "func (")
}

func isIdentContByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
}

func isIdentStartByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func readIdentBackward(s string, end int) (string, int) {
	j := end
	for j > 0 && isIdentContByte(s[j-1]) {
		j--
	}
	if j == end || !isIdentStartByte(s[j]) {
		return "", end
	}
	return s[j:end], j
}

func isSkippedCallName(qual, name string) bool {
	switch strings.ToLower(qual) {
	case "t", "b", "assert", "require", "pytest", "expect", "fmt", "strings", "strconv", "errors", "os", "filepath", "json", "console", "math":
		return true
	}
	switch name {
	case "if", "for", "while", "switch", "match", "catch", "return", "sizeof", "typeof",
		"len", "cap", "make", "new", "append", "copy", "delete", "close", "panic", "recover",
		"print", "println", "printf", "format", "assert", "assert_eq", "assert_ne",
		"expect", "toEqual", "toBe", "toThrow", "isinstance", "range", "list", "dict", "set", "str", "int", "float", "bool", "super", "Super":
		return true
	}
	return false
}

func isCommonTrivialMethod(name string) bool {
	switch strings.ToLower(name) {
	case "apply", "reset", "close", "clear", "parse", "write", "fetch", "build", "render", "value", "clone", "start", "check":
		return true
	default:
		return false
	}
}

func extractCallCandidates(line string) []callCandidate {
	var out []callCandidate
	seen := map[string]bool{}
	var quote byte
	escaped := false
	for i := range len(line) {
		c := line[i]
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
		if c == '/' && i+1 < len(line) && line[i+1] == '/' {
			break
		}
		if c == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
			break
		}
		if c != '(' {
			continue
		}
		end := i
		for end > 0 && (line[end-1] == ' ' || line[end-1] == '\t') {
			end--
		}
		if end > 0 && line[end-1] == '>' {
			if lt := strings.LastIndexByte(line[:end-1], '<'); lt > 0 && end-lt <= 64 && !strings.ContainsAny(line[lt:end], ";{}") {
				end = lt
				if end >= 2 && line[end-2] == ':' && line[end-1] == ':' {
					end -= 2
				}
			}
		}
		name, nameStart := readIdentBackward(line, end)
		if len(name) < 3 {
			continue
		}
		var qual string
		if nameStart >= 2 && line[nameStart-2] == ':' && line[nameStart-1] == ':' {
			qual, _ = readIdentBackward(line, nameStart-2)
		} else if nameStart >= 1 && line[nameStart-1] == '.' {
			qual, _ = readIdentBackward(line, nameStart-1)
		}
		if qual == "this" || qual == "self" || qual == "cls" {
			qual = ""
		}
		if isSkippedCallName(qual, name) {
			continue
		}
		key := qual + "." + name
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, callCandidate{qualifier: qual, name: name})
	}
	return out
}

func looksLikeCallError(output string) bool {
	if strings.Contains(output, "error TS2554") || strings.Contains(output, "error TS2555") ||
		strings.Contains(output, "error TS2345") || strings.Contains(output, "error TS2349") ||
		strings.Contains(output, "error TS2769") ||
		strings.Contains(output, "error[E0061]") || strings.Contains(output, "error[E0308]") ||
		strings.Contains(output, "TypeError:") ||
		strings.Contains(output, "not enough arguments") || strings.Contains(output, "too many arguments") ||
		strings.Contains(output, "too few arguments") || strings.Contains(output, "Missing positional argument") ||
		strings.Contains(output, "Unexpected keyword argument") || strings.Contains(output, "[call-arg]") ||
		strings.Contains(output, "this function takes ") || strings.Contains(output, "this method takes ") ||
		strings.Contains(output, "mismatched types") || strings.Contains(output, "in argument to ") ||
		strings.Contains(output, "positional argument") {
		return true
	}
	return strings.Contains(output, "Expected ") && strings.Contains(output, "argument")
}

func extractCallSiteTargets(output string) []failingTestTarget {
	var targets []failingTestTarget
	seen := map[string]bool{}
	add := func(filePart string, lineNo int) {
		if filePart == "" || lineNo <= 0 || !isCodeExtForSymbolScan(strings.ToLower(filepath.Ext(filePart))) {
			return
		}
		key := fmt.Sprintf("%s:%d", filePart, lineNo)
		if !seen[key] {
			seen[key] = true
			targets = append(targets, failingTestTarget{filePart: filePart, lineNo: lineNo})
		}
	}
	for line := range strings.SplitSeq(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(trimmed, `File "`); ok {
			if qIdx := strings.IndexByte(rest, '"'); qIdx > 0 {
				filePart := rest[:qIdx]
				if !strings.HasPrefix(filePart, "<") && !strings.Contains(filePart, "site-packages") &&
					!strings.Contains(filePart, "/venv/") && !strings.Contains(filePart, "/.venv/") &&
					!strings.Contains(filePart, "/lib/python") {
					if _, afterLine, ok := strings.Cut(rest[qIdx+1:], ", line "); ok {
						numStr := strings.TrimSpace(afterLine)
						if comma := strings.IndexAny(numStr, ", "); comma >= 0 {
							numStr = numStr[:comma]
						}
						if n, err := strconv.Atoi(numStr); err == nil {
							add(filePart, n)
						}
					}
				}
			}
		}
		for tok := range strings.FieldsSeq(trimmed) {
			tok = strings.TrimRight(strings.Trim(tok, "\"'`[],;!?{}<>❯"), ":")
			if tok == "" {
				continue
			}
			if strings.HasSuffix(tok, ")") {
				if lp := strings.LastIndexByte(tok, '('); lp > 0 {
					filePart := tok[:lp]
					inside := tok[lp+1 : len(tok)-1]
					if comma := strings.IndexByte(inside, ','); comma >= 0 {
						inside = inside[:comma]
					}
					if n, err := strconv.Atoi(strings.TrimSpace(inside)); err == nil {
						add(filePart, n)
						continue
					}
				}
			}
			if colon1 := strings.IndexByte(tok, ':'); colon1 > 0 {
				filePart := tok[:colon1]
				rest := tok[colon1+1:]
				if colon2 := strings.IndexByte(rest, ':'); colon2 >= 0 {
					rest = rest[:colon2]
				}
				if n, err := strconv.Atoi(rest); err == nil {
					add(filePart, n)
				}
			}
		}
	}
	return targets
}

func callErrorSourceSignatureLine(cwd, output string) string {
	if policy.SourceHintsOff() || !looksLikeCallError(output) {
		return ""
	}
	targets := extractCallSiteTargets(output)
	if len(targets) == 0 {
		return ""
	}
	scanRoot := safeScanRoot(cwd)
	if scanRoot == "" {
		return ""
	}
	tree := hookRepoTree("", scanRoot)
	for _, target := range targets {
		diskPath, _ := resolveSourceTargetPath(scanRoot, tree, target.filePart)
		raw, err := os.ReadFile(diskPath)
		if err != nil || len(raw) > 512<<10 {
			continue
		}
		lines := strings.Split(string(raw), "\n")
		if rel, declLine, sig := resolveCallFromSourceWindow(scanRoot, lines, target.lineNo, true, false); rel != "" && sig != "" {
			return formatSymbolSignatureLine(rel, declLine, sig)
		}
	}
	return ""
}

func isNearMissMarker(marker string) bool {
	switch marker {
	case "undefined: ",
		"has no field or method ",
		"cannot import name '",
		"NameError: name '",
		"Cannot find name '",
		"has no exported member '",
		"cannot find function `",
		"cannot find value `",
		"cannot find struct `":
		return true
	default:
		return false
	}
}

func extractModuleHintFromErrorLine(line string) string {
	for _, pat := range []string{" from '", " from \"", "Module '\"", "Module \"'"} {
		_, after, ok := strings.Cut(line, pat)
		if !ok {
			continue
		}
		if end := strings.IndexAny(after, "'\""); end > 0 {
			mod := strings.TrimSpace(after[:end])
			mod = strings.TrimPrefix(mod, "./")
			mod = strings.TrimPrefix(mod, "../")
			mod = strings.TrimPrefix(mod, "@/")
			return strings.ReplaceAll(mod, ".", "/")
		}
	}
	return ""
}
