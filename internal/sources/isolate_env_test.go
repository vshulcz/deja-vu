package sources

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestIsolateEnvCoversAllSourcesGetenv(t *testing.T) {
	covered := map[string]bool{
		"PATH": true, // process lookup path, not a session store root
	}
	for _, key := range isolatedHarnessEnvVars {
		covered[key] = true
	}
	for key := range redirectedBaseEnv(t.TempDir()) {
		covered[key] = true
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, parseErr := parser.ParseFile(fset, name, nil, 0)
		if parseErr != nil {
			t.Fatalf("parse %s: %v", name, parseErr)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			var fn string
			switch fun := call.Fun.(type) {
			case *ast.SelectorExpr:
				fn = fun.Sel.Name
			case *ast.Ident:
				fn = fun.Name
			}
			if fn != "Getenv" && fn != "LookupEnv" && fn != "envRootOverride" {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			key, unqErr := strconv.Unquote(lit.Value)
			if unqErr != nil || key == "" {
				return true
			}
			if strings.HasPrefix(key, "DEJA_") {
				return true
			}
			if !covered[key] {
				t.Errorf("%s reads env var %q via %s, which is not covered by IsolateEnv", name, key, fn)
			}
			return true
		})
	}
}

func TestIsolateEnvUnsetsOverridesAndRestores(t *testing.T) {
	t.Setenv("CODEARTS_HOME", "/host/codearts")
	t.Setenv("DEJA_CODEARTS_ROOT", "/host/codearts-root")
	t.Setenv("DEJA_HERMES_PG_DSN", "postgres://invalid.local/deja")
	t.Setenv("DEJA_EMBED_URL", "http://127.0.0.1:18080")
	t.Setenv("HOME", "/host/home")

	prevUnset := "DEJA_QODER_ROOT"
	_ = os.Unsetenv(prevUnset)

	root := t.TempDir()
	claudeRoot := filepath.Join(root, "claude")
	restore := IsolateEnv(root, map[string]string{
		"DEJA_CLAUDE_ROOT": claudeRoot,
	}, "DEJA_EMBED")

	if got, ok := os.LookupEnv("CODEARTS_HOME"); ok {
		t.Fatalf("CODEARTS_HOME still set to %q", got)
	}
	if got, ok := os.LookupEnv("DEJA_CODEARTS_ROOT"); ok {
		t.Fatalf("DEJA_CODEARTS_ROOT still set to %q", got)
	}
	if got, ok := os.LookupEnv("DEJA_HERMES_PG_DSN"); ok {
		t.Fatalf("DEJA_HERMES_PG_DSN still set to %q", got)
	}
	if got := os.Getenv("DEJA_EMBED_URL"); got != "http://127.0.0.1:18080" {
		t.Fatalf("DEJA_EMBED_URL = %q, want preserved", got)
	}
	if got := os.Getenv("DEJA_CLAUDE_ROOT"); got != claudeRoot {
		t.Fatalf("DEJA_CLAUDE_ROOT = %q, want %q", got, claudeRoot)
	}
	if got := os.Getenv("HOME"); got != root {
		t.Fatalf("HOME = %q, want %q", got, root)
	}
	if got, ok := os.LookupEnv(prevUnset); ok {
		t.Fatalf("%s unexpectedly set to %q", prevUnset, got)
	}

	restore()

	if got := os.Getenv("CODEARTS_HOME"); got != "/host/codearts" {
		t.Fatalf("restored CODEARTS_HOME = %q", got)
	}
	if got := os.Getenv("DEJA_CODEARTS_ROOT"); got != "/host/codearts-root" {
		t.Fatalf("restored DEJA_CODEARTS_ROOT = %q", got)
	}
	if got := os.Getenv("DEJA_HERMES_PG_DSN"); got != "postgres://invalid.local/deja" {
		t.Fatalf("restored DEJA_HERMES_PG_DSN = %q", got)
	}
	if got := os.Getenv("HOME"); got != "/host/home" {
		t.Fatalf("restored HOME = %q", got)
	}
	if _, ok := os.LookupEnv(prevUnset); ok {
		t.Fatalf("restored %s should remain unset", prevUnset)
	}
	if _, ok := os.LookupEnv("DEJA_CLAUDE_ROOT"); ok {
		t.Fatalf("restored DEJA_CLAUDE_ROOT should be unset")
	}
}
