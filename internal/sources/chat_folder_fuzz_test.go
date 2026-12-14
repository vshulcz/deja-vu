package sources

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestChatWorkspaceRootAcrossHosts(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	const stamp = "2026-10-05-15-06-37"
	for _, tc := range []struct{ cwd, want string }{
		{`C:\Users\alex\WorkBuddy AI\` + stamp + `\`, `C:\Users\alex\WorkBuddy AI`},
		{`C:\Users\alex\repo\.claude\worktrees\feat-1`, `C:\Users\alex\repo`},
		{`C:\Users\alex\repo/.codex/worktrees/feat-1`, `C:\Users\alex\repo`},
		{"C:/src/repo/" + stamp, "C:/src/repo"},
		{`\\server\share\repo\` + stamp, `\\server\share\repo`},
		{"//server/share/repo/.claude/worktrees/feat-1", "//server/share/repo"},
		{"/home/alex/src/../repo//" + stamp, "/home/alex/repo"},
		{"/Users/alex/repo/.claude/worktrees/feat-1/", "/Users/alex/repo"},
		{"/Users/alex/" + stamp, ""},
		{"/home/alex/" + stamp, ""},
		{"/root/" + stamp, ""},
		{filepath.Join(home, stamp), ""},
		{`C:\Users\alex\` + stamp, ""},
		{`C:\Users\alex\.claude\worktrees\feat-1`, ""},
		{`C:\` + stamp, ""},
		{"C:/.claude/worktrees/feat-1", ""},
		{"/.claude/worktrees/feat-1", ""},
		{"repo/.git/worktrees/feat-1", ""},
		{stamp, ""},
	} {
		if root, ok := ChatWorkspaceRoot(tc.cwd); root != tc.want || ok != (tc.want != "") {
			t.Errorf("ChatWorkspaceRoot(%q) = (%q, %t), want (%q, %t)", tc.cwd, root, ok, tc.want, tc.want != "")
		}
	}
}

func TestDropChatFolderHomeRoots(t *testing.T) {
	const stamp = "2026-10-05-15-06-37"
	for _, tc := range []struct{ cwd, want string }{
		{"Users/alex/" + stamp, "Users/alex/" + stamp},
		{"C:/USERS/alex/" + stamp, "C:/USERS/alex/" + stamp},
		{"home/alex/" + stamp, "home/alex/" + stamp},
		{"root/" + stamp, "root/" + stamp},
		{"~/" + stamp, "~/" + stamp},
		{"C:/Users/alex/repo/" + stamp, "C:/Users/alex/repo"},
	} {
		if got := dropChatFolder(strings.Split(tc.cwd, "/")); !slices.Equal(got, strings.Split(tc.want, "/")) {
			t.Errorf("dropChatFolder(%q) = %q, want %q", tc.cwd, got, tc.want)
		}
	}
}

func TestCollapseWorktreePathAcrossHosts(t *testing.T) {
	for _, tc := range []struct{ path, want string }{
		{`\\server\share\repo\.claude\worktrees\feat-1\src\a.go`, `\\server\share\repo\src\a.go`},
		{`C:\src\repo\.codex/worktrees/feat-1`, `C:\src\repo`},
		{`C:\Users\alex\.codex\worktrees\feat-1`, `C:\Users\alex\.codex\worktrees\feat-1`},
		{"/home/alex/.claude/worktrees/feat-1", "/home/alex/.claude/worktrees/feat-1"},
		{"/repo/.git/worktrees/feat-1/HEAD", "/repo/.git/worktrees/feat-1/HEAD"},
	} {
		if got := CollapseWorktreePath(tc.path); got != tc.want {
			t.Errorf("CollapseWorktreePath(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func FuzzChatWorkspaceRoot(f *testing.F) {
	for _, cwd := range []string{
		`C:\Users\alex\repo\2026-10-05-15-06-37`, `C:\2026-10-05-15-06-37`,
		`\\server\share\repo\.claude\worktrees\feat-1`, "/Users/alex/2026-10-05-15-06-37",
		"/home/alex/repo/.codex/worktrees/feat-1", "", "/",
	} {
		f.Add(cwd)
	}
	f.Fuzz(func(t *testing.T, cwd string) {
		root, ok := ChatWorkspaceRoot(cwd)
		slash := strings.ReplaceAll(root, `\`, "/")
		if ok != (root != "") || slash == "." || slash == "/" || isDriveSegment(slash) || isHomeRootPath(slash) {
			t.Fatalf("ChatWorkspaceRoot(%q) returned invalid root (%q, %t)", cwd, root, ok)
		}
		if other, found := ChatWorkspaceRoot(strings.ReplaceAll(cwd, `\`, "/")); found != ok || other != slash {
			t.Fatalf("ChatWorkspaceRoot(%q) = (%q, %t), with slashes = (%q, %t)", cwd, root, ok, other, found)
		}
	})
}

func FuzzCollapseWorktreePath(f *testing.F) {
	for _, p := range []string{
		`C:\src\repo\.claude\worktrees\feat-1\a.go`, `\\server\share\repo\.codex\worktrees\x`,
		"/home/alex/.codex/worktrees/x/repo", "/repo/.git/worktrees/x/HEAD", "/repo/.a/worktrees/x/.b/worktrees/y/file",
		"worktrees", "",
	} {
		f.Add(p)
	}
	f.Fuzz(func(t *testing.T, p string) {
		got := CollapseWorktreePath(p)
		slash := strings.ReplaceAll(p, `\`, "/")
		if got != p && (len(got) >= len(p) || got == "" || !strings.Contains(slash, "/worktrees/")) {
			t.Fatalf("CollapseWorktreePath(%q) returned invalid path %q", p, got)
		}
		if other := CollapseWorktreePath(slash); strings.ReplaceAll(got, `\`, "/") != other {
			t.Fatalf("CollapseWorktreePath(%q) = %q, with slashes = %q", p, got, other)
		}
	})
}
