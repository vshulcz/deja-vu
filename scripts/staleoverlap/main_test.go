package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func initTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		if _, err := gitIn(dir, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	run("init", "-b", "main")
	run("config", "user.name", "Alex")
	run("config", "user.email", "alex@example.com")
	writeRepoFile(t, dir, "shared.txt", "v1\n")
	writeRepoFile(t, dir, "other.txt", "base\n")
	run("add", ".")
	run("commit", "-m", "init")
	return dir
}

func writeRepoFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestFindOverlapUnwrapsSyntheticMergeCommit(t *testing.T) {
	dir := initTestRepo(t)
	run := func(args ...string) string {
		t.Helper()
		out, err := gitIn(dir, args...)
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return out
	}

	run("checkout", "-b", "pr")
	writeRepoFile(t, dir, "shared.txt", "v1\npr-line\n")
	run("add", "shared.txt")
	run("commit", "-m", "pr edit")

	run("checkout", "main")
	writeRepoFile(t, dir, "shared.txt", "main-line\nv1\n")
	run("add", "shared.txt")
	run("commit", "-m", "main edit")

	// Simulate GitHub's refs/pull/N/merge where parent1 is main and parent2 is pr.
	run("checkout", "-b", "pr-merge", "main")
	run("merge", "--no-ff", "-m", "synthetic merge", "pr")

	overlap, mineCount, err := findOverlap(dir, "main", "pr-merge")
	if err != nil {
		t.Fatalf("findOverlap: %v", err)
	}
	if mineCount != 1 || !slices.Equal(overlap, []string{"shared.txt"}) {
		t.Fatalf("got overlap=%v mine=%d, want [shared.txt] mine=1", overlap, mineCount)
	}
}

func TestFindOverlapNoOverlapAndNonMergeHead(t *testing.T) {
	dir := initTestRepo(t)
	run := func(args ...string) {
		t.Helper()
		if _, err := gitIn(dir, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}

	run("checkout", "-b", "pr")
	writeRepoFile(t, dir, "pr_only.txt", "pr\n")
	run("add", "pr_only.txt")
	run("commit", "-m", "pr only")

	run("checkout", "main")
	writeRepoFile(t, dir, "other.txt", "main\n")
	run("add", "other.txt")
	run("commit", "-m", "main only")

	overlap, mineCount, err := findOverlap(dir, "main", "pr")
	if err != nil {
		t.Fatalf("findOverlap: %v", err)
	}
	if mineCount != 1 || len(overlap) != 0 {
		t.Fatalf("got overlap=%v mine=%d, want empty mine=1", overlap, mineCount)
	}

	// Regular branch merge where parent1 is NOT an ancestor of base keeps head intact.
	run("checkout", "pr")
	run("merge", "--no-ff", "-m", "sync main", "main")
	got, err := resolveHead(dir, "main", "pr")
	if err != nil {
		t.Fatalf("resolveHead: %v", err)
	}
	if got != "pr" {
		t.Fatalf("resolveHead unwrapped non-synthetic merge to %q, want pr", got)
	}
}
