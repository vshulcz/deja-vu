package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestInternalAppImportPurity(t *testing.T) {
	allowed := map[string]bool{
		"github.com/vshulcz/deja-vu/internal/digest":  true,
		"github.com/vshulcz/deja-vu/internal/model":   true,
		"github.com/vshulcz/deja-vu/internal/query":   true,
		"github.com/vshulcz/deja-vu/internal/search":  true,
		"github.com/vshulcz/deja-vu/internal/sources": true,
		"github.com/vshulcz/deja-vu/internal/utf8cut": true,
	}

	paths, err := filepath.Glob(filepath.Join("..", "..", "internal", "app", "*.go"))
	if err != nil {
		t.Fatalf("glob internal/app: %v", err)
	}

	fset := token.NewFileSet()
	checked := 0
	for _, path := range paths {
		if strings.HasSuffix(filepath.Base(path), "_test.go") {
			continue
		}
		checked++
		file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s imports: %v", path, err)
		}
		for _, imp := range file.Imports {
			unquoted, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("unquote import %s in %s: %v", imp.Path.Value, path, err)
			}
			if !strings.HasPrefix(unquoted, "github.com/vshulcz/deja-vu/") {
				continue
			}
			if !allowed[unquoted] {
				t.Errorf("%s imports disallowed internal package %q", path, unquoted)
			}
		}
	}
	if checked == 0 {
		t.Fatal("checked 0 non-test files in internal/app")
	}
}

func TestDoctorMCPRowsMatchRegisteredSpecs(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "doctor_mcp.go", nil, 0)
	if err != nil {
		t.Fatalf("parse doctor_mcp.go: %v", err)
	}

	var fn *ast.FuncDecl
	for _, decl := range file.Decls {
		if candidate, ok := decl.(*ast.FuncDecl); ok && candidate.Name.Name == "doctorMCPConfigs" {
			fn = candidate
			break
		}
	}
	if fn == nil || fn.Body == nil {
		t.Fatal("doctorMCPConfigs not found in doctor_mcp.go")
	}

	seen := map[string]bool{}
	var doctorRows []string
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		ident, ok := call.Fun.(*ast.Ident)
		if !ok || ident.Name != "doctorMCPRow" {
			return true
		}
		if len(call.Args) != 1 {
			t.Fatalf("doctorMCPRow expected 1 argument, got %d", len(call.Args))
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			t.Fatalf("doctorMCPRow argument must be a string literal, got %T", call.Args[0])
		}
		name, err := strconv.Unquote(lit.Value)
		if err != nil {
			t.Fatalf("unquote %s: %v", lit.Value, err)
		}
		if seen[name] {
			t.Fatalf("duplicate doctorMCPRow(%q) in doctorMCPConfigs", name)
		}
		seen[name] = true
		doctorRows = append(doctorRows, name)
		return true
	})

	var registrySpecs []string
	for _, d := range harnessRegistry().Descriptors() {
		if d.MCPSpec != nil {
			registrySpecs = append(registrySpecs, d.Name)
		}
	}

	slices.Sort(doctorRows)
	slices.Sort(registrySpecs)

	if len(registrySpecs) != 38 {
		t.Fatalf("registered MCPSpec count = %d, want 38: %v", len(registrySpecs), registrySpecs)
	}
	if !slices.Equal(doctorRows, registrySpecs) {
		t.Fatalf("doctorMCPRow calls %v != registered MCPSpec names %v", doctorRows, registrySpecs)
	}
}

func TestRegisteredMCPSpecsRoundTrip(t *testing.T) {
	hermeticEnv(t)
	exe := filepath.Join(t.TempDir(), "deja")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CRUSH_GLOBAL_CONFIG", filepath.Join(t.TempDir(), "crush"))

	for _, name := range []string{"crush", "kiro", "windsurf", "openclaw", "cherrystudio"} {
		t.Run(name, func(t *testing.T) {
			row := doctorMCPRow(name)
			if row.wired(row.path) {
				t.Fatalf("%s unexpectedly wired before install at %s", name, row.path)
			}
			res, err := wireRegisteredMCP(name, exe, false)
			if err != nil {
				t.Fatalf("wire %s: %v", name, err)
			}
			if res.Action != "created" {
				t.Fatalf("wire %s Action = %q, want created", name, res.Action)
			}
			row = doctorMCPRow(name)
			if !row.wired(row.path) {
				t.Fatalf("%s not reported wired after install at %s", name, row.path)
			}
			res, err = wireRegisteredMCP(name, exe, false)
			if err != nil {
				t.Fatalf("re-wire %s: %v", name, err)
			}
			if res.Action != "unchanged" {
				t.Fatalf("re-wire %s Action = %q, want unchanged", name, res.Action)
			}
			func() {
				prev := removingWiring
				removingWiring = true
				defer func() { removingWiring = prev }()
				res, err = wireRegisteredMCP(name, exe, true)
			}()
			if err != nil {
				t.Fatalf("unwire %s: %v", name, err)
			}
			if res.Action != "removed" {
				t.Fatalf("unwire %s Action = %q, want removed", name, res.Action)
			}
			if row.wired(row.path) {
				t.Fatalf("%s still reported wired after uninstall at %s", name, row.path)
			}
		})
	}
}
