package proc

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

func TestNoRawExecCommandOutsideProc(t *testing.T) {
	t.Parallel()
	repoRoot := filepath.Join("..", "..")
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
			if strings.HasPrefix(rel, "internal/proc/") {
				return nil
			}
			checked++

			file, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", rel, err)
			}
			for _, msg := range checkNoRawExecInFile(fset, rel, file) {
				t.Error(msg)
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

func TestNoRawExecGuardCatchesSyscallExec(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		src      string
		wantHits int
	}{
		{
			name:     "syscall.Exec",
			src:      "package p\nimport \"syscall\"\nfunc f() { _ = syscall.Exec(\"a\", nil, nil) }\n",
			wantHits: 1,
		},
		{
			name:     "aliased syscall.Exec",
			src:      "package p\nimport sc \"syscall\"\nfunc f() { _ = sc.Exec(\"a\", nil, nil) }\n",
			wantHits: 1,
		},
		{
			name:     "unix.Exec",
			src:      "package p\nimport \"golang.org/x/sys/unix\"\nfunc f() { _ = unix.Exec(\"a\", nil, nil) }\n",
			wantHits: 1,
		},
		{
			name:     "unrelated syscall stays allowed",
			src:      "package p\nimport \"syscall\"\nfunc f() { _ = syscall.Kill(1, 0) }\n",
			wantHits: 0,
		},
	}
	for _, tc := range cases {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, tc.name+".go", tc.src, 0)
		if err != nil {
			t.Fatalf("%s: parse: %v", tc.name, err)
		}
		hits := checkNoRawExecInFile(fset, tc.name+".go", file)
		if len(hits) != tc.wantHits {
			t.Errorf("%s: got %d violations (%v), want %d", tc.name, len(hits), hits, tc.wantHits)
		}
	}
}

type rawExecSpec struct {
	pkgPath      string
	defaultAlias string
	funcs        map[string]string
}

var guardedRawExecs = []rawExecSpec{
	{
		pkgPath:      "os/exec",
		defaultAlias: "exec",
		funcs: map[string]string{
			"Command":        "use proc.Command (or proc.InteractiveCommandContext for foreground TTY)",
			"CommandContext": "use proc.CommandContext (or proc.InteractiveCommandContext for foreground TTY)",
		},
	},
	{
		pkgPath:      "syscall",
		defaultAlias: "syscall",
		funcs: map[string]string{
			"Exec": "use proc.ExecInteractive",
		},
	},
	{
		pkgPath:      "golang.org/x/sys/unix",
		defaultAlias: "unix",
		funcs: map[string]string{
			"Exec": "use proc.ExecInteractive",
		},
	},
}

func checkNoRawExecInFile(fset *token.FileSet, rel string, file *ast.File) []string {
	var errs []string
	banned := map[string]map[string]string{}
	for _, spec := range guardedRawExecs {
		alias, dot := findPkgAlias(file, spec.pkgPath, spec.defaultAlias)
		if dot {
			errs = append(errs, rel+": dot-import of "+spec.pkgPath+" is forbidden")
			continue
		}
		if alias != "" {
			banned[alias] = spec.funcs
		}
	}
	if len(banned) == 0 {
		return errs
	}
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		if funcs := banned[id.Name]; funcs != nil {
			if advice, hit := funcs[sel.Sel.Name]; hit {
				pos := fset.Position(call.Pos())
				errs = append(errs, fmt.Sprintf("%s:%d: raw %s.%s forbidden outside internal/proc; %s",
					rel, pos.Line, id.Name, sel.Sel.Name, advice))
			}
		}
		return true
	})
	return errs
}

func TestProcConstructorsApplyHideconsole(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "proc.go", nil, 0)
	if err != nil {
		t.Fatalf("parse proc.go: %v", err)
	}
	hideAlias := ""
	for _, imp := range file.Imports {
		if strings.Trim(imp.Path.Value, `"`) == "github.com/vshulcz/deja-vu/internal/hideconsole" {
			if imp.Name != nil {
				hideAlias = imp.Name.Name
			} else {
				hideAlias = "hideconsole"
			}
		}
	}
	if hideAlias == "" {
		t.Fatal("proc.go must import internal/hideconsole")
	}

	seen := map[string]bool{}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil || fn.Recv != nil {
			continue
		}
		name := fn.Name.Name
		if name != "Command" && name != "CommandContext" && name != "InteractiveCommandContext" {
			continue
		}
		seen[name] = true
		applied := false
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == hideAlias && sel.Sel.Name == "Apply" {
					applied = true
				}
			}
			return true
		})
		if name == "InteractiveCommandContext" && applied {
			t.Errorf("InteractiveCommandContext must not call hideconsole.Apply")
		}
		if name != "InteractiveCommandContext" && !applied {
			t.Errorf("%s must call hideconsole.Apply", name)
		}
	}
	for _, want := range []string{"Command", "CommandContext", "InteractiveCommandContext"} {
		if !seen[want] {
			t.Errorf("missing proc.%s", want)
		}
	}
}

func findPkgAlias(file *ast.File, pkgPath, defaultAlias string) (alias string, dot bool) {
	for _, imp := range file.Imports {
		if strings.Trim(imp.Path.Value, `"`) != pkgPath {
			continue
		}
		if imp.Name == nil {
			return defaultAlias, false
		}
		if imp.Name.Name == "." {
			return "", true
		}
		if imp.Name.Name == "_" {
			return "", false
		}
		return imp.Name.Name, false
	}
	return "", false
}
