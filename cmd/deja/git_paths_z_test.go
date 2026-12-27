package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

func initQuotedGitRepo(t *testing.T) (string, func(args ...string)) {
	t.Helper()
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
	runGit("config", "core.quotepath", "true")
	return repo, runGit
}

func TestChangedTaskFilesHandlesNonASCIIAndSpacedPaths(t *testing.T) {
	repo, runGit := initQuotedGitRepo(t)
	writeFile := func(rel, body string) {
		t.Helper()
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Commit an old spaced file and push it past git log -3 so only status sees
	// the staged rename.
	writeFile("old name.go", "package p\n")
	runGit("add", ".")
	runGit("commit", "-m", "add old spaced file")

	for _, rel := range []string{"c1.go", "c2.go", "pkg/résumé.go"} {
		writeFile(rel, "package p\n")
		runGit("add", ".")
		runGit("commit", "-m", "add "+rel)
	}

	// Clean working tree: git log -3 must return unquoted non-ASCII basename.
	logOnly := changedTaskFiles(repo)
	if !slices.Contains(logOnly, "résumé.go") {
		t.Fatalf("changedTaskFiles(clean) = %v, want résumé.go from git log", logOnly)
	}

	// Dirty working tree: staged rename with spaces, modified non-ASCII file,
	// and untracked spaced file.
	runGit("mv", "old name.go", "new name.go")
	writeFile("pkg/café.go", "package p\n")
	runGit("add", "pkg/café.go")
	writeFile("notes draft.md", "draft\n")

	got := changedTaskFiles(repo)
	for _, want := range []string{"new name.go", "café.go", "notes draft.md"} {
		if !slices.Contains(got, want) {
			t.Errorf("changedTaskFiles(dirty) = %v, missing %q", got, want)
		}
	}
	if slices.Contains(got, "old name.go") {
		t.Errorf("changedTaskFiles(dirty) = %v, should skip old rename path old name.go", got)
	}

	// End-to-end check that taskScores matches sessions mentioning those names.
	ss := []model.Session{
		{Harness: "claude", ID: "s1", Title: "edit café.go and notes draft.md"},
		{Harness: "claude", ID: "s2", Title: "unrelated work"},
	}
	scores, _ := taskScores(ss, got)
	if scores["claude:s1"] < 2 {
		t.Errorf("taskScores = %v, want claude:s1 to match café.go and notes draft.md", scores)
	}
}

func TestTUIBehindChangedFilesHandlesNonASCIIAndSpacedPaths(t *testing.T) {
	repo, runGit := initQuotedGitRepo(t)
	for _, rel := range []string{"pkg/café.go", "my file.go"} {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("v1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	runGit("add", ".")
	runGit("commit", "-m", "initial")

	for _, rel := range []string{"pkg/café.go", "my file.go"} {
		full := filepath.Join(repo, filepath.FromSlash(rel))
		if err := os.WriteFile(full, []byte("v2\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got := changedFiles(repo)
	for _, want := range []string{"pkg/café.go", "my file.go"} {
		if !slices.Contains(got, want) {
			t.Errorf("changedFiles = %v, missing unquoted %q", got, want)
		}
	}
}
