package index

import (
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestViewerDoesNotSubstituteForMissingLinterOrBuildTool(t *testing.T) {
	viewerCases := []struct {
		name string
		msgs []model.Message
	}{
		{
			name: "git_diff_after_missing_linter",
			msgs: msgs(
				"command", "golangci-lint run ./pkg/...",
				"tool-output", "zsh:1: command not found: golangci-lint",
				"command", "git diff --stat -- ./pkg/...",
				"tool-output", " pkg/api/server.go | 4 ++--",
			),
		},
		{
			name: "ls_after_missing_cargo",
			msgs: msgs(
				"command", "cargo clippy --all-targets --manifest-path crates/core/Cargo.toml",
				"tool-output", "bash: cargo: command not found",
				"command", "ls -la crates/core/Cargo.toml",
				"tool-output", "-rw-r--r-- 1 alex staff 412 Cargo.toml",
			),
		},
		{
			name: "rg_after_missing_pytest",
			msgs: msgs(
				"command", "pytest -q tests/unit/test_billing.py --maxfail=1",
				"tool-output", "bash: pytest: command not found",
				"command", "rg -n test_billing tests/unit/test_billing.py",
				"tool-output", "12:def test_billing():",
			),
		},
		{
			name: "git_show_after_missing_buf",
			msgs: msgs(
				"command", "buf lint proto/orders/v1/orders.proto",
				"tool-output", "bash: buf: command not found",
				"command", "git show HEAD:proto/orders/v1/orders.proto",
				"tool-output", "syntax = \"proto3\";",
			),
		},
	}
	for _, tc := range viewerCases {
		t.Run(tc.name, func(t *testing.T) {
			if pairs := fixPairsIn(tc.msgs, "claude:s1", "proj"); len(pairs) != 0 {
				t.Fatalf("viewer command must not pair as substitute for missing build/lint tool, got %+v", pairs)
			}
		})
	}

	if substitutedProgram("golangci-lint: command not found", "golangci-lint run ./pkg/api ./pkg/store", "git diff --stat ./pkg/api ./pkg/store") {
		t.Fatal("git diff must not be classified as a substitute for missing golangci-lint")
	}

	// Genuine viewer-for-viewer substitution stays valid.
	searchSwap := msgs(
		"command", "rg -n AuthToken ./pkg/auth ./internal/session",
		"tool-output", "bash: rg: command not found",
		"command", "grep -rn AuthToken ./pkg/auth ./internal/session",
		"tool-output", "./pkg/auth/verify.go:18:func AuthToken()",
	)
	if pairs := fixPairsIn(searchSwap, "claude:s2", "proj"); len(pairs) != 1 || !pairs[0].Substitute {
		t.Fatalf("search-tool substitution rg -> grep should still pair, got %+v", pairs)
	}

	// Non-viewer transport substitution stays valid.
	ghSwap := msgs(
		"command", "gh pr view 42 --repo acme/widgets --json title",
		"tool-output", "bash: gh: command not found",
		"command", "git ls-remote https://github.com/acme/widgets.git refs/pull/42/head",
		"tool-output", "abc123\trefs/pull/42/head",
	)
	if pairs := fixPairsIn(ghSwap, "claude:s3", "proj"); len(pairs) != 1 || !pairs[0].Substitute {
		t.Fatalf("gh -> git ls-remote substitution should still pair, got %+v", pairs)
	}
}
