package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestEveryTestPackageHasHermeticTestMain(t *testing.T) {
	hermeticEnv(t)

	repoRoot := filepath.Clean(filepath.Join("..", ".."))
	fset := token.NewFileSet()
	testFilesByDir := map[string][]string{}

	for _, root := range []string{"cmd", "internal"} {
		err := filepath.WalkDir(filepath.Join(repoRoot, root), func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() || !strings.HasSuffix(d.Name(), "_test.go") {
				return nil
			}
			dir := filepath.Dir(path)
			testFilesByDir[dir] = append(testFilesByDir[dir], path)
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
	if len(testFilesByDir) == 0 {
		t.Fatal("found zero test packages")
	}

	dirs := make([]string, 0, len(testFilesByDir))
	for dir := range testFilesByDir {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)

	const testenvImport = "github.com/vshulcz/deja-vu/internal/testenv"

	for _, dir := range dirs {
		rel, err := filepath.Rel(repoRoot, dir)
		if err != nil {
			t.Fatal(err)
		}
		slashDir := filepath.ToSlash(rel)
		isTestenvPkg := slashDir == "internal/testenv"

		var testMains []string
		for _, path := range testFilesByDir[dir] {
			file, perr := parser.ParseFile(fset, path, nil, 0)
			if perr != nil {
				t.Fatalf("parse %s: %v", path, perr)
			}
			testenvAlias := ""
			for _, imp := range file.Imports {
				p, uerr := strconv.Unquote(imp.Path.Value)
				if uerr != nil || p != testenvImport {
					continue
				}
				if imp.Name != nil && imp.Name.Name != "_" && imp.Name.Name != "." {
					testenvAlias = imp.Name.Name
				} else if imp.Name == nil {
					testenvAlias = "testenv"
				}
			}

			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Recv != nil || fn.Name.Name != "TestMain" {
					continue
				}
				pos := fset.Position(fn.Pos())
				loc := filepath.Base(path) + ":" + strconv.Itoa(pos.Line)
				testMains = append(testMains, loc)
				if !testMainCallsTestenv(fn, testenvAlias, isTestenvPkg) {
					t.Errorf("%s/%s: TestMain must scrub ambient env via testenv.Main or testenv.Scrub", slashDir, loc)
				}
			}
		}

		switch len(testMains) {
		case 0:
			t.Errorf("%s: missing TestMain calling testenv.Main", slashDir)
		case 1:
		default:
			t.Errorf("%s: expected 1 TestMain, found %d (%s)", slashDir, len(testMains), strings.Join(testMains, ", "))
		}
	}
}

func testMainCallsTestenv(fn *ast.FuncDecl, testenvAlias string, isTestenvPkg bool) bool {
	if fn.Body == nil {
		return false
	}
	found := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if found {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch fun := call.Fun.(type) {
		case *ast.SelectorExpr:
			id, ok := fun.X.(*ast.Ident)
			if ok && testenvAlias != "" && id.Name == testenvAlias && (fun.Sel.Name == "Main" || fun.Sel.Name == "Scrub") {
				found = true
				return false
			}
		case *ast.Ident:
			if isTestenvPkg && (fun.Name == "Main" || fun.Name == "Scrub") {
				found = true
				return false
			}
		}
		return true
	})
	return found
}

func TestSynchronousHooksAreReadOnlyAndNeverWalkStores(t *testing.T) {
	paths, err := filepath.Glob("hook*.go")
	if err != nil {
		t.Fatalf("glob hook*.go: %v", err)
	}
	paths = append(paths, "digest_cache.go")
	sort.Strings(paths)
	if len(paths) == 0 {
		t.Fatal("found no hook*.go files to check")
	}

	allowedHookSourcesLoad := map[string]bool{
		"LoadPromotedNotes":    true,
		"LoadNotes":            true,
		"LoadRepoMemory":       true,
		"LoadClaudeAutoMemory": true,
	}

	fset := token.NewFileSet()
	var violations []string
	seen := map[string]bool{}
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") || seen[p] {
			continue
		}
		seen[p] = true
		base := filepath.Base(p)
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}

		importsByAlias := make(map[string]string, len(f.Imports))
		for _, imp := range f.Imports {
			importPath, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("unquote import %s in %s: %v", imp.Path.Value, p, err)
			}
			alias := filepath.Base(importPath)
			if imp.Name != nil {
				alias = imp.Name.Name
			}
			importsByAlias[alias] = importPath
		}

		for _, decl := range f.Decls {
			fnName := ""
			if fn, ok := decl.(*ast.FuncDecl); ok {
				fnName = fn.Name.Name
			}
			allowIndexEnsure := base == "hook_embed.go" || (base == "digest_cache.go" && fnName == "runHookRefresh")

			ast.Inspect(decl, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				pos := fset.Position(call.Pos())
				switch fun := call.Fun.(type) {
				case *ast.Ident:
					if fun.Name == "requestWarmup" && base != "hook_readonly_seam.go" {
						violations = append(violations, p+":"+strconv.Itoa(pos.Line)+": direct requestWarmup call outside hook_readonly_seam.go")
					}
					switch fun.Name {
					case "orientRepoTree", "cachedRepoFiles", "loadRepoSymbolMap", "ensureRepoFileByRel":
						if base != "digest_cache.go" || fnName != "runHookRefresh" {
							violations = append(violations, p+":"+strconv.Itoa(pos.Line)+": synchronous hook calls "+fun.Name+" instead of hook* checkout cache seam")
						}
					}
				case *ast.SelectorExpr:
					pkgIdent, ok := fun.X.(*ast.Ident)
					if !ok {
						return true
					}
					pkgPath := importsByAlias[pkgIdent.Name]
					sel := fun.Sel.Name
					switch pkgPath {
					case "github.com/vshulcz/deja-vu/internal/index":
						switch {
						case sel == "RebuildInProgress":
							violations = append(violations, p+":"+strconv.Itoa(pos.Line)+": synchronous hook calls index.RebuildInProgress instead of requestWarmupIfIdle")
						case (strings.HasPrefix(sel, "Ensure") && !allowIndexEnsure) || sel == "Build" || sel == "Rebuild" || sel == "Import" || sel == "Forget":
							violations = append(violations, p+":"+strconv.Itoa(pos.Line)+": synchronous hook calls index."+sel)
						}
					case "github.com/vshulcz/deja-vu/internal/sources":
						if strings.HasPrefix(sel, "Discover") || (strings.HasPrefix(sel, "Load") && !allowedHookSourcesLoad[sel]) || strings.HasPrefix(sel, "Forget") || strings.HasPrefix(sel, "WriteBack") {
							violations = append(violations, p+":"+strconv.Itoa(pos.Line)+": synchronous hook calls sources."+sel)
						}
					case "path/filepath":
						if sel == "Walk" || sel == "WalkDir" {
							violations = append(violations, p+":"+strconv.Itoa(pos.Line)+": synchronous hook calls filepath."+sel)
						}
					}
				}
				return true
			})
		}
	}
	if len(violations) > 0 {
		t.Fatalf("synchronous hook read-only violations:\n%s", strings.Join(violations, "\n"))
	}
}

func TestQueryScopeAndValidationLiveInInternalApp(t *testing.T) {
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob *.go: %v", err)
	}
	sort.Strings(paths)
	if len(paths) == 0 {
		t.Fatal("found no *.go files in cmd/deja")
	}

	fset := token.NewFileSet()
	var violations []string
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", p, err)
		}
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Recv == nil {
					switch d.Name.Name {
					case "hasWindowsDrivePrefix", "pathProjectCandidatesFromString",
						"commandMentions", "isCommandWordRune", "firstCommandLine", "howScreenCommand",
						"writeEditContextLine", "looksLikeAPastedLine",
						"applySearchLadder", "withoutScoped", "unreadWithheld",
						"unreadEstimated", "unreadSessions", "aboutCount",
						"contextOthersNote", "bucketDayNote", "printSpawnEdges":
						pos := fset.Position(d.Pos())
						violations = append(violations, p+":"+strconv.Itoa(pos.Line)+": "+d.Name.Name+" must live in internal/app")
					}
				}
			case *ast.GenDecl:
				if d.Tok != token.VAR {
					continue
				}
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for _, ident := range vs.Names {
						if ident.Name == "knownRoles" {
							pos := fset.Position(ident.Pos())
							violations = append(violations, p+":"+strconv.Itoa(pos.Line)+": knownRoles must live in internal/app")
						}
					}
				}
			}
		}
	}
	if len(violations) > 0 {
		t.Fatalf("scope/validation duplication violations:\n%s", strings.Join(violations, "\n"))
	}
}
