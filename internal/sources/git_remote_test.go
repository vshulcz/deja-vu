package sources

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestRepoRemoteForDir(t *testing.T) {
	t.Setenv("PATH", "")

	t.Run("https and scp normalize identically including subdirs and file URIs", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)

		repoA := filepath.Join(home, "work", "widget")
		subA := filepath.Join(repoA, "cmd", "server")
		if err := os.MkdirAll(filepath.Join(repoA, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(subA, 0o755); err != nil {
			t.Fatal(err)
		}
		cfgA := "[core]\n\trepositoryformatversion = 0\n[remote \"origin\"]\n\turl = https://github.com/Acme/Widget.git\n"
		if err := os.WriteFile(filepath.Join(repoA, ".git", "config"), []byte(cfgA), 0o600); err != nil {
			t.Fatal(err)
		}

		repoB := filepath.Join(home, "tmp", "other-name")
		if err := os.MkdirAll(filepath.Join(repoB, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		cfgB := "[remote \"origin\"]\n\turl = git@github.com:acme/widget.git\n"
		if err := os.WriteFile(filepath.Join(repoB, ".git", "config"), []byte(cfgB), 0o600); err != nil {
			t.Fatal(err)
		}

		const want = "github.com/acme/widget"
		for _, dir := range []string{repoA, subA, "file://" + filepath.ToSlash(repoA), repoB} {
			if got := RepoRemoteForDir(dir); got != want {
				t.Errorf("RepoRemoteForDir(%q) = %q, want %q", dir, got, want)
			}
		}
	})

	t.Run("prefers origin over upstream and falls back when origin absent", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)

		repo := filepath.Join(home, "repo")
		if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		cfg := "[remote \"upstream\"]\n\turl = https://github.com/upstream/widget.git\n[remote \"origin\"]\n\turl = https://github.com/acme/widget.git\n"
		if err := os.WriteFile(filepath.Join(repo, ".git", "config"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := RepoRemoteForDir(repo); got != "github.com/acme/widget" {
			t.Fatalf("got %q, want github.com/acme/widget", got)
		}

		cfgFallback := "[remote \"upstream\"]\n\turl = https://github.com/upstream/widget.git\n[remote \"origin\"]\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n"
		if err := os.WriteFile(filepath.Join(repo, ".git", "config"), []byte(cfgFallback), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := RepoRemoteForDir(repo); got != "github.com/upstream/widget" {
			t.Fatalf("fallback got %q, want github.com/upstream/widget", got)
		}
	})

	t.Run("linked worktree resolves common dir config", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)

		mainRepo := filepath.Join(home, "main")
		wtGitDir := filepath.Join(mainRepo, ".git", "worktrees", "wt-1")
		wt := filepath.Join(home, "wt-1")
		if err := os.MkdirAll(wtGitDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(wt, 0o755); err != nil {
			t.Fatal(err)
		}
		cfg := "[remote \"origin\"]\n\turl = https://github.com/acme/widget.git\n"
		if err := os.WriteFile(filepath.Join(mainRepo, ".git", "config"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wtGitDir, "commondir"), []byte("../..\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+wtGitDir+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := RepoRemoteForDir(wt); got != "github.com/acme/widget" {
			t.Fatalf("worktree got %q, want github.com/acme/widget", got)
		}
	})

	t.Run("expands ssh config host alias", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)

		sshDir := filepath.Join(home, ".ssh")
		if err := os.MkdirAll(sshDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sshDir, "config"), []byte("Host gh-work\n  HostName github.com\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		repo := filepath.Join(home, "repo")
		if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		cfg := "[remote \"origin\"]\n\turl = git@gh-work:acme/widget.git\n"
		if err := os.WriteFile(filepath.Join(repo, ".git", "config"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := RepoRemoteForDir(repo); got != "github.com/acme/widget" {
			t.Fatalf("ssh alias got %q, want github.com/acme/widget", got)
		}
	})

	t.Run("quoted values and inline comments", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)

		repo := filepath.Join(home, "repo")
		if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		cfg := "[remote \"origin\"]\n\turl = \"https://gitlab.example.com/group/sub/widget.git\" # mirror\n"
		if err := os.WriteFile(filepath.Join(repo, ".git", "config"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := RepoRemoteForDir(repo); got != "gitlab.example.com/group/sub/widget" {
			t.Fatalf("quoted got %q, want gitlab.example.com/group/sub/widget", got)
		}
	})

	t.Run("local path clone resolves one hop to upstream remote or canonical path", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)

		repoA := filepath.Join(home, "repoA")
		repoB := filepath.Join(home, "repoB")
		repoC := filepath.Join(home, "repoC")
		for _, r := range []string{repoA, repoB, repoC} {
			if err := os.MkdirAll(filepath.Join(r, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(repoA, ".git", "config"), []byte("[remote \"origin\"]\n\turl = https://github.com/acme/widget.git\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repoB, ".git", "config"), []byte("[remote \"origin\"]\n\turl = "+filepath.ToSlash(repoA)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := RepoRemoteForDir(repoB); got != "github.com/acme/widget" {
			t.Fatalf("local clone of networked repo got %q, want github.com/acme/widget", got)
		}

		// Local clone of a repo without a network remote uses its canonical path.
		if err := os.WriteFile(filepath.Join(repoA, ".git", "config"), []byte("[core]\n\tbare = false\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repoC, ".git", "config"), []byte("[remote \"origin\"]\n\turl = file://"+filepath.ToSlash(repoA)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		canonA := repoA
		if ev, err := filepath.EvalSymlinks(repoA); err == nil {
			canonA = ev
		}
		wantLocal := "local:" + filepath.ToSlash(filepath.Clean(canonA))
		if got := RepoRemoteForDir(repoC); got != wantLocal {
			t.Fatalf("local clone without upstream got %q, want %q", got, wantLocal)
		}
	})

	t.Run("non-git, no remotes, and dotfiles home return empty", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)

		if got := RepoRemoteForDir(filepath.Join(home, "plain")); got != "" {
			t.Fatalf("non-git got %q, want empty", got)
		}
		noRem := filepath.Join(home, "noremote")
		if err := os.MkdirAll(filepath.Join(noRem, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(noRem, ".git", "config"), []byte("[core]\n\tbare = false\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := RepoRemoteForDir(noRem); got != "" {
			t.Fatalf("no-remote got %q, want empty", got)
		}
		if err := os.MkdirAll(filepath.Join(home, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, ".git", "config"), []byte("[remote \"origin\"]\n\turl = https://github.com/acme/dotfiles.git\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := RepoRemoteForDir(home); got != "" {
			t.Fatalf("home dotfiles got %q, want empty", got)
		}
	})

	t.Run("cache invalidates when git config changes", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("USERPROFILE", home)

		repo := filepath.Join(home, "repo")
		cfgPath := filepath.Join(repo, ".git", "config")
		if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfgPath, []byte("[remote \"origin\"]\n\turl = https://github.com/acme/one.git\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := RepoRemoteForDir(repo); got != "github.com/acme/one" {
			t.Fatalf("initial got %q, want github.com/acme/one", got)
		}
		if err := os.WriteFile(cfgPath, []byte("[remote \"origin\"]\n\turl = https://github.com/acme/two.git\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		later := time.Now().Add(2 * time.Second)
		if err := os.Chtimes(cfgPath, later, later); err != nil {
			t.Fatal(err)
		}
		if got := RepoRemoteForDir(repo); got != "github.com/acme/two" {
			t.Fatalf("updated got %q, want github.com/acme/two", got)
		}
	})
}

func TestIsUmbrellaProjectNameAndResolveSessionRemote(t *testing.T) {
	for _, tc := range []struct {
		proj string
		want bool
	}{
		{"antigravity", true},
		{"  /Claude-Code/ ", true},
		{"workspace", true},
		{"users", true},
		{"billing-api", false},
		{"", false},
	} {
		if got := isUmbrellaProjectName(tc.proj); got != tc.want {
			t.Fatalf("isUmbrellaProjectName(%q) = %v, want %v", tc.proj, got, tc.want)
		}
	}

	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	repo := filepath.Join(home, "work", "app")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := "[remote \"origin\"]\n\turl = https://github.com/acme/app.git\n"
	if err := os.WriteFile(filepath.Join(repo, ".git", "config"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	// Guard exits: nil session, preset Remote, notes harness.
	resolveSessionRemote(nil)
	preset := &model.Session{Project: "app", Remote: "github.com/acme/keep"}
	resolveSessionRemote(preset)
	if preset.Remote != "github.com/acme/keep" {
		t.Fatalf("preset Remote overwritten: %q", preset.Remote)
	}
	note := &model.Session{Harness: model.NotesHarness, Project: "app"}
	resolveSessionRemote(note)
	if note.Remote != "" {
		t.Fatalf("notes session got Remote %q", note.Remote)
	}

	msgs := []model.Message{
		{Role: RoleFiles, Text: filepath.Join(home, "other", "a.go")},
		{Role: RoleCommand, Text: "$ cd " + repo + " && go test ./..."},
	}
	umbrella := &model.Session{Harness: "codex", Project: "antigravity", Messages: msgs}
	resolveSessionRemote(umbrella)
	if umbrella.Remote != "" {
		t.Fatalf("umbrella project resolved cd fallback remote: %q", umbrella.Remote)
	}

	realProj := &model.Session{Harness: "codex", Project: "app", Messages: msgs}
	resolveSessionRemote(realProj)
	if realProj.Remote != "github.com/acme/app" {
		t.Fatalf("real project remote = %q, want github.com/acme/app", realProj.Remote)
	}
}
