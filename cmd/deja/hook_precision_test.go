package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/sources"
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

func TestInlineScriptsAndHeredocsStrippedBeforeRepoMemoryMatch(t *testing.T) {
	hermeticEnv(t)
	repo := filepath.Join(t.TempDir(), "app-repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := sources.AddRepoEntries(repo, []sources.RepoEntry{
		{
			ID:    "rm-ledger",
			Kind:  "gotcha",
			Files: []string{"internal/billing/ledger.go"},
			Text:  "Preserve idempotency keys in internal/billing/ledger.go during schema bumps.",
			Date:  "2026-10-01",
		},
		{
			ID:   "rm-deja",
			Kind: "gotcha",
			Text: "Never hand-edit .deja index state.",
			Date: "2026-10-01",
		},
	}); err != nil {
		t.Fatal(err)
	}
	pol := policy.Load()

	ignoredCmds := []string{
		`python3 -c 'print("internal/billing/ledger.go")'`,
		`bash -lc "echo internal/billing/ledger.go"`,
		`node -e "console.log('internal/billing/ledger.go')"`,
		"cat <<'EOF'\ninternal/billing/ledger.go\n.deja/memory.jsonl\nEOF",
	}
	for _, cmd := range ignoredCmds {
		if got := repoMemoryDecisionForCommand(repo, cmd, pol); got != "" {
			t.Fatalf("expected inline/heredoc payload %q not to match repo memory, got %q", cmd, got)
		}
	}

	if got := repoMemoryDecisionForCommand(repo, "gofmt -w internal/billing/ledger.go", pol); !strings.Contains(got, "idempotency keys") {
		t.Fatalf("expected direct file command to match repo memory, got %q", got)
	}
}

func TestReadOnlyShellCommandsSkipEditOnlyRepoMemoryRules(t *testing.T) {
	hermeticEnv(t)
	repo := filepath.Join(t.TempDir(), "svc-repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := sources.AddRepoEntries(repo, []sources.RepoEntry{
		{
			ID:    "rm-edit-server",
			Kind:  "gotcha",
			Files: []string{"cmd/app/server.go"},
			Text:  "When editing cmd/app/server.go, always keep middleware ordered before auth.",
			Date:  "2026-10-01",
		},
		{
			ID:    "rm-edit-routes",
			Kind:  "decision",
			Files: []string{"cmd/app/routes.go"},
			Text:  "Never modify cmd/app/routes.go without running codegen.",
			Date:  "2026-10-01",
		},
		{
			ID:   "rm-cmd-grep",
			Kind: "gotcha",
			Text: "Never pass -P to grep on BSD userlands.",
			Date: "2026-10-01",
		},
	}); err != nil {
		t.Fatal(err)
	}
	pol := policy.Load()

	readOnlyCmds := []string{
		"rg -n middleware cmd/app/server.go",
		"head -n 20 cmd/app/server.go",
		"cat cmd/app/server.go",
		"ls -la cmd/app/server.go",
		"git log -n 2 -- cmd/app/server.go",
		"git status --short cmd/app/server.go",
		"git diff cmd/app/server.go",
		"sed -n '1,20p' cmd/app/routes.go",
		"cat cmd/app/routes.go | head -n 5",
	}
	for _, cmd := range readOnlyCmds {
		if got := repoMemoryDecisionForCommand(repo, cmd, pol); got != "" {
			t.Fatalf("expected read-only command %q to skip edit-only repo memory rules, got %q", cmd, got)
		}
	}

	if got := repoMemoryDecisionForCommand(repo, "sed -i 's/a/b/' cmd/app/server.go", pol); !strings.Contains(got, "middleware") {
		t.Fatalf("expected mutating sed -i to still receive edit-only rule, got %q", got)
	}
	if got := repoMemoryDecisionForCommand(repo, "grep -rn foo cmd/app", pol); !strings.Contains(got, "-P to grep") {
		t.Fatalf("expected command-specific grep rule to still match grep, got %q", got)
	}
}

func TestRepoEntryMentionsFileNormalizedAndPrecision(t *testing.T) {
	root := filepath.Join(t.TempDir(), "order-engine")

	if !repoEntryMentionsFile(root, root+string(filepath.Separator)+filepath.FromSlash("./pkg/../pkg/worker/queue.go"), "check pkg/worker/queue.go invariants") {
		t.Fatal("expected normalized relative path match to succeed")
	}
	if !repoEntryMentionsFile(root, filepath.Join(root, "quorum_fencing.go"), "always check quorum_fencing invariants") {
		t.Fatal("expected compound stem match on quorum_fencing.go to succeed")
	}
	if !repoEntryMentionsFile(root, filepath.Join(root, "order-engine.go"), "update order-engine.go flags together") {
		t.Fatal("expected explicit filename order-engine.go to match")
	}

	falseCases := []struct {
		rel  string
		text string
	}{
		{"pkg/billing.go", "refactored mybilling.go retry loop"},
		{"pkg/billing.go", "backup left in billing.go.bak"},
		{"pkg/billing.go", "see billing.go2 notes"},
		{"pkg/io_pool.go", "moved from other/pkg/io_pool.go.old"},
		{"pkg/io_pool.go", "edited mypkg/io_pool.go earlier"},
		{"order-engine.go", "order-engine processes webhook batches"},
		{"order_engine.go", "the order-engine cluster uses TLS"},
	}
	for _, fc := range falseCases {
		p := filepath.Join(root, filepath.FromSlash(fc.rel))
		if repoEntryMentionsFile(root, p, fc.text) {
			t.Fatalf("repoEntryMentionsFile(%q, %q) = true, want false", fc.rel, fc.text)
		}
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

func TestConfirmedFixCandidateFiltersNoiseErrors(t *testing.T) {
	root := filepath.Join(t.TempDir(), "svc")
	inScope := func(string) bool { return true }
	allowed := func(string, string) bool { return true }
	when := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)

	noisyErrors := []string{
		"ls: cannot access 'dist/out': No such file or directory",
		"cat: config/local.env: No such file or directory",
		"zsh:1: command not found: widgetcli",
		"bash: widgetcli: command not found",
		"fatal: not a git repository (or any of the parent directories): .git",
		"error: pathspec 'missing.go' did not match any file(s) known to git",
		"nothing to commit, working tree clean",
	}
	for _, errMsg := range noisyErrors {
		p := index.FixPair{
			Project: "svc",
			Command: "$ go build ./cmd/svc",
			Error:   errMsg,
			When:    when,
		}
		if _, ok := confirmedFixCandidate(root, "svc", p, inScope, allowed); ok {
			t.Fatalf("confirmedFixCandidate accepted non-actionable error %q", errMsg)
		}
	}

	realPair := index.FixPair{
		Project: "svc",
		Command: "$ sqlc generate -f db/sqlc.yaml",
		Error:   "schema mismatch: column account_id missing in queries",
		When:    when,
	}
	cand, ok := confirmedFixCandidate(root, "svc", realPair, inScope, allowed)
	if !ok || !strings.Contains(cand.Text, "sqlc generate") {
		t.Fatalf("expected valid actionable fix pair to produce candidate, got ok=%v cand=%+v", ok, cand)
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
