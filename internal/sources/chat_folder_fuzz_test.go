package sources

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func setChatFolderHome(tb testing.TB, home string) {
	tb.Helper()
	tb.Setenv("HOME", home)
	tb.Setenv("USERPROFILE", home)
}

func TestChatWorkspaceRootAcrossHosts(t *testing.T) {
	home := t.TempDir()
	setChatFolderHome(t, home)
	const stamp = "2026-10-05-15-06-37"
	for _, tc := range []struct{ cwd, want string }{
		{`C:\Users\alex\WorkBuddy AI\` + stamp + `\`, `C:\Users\alex\WorkBuddy AI`},
		{`C:\Users\alex\repo\.claude\worktrees\feat-1`, `C:\Users\alex\repo`},
		{`C:\Users\alex\repo/.codex/worktrees/feat-1`, `C:\Users\alex\repo`},
		{"C:/src/repo/" + stamp, "C:/src/repo"},
		{`C:\..\repo\` + stamp, `C:\repo`},
		{`\\server\share\repo\` + stamp, `\\server\share\repo`},
		{"//server/share/repo/.claude/worktrees/feat-1", "//server/share/repo"},
		{"//server/share/../repo//src/../" + stamp, "//server/share/repo"},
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
		{`\\server\share\` + stamp, ""},
		{`\\server\\share\\` + stamp, ""},
		{"//server/share/../" + stamp, ""},
		{"//server/../repo/" + stamp, ""},
		{`\\server\` + stamp, ""},
		{`\\server\\` + stamp, ""},
		{`\\server\share\.claude\worktrees\feat`, ""},
		{"///" + stamp, ""},
		{"/.claude/worktrees/feat-1", ""},
		{"repo/.git/worktrees/feat-1", ""},
		{stamp, ""},
	} {
		if root, ok := ChatWorkspaceRoot(tc.cwd); root != tc.want || ok != (tc.want != "") {
			t.Errorf("ChatWorkspaceRoot(%q) = (%q, %t), want (%q, %t)", tc.cwd, root, ok, tc.want, tc.want != "")
		}
	}
}

func TestChatWorkspaceRootAndCollapseWorktreePathCustomHomes(t *testing.T) {
	const stamp = "2026-10-05-15-06-37"
	for _, tc := range []struct{ home, prefix, wantRoot string }{
		{"/tmp/customhome", "//tmp/customhome/", ""},
		{"/tmp/customhome", "/tmp//customhome/", ""},
		{"/tmp//old/../customhome/.", "/tmp/customhome/", ""},
		{"/tmp/customhome", "/tmp/CustomHome/", "/tmp/CustomHome"},
		{`C:\Work\AgentHome`, `c:\work\agenthome\`, ""},
		{`C:\Work\AgentHome`, `c:\\work\\agenthome\\`, ""},
		{`C:\Work\\old\..\AgentHome\.`, "c:/work/agenthome/", ""},
		{`\\Server\Share\Team\AgentHome`, "//server/share/team/agenthome/", ""},
	} {
		setChatFolderHome(t, tc.home)
		cwd := tc.prefix + stamp
		if root, ok := ChatWorkspaceRoot(cwd); root != tc.wantRoot || ok != (tc.wantRoot != "") {
			t.Errorf("home %q: ChatWorkspaceRoot(%q) = (%q, %t), want (%q, %t)", tc.home, cwd, root, ok, tc.wantRoot, tc.wantRoot != "")
		}
		path := tc.prefix + ".claude/worktrees/feat"
		want := path
		if tc.wantRoot != "" {
			want = tc.wantRoot
		}
		if got := CollapseWorktreePath(path); got != want {
			t.Errorf("home %q: CollapseWorktreePath(%q) = %q, want %q", tc.home, path, got, want)
		}
	}
}

func TestChatFolderProjectNamesAtCustomHome(t *testing.T) {
	for _, tc := range []struct{ home, cwd, leaf string }{
		{"/tmp//old/../customhome/.", "/tmp//customhome", "customhome"},
		{`C:\Work\AgentHome`, `c:\work\agenthome`, "agenthome"},
		{`\\Server\Share\Team\AgentHome`, "//server/share/team/agenthome", "agenthome"},
	} {
		setChatFolderHome(t, tc.home)
		for _, stamp := range []string{"2026-10-05-15-06-37", "2026-10-05-15-06-38"} {
			if got := plainCWDProjectName(tc.cwd + "/" + stamp); got != tc.leaf+"/"+stamp {
				t.Errorf("chat under %q named %q, want %s/%s", tc.cwd, got, tc.leaf, stamp)
			}
		}
		if got := plainCWDProjectName(tc.cwd + "/.claude/worktrees/feat"); got != "worktrees/feat" {
			t.Errorf("worktree under %q named %q, want worktrees/feat", tc.cwd, got)
		}
		if got := plainCWDProjectName(tc.cwd + "/repo/2026-10-05-15-06-37"); got != tc.leaf+"/repo" {
			t.Errorf("chat in repo under %q named %q, want %s/repo", tc.cwd, got, tc.leaf)
		}
	}
}

func TestDropChatFolderHomeRoots(t *testing.T) {
	setChatFolderHome(t, t.TempDir())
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
	setChatFolderHome(t, t.TempDir())
	for _, tc := range []struct{ path, want string }{
		{`\\server\share\repo\.claude\worktrees\feat-1\src\a.go`, `\\server\share\repo\src\a.go`},
		{`C:\src\repo\.codex/worktrees/feat-1`, `C:\src\repo`},
		{"/repo//.claude//worktrees/feat//src///a.go", "/repo/src/a.go"},
		{`\\server\share\..\repo\.claude\worktrees\feat\a.go`, `\\server\share\repo\a.go`},
	} {
		if got := CollapseWorktreePath(tc.path); got != tc.want {
			t.Errorf("CollapseWorktreePath(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
	for _, path := range []string{
		`C:\Users\alex\.codex\worktrees\feat-1`,
		"/home/alex/.claude/worktrees/feat-1",
		"/repo/.git/worktrees/feat-1/HEAD",
		`C:\.claude\worktrees\feat`,
		`\\server\share\.claude\worktrees\feat`,
		`\\server\\share\\.claude\\worktrees\\feat`,
		`\\server\.claude\worktrees\feat\a.go`,
		`\\server\\.claude\\worktrees\\feat\\a.go`,
		"//server/share/../.claude/worktrees/feat",
		"///.claude/worktrees/feat",
	} {
		if got := CollapseWorktreePath(path); got != path {
			t.Errorf("CollapseWorktreePath(%q) = %q, want unchanged", path, got)
		}
	}
}

func FuzzChatWorkspaceRoot(f *testing.F) {
	setChatFolderHome(f, "/tmp/customhome")
	for _, cwd := range []string{
		`C:\Users\alex\repo\2026-10-05-15-06-37`, `C:\2026-10-05-15-06-37`,
		`\\server\share\repo\.claude\worktrees\feat-1`, "/Users/alex/2026-10-05-15-06-37",
		`\\server\\share\\2026-10-05-15-06-37`, `\\server\2026-10-05-15-06-37`,
		"//server/share/../2026-10-05-15-06-37", "//tmp/customhome/2026-10-05-15-06-37",
		`c:\\work\\agenthome\\2026-10-05-15-06-37`, "///.claude/worktrees/feat",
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
	setChatFolderHome(f, "/tmp/customhome")
	for _, p := range []string{
		`C:\src\repo\.claude\worktrees\feat-1\a.go`, `\\server\share\repo\.codex\worktrees\x`,
		`\\server\share\.claude\worktrees\feat`, `\\server\\.claude\\worktrees\\feat\\a.go`,
		"///.claude/worktrees/feat", "/tmp//customhome/.claude/worktrees/feat",
		"/repo//.claude//worktrees/feat//src///a.go",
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
