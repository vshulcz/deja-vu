package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestGitLineCommitAndRemovedLinesNonASCIIAndBrackets(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}

	repo := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", repo}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}

	runGit("init")
	runGit("config", "user.name", "Test User")
	runGit("config", "user.email", "test@example.com")
	// Force default git path quoting so the test reproduces regardless of user
	// global git config.
	runGit("config", "core.quotepath", "true")

	cases := []struct {
		name    string
		rel     string
		oldLine string
		newLine string
	}{
		{
			name:    "non-ascii filename",
			rel:     "pkg/café.go",
			oldLine: "const retryBudgetLimit = 10 // old budget value",
			newLine: "const retryBudgetLimit = 42 // updated budget value",
		},
		{
			name:    "bracketed route filename",
			rel:     "app/users/[id]/page.tsx",
			oldLine: "export const cachePolicyWindow = 'no-store-initial'",
			newLine: "export const cachePolicyWindow = 'revalidate-60s'",
		},
	}

	for _, tc := range cases {
		full := filepath.Join(repo, filepath.FromSlash(tc.rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("header\n"+tc.oldLine+"\nfooter\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Add a sibling file that a non-literal glob pathspec `app/users/[id]/page.tsx`
	// matches so we verify gitRemovedLines uses :(top,literal).
	globSibling := filepath.Join(repo, filepath.FromSlash("app/users/i/page.tsx"))
	if err := os.MkdirAll(filepath.Dir(globSibling), 0o755); err != nil {
		t.Fatal(err)
	}
	const siblingOldLine = "export const unrelatedGlobSiblingValue = 'old-sibling-value'"
	const siblingNewLine = "export const unrelatedGlobSiblingValue = 'new-sibling-value'"
	if err := os.WriteFile(globSibling, []byte("header\n"+siblingOldLine+"\nfooter\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	runGit("add", ".")
	runGit("commit", "-m", "initial")

	for _, tc := range cases {
		full := filepath.Join(repo, filepath.FromSlash(tc.rel))
		if err := os.WriteFile(full, []byte("header\n"+tc.newLine+"\nfooter\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(globSibling, []byte("header\n"+siblingNewLine+"\nfooter\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".")
	runGit("commit", "-m", "update values")

	siblingKey := blameSpanKey(siblingOldLine)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			full := filepath.Join(repo, filepath.FromSlash(tc.rel))
			c, why := gitLineCommit(full, 2)
			if why != "" {
				t.Fatalf("gitLineCommit(%q, 2): %s", tc.rel, why)
			}
			if c.File != tc.rel {
				t.Fatalf("gitLineCommit File = %q, want %q", c.File, tc.rel)
			}
			removed := gitRemovedLines(full, c)
			wantKey := blameSpanKey(tc.oldLine)
			if !removed[wantKey] {
				t.Fatalf("gitRemovedLines(%q) = %v, missing removed line key %q", tc.rel, removed, wantKey)
			}
			if removed[siblingKey] {
				t.Fatalf("gitRemovedLines(%q) leaked glob-matched sibling line %q: %v", tc.rel, siblingKey, removed)
			}
		})
	}
}
