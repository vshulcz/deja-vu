package atomicfile

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var internalRenameAllowlist = map[string]bool{
	"internal/atomicfile/atomicfile.go": true,
	"internal/index/store_swap.go":      true,
	"internal/vault/archive.go":         true,
	"internal/harness/spec.go":          true,
}

var cmdWriteFileAllowlist = map[string]bool{
	"cmd/deja/bench_ingest.go":        true,
	"cmd/deja/bench_read.go":          true,
	"cmd/deja/codex_hook_trust.go":    true,
	"cmd/deja/guidance.go":            true,
	"cmd/deja/install_antigravity.go": true,
	"cmd/deja/install_config_io.go":   true,
	"cmd/deja/install_gemini.go":      true,
	"cmd/deja/install_goose.go":       true,
	"cmd/deja/install_reasonix.go":    true,
	"cmd/deja/launcher.go":            true,
	"cmd/deja/restore.go":             true,
	"cmd/deja/secrets_scrub.go":       true,
	"cmd/deja/statscard.go":           true,
	"cmd/deja/statshtml.go":           true,
	"cmd/deja/view.go":                true,
}

func osImport(file *ast.File) (alias string, dot bool) {
	for _, imp := range file.Imports {
		if strings.Trim(imp.Path.Value, `"`) != "os" {
			continue
		}
		if imp.Name == nil {
			return "os", false
		}
		switch imp.Name.Name {
		case ".":
			return "", true
		case "_":
			return "", false
		default:
			return imp.Name.Name, false
		}
	}
	return "", false
}

func checkAtomicWriteAST(fset *token.FileSet, rel string, file *ast.File) []string {
	osAlias, dotImport := osImport(file)
	if dotImport {
		return []string{fmt.Sprintf("%s: dot-import of os is forbidden", rel)}
	}
	if osAlias == "" {
		return nil
	}
	var violations []string
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok || id.Name != osAlias {
			return true
		}
		pos := fset.Position(sel.Pos())
		switch sel.Sel.Name {
		case "WriteFile":
			if strings.HasPrefix(rel, "internal/") {
				violations = append(violations, fmt.Sprintf("%s:%d: raw %s.WriteFile forbidden in internal/; use atomicfile.Write or Store", rel, pos.Line, osAlias))
			} else if strings.HasPrefix(rel, "cmd/") && !cmdWriteFileAllowlist[rel] {
				violations = append(violations, fmt.Sprintf("%s:%d: raw %s.WriteFile forbidden outside frozen cmd/deja allowlist; use atomicfile.Write", rel, pos.Line, osAlias))
			}
		case "Rename":
			if strings.HasPrefix(rel, "internal/") && !internalRenameAllowlist[rel] {
				violations = append(violations, fmt.Sprintf("%s:%d: raw %s.Rename forbidden outside allowlist; use atomicfile.Publish or Stage", rel, pos.Line, osAlias))
			}
		}
		return true
	})
	return violations
}

func TestAtomicWriteGuardAllowlistsAndRepo(t *testing.T) {
	repoRoot := filepath.Join("..", "..")
	for _, allow := range []map[string]bool{internalRenameAllowlist, cmdWriteFileAllowlist} {
		for rel := range allow {
			if _, err := os.Stat(filepath.Join(repoRoot, filepath.FromSlash(rel))); err != nil {
				t.Errorf("stale allowlist entry %s: %v", rel, err)
			}
		}
	}

	fset := token.NewFileSet()
	var checked int
	for _, root := range []string{filepath.Join(repoRoot, "cmd"), filepath.Join(repoRoot, "internal")} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				name := d.Name()
				if name == "testdata" || strings.HasPrefix(name, ".") {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			rel, err := filepath.Rel(repoRoot, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			checked++

			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", rel, err)
			}
			for _, v := range checkAtomicWriteAST(fset, rel, file) {
				t.Error(v)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	if checked == 0 {
		t.Fatal("walked zero non-test Go files")
	}
}

func TestAtomicWriteGuardCatchesViolations(t *testing.T) {
	cases := []struct {
		name      string
		rel       string
		src       string
		wantCount int
		wantSub   string
	}{
		{
			name:      "dotImportOS",
			rel:       "internal/example/bad.go",
			src:       "package example\nimport . \"os\"\nvar _ = WriteFile\n",
			wantCount: 1,
			wantSub:   "dot-import of os is forbidden",
		},
		{
			name:      "internalWriteFile",
			rel:       "internal/example/bad.go",
			src:       "package example\nimport \"os\"\nfunc f() { _ = os.WriteFile(\"x\", nil, 0o600) }\n",
			wantCount: 1,
			wantSub:   "raw os.WriteFile forbidden in internal/",
		},
		{
			name:      "aliasedInternalRename",
			rel:       "internal/example/bad.go",
			src:       "package example\nimport stdos \"os\"\nvar r = stdos.Rename\n",
			wantCount: 1,
			wantSub:   "raw stdos.Rename forbidden outside allowlist",
		},
		{
			name:      "cmdUnlistedWriteFile",
			rel:       "cmd/deja/unlisted.go",
			src:       "package main\nimport \"os\"\nfunc f() { _ = os.WriteFile(\"x\", nil, 0o600) }\n",
			wantCount: 1,
			wantSub:   "raw os.WriteFile forbidden outside frozen cmd/deja allowlist",
		},
		{
			name:      "allowlistedCmdWriteFile",
			rel:       "cmd/deja/view.go",
			src:       "package main\nimport \"os\"\nfunc f() { _ = os.WriteFile(\"x\", nil, 0o600) }\n",
			wantCount: 0,
		},
		{
			name:      "methodWriteFileOnRootNotFlagged",
			rel:       "internal/example/ok.go",
			src:       "package example\nimport \"os\"\nfunc f(r *os.Root) { _ = r.WriteFile(\"x\", nil, 0o600) }\n",
			wantCount: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, tc.rel, tc.src, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", tc.rel, err)
			}
			got := checkAtomicWriteAST(fset, tc.rel, file)
			if len(got) != tc.wantCount {
				t.Fatalf("violations = %v (len %d), want %d", got, len(got), tc.wantCount)
			}
			if tc.wantSub != "" && !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, tc.wantSub) }) {
				t.Fatalf("violations = %v, want substring %q", got, tc.wantSub)
			}
		})
	}
}
