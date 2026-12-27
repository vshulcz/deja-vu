package search

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestResolveBlamePathInRelativeSymbolAndLiteralColon(t *testing.T) {
	repoDir := t.TempDir()
	otherDir := t.TempDir()
	pkgDir := filepath.Join(repoDir, "pkg")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}

	poolFile := filepath.Join(pkgDir, "pool.go")
	src := "package pkg\n\nimport \"context\"\n\nfunc RunTask(ctx context.Context) error {\n\tif ctx == nil {\n\t\treturn nil\n\t}\n\treturn nil\n}\n"
	if err := os.WriteFile(poolFile, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}

	// Run from an unrelated working directory to match MCP / --project callers.
	t.Chdir(otherDir)

	target, err := ResolveBlamePathIn(repoDir, "pkg/pool.go:RunTask")
	if err != nil {
		t.Fatalf("ResolveBlamePathIn: %v", err)
	}
	if target.FullPath != poolFile || target.Symbol != "RunTask" || target.Line != 5 || target.EndLine != 10 || target.LineNote != "" {
		t.Fatalf("got %+v, want FullPath=%q Symbol=RunTask Line=5 EndLine=10 LineNote=\"\"", target, poolFile)
	}

	if runtime.GOOS != "windows" {
		literalColon := filepath.Join(pkgDir, "note.txt:draft")
		if writeErr := os.WriteFile(literalColon, []byte("hello\n"), 0o600); writeErr != nil {
			t.Fatal(writeErr)
		}
		litTarget, litErr := ResolveBlamePathIn(repoDir, "pkg/note.txt:draft")
		if litErr != nil {
			t.Fatalf("ResolveBlamePathIn literal colon: %v", litErr)
		}
		if litTarget.FullPath != literalColon || litTarget.Line != 0 || litTarget.LineNote != "" {
			t.Fatalf("literal colon target = %+v, want FullPath=%q Line=0 LineNote=\"\"", litTarget, literalColon)
		}
	}
}

func TestResolveBlamePathMultilineSymbolDeclarations(t *testing.T) {
	dir := t.TempDir()

	goFile := filepath.Join(dir, "worker.go")
	goSrc := `package worker

import "context"

type PoolID string

func Next() {
	_ = "next"
}

func RunTask(
	ctx context.Context,
	done chan struct{},
) (
	int,
	error,
) {
	<-done
	return 1, ctx.Err()
}
`
	if err := os.WriteFile(goFile, []byte(goSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	tsFile := filepath.Join(dir, "client.ts")
	tsSrc := `export async function fetchUser(
  id: string,
  retries: number,
): Promise<string> {
  const res = id + retries
  return res
}

export function allman(a: number)
{
  return a + 1
}
`
	if err := os.WriteFile(tsFile, []byte(tsSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	rsFile := filepath.Join(dir, "sched.rs")
	rsSrc := `pub fn schedule<T>(
    item: T,
) -> Option<T>
where
    T: Clone,
{
    Some(item.clone())
}
`
	if err := os.WriteFile(rsFile, []byte(rsSrc), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name      string
		spec      string
		wantStart int
		wantEnd   int
	}{
		{"go single-line type does not swallow next func", goFile + ":PoolID", 5, 5},
		{"go multiline signature with struct{} param and multiline returns", goFile + ":RunTask", 11, 20},
		{"ts multiline signature", tsFile + ":fetchUser", 1, 7},
		{"ts allman brace on next line", tsFile + ":allman", 9, 12},
		{"rust multiline signature with where clause", rsFile + ":schedule", 1, 8},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ResolveBlamePath(tc.spec)
			if err != nil {
				t.Fatalf("ResolveBlamePath(%q): %v", tc.spec, err)
			}
			if got.Line != tc.wantStart || got.EndLine != tc.wantEnd || got.LineNote != "" {
				t.Fatalf("got Line=%d EndLine=%d Note=%q, want Line=%d EndLine=%d",
					got.Line, got.EndLine, got.LineNote, tc.wantStart, tc.wantEnd)
			}
		})
	}
}
