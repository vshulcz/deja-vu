package sources

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

func makeLinkedWorktreeFixture(t *testing.T, mainRepo, wtDir, wtName string, relativeGitDir, withCommonDir bool) {
	t.Helper()
	wtAdmin := filepath.Join(mainRepo, ".git", "worktrees", wtName)
	if err := os.MkdirAll(wtAdmin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(wtDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if withCommonDir {
		if err := os.WriteFile(filepath.Join(wtAdmin, "commondir"), []byte("../..\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gitTarget := wtAdmin
	if relativeGitDir {
		rel, err := filepath.Rel(wtDir, wtAdmin)
		if err != nil {
			t.Fatal(err)
		}
		gitTarget = rel
	}
	if err := os.WriteFile(filepath.Join(wtDir, ".git"), []byte("gitdir: "+filepath.ToSlash(gitTarget)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLinkedGitWorktreeResolvesToMainRepoRoot(t *testing.T) {
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("USERPROFILE", base)
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(base, "notes.jsonl"))
	t.Setenv("DEJA_INDEX_DIR", filepath.Join(base, "idx"))

	mainRepo := filepath.Join(base, "work", "payments-api")
	if err := os.MkdirAll(filepath.Join(mainRepo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. External linked worktree with absolute gitdir and commondir.
	absWT := filepath.Join(base, "ext-worktrees", "feature-a")
	makeLinkedWorktreeFixture(t, mainRepo, absWT, "feature-a", false, true)
	absSub := filepath.Join(absWT, "internal", "billing")
	if err := os.MkdirAll(absSub, 0o755); err != nil {
		t.Fatal(err)
	}
	absFile := filepath.Join(absSub, "charge.go")
	if err := os.WriteFile(absFile, []byte("package billing\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Linked worktree with relative gitdir and no commondir (fallback to /.git/worktrees/).
	relWT := filepath.Join(base, "work", "rel-wt")
	makeLinkedWorktreeFixture(t, mainRepo, relWT, "relwt", true, false)

	// 3. Linked worktree whose admin dir sits outside /.git/worktrees/ with absolute commondir.
	customAdmin := filepath.Join(base, "custom-admin", "wt-x")
	if err := os.MkdirAll(customAdmin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(customAdmin, "commondir"), []byte(filepath.ToSlash(filepath.Join(mainRepo, ".git"))+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	customWT := filepath.Join(base, "custom-wt")
	if err := os.MkdirAll(customWT, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(customWT, ".git"), []byte("gitdir: "+filepath.ToSlash(customAdmin)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 4. Git submodule (.git -> .../.git/modules/<name>) must stay at submodule root.
	submodDir := filepath.Join(mainRepo, "vendor", "sublib")
	submodAdmin := filepath.Join(mainRepo, ".git", "modules", "vendor", "sublib")
	if err := os.MkdirAll(submodDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(submodAdmin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(submodDir, ".git"), []byte("gitdir: ../../.git/modules/vendor/sublib\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 5. Bare repository linked worktree (commondir ends in foo.git, not .git) stays at worktree root.
	bareRepo := filepath.Join(base, "bare", "payments.git")
	bareWTAdmin := filepath.Join(bareRepo, "worktrees", "wt-bare")
	bareWT := filepath.Join(base, "bare-wt")
	if err := os.MkdirAll(bareWTAdmin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(bareWT, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bareWTAdmin, "commondir"), []byte("../..\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bareWT, ".git"), []byte("gitdir: "+filepath.ToSlash(bareWTAdmin)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 6. Separate git dir without commondir pointing at an external .git stays at checkout root.
	sepGitDir := filepath.Join(base, "separate", ".git")
	sepCheckout := filepath.Join(base, "sep-checkout")
	if err := os.MkdirAll(sepGitDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sepCheckout, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sepCheckout, ".git"), []byte("gitdir: "+filepath.ToSlash(sepGitDir)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 7. Malformed .git pointer file falls back to checkout root.
	badWT := filepath.Join(base, "bad-wt")
	if err := os.MkdirAll(badWT, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badWT, ".git"), []byte("not-a-gitdir-line\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 8. Linked worktree under Unicode path segments whose lowercase byte length differs (İ, K) without commondir.
	unicodeSeg := "work-\u0130-\u212a"
	unicodeRepo := filepath.Join(base, unicodeSeg, "payments-api")
	if err := os.MkdirAll(filepath.Join(unicodeRepo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	unicodeWT := filepath.Join(base, "ext-worktrees", "unicode-wt")
	makeLinkedWorktreeFixture(t, unicodeRepo, unicodeWT, "unicode-wt", false, false)

	cases := []struct {
		name string
		dir  string
		want string
	}{
		{name: "abs_gitdir_with_commondir", dir: absSub, want: mainRepo},
		{name: "rel_gitdir_without_commondir", dir: relWT, want: mainRepo},
		{name: "custom_admin_commondir", dir: customWT, want: mainRepo},
		{name: "unicode_casefold_without_commondir", dir: unicodeWT, want: unicodeRepo},
		{name: "submodule_stays_at_submodule_root", dir: submodDir, want: submodDir},
		{name: "bare_repo_worktree_stays_at_wt_root", dir: bareWT, want: bareWT},
		{name: "separate_git_dir_without_commondir", dir: sepCheckout, want: sepCheckout},
		{name: "malformed_dot_git_file", dir: badWT, want: badWT},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := mainRepoRoot(tc.dir); got != tc.want {
				t.Fatalf("mainRepoRoot(%q) = %q, want %q", tc.dir, got, tc.want)
			}
		})
	}

	if got := RepoRoot(absSub); got != absWT {
		t.Fatalf("RepoRoot(%q) = %q, want checkout root %q", absSub, got, absWT)
	}

	if proj, ok := repoProjectForFile(absFile); !ok || proj != "work/payments-api" {
		t.Fatalf("repoProjectForFile(%q) = (%q, %v), want (%q, true)", absFile, proj, ok, "work/payments-api")
	}

	// antigravityProjectFromFiles also resolves a single touched file in a linked worktree to the main repo.
	gotProj := antigravityProjectFromFiles([]model.Message{{Role: RoleFiles, Text: absFile}})
	if gotProj != "work/payments-api" {
		t.Fatalf("antigravityProjectFromFiles(%q) = %q, want %q", absFile, gotProj, "work/payments-api")
	}

	// gitCommonDir shares the same pointer parser and resolves linked worktrees,
	// submodules, and malformed .git files directly when passed a worktree root.
	commonCases := []struct {
		name string
		dir  string
		want string
	}{
		{name: "linked_worktree_with_commondir", dir: absWT, want: filepath.Join(mainRepo, ".git")},
		{name: "submodule_without_commondir", dir: submodDir, want: submodAdmin},
		{name: "malformed_dot_git", dir: badWT, want: ""},
	}
	for _, tc := range commonCases {
		t.Run("gitCommonDir_"+tc.name, func(t *testing.T) {
			if got := gitCommonDir(tc.dir); got != tc.want {
				t.Fatalf("gitCommonDir(%q) = %q, want %q", tc.dir, got, tc.want)
			}
		})
	}
}

func TestIsAgentScratchPathPreservesLinkedGitWorktrees(t *testing.T) {
	base := t.TempDir()
	t.Setenv("HOME", base)
	t.Setenv("USERPROFILE", base)
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(base, "notes.jsonl"))
	t.Setenv("DEJA_INDEX_DIR", filepath.Join(base, "idx"))

	mainRepo := filepath.Join(base, "work", "deja-vu")
	if err := os.MkdirAll(filepath.Join(mainRepo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Linked worktree placed under an agent dot-directory outside `.<dir>/worktrees/`.
	dotWT := filepath.Join(base, ".gemini", "custom-wt", "w1")
	makeLinkedWorktreeFixture(t, mainRepo, dotWT, "dot-w1", false, true)
	wtFile := filepath.Join(dotWT, "cmd", "main.go")
	if err := os.MkdirAll(filepath.Dir(wtFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wtFile, []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Standalone repo (.git directory, not a linked worktree) inside an agent scratch dir remains scratch.
	scratchRepo := filepath.Join(base, ".claude", "scratch-clone")
	if err := os.MkdirAll(filepath.Join(scratchRepo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	scratchRepoFile := filepath.Join(scratchRepo, "main.go")

	// Linked worktree whose main repository itself lives inside an agent scratch dir remains scratch.
	scratchLinkedWT := filepath.Join(base, ".codex", "nested-wt", "w2")
	makeLinkedWorktreeFixture(t, scratchRepo, scratchLinkedWT, "nested-w2", false, true)
	scratchLinkedFile := filepath.Join(scratchLinkedWT, "main.go")

	cases := []struct {
		name string
		path string
		want bool
	}{
		{name: "file_inside_linked_worktree_under_dotdir", path: wtFile, want: false},
		{name: "slashed_file_inside_linked_worktree", path: filepath.ToSlash(wtFile), want: false},
		{name: "linked_worktree_root_dir", path: dotWT, want: false},
		{name: "nested_scratch_file_inside_linked_worktree", path: filepath.Join(dotWT, ".claude", "memory.md"), want: true},
		{name: "nested_scratch_dir_trailing_slash_inside_linked_worktree", path: filepath.ToSlash(filepath.Join(dotWT, ".claude")) + "/", want: true},
		{name: "standalone_clone_inside_scratch_dir", path: scratchRepoFile, want: true},
		{name: "linked_worktree_of_scratch_repo", path: scratchLinkedFile, want: true},
		{name: "plain_agent_scratch_file", path: filepath.Join(base, ".gemini", "brain", "conv-1", "plan.md"), want: true},
		{name: "relative_path_under_dotdir", path: "rel/.gemini/custom-wt/w1/cmd/main.go", want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsAgentScratchPath(tc.path); got != tc.want {
				t.Fatalf("IsAgentScratchPath(%q) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}

	if proj, ok := repoProjectForFile(wtFile); !ok || proj != "work/deja-vu" {
		t.Fatalf("repoProjectForFile(%q) = (%q, %v), want (%q, true)", wtFile, proj, ok, "work/deja-vu")
	}
}
