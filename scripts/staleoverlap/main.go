// Command staleoverlap fails when a pull request would silently revert what
// landed on its base while it was open.
//
// A squash merge applies the branch's own diff. If something merged ahead of
// it rewrote the same region, the diff still applies — GitHub calls the PR
// mergeable, both PRs are green, and the second merge restores the first one's
// old lines along with dropping its tests. That happened here: #2875 made the
// goose filter a deny-list at 09:34 and #2877, branched before it, put the
// allow-list back at 09:44 (#2911).
//
// Requiring every branch to be up to date would prevent it and costs a rebase
// per PR on a busy day. This is the narrow version of the same rule: a rebase
// is demanded only where the base has moved on a file the branch also touches,
// which is the only case that can revert anything.
//
//	go run ./scripts/staleoverlap -base origin/main
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
)

func main() {
	base := flag.String("base", "origin/main", "the branch this one will be merged into")
	head := flag.String("head", "HEAD", "the branch to check")
	flag.Parse()

	overlap, mineCount, err := findOverlap("", *base, *head)
	if err != nil {
		fmt.Fprintln(os.Stderr, "staleoverlap:", err)
		os.Exit(2)
	}
	if len(overlap) == 0 {
		fmt.Printf("nothing on %s has touched the %d file(s) this branch changes\n", *base, mineCount)
		return
	}
	fmt.Fprintf(os.Stderr, "this branch changes %d file(s) that %s has changed since it was cut:\n", len(overlap), *base)
	for _, f := range overlap {
		fmt.Fprintln(os.Stderr, "  "+f)
	}
	fmt.Fprintf(os.Stderr, "rebase on %s and push again — merging as it stands would apply this branch's\n"+
		"version of those files over the newer one, which is a revert no check can see (#2911)\n", *base)
	os.Exit(1)
}

func findOverlap(dir, base, head string) ([]string, int, error) {
	resolvedHead, err := resolveHead(dir, base, head)
	if err != nil {
		return nil, 0, err
	}
	mergeBase, err := gitIn(dir, "merge-base", base, resolvedHead)
	if err != nil {
		return nil, 0, err
	}
	mine, err := changedFiles(dir, mergeBase, resolvedHead)
	if err != nil {
		return nil, 0, err
	}
	theirs, err := changedFiles(dir, mergeBase, base)
	if err != nil {
		return nil, 0, err
	}
	var overlap []string
	for f := range mine {
		if theirs[f] {
			overlap = append(overlap, f)
		}
	}
	sort.Strings(overlap)
	return overlap, len(mine), nil
}

// resolveHead unwraps a synthetic PR merge commit (parent1 is an ancestor of
// base) to parent2 so merge-base reflects where the branch was originally cut.
func resolveHead(dir, base, head string) (string, error) {
	out, err := gitIn(dir, "rev-list", "--parents", "-n", "1", head)
	if err != nil {
		return "", err
	}
	fields := strings.Fields(out)
	if len(fields) != 3 {
		return head, nil
	}
	anc, err := isAncestorIn(dir, fields[1], base)
	if err != nil {
		return "", err
	}
	if anc {
		return fields[2], nil
	}
	return head, nil
}

func changedFiles(dir, from, to string) (map[string]bool, error) {
	out, err := gitIn(dir, "diff", "--name-only", from, to)
	if err != nil {
		return nil, err
	}
	files := map[string]bool{}
	for line := range strings.SplitSeq(out, "\n") {
		if f := strings.TrimSpace(line); f != "" {
			files[f] = true
		}
	}
	return files, nil
}

func isAncestorIn(dir, commit, ref string) (bool, error) {
	cmd := exec.CommandContext(context.Background(), "git", "merge-base", "--is-ancestor", commit, ref)
	cmd.Dir = dir
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return true, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
		return false, nil
	}
	return false, fmt.Errorf("git merge-base --is-ancestor %s %s: %w: %s", commit, ref, err, strings.TrimSpace(stderr.String()))
}

func gitIn(dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(context.Background(), "git", args...)
	cmd.Dir = dir
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}
