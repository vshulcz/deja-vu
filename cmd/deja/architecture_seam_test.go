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
	var orderDecl *ast.ValueSpec
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Name.Name == "doctorMCPConfigs" {
				fn = d
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, ident := range vs.Names {
					if ident.Name == "doctorMCPOrder" {
						orderDecl = vs
					}
				}
			}
		}
	}
	if fn == nil || fn.Body == nil {
		t.Fatal("doctorMCPConfigs not found in doctor_mcp.go")
	}
	if orderDecl == nil || len(orderDecl.Values) != 1 {
		t.Fatal("doctorMCPOrder not found in doctor_mcp.go")
	}

	sawMCPRowsCall := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		if _, isComp := n.(*ast.CompositeLit); isComp {
			t.Fatal("doctorMCPConfigs must not contain manual composite literals")
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		ident, ok := call.Fun.(*ast.Ident)
		if ok && ident.Name == "doctorMCPRows" {
			sawMCPRowsCall = true
		}
		return true
	})
	if !sawMCPRowsCall {
		t.Fatal("doctorMCPConfigs must delegate to doctorMCPRows")
	}

	orderLit, ok := orderDecl.Values[0].(*ast.CompositeLit)
	if !ok {
		t.Fatalf("doctorMCPOrder must be a composite literal, got %T", orderDecl.Values[0])
	}
	seen := map[string]bool{}
	doctorRows := make([]string, 0, len(orderLit.Elts))
	for _, elt := range orderLit.Elts {
		lit, ok := elt.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			t.Fatalf("doctorMCPOrder element must be a string literal, got %T", elt)
		}
		name, err := strconv.Unquote(lit.Value)
		if err != nil {
			t.Fatalf("unquote %s: %v", lit.Value, err)
		}
		if seen[name] {
			t.Fatalf("duplicate entry %q in doctorMCPOrder", name)
		}
		seen[name] = true
		doctorRows = append(doctorRows, name)
	}
	if !slices.Equal(doctorRows, doctorMCPOrder) {
		t.Fatalf("parsed doctorMCPOrder %v != runtime doctorMCPOrder %v", doctorRows, doctorMCPOrder)
	}

	var registrySpecs []string
	var withoutMCP []string
	for _, d := range harnessRegistry().Descriptors() {
		if len(d.AllMCPSpecs("")) > 0 {
			registrySpecs = append(registrySpecs, d.Name)
		} else {
			withoutMCP = append(withoutMCP, d.Name)
		}
	}

	slices.Sort(doctorRows)
	slices.Sort(registrySpecs)
	slices.Sort(withoutMCP)

	if len(registrySpecs) != 50 {
		t.Fatalf("registered MCPSpec count = %d, want 50: %v", len(registrySpecs), registrySpecs)
	}
	if !slices.Equal(doctorRows, registrySpecs) {
		t.Fatalf("doctorMCPOrder %v != registered MCPSpec names %v", doctorRows, registrySpecs)
	}
	if !slices.Equal(withoutMCP, []string{"aider"}) {
		t.Fatalf("descriptors without MCP specs = %v, want [aider]", withoutMCP)
	}
}

func TestRegisteredMCPSpecsRoundTrip(t *testing.T) {
	hermeticEnv(t)
	prevReasonixCLI := reasonixCLI
	reasonixCLI = func() string { return "" }
	t.Cleanup(func() { reasonixCLI = prevReasonixCLI })

	exe := filepath.Join(t.TempDir(), "deja")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CRUSH_GLOBAL_CONFIG", filepath.Join(t.TempDir(), "crush"))

	var withoutMCP []string
	tested := 0
	for _, d := range harnessRegistry().Descriptors() {
		name := d.Name
		if len(d.AllMCPSpecs(exe)) == 0 {
			withoutMCP = append(withoutMCP, name)
			continue
		}
		tested++
		t.Run(name, func(t *testing.T) {
			hermeticEnv(t)
			t.Setenv("CRUSH_GLOBAL_CONFIG", filepath.Join(t.TempDir(), "crush"))
			rows := doctorMCPRows(name)
			if len(rows) == 0 {
				t.Fatalf("%s returned zero doctor MCP rows", name)
			}
			for _, row := range rows {
				if row.wired(row.path) {
					t.Fatalf("%s unexpectedly wired before install at %s", name, row.path)
				}
			}
			res, err := wireRegisteredMCP(name, exe, false)
			if err != nil {
				t.Fatalf("wire %s: %v", name, err)
			}
			if res.Action != "created" {
				t.Fatalf("wire %s Action = %q, want created", name, res.Action)
			}
			for _, row := range doctorMCPRows(name) {
				if !row.wired(row.path) {
					t.Fatalf("%s not reported wired after install at %s", name, row.path)
				}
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
			if res.Action != "removed" && (name != "muse" || res.Action != "updated") {
				t.Fatalf("unwire %s Action = %q, want removed", name, res.Action)
			}
			for _, row := range doctorMCPRows(name) {
				if row.wired(row.path) {
					t.Fatalf("%s still reported wired after uninstall at %s", name, row.path)
				}
			}
		})
	}
	slices.Sort(withoutMCP)
	if !slices.Equal(withoutMCP, []string{"aider"}) {
		t.Fatalf("descriptors without MCP = %v, want [aider]", withoutMCP)
	}
	if tested != 50 {
		t.Fatalf("tested %d MCP descriptors, want 50", tested)
	}
}
