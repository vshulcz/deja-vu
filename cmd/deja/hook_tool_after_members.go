package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
)

func attributeErrorSignatureLine(cwd, output string) string {
	for line := range strings.SplitSeq(output, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		typeName, attr, isModule, ok := parseAttributeErrorLine(trimmed)
		if !ok {
			continue
		}
		if hint := lookupTypeMemberHint(cwd, typeName, attr, isModule); hint != "" {
			return hint
		}
	}
	return ""
}

func parseAttributeErrorLine(line string) (typeName, attr string, isModule, ok bool) {
	if _, after, found := strings.Cut(line, "AttributeError: module '"); found {
		if mod, rest, foundAttr := strings.Cut(after, "' has no attribute '"); foundAttr {
			name, _, _ := strings.Cut(rest, "'")
			attr = leadingIdent(strings.TrimSpace(name))
			if mod != "" && len(attr) >= 2 {
				return strings.TrimSpace(mod), attr, true, true
			}
		}
	}
	if _, after, found := strings.Cut(line, "AttributeError: '"); found {
		if typ, rest, foundAttr := strings.Cut(after, "' object has no attribute '"); foundAttr {
			name, _, _ := strings.Cut(rest, "'")
			if dot := strings.LastIndexByte(typ, '.'); dot >= 0 && dot+1 < len(typ) {
				typ = typ[dot+1:]
			}
			typeName = leadingIdent(strings.TrimSpace(typ))
			attr = leadingIdent(strings.TrimSpace(name))
			if len(typeName) >= 2 && len(attr) >= 2 {
				return typeName, attr, false, true
			}
		}
	}
	if _, after, found := strings.Cut(line, "Property '"); found {
		if prop, rest, foundType := strings.Cut(after, "' does not exist on type '"); foundType {
			typ, _, _ := strings.Cut(rest, "'")
			typeName = cleanTSTypeIdent(typ)
			attr = leadingIdent(strings.TrimSpace(prop))
			if len(typeName) >= 2 && len(attr) >= 2 {
				return typeName, attr, false, true
			}
		}
	}
	if strings.Contains(line, "Object literal may only specify known properties") {
		if idx := strings.Index(line, "' does not exist in type '"); idx > 0 {
			before := line[:idx]
			if q := strings.LastIndexByte(before, '\''); q >= 0 && q+1 < len(before) {
				prop := before[q+1:]
				rest := line[idx+len("' does not exist in type '"):]
				typ, _, _ := strings.Cut(rest, "'")
				typeName = cleanTSTypeIdent(typ)
				attr = leadingIdent(strings.TrimSpace(prop))
				if len(typeName) >= 2 && len(attr) >= 2 {
					return typeName, attr, false, true
				}
			}
		}
	}
	if _, after, found := strings.Cut(line, "no method named `"); found {
		if method, rest, foundFor := strings.Cut(after, "` found for "); foundFor {
			if _, inTick, hasTick := strings.Cut(rest, "`"); hasTick {
				typ, _, _ := strings.Cut(inTick, "`")
				typeName = cleanRustTypeIdent(typ)
				attr = leadingIdent(strings.TrimSpace(method))
				if len(typeName) >= 2 && len(attr) >= 2 {
					return typeName, attr, false, true
				}
			}
		}
	}
	if _, after, found := strings.Cut(line, "struct `"); found {
		if typPart, rest, hasField := strings.Cut(after, "` has no field named `"); hasField {
			fieldName, _, _ := strings.Cut(rest, "`")
			typeName = cleanRustTypeIdent(typPart)
			attr = leadingIdent(strings.TrimSpace(fieldName))
			if len(typeName) >= 2 && len(attr) >= 2 {
				return typeName, attr, false, true
			}
		}
	}
	if _, after, found := strings.Cut(line, "no field `"); found {
		if fieldPart, rest, hasType := strings.Cut(after, "` on type `"); hasType {
			typPart, _, _ := strings.Cut(rest, "`")
			typeName = cleanRustTypeIdent(typPart)
			attr = leadingIdent(strings.TrimSpace(fieldPart))
			if len(typeName) >= 2 && len(attr) >= 2 {
				return typeName, attr, false, true
			}
		}
	}
	if before, after, found := strings.Cut(line, " has no field or method "); found {
		attr = leadingIdent(strings.TrimSpace(after))
		if idx := strings.LastIndex(before, "type "); idx >= 0 {
			typeName = cleanGoTypeIdent(before[idx+len("type "):])
			if len(typeName) >= 2 && len(attr) >= 2 {
				return typeName, attr, false, true
			}
		}
	}
	if _, after, found := strings.Cut(line, "unknown field "); found {
		if fieldPart, rest, hasType := strings.Cut(after, " in struct literal of type "); hasType {
			attr = leadingIdent(strings.Trim(strings.TrimSpace(fieldPart), "'\"`"))
			typeName = cleanGoTypeIdent(rest)
			if len(typeName) >= 2 && len(attr) >= 2 {
				return typeName, attr, false, true
			}
		}
	}
	return "", "", false, false
}

func cleanTSTypeIdent(typ string) string {
	typ = strings.TrimSpace(typ)
	typ = strings.TrimPrefix(typ, "typeof ")
	typ = strings.TrimPrefix(typ, "readonly ")
	if idx := strings.IndexAny(typ, "<|["); idx > 0 {
		typ = typ[:idx]
	}
	return leadingIdent(strings.TrimSpace(typ))
}

func cleanRustTypeIdent(typ string) string {
	typ = strings.TrimLeft(strings.TrimSpace(typ), "&")
	typ = strings.TrimPrefix(typ, "mut ")
	if idx := strings.IndexAny(typ, "< \t"); idx > 0 {
		typ = typ[:idx]
	}
	if sep := strings.LastIndex(typ, "::"); sep >= 0 && sep+2 < len(typ) {
		typ = typ[sep+2:]
	}
	return leadingIdent(strings.TrimSpace(typ))
}

func cleanGoTypeIdent(typ string) string {
	typ = strings.TrimLeft(strings.TrimSpace(typ), "*&")
	if end := strings.IndexAny(typ, " \t()[{,;:"); end > 0 {
		typ = typ[:end]
	}
	if dot := strings.LastIndexByte(typ, '.'); dot >= 0 && dot+1 < len(typ) {
		typ = typ[dot+1:]
	}
	return leadingIdent(typ)
}

type repoMemberDecl struct {
	name   string
	rel    string
	lineNo int
	sig    string
}

func lookupTypeMemberHint(cwd, typeName, missingAttr string, isModule bool) string {
	defRel, defLine, members := collectTypeMembersInRepo(cwd, typeName, isModule)
	if len(members) == 0 {
		return ""
	}
	bestIdx := -1
	bestScore := 1 << 20
	for i, m := range members {
		score, ok := nearMissScore(missingAttr, m.name)
		if !ok {
			continue
		}
		if score < bestScore {
			bestScore = score
			bestIdx = i
		}
	}
	var names []string
	seen := map[string]bool{}
	if bestIdx >= 0 {
		names = append(names, members[bestIdx].name)
		seen[members[bestIdx].name] = true
	}
	for _, passDunder := range []bool{false, true} {
		for _, m := range members {
			if seen[m.name] {
				continue
			}
			isDunder := strings.HasPrefix(m.name, "__") && strings.HasSuffix(m.name, "__")
			if isDunder != passDunder {
				continue
			}
			seen[m.name] = true
			names = append(names, m.name)
			if len(names) >= 5 {
				break
			}
		}
		if len(names) >= 5 {
			break
		}
	}
	if bestIdx >= 0 {
		best := members[bestIdx]
		return fmt.Sprintf("attribute hint for %s — %s.%s (%s:%d: %s); members: %s",
			search.SafeLine(typeName), search.SafeLine(typeName), search.SafeLine(best.name),
			search.SafePath(best.rel), best.lineNo, clipDecision(search.SafeText(best.sig), 120),
			search.SafeLine(strings.Join(names, ", ")))
	}
	if defRel == "" {
		defRel = members[0].rel
		defLine = members[0].lineNo
	}
	return fmt.Sprintf("attributes on %s (%s:%d) — members: %s (e.g. %s)",
		search.SafeLine(typeName), search.SafePath(defRel), defLine,
		search.SafeLine(strings.Join(names, ", ")), clipDecision(search.SafeText(members[0].sig), 100))
}

func collectTypeMembersInRepo(cwd, typeName string, isModule bool) (defRel string, defLine int, members []repoMemberDecl) {
	if policy.SourceHintsOff() {
		return "", 0, nil
	}
	scanRoot := safeScanRoot(cwd)
	if scanRoot == "" {
		return "", 0, nil
	}
	modPath := strings.ReplaceAll(typeName, ".", "/")
	filesScanned := 0
	var paths []string
	_ = filepath.WalkDir(scanRoot, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil //nolint:nilerr // skip unreadable paths during symbol lookup
		}
		if d.IsDir() {
			name := d.Name()
			if p != scanRoot && (strings.HasPrefix(name, ".") || isSkippedScanDir(name) || name == "__pycache__" || name == ".venv" || name == "target") {
				return filepath.SkipDir
			}
			return nil
		}
		if filesScanned >= 300 {
			return filepath.SkipAll
		}
		ext := strings.ToLower(filepath.Ext(d.Name()))
		if !isCodeExtForSymbolScan(ext) {
			return nil
		}
		rel, rErr := filepath.Rel(scanRoot, p)
		if rErr != nil || strings.HasPrefix(rel, "..") {
			return nil //nolint:nilerr // ignore paths outside scanRoot
		}
		rel = filepath.ToSlash(rel)
		if isTestFilePath(rel) {
			return nil
		}
		if isModule && ext != ".py" {
			return nil
		}
		filesScanned++
		paths = append(paths, rel)
		return nil
	})
	for _, rel := range paths {
		ext := strings.ToLower(filepath.Ext(rel))
		if isModule && !matchesPythonModuleRel(rel, modPath) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(scanRoot, filepath.FromSlash(rel)))
		if err != nil || len(raw) > 256<<10 {
			continue
		}
		if isModule {
			dr, dl, ms := parsePythonModuleMembers(rel, string(raw))
			if len(ms) > 0 {
				return dr, dl, ms
			}
			continue
		}
		switch ext {
		case ".py":
			dr, dl, ms := parsePythonClassMembers(rel, typeName, string(raw))
			if dr != "" && defRel == "" {
				defRel, defLine = dr, dl
			}
			members = append(members, ms...)
		case ".go":
			dr, dl, ms := parseGoTypeMembers(rel, typeName, string(raw))
			if dr != "" && defRel == "" {
				defRel, defLine = dr, dl
			}
			members = append(members, ms...)
		case ".ts", ".tsx", ".js", ".jsx", ".mjs":
			dr, dl, ms := parseTSTypeMembers(rel, typeName, string(raw))
			if dr != "" && defRel == "" {
				defRel, defLine = dr, dl
			}
			members = append(members, ms...)
		case ".rs":
			dr, dl, ms := parseRustTypeMembers(rel, typeName, string(raw))
			if dr != "" && defRel == "" {
				defRel, defLine = dr, dl
			}
			members = append(members, ms...)
		}
	}
	return defRel, defLine, members
}

func isCodeExtForSymbolScan(ext string) bool {
	switch ext {
	case ".go", ".py", ".ts", ".tsx", ".js", ".jsx", ".mjs", ".rs":
		return true
	default:
		return false
	}
}

func matchesPythonModuleRel(rel, modPath string) bool {
	noExt := strings.TrimSuffix(rel, ".py")
	if noExt == modPath || strings.HasSuffix(noExt, "/"+modPath) {
		return true
	}
	if noExt == modPath+"/__init__" || strings.HasSuffix(noExt, "/"+modPath+"/__init__") {
		return true
	}
	if idx := strings.LastIndexByte(modPath, '/'); idx >= 0 {
		base := modPath[idx+1:]
		return filepath.Base(noExt) == base
	}
	return false
}

func parsePythonModuleMembers(rel, content string) (string, int, []repoMemberDecl) {
	var members []repoMemberDecl
	lines := strings.Split(content, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		lineNo := i + 1
		if line == "" || line[0] == ' ' || line[0] == '\t' || strings.HasPrefix(line, "#") {
			continue
		}
		collapsed, endIdx := collapseMemberLineWindow(lines, i)
		if name, sig := parseDeclarationLine(collapsed); name != "" {
			members = append(members, repoMemberDecl{name: name, rel: rel, lineNo: lineNo, sig: cleanMemberSig(sig)})
			i = endIdx
			continue
		}
		if id, rest, ok := strings.Cut(collapsed, "="); ok {
			name := leadingIdent(strings.TrimSpace(id))
			if name != "" && name == strings.TrimSpace(id) && !strings.HasPrefix(rest, "=") {
				members = append(members, repoMemberDecl{name: name, rel: rel, lineNo: lineNo, sig: cleanMemberSig(collapsed)})
				i = endIdx
			}
		}
	}
	return rel, 1, members
}

func parsePythonClassMembers(rel, typeName, content string) (defRel string, defLine int, members []repoMemberDecl) {
	inClass := false
	baseIndent := 0
	memberIndent := -1
	lines := strings.Split(content, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		lineNo := i + 1
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := leadingWhitespaceCount(line)
		if inClass && indent <= baseIndent {
			inClass = false
			memberIndent = -1
		}
		if !inClass {
			if matchDeclKeywordTarget(trimmed, "class", typeName) {
				inClass = true
				baseIndent = indent
				defRel = rel
				defLine = lineNo
			}
			continue
		}
		if memberIndent < 0 {
			memberIndent = indent
		}
		if indent != memberIndent {
			continue
		}
		collapsed, endIdx := collapseMemberLineWindow(lines, i)
		if name, sig := parseDeclarationLine(collapsed); name != "" {
			members = append(members, repoMemberDecl{name: name, rel: rel, lineNo: lineNo, sig: cleanMemberSig(sig)})
			i = endIdx
			continue
		}
		if left, ok := cutClassFieldAssign(collapsed); ok {
			members = append(members, repoMemberDecl{name: left, rel: rel, lineNo: lineNo, sig: cleanMemberSig(collapsed)})
		}
		if endIdx > i {
			i = endIdx
		}
	}
	return defRel, defLine, members
}

func cutClassFieldAssign(trimmed string) (string, bool) {
	if strings.HasPrefix(trimmed, "def ") || strings.HasPrefix(trimmed, "async ") || strings.HasPrefix(trimmed, "@") {
		return "", false
	}
	for _, sep := range []string{":", "="} {
		if left, _, ok := strings.Cut(trimmed, sep); ok {
			cand := strings.TrimSpace(left)
			id := leadingIdent(cand)
			if id != "" && id == cand {
				return id, true
			}
		}
	}
	return "", false
}

func parseGoTypeMembers(rel, typeName, content string) (defRel string, defLine int, members []repoMemberDecl) {
	inStruct := false
	depth := 0
	lines := strings.Split(content, "\n")
	for i := 0; i < len(lines); i++ {
		lineNo := i + 1
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" || strings.HasPrefix(trimmed, "//") {
			continue
		}
		if !inStruct && matchDeclKeywordTarget(trimmed, "type", typeName) && strings.Contains(trimmed, "struct") {
			defRel = rel
			defLine = lineNo
			if strings.Contains(trimmed, "{") && !strings.Contains(trimmed, "}") {
				inStruct = true
				depth = braceDelta(trimmed)
			}
			continue
		}
		if inStruct {
			if depth == 1 && !strings.HasPrefix(trimmed, "}") {
				field := leadingIdent(trimmed)
				if field != "" {
					members = append(members, repoMemberDecl{name: field, rel: rel, lineNo: lineNo, sig: trimmed})
				}
			}
			depth += braceDelta(trimmed)
			if depth <= 0 {
				inStruct = false
			}
			continue
		}
		if strings.HasPrefix(trimmed, "func (") || strings.HasPrefix(trimmed, "func(") {
			collapsed, endIdx := collapseMemberLineWindow(lines, i)
			if method := parseGoReceiverMethod(collapsed, typeName); method != "" {
				members = append(members, repoMemberDecl{name: method, rel: rel, lineNo: lineNo, sig: cleanMemberSig(collapsed)})
			}
			if endIdx > i {
				i = endIdx
			}
		}
	}
	return defRel, defLine, members
}

func parseGoReceiverMethod(trimmed, typeName string) string {
	if !strings.HasPrefix(trimmed, "func (") && !strings.HasPrefix(trimmed, "func(") {
		return ""
	}
	_, afterOpen, ok := strings.Cut(trimmed, "(")
	if !ok {
		return ""
	}
	recv, afterClose, ok := strings.Cut(afterOpen, ")")
	if !ok {
		return ""
	}
	fields := strings.Fields(recv)
	if len(fields) == 0 {
		return ""
	}
	recvType := strings.TrimLeft(fields[len(fields)-1], "*")
	if idx := strings.IndexByte(recvType, '['); idx > 0 {
		recvType = recvType[:idx]
	}
	if recvType != typeName {
		return ""
	}
	return leadingIdent(strings.TrimSpace(afterClose))
}

func parseTSTypeMembers(rel, typeName, content string) (defRel string, defLine int, members []repoMemberDecl) {
	inBlock := false
	depth := 0
	lines := strings.Split(content, "\n")
	for i := 0; i < len(lines); i++ {
		lineNo := i + 1
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "/*") || strings.HasPrefix(trimmed, "*") {
			continue
		}
		if !inBlock {
			clean := trimmed
			clean = strings.TrimPrefix(clean, "export ")
			clean = strings.TrimPrefix(clean, "default ")
			clean = strings.TrimPrefix(clean, "abstract ")
			clean = strings.TrimPrefix(clean, "declare ")
			if matchDeclKeywordTarget(clean, "class", typeName) || matchDeclKeywordTarget(clean, "interface", typeName) || matchDeclKeywordTarget(clean, "type", typeName) {
				defRel = rel
				defLine = lineNo
				if strings.Contains(trimmed, "{") {
					d := braceDelta(trimmed)
					if d > 0 {
						inBlock = true
						depth = d
					}
				}
			}
			continue
		}
		endIdx := i
		if depth == 1 && !strings.HasPrefix(trimmed, "}") {
			var collapsed string
			collapsed, endIdx = collapseMemberLineWindow(lines, i)
			if member := parseTSMemberName(collapsed); member != "" {
				members = append(members, repoMemberDecl{name: member, rel: rel, lineNo: lineNo, sig: cleanMemberSig(collapsed)})
			}
		}
		for k := i; k <= endIdx; k++ {
			depth += braceDelta(lines[k])
		}
		i = endIdx
		if depth <= 0 {
			inBlock = false
		}
	}
	return defRel, defLine, members
}

func parseTSMemberName(trimmed string) string {
	s := trimmed
	for {
		moved := false
		for _, mod := range []string{"public ", "private ", "protected ", "readonly ", "static ", "async ", "override ", "get ", "set "} {
			if strings.HasPrefix(s, mod) {
				s = strings.TrimSpace(s[len(mod):])
				moved = true
			}
		}
		if !moved {
			break
		}
	}
	id := leadingIdent(s)
	switch id {
	case "", "constructor", "if", "for", "while", "switch", "return", "throw", "try", "catch":
		return ""
	}
	rest := strings.TrimSpace(s[len(id):])
	if strings.HasPrefix(rest, "(") || strings.HasPrefix(rest, "<") || strings.HasPrefix(rest, ": ") || strings.HasPrefix(rest, ":") || strings.HasPrefix(rest, "?:") || strings.HasPrefix(rest, "?(") || strings.HasPrefix(rest, "?<") || strings.HasPrefix(rest, "!") || strings.HasPrefix(rest, "=") {
		return id
	}
	return ""
}

func parseRustTypeMembers(rel, typeName, content string) (defRel string, defLine int, members []repoMemberDecl) {
	inBlock := false
	isImpl := false
	depth := 0
	lines := strings.Split(content, "\n")
	for i := 0; i < len(lines); i++ {
		lineNo := i + 1
		trimmed := strings.TrimSpace(lines[i])
		if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "#[") {
			continue
		}
		if !inBlock {
			clean := strings.TrimPrefix(trimmed, "pub ")
			clean = strings.TrimSpace(strings.TrimPrefix(clean, "pub(crate) "))
			matched := false
			if matchDeclKeywordTarget(clean, "struct", typeName) || matchDeclKeywordTarget(clean, "enum", typeName) {
				matched = true
				isImpl = false
				if defRel == "" {
					defRel = rel
					defLine = lineNo
				}
			} else if matchRustImplTarget(clean, typeName) {
				matched = true
				isImpl = true
				if defRel == "" {
					defRel = rel
					defLine = lineNo
				}
			}
			if matched && strings.Contains(trimmed, "{") {
				d := braceDelta(trimmed)
				if d > 0 {
					inBlock = true
					depth = d
				}
			}
			continue
		}
		endIdx := i
		if depth == 1 && !strings.HasPrefix(trimmed, "}") {
			var collapsed string
			collapsed, endIdx = collapseMemberLineWindow(lines, i)
			if isImpl {
				if name, sig := parseDeclarationLine(collapsed); name != "" {
					members = append(members, repoMemberDecl{name: name, rel: rel, lineNo: lineNo, sig: cleanMemberSig(sig)})
				}
			} else {
				cleanField := strings.TrimPrefix(collapsed, "pub ")
				cleanField = strings.TrimSpace(strings.TrimPrefix(cleanField, "pub(crate) "))
				if field := leadingIdent(cleanField); field != "" && strings.Contains(cleanField, ":") {
					members = append(members, repoMemberDecl{name: field, rel: rel, lineNo: lineNo, sig: cleanMemberSig(collapsed)})
				}
			}
		}
		for k := i; k <= endIdx; k++ {
			depth += braceDelta(lines[k])
		}
		i = endIdx
		if depth <= 0 {
			inBlock = false
		}
	}
	return defRel, defLine, members
}

func matchRustImplTarget(trimmed, typeName string) bool {
	if !strings.HasPrefix(trimmed, "impl") {
		return false
	}
	rest := trimmed[len("impl"):]
	if rest == "" || (rest[0] != ' ' && rest[0] != '\t' && rest[0] != '<') {
		return false
	}
	rest = strings.TrimSpace(rest)
	if strings.HasPrefix(rest, "<") {
		if _, after, ok := strings.Cut(rest, ">"); ok {
			rest = strings.TrimSpace(after)
		}
	}
	if before, _, ok := strings.Cut(rest, "{"); ok {
		rest = before
	}
	if before, _, ok := strings.Cut(rest, " where "); ok {
		rest = before
	}
	rest = strings.TrimSpace(rest)
	if _, after, ok := strings.Cut(rest, " for "); ok {
		rest = strings.TrimSpace(after)
	}
	if sep := strings.LastIndex(rest, "::"); sep >= 0 && sep+2 < len(rest) {
		rest = rest[sep+2:]
	}
	if idx := strings.IndexByte(rest, '<'); idx > 0 {
		rest = rest[:idx]
	}
	return leadingIdent(rest) == typeName
}

func matchDeclKeywordTarget(trimmed, kw, typeName string) bool {
	if !strings.HasPrefix(trimmed, kw) {
		return false
	}
	rest := trimmed[len(kw):]
	if rest == "" || (rest[0] != ' ' && rest[0] != '\t') {
		return false
	}
	rest = strings.TrimSpace(rest)
	if typeName == "*" {
		return leadingIdent(rest) != ""
	}
	if !strings.HasPrefix(rest, typeName) {
		return false
	}
	tail := rest[len(typeName):]
	if tail == "" {
		return true
	}
	switch tail[0] {
	case ' ', '\t', '(', ':', '<', '{', '[', '=':
		return true
	default:
		return false
	}
}

func leadingWhitespaceCount(line string) int {
	n := 0
	for i := range len(line) {
		if line[i] != ' ' && line[i] != '\t' {
			break
		}
		n++
	}
	return n
}

func braceDelta(s string) int {
	d := 0
	for i := range len(s) {
		switch s[i] {
		case '{':
			d++
		case '}':
			d--
		}
	}
	return d
}

func nearMissSymbolSignatureLine(cwd, missingSym, modHint string) string {
	if policy.SourceHintsOff() {
		return ""
	}
	scanRoot := safeScanRoot(cwd)
	if scanRoot == "" || len(missingSym) < 4 {
		return ""
	}
	var paths []string
	_ = filepath.WalkDir(scanRoot, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil //nolint:nilerr // skip unreadable paths during near-miss lookup
		}
		if d.IsDir() {
			name := d.Name()
			if p != scanRoot && (strings.HasPrefix(name, ".") || isSkippedScanDir(name) || name == "__pycache__" || name == ".venv" || name == "target") {
				return filepath.SkipDir
			}
			return nil
		}
		if len(paths) >= 300 {
			return filepath.SkipAll
		}
		if !isCodeExtForSymbolScan(strings.ToLower(filepath.Ext(d.Name()))) {
			return nil
		}
		rel, rErr := filepath.Rel(scanRoot, p)
		if rErr != nil || strings.HasPrefix(rel, "..") {
			return nil //nolint:nilerr // ignore paths outside scanRoot
		}
		rel = filepath.ToSlash(rel)
		if isTestFilePath(rel) {
			return nil
		}
		paths = append(paths, rel)
		return nil
	})
	var best repoMemberDecl
	bestScore := 1 << 20
	for _, rel := range paths {
		raw, rErr := os.ReadFile(filepath.Join(scanRoot, filepath.FromSlash(rel)))
		if rErr != nil || len(raw) > 256<<10 {
			continue
		}
		modBonus := 0
		if modHint != "" && strings.Contains(strings.TrimSuffix(rel, filepath.Ext(rel)), modHint) {
			modBonus = 2
		}
		lines := strings.Split(string(raw), "\n")
		for i := 0; i < len(lines); i++ {
			startLine := i + 1
			trimmed := strings.TrimSpace(lines[i])
			if trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "#") {
				continue
			}
			collapsed, endIdx := collapseDeclarationWindow(lines, i)
			name, sig := parseDeclarationLine(collapsed)
			if endIdx > i {
				i = endIdx
			}
			if len(name) < 4 || sig == "" {
				continue
			}
			score, ok := nearMissScore(missingSym, name)
			if !ok {
				continue
			}
			rank := score - modBonus
			if rank < bestScore {
				bestScore = rank
				best = repoMemberDecl{name: name, rel: rel, lineNo: startLine, sig: clipDeclSignature(sig)}
			}
		}
	}
	if best.name == "" {
		return ""
	}
	return fmt.Sprintf("symbol near-match in repo — %s:%d: %s",
		search.SafePath(best.rel), best.lineNo, clipDecision(search.SafeText(best.sig), 160))
}

func nearMissScore(missing, cand string) (int, bool) {
	lowM := strings.ToLower(missing)
	lowC := strings.ToLower(cand)
	if lowM == lowC {
		return 0, true
	}
	dist := levenshteinDistance(lowM, lowC)
	pref := commonPrefixLength(lowM, lowC)
	suf := commonSuffixLength(lowM, lowC)
	maxLen := max(len(lowM), len(lowC))
	minLen := min(len(lowM), len(lowC))
	ok := dist <= 2 ||
		(maxLen >= 6 && dist <= 3 && (pref >= 3 || suf >= 4)) ||
		(minLen >= 5 && float64(minLen)/float64(maxLen) >= 0.6 && (strings.Contains(lowC, lowM) || strings.Contains(lowM, lowC))) ||
		(hasSharedIdentifierWord(missing, cand) && dist <= maxLen/2)
	if !ok {
		return 0, false
	}
	score := dist*4 - pref*2 - suf
	if hasSharedIdentifierWord(missing, cand) {
		score -= 2
	}
	return score, true
}

func hasSharedIdentifierWord(a, b string) bool {
	wordsA := splitIdentifierWords(a)
	wordsB := splitIdentifierWords(b)
	for _, wa := range wordsA {
		if len(wa) < 3 {
			continue
		}
		if slices.Contains(wordsB, wa) {
			return true
		}
	}
	return false
}
