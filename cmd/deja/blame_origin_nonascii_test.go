package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/search"
)

func TestGitOriginCommitsNonASCIIAndDiffConfig(t *testing.T) {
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
	// Force default quotepath and hostile diff prefix settings so the test
	// reproduces regardless of user global git config.
	runGit("config", "core.quotepath", "true")
	runGit("config", "diff.noprefix", "true")
	runGit("config", "diff.mnemonicPrefix", "true")

	cafeRel := "pkg/café.go"
	plainRel := "pkg/plain.go"
	delRel := "pkg/old café.go"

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

	const (
		cafeOld  = "const retryBudgetLimit = 10 // old cafe limit"
		cafeNew  = "const retryBudgetLimit = 42 // new cafe limit"
		plainOld = "const poolTimeoutSecs = 5 // old plain timeout"
		plainNew = "const poolTimeoutSecs = 30 // new plain timeout"
		delOld   = "const retiredFlagValue = 99 // removed file line"
	)

	writeFile(cafeRel, "package pkg\n"+cafeOld+"\n")
	writeFile(plainRel, "package pkg\n"+plainOld+"\n")
	writeFile(delRel, "package pkg\n"+delOld+"\n")
	runGit("add", ".")
	runGit("commit", "-m", "initial")

	writeFile(cafeRel, "package pkg\n"+cafeNew+"\n")
	writeFile(plainRel, "package pkg\n"+plainNew+"\n")
	if err := os.Remove(filepath.Join(repo, filepath.FromSlash(delRel))); err != nil {
		t.Fatal(err)
	}
	runGit("add", "-A")
	runGit("commit", "-m", "update cafe and plain, delete old cafe")

	if !isBlameCommitOrRange(repo, "HEAD") {
		t.Fatal("isBlameCommitOrRange(HEAD) = false, want true")
	}
	if !isBlameCommitOrRange(repo, "HEAD~1..HEAD") {
		t.Fatal("isBlameCommitOrRange(HEAD~1..HEAD) = false, want true")
	}
	if isBlameCommitOrRange(repo, "--all") {
		t.Fatal("isBlameCommitOrRange(--all) = true, want false")
	}

	commits, err := gitOriginCommits(repo, "HEAD", 5)
	if err != nil {
		t.Fatalf("gitOriginCommits(HEAD): %v", err)
	}
	if len(commits) != 1 {
		t.Fatalf("got %d commits, want 1", len(commits))
	}

	byPath := map[string]originFilePatch{}
	for _, p := range commits[0].Patches {
		byPath[p.Path] = p
	}

	for _, tc := range []struct {
		rel     string
		removed string
		wantAdd bool
	}{
		{cafeRel, cafeOld, true},
		{plainRel, plainOld, true},
		{delRel, delOld, false},
	} {
		patch, ok := byPath[tc.rel]
		if !ok {
			t.Errorf("missing patch for %q; got paths: %v", tc.rel, byPath)
			continue
		}
		if key := blameSpanKey(tc.removed); !patch.Removed[key] {
			t.Errorf("patch %q missing removed key %q: %v", tc.rel, key, patch.Removed)
		}
		if tc.wantAdd && len(patch.Added) == 0 {
			t.Errorf("patch %q missing added line hashes", tc.rel)
		}
	}

	rangeCommits, err := gitOriginCommits(repo, "HEAD~1..HEAD", 5)
	if err != nil || len(rangeCommits) != 1 {
		t.Fatalf("gitOriginCommits(HEAD~1..HEAD) = (%d, %v), want 1 commit", len(rangeCommits), err)
	}
}

func TestSessionSaysItMovedIgnoresToolOutputAndEarlierNameBackslashPaths(t *testing.T) {
	tmp := hermeticEnv(t)
	claudeRoot := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)

	// Session 1: mentions "renamed legacy_pool.go to modern_pool.go" ONLY inside
	// a tool_result block (indexed as sources.RoleToolOutput), never in prose.
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-app", "tool-only.jsonl"), "tool-only", []string{
		jsonLine(t, map[string]any{
			"type":      "user",
			"sessionId": "tool-only",
			"cwd":       "/work/app",
			"timestamp": "2026-07-10T10:00:00Z",
			"message": map[string]any{
				"role":    "user",
				"content": "inspect the repository log",
			},
		}),
		jsonLine(t, map[string]any{
			"type":      "user",
			"sessionId": "tool-only",
			"cwd":       "/work/app",
			"timestamp": "2026-07-10T10:01:00Z",
			"message": map[string]any{
				"role": "user",
				"content": []any{map[string]any{
					"type":        "tool_result",
					"tool_use_id": "t1",
					"content":     "commit abc: renamed legacy_pool.go to modern_pool.go",
				}},
			},
		}),
	})

	// Session 2: Windows-style backslash paths where assistant genuinely states
	// the rename, followed by session 3 touching only the new path.
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-winapp", "win-rename.jsonl"), "win-rename", []string{
		jsonLine(t, map[string]any{
			"type":      "user",
			"sessionId": "win-rename",
			"cwd":       "/work/winapp",
			"timestamp": "2026-07-10T10:00:00Z",
			"message": map[string]any{
				"role":    "user",
				"content": "rename the pool file",
			},
		}),
		jsonLine(t, map[string]any{
			"type":      "assistant",
			"sessionId": "win-rename",
			"cwd":       "/work/winapp",
			"timestamp": "2026-07-10T10:01:00Z",
			"message": map[string]any{
				"role": "assistant",
				"content": []any{
					map[string]any{"type": "tool_use", "id": "e1", "name": "Edit", "input": map[string]any{"file_path": `C:\work\winapp\pkg\legacy_pool.go`, "old_string": "a", "new_string": "b"}},
					map[string]any{"type": "tool_use", "id": "e2", "name": "Write", "input": map[string]any{"file_path": `C:\work\winapp\pkg\modern_pool.go`, "content": "package pkg\n"}},
					map[string]any{"type": "text", "text": "Renamed legacy_pool.go to modern_pool.go."},
				},
			},
		}),
	})
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-winapp", "win-after.jsonl"), "win-after", []string{
		jsonLine(t, map[string]any{
			"type":      "assistant",
			"sessionId": "win-after",
			"cwd":       "/work/winapp",
			"timestamp": "2026-07-11T10:00:00Z",
			"message": map[string]any{
				"role": "assistant",
				"content": []any{
					map[string]any{"type": "tool_use", "id": "e3", "name": "Edit", "input": map[string]any{"file_path": `C:\work\winapp\pkg\modern_pool.go`, "old_string": "b", "new_string": "c"}},
				},
			},
		}),
	})

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	if sessionSaysItMoved(dir, "claude", "tool-only", "legacy_pool.go", "modern_pool.go") {
		t.Error("sessionSaysItMoved treated tool-output text as a rename confirmation")
	}
	if !sessionSaysItMoved(dir, "claude", "win-rename", "legacy_pool.go", "modern_pool.go") {
		t.Error("sessionSaysItMoved failed to confirm assistant rename message")
	}

	note := earlierNameNote(dir, "modern_pool.go", search.BlameTarget{
		Base:     "modern_pool.go",
		FullPath: `C:\work\winapp\pkg\modern_pool.go`,
	})
	if !strings.Contains(note, "legacy_pool.go") {
		t.Errorf("earlierNameNote missed Windows backslash rename candidate; got %q", note)
	}
}
