package main

import (
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

type testCallSource struct {
	file string
}

func (src *testCallSource) resolve(root string, cand callCandidate) (string, int, string) {
	if cand.qualifier != "" {
		// Only Python tests use the Python module lookup. Receiver lookup applies to all tests.
		rel, n, sig := findQualifiedMember(root, cand.qualifier, cand.name, filepath.Ext(src.file) == ".py")
		// Member lookup also returns fields and types from other languages.
		if rel != "" && !isTestFilePath(rel) && testLanguage(src.file) == testLanguage(rel) && strings.Contains(sig, "(") {
			return rel, n, sig
		}
	}
	// Package calls such as demo.InstallThing in package demo_test, Rust
	// crate:: and super:: paths, and Python aliases use the same fallback
	// as bare calls. Matching the language keeps Go out.String() away from
	// out.py. Requiring a plain function excludes unrelated String methods
	// and keeps a local read() from matching def read(self, n: int) or
	// pub fn read(&self).
	rel, n, sig := findSymbolDeclarationInRepo(root, cand.name)
	if rel == "" || isTestFilePath(rel) || testLanguage(src.file) != testLanguage(rel) || !plainTestFunction(root, rel, n, sig, cand.name) {
		return "", 0, ""
	}
	return rel, n, sig
}

func testLanguage(file string) string {
	ext := filepath.Ext(file)
	switch ext {
	case ".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx":
		return ".js"
	}
	return ext
}

func plainTestFunction(root, rel string, n int, sig, name string) bool {
	id, _ := parseDeclarationLine(sig)
	if id != name {
		return false
	}
	if path.Ext(rel) == ".go" {
		rest, ok := strings.CutPrefix(sig, "func ")
		return ok && !strings.HasPrefix(strings.TrimSpace(rest), "(")
	}
	raw, _, ok := readBoundedRepoSource(filepath.Join(root, rel), 256<<10)
	if !ok {
		return false
	}
	lines := strings.Split(raw, "\n")
	if n < 1 || n > len(lines) {
		return false
	}
	top := changeLineIndent(lines[n-1]) == 0
	_, params, _ := strings.Cut(sig, "(")
	switch testLanguage(rel) {
	case ".js":
		s := strings.TrimPrefix(sig, "export ")
		s = strings.TrimPrefix(s, "default ")
		return top && strings.HasPrefix(strings.TrimPrefix(s, "async "), "function ")
	case ".py":
		// Column zero excludes nested methods even across docstrings. We skip
		// module-level defs inside if/try because a wrong target is more costly.
		first := leadingIdent(strings.TrimSpace(params))
		return top && first != "self" && first != "cls" && strings.HasPrefix(strings.TrimPrefix(sig, "async "), "def ")
	case ".rs":
		s := strings.TrimPrefix(sig, "pub ")
		return strings.HasPrefix(strings.TrimPrefix(s, "async "), "fn ") && rustModuleScope(strings.Join(lines[:n-1], "\n"))
	}
	return false
}

var (
	rustTestLiterals = regexp.MustCompile(`//[^\n]*|(?s:/\*.*?\*/|r##".*?"##|r#".*?"#|r".*?")|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])'`)
	rustModuleHeader = regexp.MustCompile(`\bmod\s+\w+\s*$`)
)

// Check every enclosing block because a module inside a function is local.
// A where clause can put the brace several lines below an impl or trait,
// and a literal such as '{' does not open a block.
func rustModuleScope(before string) bool {
	code := rustTestLiterals.ReplaceAllString(before, " ")
	depth := 0
	for i := len(code) - 1; i >= 0; i-- {
		switch code[i] {
		case '}':
			depth++
		case '{':
			if depth == 0 {
				start := strings.LastIndexAny(code[:i], "{};") + 1
				if !rustModuleHeader.MatchString(code[start:i]) {
					return false
				}
				continue
			}
			depth--
		}
	}
	return depth == 0
}
