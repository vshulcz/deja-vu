package sources

import (
	"strings"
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
			{"/home/user/.claude/claude-501/output.jsonl", true},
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
	t.Run("cd with space", func(t *testing.T) {
		ms := []model.Message{
			{Role: model.RoleCommand, Text: "$ cd /home/user/project"},
		}
		got := projectFromCommandCD(ms)
		t.Logf("projectFromCommandCD with cd space = %q", got)
	})

	t.Run("cd with tab", func(t *testing.T) {
		ms := []model.Message{
			{Role: model.RoleCommand, Text: "$ cd\t/home/user/project"},
		}
		got := projectFromCommandCD(ms)
		t.Logf("projectFromCommandCD with tab = %q", got)
	})

	t.Run("cd --", func(t *testing.T) {
		ms := []model.Message{
			{Role: model.RoleCommand, Text: "$ cd -- /home/user/project"},
		}
		got := projectFromCommandCD(ms)
		t.Logf("projectFromCommandCD with cd -- = %q", got)
	})

	t.Run("cd -P", func(t *testing.T) {
		ms := []model.Message{
			{Role: model.RoleCommand, Text: "$ cd -P /home/user/project"},
		}
		got := projectFromCommandCD(ms)
		t.Logf("projectFromCommandCD with cd -P = %q", got)
	})

	t.Run("cd -L", func(t *testing.T) {
		ms := []model.Message{
			{Role: model.RoleCommand, Text: "$ cd -L /home/user/project"},
		}
		got := projectFromCommandCD(ms)
		t.Logf("projectFromCommandCD with cd -L = %q", got)
	})

	t.Run("cd /d", func(t *testing.T) {
		ms := []model.Message{
			{Role: model.RoleCommand, Text: "$ cd /d C:/project"},
		}
		got := projectFromCommandCD(ms)
		t.Logf("projectFromCommandCD with cd /d = %q", got)
	})

	t.Run("pushd", func(t *testing.T) {
		ms := []model.Message{
			{Role: model.RoleCommand, Text: "$ pushd /home/user/project"},
		}
		got := projectFromCommandCD(ms)
		t.Logf("projectFromCommandCD with pushd = %q", got)
	})

	t.Run("cd without argument", func(t *testing.T) {
		ms := []model.Message{
			{Role: model.RoleCommand, Text: "$ cd"},
		}
		got := projectFromCommandCD(ms)
		if got != "" {
			t.Errorf("projectFromCommandCD with no arg = %q, want empty", got)
		}
	})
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
		want := `hello\"world`
		if got != want {
			t.Errorf("parseCommandArgToken(%q) = %q, want %q", `"hello\"world"`, got, want)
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
		got := parseCommandArgToken(`C:\Users\name\path`)
		t.Logf("parseCommandArgToken unquoted = %q", got)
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

	f.Fuzz(func(_ *testing.T, data string) {
		switch {
		case strings.HasPrefix(data, "$ "):
			ms := []model.Message{
				{Role: model.RoleCommand, Text: data},
			}
			projectFromCommandCD(ms)
		case strings.Contains(data, "/claude-"):
			_ = IsAgentScratchPath(data)
		case strings.HasPrefix(data, "/"):
			_ = IsAgentScratchPath(data)
		case data == "Users/alice" || data == "home/alice" || data == "root":
			_ = isHomeOrEmptyProject(data)
		case data == "coding/other":
			_ = isHomeOrEmptyProject(data)
		default:
			_ = parseCommandArgToken(data)
		}
	})
}