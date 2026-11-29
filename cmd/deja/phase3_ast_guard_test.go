package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestPhase3ArchitectureContracts(t *testing.T) {
	hermeticEnv(t)

	repoRoot := filepath.Clean(filepath.Join("..", ".."))
	fset := token.NewFileSet()
	xdgVars := map[string]bool{
		"XDG_CONFIG_HOME": true,
		"XDG_DATA_HOME":   true,
		"XDG_STATE_HOME":  true,
		"XDG_CACHE_HOME":  true,
	}

	var scanned int
	for _, root := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(repoRoot, root), func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			scanned++
			rel, err := filepath.Rel(repoRoot, path)
			if err != nil {
				return err
			}
			slashRel := filepath.ToSlash(rel)

			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}

			osAlias, utf8Alias := "os", "utf8"
			for _, imp := range file.Imports {
				p, uerr := strconv.Unquote(imp.Path.Value)
				if uerr != nil {
					continue
				}
				if p == "os" && imp.Name != nil && imp.Name.Name != "_" && imp.Name.Name != "." {
					osAlias = imp.Name.Name
				}
				if p == "unicode/utf8" && imp.Name != nil && imp.Name.Name != "_" && imp.Name.Name != "." {
					utf8Alias = imp.Name.Name
				}
			}

			allowXDG := strings.HasPrefix(slashRel, "internal/ospaths/")
			allowRuneStart := strings.HasPrefix(slashRel, "internal/utf8cut/") || slashRel == "internal/redact/find.go"

			ast.Inspect(file, func(n ast.Node) bool {
				switch node := n.(type) {
				case *ast.CallExpr:
					if allowXDG {
						return true
					}
					sel, ok := node.Fun.(*ast.SelectorExpr)
					if !ok {
						return true
					}
					id, ok := sel.X.(*ast.Ident)
					if !ok || id.Name != osAlias {
						return true
					}
					if sel.Sel.Name != "Getenv" && sel.Sel.Name != "LookupEnv" {
						return true
					}
					if len(node.Args) == 1 {
						if lit, ok := node.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
							if v, uerr := strconv.Unquote(lit.Value); uerr == nil && xdgVars[v] {
								pos := fset.Position(node.Pos())
								t.Errorf("%s:%d: raw %s.%s(%q) outside internal/ospaths", slashRel, pos.Line, osAlias, sel.Sel.Name, v)
							}
						}
					}
				case *ast.ForStmt:
					if allowRuneStart || node.Cond == nil {
						return true
					}
					ast.Inspect(node.Cond, func(cn ast.Node) bool {
						sel, ok := cn.(*ast.SelectorExpr)
						if !ok || sel.Sel.Name != "RuneStart" {
							return true
						}
						if id, ok := sel.X.(*ast.Ident); ok && id.Name == utf8Alias {
							pos := fset.Position(node.Pos())
							t.Errorf("%s:%d: ad-hoc %s.RuneStart loop condition outside internal/utf8cut", slashRel, pos.Line, utf8Alias)
						}
						return true
					})
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	if scanned == 0 {
		t.Fatal("scanned 0 Go files")
	}

	checks := existingTargetChecks()
	if len(checks) == 0 {
		t.Fatal("existingTargetChecks returned empty map")
	}
	for target := range checks {
		if !knownInstallTarget(target) {
			t.Errorf("existingTargetChecks target %q is not registered in knownInstallTarget", target)
		}
	}
}
