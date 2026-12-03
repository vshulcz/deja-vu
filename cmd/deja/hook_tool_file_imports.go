package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
)

var callExprRe = regexp.MustCompile(`\b([a-zA-Z0-9_]+)\.([A-Z][a-zA-Z0-9_]*)\(`)

type pkgDecl struct {
	name    string
	relFile string
	lineNo  int
	sigLine string
}

func hallucinatedPkgSymbolLine(cwd, path, oldStr, newStr string) string {
	if policy.SourceHintsOff() {
		return ""
	}
	if line := hallucinatedLocalImportLine(cwd, path, oldStr, newStr); line != "" {
		return line
	}
	if newStr == "" || cwd == "" {
		return ""
	}
	matches := callExprRe.FindAllStringSubmatch(newStr, -1)
	if len(matches) == 0 {
		return ""
	}
	root := sources.RepoRoot(cwd)
	if root == "" {
		root = cwd
	}
	seenCall := map[string]bool{}
	for _, m := range matches {
		if len(m) < 3 {
			continue
		}
		pkg, sym := m[1], m[2]
		callKey := pkg + "." + sym
		if seenCall[callKey] {
			continue
		}
		seenCall[callKey] = true
		if oldStr != "" && strings.Contains(oldStr, callKey) {
			continue
		}
		pkgDir := locatePkgDir(cwd, root, pkg)
		if pkgDir == "" {
			continue
		}
		decls, hasExact := scanPkgDeclarations(pkgDir, root, cwd, sym)
		if hasExact || len(decls) == 0 {
			continue
		}
		best, found := findClosestPkgDecl(sym, decls)
		if !found {
			continue
		}
		return fmt.Sprintf(" — %s has no exported %s; closest match in %s:%d: %s",
			search.SafePath(pkg), search.SafeLine(sym), search.SafePath(best.relFile), best.lineNo, search.SafeLine(best.sigLine))
	}
	return ""
}

func locatePkgDir(cwd, root, pkg string) string {
	for _, base := range []string{cwd, root} {
		for _, sub := range []string{"internal/" + pkg, "cmd/" + pkg, pkg} {
			cand := filepath.Join(base, filepath.FromSlash(sub))
			if fi, err := os.Stat(cand); err == nil && fi.IsDir() {
				return cand
			}
		}
	}
	return ""
}

func scanPkgDeclarations(pkgDir, root, cwd, sym string) ([]pkgDecl, bool) {
	entries, err := os.ReadDir(pkgDir)
	if err != nil {
		return nil, false
	}
	var decls []pkgDecl
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".go") || strings.HasSuffix(de.Name(), "_test.go") {
			continue
		}
		fpath := filepath.Join(pkgDir, de.Name())
		content, err := os.ReadFile(fpath)
		if err != nil {
			continue
		}
		relFile := filepath.ToSlash(fpath)
		if rel, err := filepath.Rel(root, fpath); err == nil && !strings.HasPrefix(rel, "..") {
			relFile = filepath.ToSlash(rel)
		} else if rel, err := filepath.Rel(cwd, fpath); err == nil && !strings.HasPrefix(rel, "..") {
			relFile = filepath.ToSlash(rel)
		}
		lines := strings.Split(string(content), "\n")
		for lineIdx := 0; lineIdx < len(lines); lineIdx++ {
			trimmed := strings.TrimSpace(lines[lineIdx])
			if trimmed == "" || strings.HasPrefix(trimmed, "//") {
				continue
			}
			collapsed, endIdx := collapseDeclarationWindow(lines, lineIdx)
			if collapsed != "" {
				trimmed = collapsed
			}
			if strings.HasPrefix(trimmed, "func "+sym+"(") ||
				strings.HasPrefix(trimmed, "type "+sym+" ") ||
				strings.HasPrefix(trimmed, "var "+sym+" ") ||
				strings.HasPrefix(trimmed, "const "+sym+" ") ||
				strings.Contains(trimmed, ") "+sym+"(") {
				return nil, true
			}
			if rest, ok := strings.CutPrefix(trimmed, "func "); ok {
				if strings.HasPrefix(rest, "(") {
					if closeParen := strings.Index(rest, ")"); closeParen >= 0 {
						rest = strings.TrimSpace(rest[closeParen+1:])
					}
				}
				if paren := strings.Index(rest, "("); paren > 0 {
					fnName := strings.TrimSpace(rest[:paren])
					if len(fnName) > 0 && unicode.IsUpper(rune(fnName[0])) {
						sig := trimmed
						if bodyBrace := declBodyBraceIndex(sig); bodyBrace >= 0 {
							sig = strings.TrimSpace(sig[:bodyBrace])
						} else {
							sig = strings.TrimRight(sig, " {")
						}
						decls = append(decls, pkgDecl{
							name:    fnName,
							relFile: relFile,
							lineNo:  lineIdx + 1,
							sigLine: clipDeclSignature(sig),
						})
					}
				}
			}
			if endIdx > lineIdx {
				lineIdx = endIdx
			}
		}
	}
	return decls, false
}

func findClosestPkgDecl(sym string, decls []pkgDecl) (pkgDecl, bool) {
	type scoredMatch struct {
		d     pkgDecl
		lev   int
		affix int
	}
	var eligible []scoredMatch
	for _, d := range decls {
		lev := levenshteinDistance(sym, d.name)
		pref := commonPrefixLength(sym, d.name)
		suff := commonSuffixLength(sym, d.name)
		affix := pref + suff
		if pref >= 4 || suff >= 4 || lev <= 5 {
			eligible = append(eligible, scoredMatch{
				d:     d,
				lev:   lev,
				affix: affix,
			})
		}
	}
	if len(eligible) == 0 {
		return pkgDecl{}, false
	}
	sort.SliceStable(eligible, func(i, j int) bool {
		if eligible[i].lev != eligible[j].lev {
			return eligible[i].lev < eligible[j].lev
		}
		if eligible[i].affix != eligible[j].affix {
			return eligible[i].affix > eligible[j].affix
		}
		return eligible[i].d.name < eligible[j].d.name
	})
	return eligible[0].d, true
}

func levenshteinDistance(a, b string) int {
	la, lb := len(a), len(b)
	if la == 0 {
		return lb
	}
	if lb == 0 {
		return la
	}
	dp := make([]int, lb+1)
	for j := 0; j <= lb; j++ {
		dp[j] = j
	}
	for i := 1; i <= la; i++ {
		prev := dp[0]
		dp[0] = i
		for j := 1; j <= lb; j++ {
			cost := 0
			if a[i-1] != b[j-1] {
				cost = 1
			}
			cur := min(dp[j]+1, min(dp[j-1]+1, prev+cost))
			prev = dp[j]
			dp[j] = cur
		}
	}
	return dp[lb]
}

func commonPrefixLength(a, b string) int {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

func commonSuffixLength(a, b string) int {
	la, lb := len(a), len(b)
	n := min(la, lb)
	for i := range n {
		if a[la-1-i] != b[lb-1-i] {
			return i
		}
	}
	return n
}

const (
	missingFileLocatedLabel = " — file not at requested path, located in repo: "
	missingFileSiblingLabel = " — file does not exist here; sibling files: "
)

// missingFileHintLine inspects a read or edit target path that does not exist
// on disk and points the agent to either the file's real path in the
// repository or existing sibling files sharing the same stem in that directory.
func missingFileHintLine(cwd, path, toolName string) string {
	if cwd == "" || path == "" || isFileCreationTool(toolName) || policy.SourceHintsOff() {
		return ""
	}
	diskPath := path
	if !filepath.IsAbs(diskPath) {
		diskPath = filepath.Join(cwd, diskPath)
	}
	if _, err := os.Stat(diskPath); !os.IsNotExist(err) {
		return ""
	}
	scanRoot := safeScanRoot(cwd)
	if scanRoot == "" {
		return ""
	}
	base := filepath.Base(diskPath)
	tree := hookRepoTree("", scanRoot)
	if resolved := tree.resolveRel(base); resolved != "" {
		return missingFileLocatedLabel + search.SafePath(resolved)
	}
	dirPath := filepath.Dir(diskPath)
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return ""
	}
	ext := strings.ToLower(filepath.Ext(base))
	stem := strings.ToLower(strings.TrimSuffix(base, filepath.Ext(base)))
	if len(stem) < 3 {
		return ""
	}
	var siblings []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.EqualFold(filepath.Ext(name), ext) {
			continue
		}
		candStem := strings.ToLower(strings.TrimSuffix(name, filepath.Ext(name)))
		if commonPrefixLength(stem, candStem) >= 4 || commonSuffixLength(stem, candStem) >= 4 || levenshteinDistance(stem, candStem) <= 2 {
			siblings = append(siblings, search.SafePath(name))
			if len(siblings) == 3 {
				break
			}
		}
	}
	if len(siblings) > 0 {
		return missingFileSiblingLabel + strings.Join(siblings, ", ")
	}
	return ""
}

// hallucinatedLocalImportLine checks newly edited Python or JS/TS relative/local
// imports against the resolved repository file's declared top-level exports.
func hallucinatedLocalImportLine(cwd, path, oldStr, newStr string) string {
	if cwd == "" || path == "" || newStr == "" {
		return ""
	}
	ext := strings.ToLower(filepath.Ext(path))
	isPy := ext == ".py"
	isTS := isTSOrJSExt(ext)
	if !isPy && !isTS {
		return ""
	}
	scanRoot := safeScanRoot(cwd)
	if scanRoot == "" {
		return ""
	}
	oldSpecs := parseLocalImportSpecs(oldStr, isPy)
	oldSet := make(map[string]bool, len(oldSpecs))
	for _, s := range oldSpecs {
		oldSet[s.mod+"\x00"+s.sym] = true
	}
	fileDir := filepath.Dir(path)
	if !filepath.IsAbs(fileDir) {
		fileDir = filepath.Join(cwd, fileDir)
	}
	for _, imp := range parseLocalImportSpecs(newStr, isPy) {
		if oldSet[imp.mod+"\x00"+imp.sym] || len(imp.sym) < 2 {
			continue
		}
		targetDisk, relTarget := resolveLocalImportTarget(scanRoot, fileDir, imp.mod, isPy)
		if targetDisk == "" {
			continue
		}
		raw, err := os.ReadFile(targetDisk)
		if err != nil || len(raw) > 256<<10 {
			continue
		}
		exports, dynamic := parseLocalModuleExports(string(raw), isPy)
		if dynamic || len(exports) == 0 {
			continue
		}
		found := false
		for _, ex := range exports {
			if ex.name == imp.sym {
				found = true
				break
			}
		}
		if found {
			continue
		}
		if hint := formatMissingLocalImportHint(relTarget, imp.sym, exports); hint != "" {
			return hint
		}
	}
	return ""
}

type localImportSpec struct {
	mod string
	sym string
}

type localExportDecl struct {
	name   string
	lineNo int
}

func isTSOrJSExt(ext string) bool {
	switch ext {
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".mts", ".cjs":
		return true
	default:
		return false
	}
}

func parseLocalImportSpecs(src string, isPy bool) []localImportSpec {
	var specs []localImportSpec
	lines := strings.Split(src, "\n")
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") {
			continue
		}
		stmt := trimmed
		if strings.Contains(stmt, "(") && !strings.Contains(stmt, ")") || strings.Contains(stmt, "{") && !strings.Contains(stmt, "}") {
			var sb strings.Builder
			sb.WriteString(trimmed)
			for j := i + 1; j < len(lines) && j <= i+20; j++ {
				sb.WriteByte(' ')
				sb.WriteString(strings.TrimSpace(lines[j]))
				if (isPy && strings.Contains(lines[j], ")")) || (!isPy && strings.Contains(lines[j], "}")) {
					i = j
					break
				}
			}
			stmt = sb.String()
		}
		if isPy {
			if mod, rest, ok := parsePythonFromImportStmt(stmt); ok {
				for _, sym := range splitImportList(rest) {
					specs = append(specs, localImportSpec{mod: mod, sym: sym})
				}
			}
			continue
		}
		if mod, rest, ok := parseTSNamedImportStmt(stmt); ok {
			for _, sym := range splitImportList(rest) {
				specs = append(specs, localImportSpec{mod: mod, sym: sym})
			}
		}
	}
	return specs
}

func parsePythonFromImportStmt(stmt string) (mod, names string, ok bool) {
	if !strings.HasPrefix(stmt, "from ") {
		return "", "", false
	}
	rest := strings.TrimSpace(stmt[len("from "):])
	modPart, afterImport, found := strings.Cut(rest, " import ")
	if !found {
		return "", "", false
	}
	modPart = strings.TrimSpace(modPart)
	if modPart == "" || modPart == "__future__" {
		return "", "", false
	}
	afterImport = strings.TrimSpace(afterImport)
	if afterImport == "" || strings.HasPrefix(afterImport, "*") {
		return "", "", false
	}
	afterImport = strings.TrimPrefix(afterImport, "(")
	if before, _, hasClose := strings.Cut(afterImport, ")"); hasClose {
		afterImport = before
	}
	return modPart, afterImport, true
}

func parseTSNamedImportStmt(stmt string) (mod, names string, ok bool) {
	if !strings.HasPrefix(stmt, "import ") {
		return "", "", false
	}
	openBrace := strings.IndexByte(stmt, '{')
	closeBrace := strings.IndexByte(stmt, '}')
	if openBrace < 0 || closeBrace <= openBrace {
		return "", "", false
	}
	afterBrace := strings.TrimSpace(stmt[closeBrace+1:])
	if !strings.HasPrefix(afterBrace, "from ") {
		return "", "", false
	}
	quoted := strings.TrimSpace(afterBrace[len("from "):])
	if len(quoted) < 3 {
		return "", "", false
	}
	q := quoted[0]
	if q != '\'' && q != '"' {
		return "", "", false
	}
	end := strings.IndexByte(quoted[1:], q)
	if end < 0 {
		return "", "", false
	}
	mod = quoted[1 : 1+end]
	if !strings.HasPrefix(mod, "./") && !strings.HasPrefix(mod, "../") && !strings.HasPrefix(mod, "@/") {
		return "", "", false
	}
	return mod, stmt[openBrace+1 : closeBrace], true
}

func splitImportList(raw string) []string {
	var out []string
	for part := range strings.SplitSeq(raw, ",") {
		part = strings.TrimSpace(part)
		part = strings.TrimPrefix(part, "type ")
		part = strings.TrimSpace(part)
		if part == "" || part == "*" {
			continue
		}
		if beforeAs, _, hasAs := strings.Cut(part, " as "); hasAs {
			part = strings.TrimSpace(beforeAs)
		}
		if id := leadingIdent(part); id != "" && id == part {
			out = append(out, id)
		}
	}
	return out
}

func resolveLocalImportTarget(scanRoot, fileDir, mod string, isPy bool) (diskPath, relPath string) {
	var candidates []string
	if isPy {
		dots := 0
		for dots < len(mod) && mod[dots] == '.' {
			dots++
		}
		if dots > 0 {
			baseDir := fileDir
			for range dots - 1 {
				baseDir = filepath.Dir(baseDir)
			}
			sub := strings.ReplaceAll(mod[dots:], ".", "/")
			if sub == "" {
				candidates = append(candidates, filepath.Join(baseDir, "__init__.py"))
			} else {
				candidates = append(candidates,
					filepath.Join(baseDir, sub+".py"),
					filepath.Join(baseDir, sub, "__init__.py"),
				)
			}
		} else {
			sub := strings.ReplaceAll(mod, ".", "/")
			candidates = append(candidates,
				filepath.Join(scanRoot, sub+".py"),
				filepath.Join(scanRoot, sub, "__init__.py"),
				filepath.Join(scanRoot, "src", sub+".py"),
				filepath.Join(scanRoot, "src", sub, "__init__.py"),
			)
		}
	} else {
		var base string
		if after, ok := strings.CutPrefix(mod, "@/"); ok {
			base = filepath.Join(scanRoot, filepath.FromSlash(after))
		} else {
			base = filepath.Join(fileDir, filepath.FromSlash(mod))
		}
		noExt := base
		for _, ext := range []string{".js", ".jsx", ".mjs", ".ts", ".tsx"} {
			if trimmedBase, ok := strings.CutSuffix(base, ext); ok {
				noExt = trimmedBase
				break
			}
		}
		candidates = append(candidates,
			base,
			noExt+".ts",
			noExt+".tsx",
			noExt+".js",
			noExt+".jsx",
			noExt+".mjs",
			filepath.Join(noExt, "index.ts"),
			filepath.Join(noExt, "index.tsx"),
			filepath.Join(noExt, "index.js"),
		)
	}
	for _, cand := range candidates {
		info, err := os.Stat(cand)
		if err != nil || info.IsDir() {
			continue
		}
		rel, rErr := filepath.Rel(scanRoot, cand)
		if rErr != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		return cand, filepath.ToSlash(rel)
	}
	return "", ""
}

func parseLocalModuleExports(content string, isPy bool) (decls []localExportDecl, dynamic bool) {
	seen := map[string]bool{}
	add := func(name string, lineNo int) {
		if name == "" || seen[name] {
			return
		}
		seen[name] = true
		decls = append(decls, localExportDecl{name: name, lineNo: lineNo})
	}
	if isPy {
		dynamic = parsePythonModuleExports(content, add)
		return decls, dynamic
	}
	dynamic = parseTSModuleExports(content, add)
	return decls, dynamic
}

func parsePythonModuleExports(content string, add func(string, int)) bool {
	lineNo := 0
	for line := range strings.SplitSeq(content, "\n") {
		lineNo++
		if strings.Contains(line, "import *") || strings.HasPrefix(strings.TrimSpace(line), "def __getattr__") {
			return true
		}
		if line == "" || line[0] == ' ' || line[0] == '\t' || strings.HasPrefix(line, "#") {
			continue
		}
		trimmed := strings.TrimSpace(line)
		if name, _ := parseDeclarationLine(trimmed); name != "" {
			add(name, lineNo)
			continue
		}
		if strings.HasPrefix(trimmed, "from ") {
			addPythonReexports(trimmed, lineNo, add)
			continue
		}
		addPythonTopLevelBinding(trimmed, lineNo, add)
	}
	return false
}

func addPythonReexports(trimmed string, lineNo int, add func(string, int)) {
	_, names, ok := parsePythonFromImportStmt(trimmed)
	if !ok {
		return
	}
	for part := range strings.SplitSeq(names, ",") {
		part = strings.TrimSpace(part)
		if _, alias, hasAs := strings.Cut(part, " as "); hasAs {
			add(leadingIdent(strings.TrimSpace(alias)), lineNo)
			continue
		}
		add(leadingIdent(part), lineNo)
	}
}

func addPythonTopLevelBinding(trimmed string, lineNo int, add func(string, int)) {
	for _, sep := range []string{":", "="} {
		left, right, ok := strings.Cut(trimmed, sep)
		if !ok {
			continue
		}
		cand := strings.TrimSpace(left)
		if sep == "=" && strings.HasPrefix(right, "=") {
			return
		}
		if id := leadingIdent(cand); id != "" && id == cand {
			add(id, lineNo)
		}
		return
	}
}

func parseTSModuleExports(content string, add func(string, int)) bool {
	lineNo := 0
	for line := range strings.SplitSeq(content, "\n") {
		lineNo++
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "/*") {
			continue
		}
		if strings.HasPrefix(trimmed, "export *") {
			return true
		}
		if !strings.HasPrefix(trimmed, "export ") {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "export "))
		rest = strings.TrimSpace(strings.TrimPrefix(rest, "default "))
		if strings.HasPrefix(rest, "{") {
			addTSBracedExports(rest[1:], lineNo, add)
			continue
		}
		rest = strings.TrimSpace(strings.TrimPrefix(rest, "declare "))
		if name, _ := parseDeclarationLine(rest); name != "" {
			add(name, lineNo)
			continue
		}
		for _, kw := range []string{"const ", "let ", "var ", "type ", "interface ", "enum ", "class ", "function ", "async function "} {
			if after, ok := strings.CutPrefix(rest, kw); ok {
				add(leadingIdent(strings.TrimSpace(after)), lineNo)
				break
			}
		}
	}
	return false
}

func addTSBracedExports(afterOpen string, lineNo int, add func(string, int)) {
	inner, _, ok := strings.Cut(afterOpen, "}")
	if !ok {
		return
	}
	for part := range strings.SplitSeq(inner, ",") {
		part = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(part), "type "))
		if _, alias, hasAs := strings.Cut(part, " as "); hasAs {
			add(leadingIdent(strings.TrimSpace(alias)), lineNo)
			continue
		}
		add(leadingIdent(part), lineNo)
	}
}

func formatMissingLocalImportHint(relTarget, sym string, exports []localExportDecl) string {
	bestName := ""
	bestLine := 0
	bestScore := 1 << 20
	for _, ex := range exports {
		lowImp := strings.ToLower(sym)
		lowEx := strings.ToLower(ex.name)
		dist := levenshteinDistance(lowImp, lowEx)
		pref := commonPrefixLength(lowImp, lowEx)
		suf := commonSuffixLength(lowImp, lowEx)
		maxLen := max(len(lowImp), len(lowEx))
		if dist <= 2 || (maxLen >= 6 && dist <= 3 && (pref >= 3 || suf >= 4)) {
			score := dist*4 - pref*2 - suf
			if score < bestScore {
				bestScore = score
				bestName = ex.name
				bestLine = ex.lineNo
			}
		}
	}
	if bestName != "" {
		return fmt.Sprintf(" — check import from %s — %q not declared; did you mean %q (%s:%d)?",
			search.SafePath(relTarget), search.SafeLine(sym), search.SafeLine(bestName),
			search.SafePath(relTarget), bestLine)
	}
	var names []string
	for _, ex := range exports {
		if strings.HasPrefix(ex.name, "_") {
			continue
		}
		names = append(names, search.SafeLine(ex.name))
		if len(names) >= 5 {
			break
		}
	}
	if len(names) == 0 {
		return ""
	}
	return fmt.Sprintf(" — check import from %s — %q not declared; exported: %s",
		search.SafePath(relTarget), search.SafeLine(sym), strings.Join(names, ", "))
}

func isFileCreationTool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "write", "write_file", "write_to_file", "create", "create_file", "fs_write", "fs_append", "notebookedit", "notebook_edit":
		return true
	}
	return false
}
