package main

import (
	"reflect"
	"testing"
)

func TestSplitCommandSegmentsQuoteAndEscapeAware(t *testing.T) {
	cases := []struct {
		name string
		cmd  string
		want []string
	}{
		{
			name: "single_quoted_pipe",
			cmd:  "rg -n 'foo|bar' src/main.go",
			want: []string{"rg -n 'foo|bar' src/main.go"},
		},
		{
			name: "double_quoted_and_semicolon",
			cmd:  `echo "a && b; c" && git status`,
			want: []string{`echo "a && b; c"`, "git status"},
		},
		{
			name: "escaped_separators",
			cmd:  `echo a\;b\&c\|d && pwd`,
			want: []string{`echo a\;b\&c\|d`, "pwd"},
		},
		{
			name: "fd_redirect_ampersand",
			cmd:  "go test ./pkg 2>&1 | grep PASS",
			want: []string{"go test ./pkg 2>&1", "grep PASS"},
		},
		{
			name: "newline_inside_quotes",
			cmd:  "printf '%s\n' \"line1\nline2\" ; ls",
			want: []string{"printf '%s\n' \"line1\nline2\"", "ls"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := splitCommandSegments(tc.cmd)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("splitCommandSegments(%q) = %#v, want %#v", tc.cmd, got, tc.want)
			}
		})
	}
}

func TestIsMalformedStandingRuleTextRejectsRefusalsAndHedging(t *testing.T) {
	bad := []string{
		"I can't help with that.",
		"Sorry, I cannot access external services.",
		"As an AI language model, I cannot verify that.",
		"No, don't do that.",
		"Do not do that again.",
		"Never mind, cancel that.",
		"Would you like me to inspect the logs?",
		"Do not suggest that: it did not work",
	}
	for _, s := range bad {
		if !isMalformedStandingRuleText(s) {
			t.Fatalf("isMalformedStandingRuleText(%q) = false, want true", s)
		}
	}

	good := []string{
		"Never push to origin without explicit user approval.",
		"Always run go test -race before editing internal/store/wal.go.",
		"Do not suggest mockstore: always use a real temp index.",
		"Никогда не делай force-push в main.",
	}
	for _, s := range good {
		if isMalformedStandingRuleText(s) {
			t.Fatalf("isMalformedStandingRuleText(%q) = true, want false", s)
		}
	}
}

func TestRepoEntryMentionsCommandAndMentionsCommandPrecision(t *testing.T) {
	falseRepoCases := []struct {
		name string
		cmd  string
		text string
	}{
		{
			name: "shell_loop_done_keyword",
			cmd:  `for d in wt_a wt_b; do git -C "$d" status; done`,
			text: "Telegram outreach already done in October",
		},
		{
			name: "shell_which_keyword",
			cmd:  "which golangci-lint",
			text: "Choose which config header to keep",
		},
		{
			name: "shell_head_builtin",
			cmd:  "head -n 20 README.md",
			text: "Keep header rules at the head of the guide",
		},
		{
			name: "shell_echo_builtin",
			cmd:  "echo ok",
			text: "Echo every retry reason once",
		},
		{
			name: "generic_git_show_different_ref",
			cmd:  "git show d6c101562",
			text: "Checked `git show abc1234` and `go test ./...` before release",
		},
		{
			name: "generic_go_test_different_pkg",
			cmd:  "go test -race -count=1 ./internal/search",
			text: "Checked `git show abc1234` and `go test ./...` before release",
		},
		{
			name: "generic_git_worktree_different_subaction",
			cmd:  "git worktree list",
			text: "Never run `git worktree prune` while a build is active",
		},
		{
			name: "phrase_word_boundary",
			cmd:  "git show d6c101562",
			text: "git shown in release summary only",
		},
	}
	for _, tc := range falseRepoCases {
		if repoEntryMentionsCommand(tc.cmd, tc.text) {
			t.Errorf("%s: repoEntryMentionsCommand(%q, %q) = true, want false", tc.name, tc.cmd, tc.text)
		}
	}

	trueRepoCases := []struct {
		name string
		cmd  string
		text string
	}{
		{
			name: "go_test_matching_package",
			cmd:  "go test -count=1 ./internal/vault",
			text: "Never run `go test ./internal/vault` without FUSE mounted",
		},
		{
			name: "git_worktree_matching_subaction",
			cmd:  "git worktree remove wt_old",
			text: "Prefer `git worktree remove` after checking dirty status",
		},
		{
			name: "non_generic_subcommand",
			cmd:  "deja release",
			text: "Run `deja release` only from a clean tagged main checkout",
		},
		{
			name: "non_generic_binary",
			cmd:  "golangci-lint run ./...",
			text: "Always pass local config when running golangci-lint",
		},
	}
	for _, tc := range trueRepoCases {
		if !repoEntryMentionsCommand(tc.cmd, tc.text) {
			t.Errorf("%s: repoEntryMentionsCommand(%q, %q) = false, want true", tc.name, tc.cmd, tc.text)
		}
	}

	falseMentions := []struct {
		name string
		cmd  string
		text string
	}{
		{"git_in_github", "git push", "Check github Actions logs before retrying"},
		{"test_in_latest", "test -f foo", "Always pick the latest schema migration"},
		{"done_in_abandoned", "done", "Note mentions abandoned cache"},
		{"done_word", `for d in a b; do ls "$d"; done`, "Already done in prior release"},
	}
	for _, tc := range falseMentions {
		if mentionsCommand(tc.cmd, tc.text) {
			t.Errorf("%s: mentionsCommand(%q, %q) = true, want false", tc.name, tc.cmd, tc.text)
		}
	}
	trueMentions := []struct {
		name string
		cmd  string
		text string
	}{
		{"npm_word_bound", "npm root -g", "Never run npm root -g inside CI"},
		{"git_rebase_subcmd", "git rebase main", "Never rebase shared branches"},
		{"go_test_phrase_and_flag", "go test ./internal/charge/... -race", "always pass -race when running go test in payments"},
		{"go_test_flag_only", "go test ./internal/charge/... -race", "always pass -race in payments"},
		{"env_prefix_go_test", "CGO_ENABLED=0 go test ./...", "always run go test with CGO_ENABLED=0"},
		{"two_letter_prog_subcmd", "uv run pytest", "always use uv run in this repo"},
	}
	for _, tc := range trueMentions {
		if !mentionsCommand(tc.cmd, tc.text) {
			t.Errorf("%s: mentionsCommand(%q, %q) = false, want true", tc.name, tc.cmd, tc.text)
		}
	}
}
