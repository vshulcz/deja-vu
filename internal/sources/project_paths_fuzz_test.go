package sources

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestIsAgentScratchPath(t *testing.T) {
	t.Run("linuxClaudeUIDScratchDirs", func(t *testing.T) {
		tests := []struct {
			path string
			want bool
		}{
			{"/tmp/claude-1000/session.jsonl", true},
			{"/tmp/claude-0/session.jsonl", true},
			{"/tmp/claude-1000", true},
			{"/home/user/.claude/claude-501/output.jsonl", true},
			// The first "/claude-" is not followed by digits; a later one is.
			{"/Users/claude-dev/tmp/claude-1000/a.jsonl", true},
			{"/Users/claude-dev/tmp/claude-x/a.jsonl", false},
			{"/tmp/claude-/a.jsonl", false},
			{"/tmp/foo/bar.txt", false},
		}
		for _, tc := range tests {
			got := IsAgentScratchPath(tc.path)
			if got != tc.want {
				t.Errorf("IsAgentScratchPath(%q) = %v, want %v", tc.path, got, tc.want)
			}
		}
	})

	t.Run("dot-directories-case-insensitive", func(t *testing.T) {
		tests := []struct {
			path string
			want bool
		}{
			{"/Users/alice/.CODEX/config.json", true},
			{"/users/bob/.Codex/config.json", true},
			{"/HOME/.GEMINI/config.json", true},
			{"/home/.OPENCODE/config.json", true},
			{"/.opencode/", true},
			{"/.OPENCODE/", true},
			{"/.openclaw/", true},
			{"/.HERMES/", true},
			{"/.goose/", true},
			{"/.kimi/", true},
			{"/.grok/", true},
			{"/.devin/", true},
			{"/.crush/", true},
			{"/Users/alice/.qoder/config.json", true},
			{"/Users/alice/.cursor/config.json", true},
			{"/Users/alice/.windsurf/config.json", true},
			{"/Users/alice/.kiro/config.json", true},
			{"/Users/alice/.roo/config.json", true},
			{"/Users/alice/.cline/config.json", true},
			{"/Users/alice/.zcode/config.json", true},
			{"/Users/alice/.codebuddy/config.json", true},
			{"/Users/alice/.trae/config.json", true},
			{"/tasks/", true},
			{"/scratchpad/", true},
			{"/.cache/", true},
		}
		for _, tc := range tests {
			got := IsAgentScratchPath(tc.path)
			if got != tc.want {
				t.Errorf("IsAgentScratchPath(%q) = %v, want %v", tc.path, got, tc.want)
			}
		}
	})

	t.Run("worktreeStripDoesNotFlag", func(t *testing.T) {
		// Files inside worktree checkouts should NOT be flagged as scratch.
		tests := []string{
			"/Users/alex/.codex/worktrees/ab12/repo/a.go",
			"/Users/alex/repo/.qoder/worktrees/wt-2/pkg/b.go",
		}
		for _, path := range tests {
			got := IsAgentScratchPath(path)
			if got {
				t.Errorf("IsAgentScratchPath(%q) = true, want false (worktree should be stripped)", path)
			}
		}
	})

	t.Run("non-scratch-paths-return-false", func(t *testing.T) {
		tests := []string{
			"/Users/alice/repo/src/main.go",
			"/home/bob/project/go.mod",
		}
		for _, path := range tests {
			got := IsAgentScratchPath(path)
			if got {
				t.Errorf("IsAgentScratchPath(%q) = true, want false", path)
			}
		}
	})
}

func TestProjectFromCommandCD(t *testing.T) {
	// A real repository so a parsed directory yields a known project name:
	// cwdProjectName names the last two segments, "parent/myrepo".
	repo := filepath.Join(t.TempDir(), "parent", "myrepo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatalf("create test repo: %v", err)
	}
	// repoRoot walks the host filesystem, so a synced Windows or UNC path
	// has no .git to find on a POSIX host. Seed the cache with those roots
	// to prove the command parsing and absolute-path check accept them.
	seeded := []string{"C:/project", `C:\repo\`, `\\server\share\proj`}
	for _, dir := range seeded {
		repoRootCache.Store(dir, dir)
	}
	t.Cleanup(func() {
		for _, dir := range seeded {
			repoRootCache.Delete(dir)
		}
	})

	tests := []struct {
		name string
		cmd  string
		want string
	}{
		{"cd with space", "$ cd " + repo, "parent/myrepo"},
		{"cd with tab", "$ cd\t" + repo, "parent/myrepo"},
		{"cd --", "$ cd -- " + repo, "parent/myrepo"},
		{"cd -P", "$ cd -P " + repo, "parent/myrepo"},
		{"cd -L", "$ cd -L " + repo, "parent/myrepo"},
		{"cd -LP combined", "$ cd -LP " + repo, "parent/myrepo"},
		{"cd -P -- combined", "$ cd -P -- " + repo, "parent/myrepo"},
		{"cd /d", "$ cd /d C:/project", "project"},
		{"cd /D uppercase", "$ cd /D C:/project", "project"},
		{"CD /D uppercase", "$ CD /D C:/project", "project"},
		{"pushd", "$ pushd " + repo, "parent/myrepo"},
		{"pushd with tab", "$ pushd\t" + repo, "parent/myrepo"},
		{"cd single-quoted windows", `$ cd 'C:\repo\'`, "repo"},
		{"cd UNC", `$ cd \\server\share\proj`, "share/proj"},
		{"cd --help", "$ cd --help " + repo, ""},
		{"cd unknown dash flag", "$ cd -x " + repo, ""},
		{"empty command", "$ ", ""},
		{"cd without argument", "$ cd", ""},
		{"cd - without argument", "$ cd -", ""},
		{"cd -P without argument", "$ cd -P", ""},
		{"cd -- without argument", "$ cd --", ""},
		{"cd relative", "$ cd relative/path", ""},
		{"cd scratch", "$ cd /tmp/claude-1000", ""},
		{"not a cd command", "$ ls " + repo, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ms := []model.Message{
				{Role: model.RoleCommand, Text: tc.cmd},
			}
			got := projectFromCommandCD(ms)
			if got != tc.want {
				t.Errorf("projectFromCommandCD(%q) = %q, want %q", tc.cmd, got, tc.want)
			}
		})
	}
}

func TestParseCommandArgToken(t *testing.T) {
	t.Run("simple token", func(t *testing.T) {
		got := parseCommandArgToken("/path/to/dir")
		want := "/path/to/dir"
		if got != want {
			t.Errorf("parseCommandArgToken(%q) = %q, want %q", "/path/to/dir", got, want)
		}
	})

	t.Run("quoted string with escaped quote", func(t *testing.T) {
		got := parseCommandArgToken(`"hello\"world"`)
		want := `hello"world`
		if got != want {
			t.Errorf("parseCommandArgToken(%q) = %q, want %q", `"hello\"world"`, got, want)
		}
	})

	t.Run("single-quoted windows path with trailing backslash", func(t *testing.T) {
		got := parseCommandArgToken(`'C:\repo\'`)
		want := `C:\repo\`
		if got != want {
			t.Errorf("parseCommandArgToken(%q) = %q, want %q", `'C:\repo\'`, got, want)
		}
	})

	t.Run("single-quoted string with space", func(t *testing.T) {
		got := parseCommandArgToken(`'hello world'`)
		want := "hello world"
		if got != want {
			t.Errorf("parseCommandArgToken(%q) = %q, want %q", `'hello world'`, got, want)
		}
	})

	t.Run("double-quoted windows path keeps backslashes", func(t *testing.T) {
		got := parseCommandArgToken(`"C:\Users\name"`)
		want := `C:\Users\name`
		if got != want {
			t.Errorf("parseCommandArgToken(%q) = %q, want %q", `"C:\Users\name"`, got, want)
		}
	})

	t.Run("double-quoted escaped backslash", func(t *testing.T) {
		got := parseCommandArgToken(`"C:\\Users"`)
		want := `C:\Users`
		if got != want {
			t.Errorf("parseCommandArgToken(%q) = %q, want %q", `"C:\\Users"`, got, want)
		}
	})

	t.Run("unterminated double quote", func(t *testing.T) {
		if got := parseCommandArgToken(`"hello`); got != "" {
			t.Errorf("parseCommandArgToken(%q) = %q, want empty", `"hello`, got)
		}
	})

	t.Run("unterminated single quote", func(t *testing.T) {
		if got := parseCommandArgToken(`'hello`); got != "" {
			t.Errorf("parseCommandArgToken(%q) = %q, want empty", `'hello`, got)
		}
	})

	t.Run("quoted string without escapes", func(t *testing.T) {
		got := parseCommandArgToken(`"hello world"`)
		want := "hello world"
		if got != want {
			t.Errorf("parseCommandArgToken(%q) = %q, want %q", `"hello world"`, got, want)
		}
	})

	t.Run("unescape double backslash", func(t *testing.T) {
		got := parseCommandArgToken("C:\\\\Users\\\\name")
		want := "C:\\Users\\name"
		if got != want {
			t.Errorf("parseCommandArgToken(%q) = %q, want %q", "C:\\Users\\name", got, want)
		}
	})

	t.Run("backslash-space in unquoted", func(t *testing.T) {
		got := parseCommandArgToken(`/work/my\ repo`)
		want := "/work/my repo"
		if got != want {
			t.Errorf("parseCommandArgToken(%q) = %q, want %q", `/work/my\ repo`, got, want)
		}
	})

	t.Run("backslash-space then unescaped delimiter", func(t *testing.T) {
		got := parseCommandArgToken(`/work/my\ repo && ls`)
		want := "/work/my repo"
		if got != want {
			t.Errorf("parseCommandArgToken(%q) = %q, want %q", `/work/my\ repo && ls`, got, want)
		}
	})

	t.Run("unquoted windows path keeps backslashes", func(t *testing.T) {
		got := parseCommandArgToken(`C:\Users\name\path`)
		want := `C:\Users\name\path`
		if got != want {
			t.Errorf("parseCommandArgToken(%q) = %q, want %q", `C:\Users\name\path`, got, want)
		}
	})

	t.Run("unquoted UNC path", func(t *testing.T) {
		got := parseCommandArgToken(`\\server\share\proj`)
		want := `\\server\share\proj`
		if got != want {
			t.Errorf("parseCommandArgToken(%q) = %q, want %q", `\\server\share\proj`, got, want)
		}
	})

	t.Run("unquoted stops at semicolon", func(t *testing.T) {
		got := parseCommandArgToken("/path/to/dir; rm -rf /")
		want := "/path/to/dir"
		if got != want {
			t.Errorf("parseCommandArgToken(%q) = %q, want %q", "/path/to/dir; rm -rf /", got, want)
		}
	})

	t.Run("empty token", func(t *testing.T) {
		if got := parseCommandArgToken(""); got != "" {
			t.Errorf("parseCommandArgToken(%q) = %q, want empty", "", got)
		}
		if got := parseCommandArgToken("  \t"); got != "" {
			t.Errorf("parseCommandArgToken(%q) = %q, want empty", "  \t", got)
		}
	})
}

func TestIsHomeOrEmptyProject(t *testing.T) {
	t.Run("Users home", func(t *testing.T) {
		if !isHomeOrEmptyProject("Users/alice") {
			t.Error("isHomeOrEmptyProject(Users/alice) should be true")
		}
		// Users/ has empty name part, should be false
		if isHomeOrEmptyProject("Users/") {
			t.Error("isHomeOrEmptyProject(Users/) should be false (needs name)")
		}
	})

	t.Run("home directory", func(t *testing.T) {
		if !isHomeOrEmptyProject("home/alice") {
			t.Error("isHomeOrEmptyProject(home/alice) should be true")
		}
	})

	t.Run("root directory", func(t *testing.T) {
		if !isHomeOrEmptyProject("root") {
			t.Error("isHomeOrEmptyProject(root) should be true")
		}
		if !isHomeOrEmptyProject("/root") {
			t.Error("isHomeOrEmptyProject(/root) should be true")
		}
	})

	t.Run("non-home projects", func(t *testing.T) {
		if isHomeOrEmptyProject("coding/other") {
			t.Error("isHomeOrEmptyProject(coding/other) should be false")
		}
	})
}

func TestIsHomeOrEmptyProjectEdgeCases(t *testing.T) {
	t.Run("single part", func(t *testing.T) {
		if isHomeOrEmptyProject("Users") {
			t.Error("isHomeOrEmptyProject(Users) should be false (need name too)")
		}
	})

	t.Run("three parts", func(t *testing.T) {
		if isHomeOrEmptyProject("Users/alice/extra") {
			t.Error("isHomeOrEmptyProject(Users/alice/extra) should be false")
		}
	})

	t.Run("case insensitivity", func(t *testing.T) {
		if !isHomeOrEmptyProject("HOME/alice") {
			t.Error("isHomeOrEmptyProject(HOME/alice) should be true")
		}
		// HOME/ has empty name part
		if isHomeOrEmptyProject("HOME/") {
			t.Error("isHomeOrEmptyProject(HOME/) should be false (needs name)")
		}
	})
}

func FuzzProjectPaths(f *testing.F) {
	f.Add("/tmp/claude-1000/session.jsonl")
	f.Add("/tmp/claude-0/session.jsonl")
	f.Add("/home/user/.claude/claude-501/output.jsonl")
	f.Add("/Users/alice/.codex/sessions/2026/11/rollout.jsonl")
	f.Add("/Users/alice/.qoder/projects/-Users-alex-repo/s.jsonl")
	f.Add("/Users/alice/.cursor/plans/plan.md")
	f.Add("$ cd /home/user/project")
	f.Add("$ cd -- /home/user/project")
	f.Add("$ cd -P /home/user/project")
	f.Add("$ cd -L /home/user/project")
	f.Add("$ pushd /home/user/project")
	f.Add("$ cd /tmp/claude-1000")
	f.Add("$ cd /Users/alice/.codex/sessions/2026/11/rollout.jsonl")
	f.Add("coding/other")
	f.Add("/Users/claude-dev/tmp/claude-1000/a.jsonl")
	f.Add("$ cd /D C:/project")
	f.Add("$ cd -P -- /home/user/project")
	f.Add("$ cd -LP /home/user/project")
	f.Add("$ cd --help")
	f.Add(`$ cd 'C:\repo\'`)
	f.Add(`/work/my\ repo`)
	f.Add(`"hello\"world"`)
	f.Add(`\\server\share\proj`)

	f.Fuzz(func(_ *testing.T, data string) {
		_ = IsAgentScratchPath(data)
		_ = IsHomeOrEmptyProject(data)
		_ = parseCommandArgToken(data)
		ms := []model.Message{
			{Role: model.RoleCommand, Text: data},
		}
		_ = projectFromCommandCD(ms)
	})
}
