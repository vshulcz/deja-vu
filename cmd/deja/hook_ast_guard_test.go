package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestHookASTGuard(t *testing.T) {
	files, err := filepath.Glob("hook_*.go")
	if err != nil {
		t.Fatalf("glob hook_*.go: %v", err)
	}
	if len(files) == 0 {
		t.Fatal("no hook_*.go files found")
	}

	fset := token.NewFileSet()
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}

		filepathAliases := map[string]bool{}
		indexAliases := map[string]bool{}
		for _, imp := range f.Imports {
			impPath, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				continue
			}
			alias := ""
			if imp.Name != nil {
				alias = imp.Name.Name
			} else {
				alias = filepath.Base(impPath)
			}
			switch impPath {
			case "path/filepath":
				filepathAliases[alias] = true
			case "github.com/vshulcz/deja-vu/internal/index":
				indexAliases[alias] = true
			}
		}

		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			pos := fset.Position(call.Pos())
			if filepathAliases[pkg.Name] && sel.Sel.Name == "WalkDir" {
				if path != "hook_repo_files.go" && path != "hook_symbol_map.go" {
					t.Errorf("%s:%d: disallowed filepath.WalkDir in hook code; use orientRepoTree / cachedRepoFiles", path, pos.Line)
				}
			}
			if indexAliases[pkg.Name] {
				switch sel.Sel.Name {
				case "Ensure", "EnsureForSearch", "Build":
					if path != "hook_embed.go" {
						t.Errorf("%s:%d: disallowed index.%s in hook code; only hook_embed.go may build indexes", path, pos.Line, sel.Sel.Name)
					}
				}
			}
			return true
		})
	}
}
