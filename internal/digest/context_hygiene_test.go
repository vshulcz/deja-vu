package digest

import (
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func TestCarryVerdictRejectsCritiqueBulletsAndTables(t *testing.T) {
	if carryVerdict("1. **Cache hypothesis — REJECTED**: stale entry remained") {
		t.Fatal("numbered markdown critique bullet must not feed carry verdict")
	}
	if carryVerdict("| PR #42 | Cache hypothesis — REJECTED | open |") {
		t.Fatal("markdown table row must not feed carry verdict")
	}
	if !carryVerdict("Cache hypothesis — REJECTED because TTL expired") {
		t.Fatal("plain verdict line should still match")
	}
}

func TestExtractCompactionContextDeadEndsAndRender(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	s := model.Session{
		ID:      "sess-deadend",
		Harness: "claude",
		Project: "alpha",
		Messages: []model.Message{
			{Role: "user", Text: "Fix retry timeout handling in the worker.", Time: t0},
			{Role: sources.RoleCommand, Text: "go test ./pkg/retry -> exit 1", Time: t0.Add(time.Minute)},
			{Role: sources.RoleCommand, Text: "go test ./pkg/retry -> exit 0", Time: t0.Add(2 * time.Minute)},
			{Role: sources.RoleCommand, Text: "go test ./pkg/dead -> exit 2", Time: t0.Add(3 * time.Minute)},
			{Role: "user", Text: "No, revert the static sleep backoff approach.", Time: t0.Add(4 * time.Minute)},
		},
	}

	ctx := ExtractCompactionContext(s, ExtractOptions{})
	if len(ctx.DeadEnds) != 2 {
		t.Fatalf("DeadEnds = %+v; want 2 entries (failed unrecovered cmd + user rejection)", ctx.DeadEnds)
	}
	joined := ctx.DeadEnds[0].Text + "\n" + ctx.DeadEnds[1].Text
	if strings.Contains(joined, "./pkg/retry") {
		t.Fatalf("recovered command must not appear in DeadEnds: %q", joined)
	}
	if !strings.Contains(joined, "./pkg/dead") || !strings.Contains(joined, "revert the static sleep backoff") {
		t.Fatalf("DeadEnds missing expected items: %q", joined)
	}

	compRendered := RenderCompactionContext(ctx, 4096)
	handoffRendered := RenderHandoffContext(ctx, 4096)
	for name, out := range map[string]string{"compaction": compRendered, "handoff": handoffRendered} {
		if !strings.Contains(out, "Rejected / dead ends in this session") {
			t.Fatalf("%s render missing DeadEnds heading:\n%s", name, out)
		}
	}
}

func TestDetectEpochReset(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	prevGoal := model.ContextFact{
		Text:       "Fix orderbook websocket reconnect backoff",
		Provenance: model.ContextRef{SessionID: "s1", Role: "user", At: t0},
	}
	prevMod := []model.ContextFact{
		{Text: "internal/orderbook/reconnect.go"},
	}

	gapTail := model.Session{Messages: []model.Message{
		{Role: "user", Text: "Continue with the reconnect backoff checks", Time: t0.Add(25 * time.Hour)},
	}}
	if !DetectEpochReset(prevGoal, prevMod, gapTail) {
		t.Fatal("expected epoch reset after >=24h gap")
	}

	shiftTail := model.Session{Messages: []model.Message{
		{Role: "user", Text: "Redesign settings dialog typography and sidebar spacing", Time: t0.Add(time.Hour)},
	}}
	if !DetectEpochReset(prevGoal, prevMod, shiftTail) {
		t.Fatal("expected epoch reset on same-script zero-overlap topic switch")
	}

	bilingualTail := model.Session{Messages: []model.Message{
		{Role: "user", Text: "Добавь ещё один тест на переподключение сокета", Time: t0.Add(time.Hour)},
	}}
	if DetectEpochReset(prevGoal, prevMod, bilingualTail) {
		t.Fatal("bilingual continuation under 24h must not trigger false epoch reset")
	}

	nudgeTail := model.Session{Messages: []model.Message{
		{Role: "user", Text: "continue please", Time: t0.Add(25 * time.Hour)},
	}}
	if DetectEpochReset(prevGoal, prevMod, nudgeTail) {
		t.Fatal("trivial continuation must not trigger epoch reset")
	}

	crossCueTail := model.Session{Messages: []model.Message{
		{Role: "user", Text: "Теперь давай займёмся настройкой тем и шрифтов в диалоге", Time: t0.Add(time.Hour)},
	}}
	if !DetectEpochReset(prevGoal, prevMod, crossCueTail) {
		t.Fatal("cross-script switch with explicit topic-switch cue and no anchor overlap must reset epoch")
	}

	crossAnchorTail := model.Session{Messages: []model.Message{
		{Role: "user", Text: "Почини отступы в sidebar_layout.go для мобильного экрана", Time: t0.Add(time.Hour)},
	}}
	if !DetectEpochReset(prevGoal, prevMod, crossAnchorTail) {
		t.Fatal("cross-script switch with conflicting script-neutral anchor must reset epoch")
	}

	workflowPrev := model.ContextFact{
		Text:       "Fix deja test release branch index commit file workflow",
		Provenance: model.ContextRef{SessionID: "s1", Role: "user", At: t0},
	}
	workflowShift := model.Session{Messages: []model.Message{
		{Role: "user", Text: "Update deja release branch index file tests for billing invoices", Time: t0.Add(time.Hour)},
	}}
	if !DetectEpochReset(workflowPrev, nil, workflowShift) {
		t.Fatal("same-repo switch sharing only generic workflow words must reset epoch")
	}

	workflowSame := model.Session{Messages: []model.Message{
		{Role: "user", Text: "Add one more regression check for internal/orderbook/reconnect.go", Time: t0.Add(time.Hour)},
	}}
	if DetectEpochReset(prevGoal, prevMod, workflowSame) {
		t.Fatal("follow-up sharing file path must not reset epoch")
	}
}

func TestDeadEndsFilterPollingAndMergeCarryForward(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	s := model.Session{
		ID:      "sess-poll",
		Harness: "claude",
		Project: "alpha",
		Messages: []model.Message{
			{Role: "user", Text: "Ship billing parser fix.", Time: t0},
			{Role: sources.RoleCommand, Text: "gh pr checks 42 -> exit 8", Time: t0.Add(time.Minute)},
			{Role: sources.RoleCommand, Text: "gh run view 99 -> exit 1", Time: t0.Add(2 * time.Minute)},
			{Role: sources.RoleCommand, Text: "gh api repos/acme/alpha/pulls -> exit 1", Time: t0.Add(3 * time.Minute)},
			{Role: sources.RoleCommand, Text: "git status -> exit 1", Time: t0.Add(4 * time.Minute)},
			{Role: sources.RoleCommand, Text: "ps aux -> exit 1", Time: t0.Add(5 * time.Minute)},
			{Role: sources.RoleCommand, Text: "go test ./pkg/billing -> exit 1", Time: t0.Add(6 * time.Minute)},
		},
	}
	ctx := ExtractCompactionContext(s, ExtractOptions{})
	if len(ctx.DeadEnds) != 1 || !strings.Contains(ctx.DeadEnds[0].Text, "./pkg/billing") {
		t.Fatalf("DeadEnds = %+v; want only ./pkg/billing (polling commands filtered)", ctx.DeadEnds)
	}

	prev := []model.ContextFact{
		{Text: "Failed: go test ./pkg/legacy -> exit 1"},
		{Text: "Failed: go test ./pkg/fixed -> exit 1"},
		{Text: "Failed: gh pr checks 12 -> exit 8"},
		{Text: "Rejected the static cache map approach."},
	}
	tail := model.Session{
		Messages: []model.Message{
			{Role: sources.RoleCommand, Text: "go test ./pkg/fixed -> exit 0", Time: t0.Add(10 * time.Minute)},
		},
	}
	merged := MergeDeadEnds(prev, ctx.DeadEnds, tail)
	texts := make([]string, 0, len(merged))
	for _, f := range merged {
		texts = append(texts, f.Text)
	}
	joined := strings.Join(texts, "\n")
	if strings.Contains(joined, "./pkg/fixed") {
		t.Fatalf("passed command must drop from merged DeadEnds: %q", joined)
	}
	if strings.Contains(joined, "gh pr checks") {
		t.Fatalf("polling command must drop from merged DeadEnds: %q", joined)
	}
	if !strings.Contains(joined, "./pkg/legacy") || !strings.Contains(joined, "./pkg/billing") || !strings.Contains(joined, "static cache map") {
		t.Fatalf("merged DeadEnds missing expected unresolved entries: %q", joined)
	}
}

func TestExtractCarryCommandClosuresScopedAndOutcomeAware(t *testing.T) {
	cases := []struct {
		name string
		msgs []model.Message
		prev []model.ContextCarry
		want []string
	}{
		{
			name: "failed exit code does not close",
			msgs: []model.Message{
				{Role: sources.RoleCommand, Text: "gh pr merge 7072 --author-email bad@example.com -> exit 1"},
			},
			prev: []model.ContextCarry{{Kind: "open", Key: "#7072", Text: "PR #7072 waiting for merge"}},
			want: []string{"#7072"},
		},
		{
			name: "failed tool output verdict does not close",
			msgs: []model.Message{
				{Role: sources.RoleCommand, Text: "gh pr merge 7072 --squash"},
				{Role: sources.RoleToolOutput, Text: "exit_code: 1\nGraphQL: Invalid email address"},
			},
			prev: []model.ContextCarry{{Kind: "open", Key: "#7072", Text: "PR #7072 waiting for merge"}},
			want: []string{"#7072"},
		},
		{
			name: "unrelated chained clause number stays open",
			msgs: []model.Message{
				{Role: sources.RoleCommand, Text: "cd /tmp/work-7010 && gh pr merge 7072 --squash"},
			},
			prev: []model.ContextCarry{
				{Kind: "open", Key: "#7010", Text: "PR #7010 waiting for author changes"},
				{Kind: "open", Key: "#7072", Text: "PR #7072 waiting for merge"},
			},
			want: []string{"#7010"},
		},
		{
			name: "gh api pulls merge closes exact PR",
			msgs: []model.Message{
				{Role: sources.RoleCommand, Text: "gh api -X PUT repos/acme/app/pulls/7073/merge"},
			},
			prev: []model.ContextCarry{{Kind: "open", Key: "#7073", Text: "PR #7073 waiting for merge"}},
			want: nil,
		},
		{
			name: "for loop merges both PRs",
			msgs: []model.Message{
				{Role: sources.RoleCommand, Text: "for n in 12 34; do gh pr merge $n --squash; done"},
			},
			prev: []model.ContextCarry{
				{Kind: "open", Key: "#12", Text: "PR #12 waiting"},
				{Kind: "open", Key: "#34", Text: "PR #34 waiting"},
			},
			want: nil,
		},
		{
			name: "echo quotes escapes and pipes keep unrelated PRs open",
			msgs: []model.Message{
				{Role: sources.RoleCommand, Text: `echo 'gh pr merge 7010' && echo "skip \" 7011" | cat || gh pr merge 7072 --squash`},
			},
			prev: []model.ContextCarry{
				{Kind: "open", Key: "#7010", Text: "PR #7010 waiting"},
				{Kind: "open", Key: "#7011", Text: "PR #7011 waiting"},
				{Kind: "open", Key: "#7072", Text: "PR #7072 waiting"},
			},
			want: []string{"#7010", "#7011"},
		},
		{
			name: "value flags hash refs and repo-qualified refs",
			msgs: []model.Message{
				{Role: sources.RoleCommand, Text: `gh issue close #7027 --comment "7010" -R acme/7011 && gh issue close acme/app#7028`},
			},
			prev: []model.ContextCarry{
				{Kind: "open", Key: "#7010", Text: "Issue #7010 waiting"},
				{Kind: "open", Key: "#7011", Text: "Issue #7011 waiting"},
				{Kind: "open", Key: "#7027", Text: "Issue #7027 waiting"},
				{Kind: "open", Key: "#7028", Text: "Issue #7028 waiting"},
			},
			want: []string{"#7010", "#7011"},
		},
		{
			name: "url ref and punctuation token",
			msgs: []model.Message{
				{Role: sources.RoleCommand, Text: "gh pr merge https://github.com/acme/app/pull/7074 () --squash"},
			},
			prev: []model.ContextCarry{{Kind: "open", Key: "#7074", Text: "PR #7074 waiting"}},
			want: nil,
		},
		{
			name: "braced loop variable closes both PRs",
			msgs: []model.Message{
				{Role: sources.RoleCommand, Text: "for n in 12 34; do gh pr close ${n}; done"},
			},
			prev: []model.ContextCarry{
				{Kind: "open", Key: "#12", Text: "PR #12 waiting"},
				{Kind: "open", Key: "#34", Text: "PR #34 waiting"},
			},
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ExtractCarry(tc.msgs, tc.prev)
			var keys []string
			for _, item := range got {
				keys = append(keys, item.Key)
			}
			if strings.Join(keys, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("keys = %v, want %v (items=%+v)", keys, tc.want, got)
			}
		})
	}
	if got := carryClosedNumsFromCommandLine("gh pr merge 7010 -> exit 1"); len(got) != 0 {
		t.Fatalf("failed command line closed %v, want empty", got)
	}
	if !isFailedCarryToolOutput("HTTP 502 Bad Gateway") {
		t.Fatal("expected HTTP 502 Bad Gateway to be treated as failed tool output")
	}
}

func TestDeadEndsActionableClausesAndMergeDeadEndsAsync(t *testing.T) {
	got := actionableAndClauses("git checkout main && git pull --ff-only origin main && gh pr checks 42 && echo done")
	if len(got) != 1 || got[0] != "git pull --ff-only origin main" {
		t.Fatalf("actionableAndClauses = %q, want [git pull --ff-only origin main]", got)
	}
	roOnly := actionableAndClauses("gh pr checks 42")
	if len(roOnly) != 1 || roOnly[0] != "gh pr checks 42" {
		t.Fatalf("readonly-only actionableAndClauses = %q, want [gh pr checks 42]", roOnly)
	}

	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	prev := []model.ContextFact{
		{Text: "Failed: cd /tmp/wt && go test -run TestFoo ./pkg/a && echo done -> exit 1"},
		{Text: "Failed: go test ./pkg/other -> exit 1"},
	}
	cur := []model.ContextFact{
		{Text: "Failed: go test -run TestBar ./pkg/a -> exit 1"},
		{Text: "Failed: gh pr checks 99 -> exit 1"},
		{Text: "Failed: go test ./pkg/cur -> exit 1"},
	}
	tail := model.Session{
		Messages: []model.Message{
			{Role: sources.RoleCommand, Text: "python3 /tmp/agent_job.py run --cwd /tmp/wt -- cd /tmp/wt && go test ./pkg/...", Time: t0},
			{Role: sources.RoleToolOutput, Text: `{"job_id":"job-0001","status":"running"}`, Time: t0.Add(time.Second)},
			{Role: sources.RoleCommand, Text: "python3 /tmp/agent_job.py wait job-0001", Time: t0.Add(2 * time.Second)},
			{Role: sources.RoleToolOutput, Text: `{"job_id":"job-0001","status":"exited","exit_code":0}`, Time: t0.Add(3 * time.Second)},
		},
	}
	merged := MergeDeadEnds(prev, cur, tail)
	texts := make([]string, 0, len(merged))
	for _, f := range merged {
		texts = append(texts, f.Text)
	}
	joined := strings.Join(texts, "\n")
	if len(merged) != 2 || !strings.Contains(joined, "./pkg/other") || !strings.Contains(joined, "./pkg/cur") {
		t.Fatalf("MergeDeadEnds = %+v, want only ./pkg/other and ./pkg/cur after async broader pass", merged)
	}
	if strings.Contains(joined, "./pkg/a") || strings.Contains(joined, "gh pr checks 99") {
		t.Fatalf("MergeDeadEnds leaked resolved or polling entry: %+v", merged)
	}
}

func TestExtractStandingRulesRejectsHarnessDirectives(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	prev := []model.ContextFact{
		{Text: "Не повторяй выполненные команды из этого списка."},
		{Text: "Do not restart the task from scratch."},
		{Text: "Always run pytest with -q in this repo."},
	}
	s := model.Session{
		ID:      "sess-rules",
		Harness: "claude",
		Project: "alpha",
		Messages: []model.Message{
			{Role: "user", Text: "Не повторяй выполненные команды.\nНе начинай задачу заново.\nDo not repeat completed commands.\nNever commit generated bundles.", Time: t0},
		},
	}
	got := ExtractStandingRules(s, prev)
	texts := make([]string, 0, len(got))
	for _, f := range got {
		texts = append(texts, f.Text)
	}
	joined := strings.Join(texts, "\n")
	for _, bad := range []string{"Не повторяй", "Не начинай", "Do not restart", "Do not repeat"} {
		if strings.Contains(joined, bad) {
			t.Fatalf("harness directive leaked into standing rules (%q): %q", bad, joined)
		}
	}
	if !strings.Contains(joined, "Always run pytest") || !strings.Contains(joined, "Never commit generated bundles") {
		t.Fatalf("real user rules dropped: %q", joined)
	}
}

func TestExtractCheckpointAndRender(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	s := model.Session{
		ID:      "sess-ckpt",
		Harness: "claude",
		Project: "alpha",
		Messages: []model.Message{
			{Role: "user", Text: "Fix retry parser and update scheduler.", Time: t0},
			{Role: sources.RoleEdit, Text: "/work/alpha/pkg/retry.go\nupdated backoff", Time: t0.Add(time.Minute)},
			{Role: sources.RoleCommand, Text: "go test ./pkg/retry -> exit 0", Time: t0.Add(2 * time.Minute)},
			{Role: sources.RoleEdit, Text: "/work/alpha/pkg/scheduler.go\nchanged jitter", Time: t0.Add(3 * time.Minute)},
			{Role: "assistant", Text: "Осталось: проверить лимит очередей в проде.", Time: t0.Add(4 * time.Minute)},
		},
	}
	ctx := ExtractCompactionContext(s, ExtractOptions{Workspace: "/work/alpha"})
	ctx.Carry = []model.ContextCarry{
		{Kind: "open", Text: "PR #55 still open"},
		{Kind: "awaiting", Text: "Need user confirmation on timeout default"},
		{Kind: "verdict", Text: "Old hypothesis settled"},
	}
	SyncCheckpointCarry(&ctx)

	var hasVerified, hasInFlight, hasOpenGap, hasOpenCarry bool
	for _, cp := range ctx.Checkpoint {
		switch {
		case cp.Status == "verified" && strings.Contains(cp.Text, "pkg/retry.go"):
			hasVerified = true
		case cp.Status == "in_flight" && strings.Contains(cp.Text, "pkg/scheduler.go"):
			hasInFlight = true
		case cp.Status == "open" && strings.Contains(cp.Text, "лимит очередей"):
			hasOpenGap = true
		case cp.Status == "open" && strings.Contains(cp.Text, "PR #55"):
			hasOpenCarry = true
		}
	}
	if !hasVerified || !hasInFlight || !hasOpenGap || !hasOpenCarry {
		t.Fatalf("Checkpoint = %+v; want verified(retry.go), in_flight(scheduler.go), open(gap), open(PR #55)", ctx.Checkpoint)
	}
	for name, out := range map[string]string{
		"compaction": RenderCompactionContext(ctx, 4096),
		"handoff":    RenderHandoffContext(ctx, 4096),
	} {
		if !strings.Contains(out, "Task checkpoint") || !strings.Contains(out, "Verified done") || !strings.Contains(out, "In flight") {
			t.Fatalf("%s render missing Task checkpoint section:\n%s", name, out)
		}
	}
}

func TestIsVerificationCommandRejectsEchoAndGrepPipelines(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	for _, cmd := range []string{
		`echo "go test ./..." -> exit 0`,
		`ps aux | rg '34203|go test' -> exit 0`,
		`rg "pytest" -> exit 0`,
		`git log -S "go test" -> exit 0`,
		`command -v pytest -> exit 0`,
	} {
		s := model.Session{
			ID:      "sess-nonverify",
			Harness: "claude",
			Project: "alpha",
			Messages: []model.Message{
				{Role: "user", Text: "Edit worker and check process.", Time: t0},
				{Role: sources.RoleEdit, Text: "/work/alpha/pkg/worker.go\nupdated loop", Time: t0.Add(time.Minute)},
				{Role: sources.RoleCommand, Text: cmd, Time: t0.Add(2 * time.Minute)},
			},
		}
		ctx := ExtractCompactionContext(s, ExtractOptions{Workspace: "/work/alpha"})
		if len(ctx.Tests) != 0 {
			t.Fatalf("command %q was wrongly recorded as verification test: %+v", cmd, ctx.Tests)
		}
		for _, cp := range ctx.Checkpoint {
			if cp.Status == "verified" {
				t.Fatalf("command %q wrongly marked file verified: %+v", cmd, ctx.Checkpoint)
			}
		}
	}

	for _, cmd := range []string{
		`cd sub && ENV=1 go test ./... -> exit 0`,
		`bash -lc "pytest -q" -> exit 0`,
	} {
		s := model.Session{
			ID:      "sess-verify",
			Harness: "claude",
			Project: "alpha",
			Messages: []model.Message{
				{Role: "user", Text: "Edit worker and run tests.", Time: t0},
				{Role: sources.RoleEdit, Text: "/work/alpha/pkg/worker.go\nupdated loop", Time: t0.Add(time.Minute)},
				{Role: sources.RoleCommand, Text: cmd, Time: t0.Add(2 * time.Minute)},
			},
		}
		ctx := ExtractCompactionContext(s, ExtractOptions{Workspace: "/work/alpha"})
		hasVerified := false
		for _, cp := range ctx.Checkpoint {
			if cp.Status == "verified" && strings.Contains(cp.Text, "pkg/worker.go") {
				hasVerified = true
			}
		}
		if !hasVerified {
			t.Fatalf("command %q failed to verify worker.go: tests=%+v checkpoint=%+v", cmd, ctx.Tests, ctx.Checkpoint)
		}
	}
}

func TestCheckpointDoesNotCarryPassAcrossBranchSwitch(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		msgs []model.Message
	}{
		{
			name: "branch metadata switch",
			msgs: []model.Message{
				{Role: "user", Text: "Verify feat/a then edit feat/b.", Time: t0},
				{Role: sources.RoleEdit, Text: "/work/alpha/pkg/a.go\nedit a", Time: t0.Add(time.Minute)},
				{Role: sources.RoleCommand, Text: "go test ./... -> exit 0", Branch: "feat/a", Time: t0.Add(2 * time.Minute)},
				{Role: sources.RoleCommand, Text: "git status -> exit 0", Branch: "feat/b", Time: t0.Add(3 * time.Minute)},
				{Role: sources.RoleEdit, Text: "/work/alpha/pkg/b.go\nedit b", Time: t0.Add(4 * time.Minute)},
			},
		},
		{
			name: "explicit git switch",
			msgs: []model.Message{
				{Role: "user", Text: "Verify then switch branch and edit.", Time: t0},
				{Role: sources.RoleEdit, Text: "/work/alpha/pkg/a.go\nedit a", Time: t0.Add(time.Minute)},
				{Role: sources.RoleCommand, Text: "go test ./... -> exit 0", Time: t0.Add(2 * time.Minute)},
				{Role: sources.RoleCommand, Text: "git switch feat/b -> exit 0", Time: t0.Add(3 * time.Minute)},
				{Role: sources.RoleEdit, Text: "/work/alpha/pkg/b.go\nedit b", Time: t0.Add(4 * time.Minute)},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := ExtractCompactionContext(model.Session{
				ID:       "sess-branch-ckpt",
				Harness:  "claude",
				Project:  "alpha",
				Messages: tc.msgs,
			}, ExtractOptions{Workspace: "/work/alpha"})
			for _, cp := range ctx.Checkpoint {
				if cp.Status == "verified" && strings.Contains(cp.Text, "pkg/b.go") {
					t.Fatalf("pass carried across branch switch to verify pkg/b.go: %+v", ctx.Checkpoint)
				}
				if cp.Status == "verified" && strings.Contains(cp.Text, "pkg/a.go") {
					t.Fatalf("pass from prior branch epoch stayed verified after switch: %+v", ctx.Checkpoint)
				}
			}
		})
	}
}

func TestDetectEpochResetIgnoresTrailingHostSummary(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	prevGoal := model.ContextFact{
		Text:       "Fix orderbook websocket reconnect backoff",
		Provenance: model.ContextRef{SessionID: "s1", Role: "user", At: t0},
	}
	prevMod := []model.ContextFact{
		{Text: "internal/orderbook/reconnect.go"},
	}
	tail := model.Session{Messages: []model.Message{
		{Role: "user", Text: "Redesign settings dialog typography and sidebar spacing", Time: t0.Add(time.Hour)},
		{Role: "assistant", Text: "Updated dialog typography tokens.", Time: t0.Add(65 * time.Minute)},
		{Role: sources.RoleSummary, Text: "Host compaction summary closing previous segment.", Time: t0.Add(70 * time.Minute)},
	}}
	if !DetectEpochReset(prevGoal, prevMod, tail) {
		t.Fatal("DetectEpochReset was blinded by trailing host summary")
	}
}

func TestExtractStandingRulesSkipsContrastiveRatherThanClauses(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	nonRules := []string{
		"Инжектор стоит привязывать к целевому файлу, а не вызывать на каждый поиск по коду (плюс не возвращать закрытые записи без свежей привязки).",
		"Парсер должен возвращать ошибку валидации, а не падать на пустом заголовке.",
		"Лучше читать конфигурацию один раз при старте, а не открывать файл на каждый запрос.",
		"索引器应该绑定到目标文件，而不是每次搜索都重新扫描仓库。",
	}
	for _, turn := range nonRules {
		s := model.Session{
			ID:       "sess-contrastive-nonrule",
			Harness:  "claude",
			Project:  "alpha",
			Messages: []model.Message{{Role: "user", Text: turn, Time: t0}},
		}
		if got := ExtractStandingRules(s, nil); len(got) != 0 {
			t.Errorf("contrastive clause %q extracted as standing rule: %+v", turn, got)
		}
	}

	prev := []model.ContextFact{
		{Text: "не вызывать на каждый поиск по коду (плюс не возвращать закрытые записи без свежей привязки)."},
		{Text: "Always run pytest with -q."},
	}
	kept := ExtractStandingRules(model.Session{ID: "sess-prev", Harness: "claude"}, prev)
	if len(kept) != 1 || kept[0].Text != "Always run pytest with -q." {
		t.Fatalf("ExtractStandingRules(prev) = %+v; want only real rule", kept)
	}

	cases := []struct {
		turn string
		want string
	}{
		{"давай доработаем воркер, а кэш я трогать не буду, он общий", "кэш я трогать не буду, он общий"},
		{"конфиг оставь локально, а вот пушить не надо в ветку", "пушить не надо в ветку"},
		{"давай обновим хендлер, а не надо пока трогать миграции", "не надо пока трогать миграции"},
		{"не трогай legacy и не коммить без проверки", "не трогай legacy и не коммить без проверки"},
		{"Используй slices, а не sort в новом коде.", "Используй slices, а не sort в новом коде."},
	}
	for _, tc := range cases {
		s := model.Session{
			ID:       "sess-contrastive-real",
			Harness:  "claude",
			Project:  "alpha",
			Messages: []model.Message{{Role: "user", Text: tc.turn, Time: t0}},
		}
		got := ExtractStandingRules(s, nil)
		if len(got) != 1 || got[0].Text != tc.want {
			t.Errorf("ExtractStandingRules(%q) = %+v; want [%q]", tc.turn, got, tc.want)
		}
	}
}

func TestExtractCheckpointSkipsExternalAgentScratchArtifacts(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)

	t.Run("external harness brain and plan artifacts excluded", func(t *testing.T) {
		s := model.Session{
			ID:      "sess-scratch-ckpt",
			Harness: "antigravity",
			Project: "alpha",
			Messages: []model.Message{
				{Role: "user", Text: "Fix retry parser.", Time: t0},
				{Role: sources.RoleEdit, Text: "/work/alpha/pkg/retry.go\nupdated backoff", Time: t0.Add(time.Minute)},
				{Role: sources.RoleCommand, Text: "go test ./pkg/retry -> exit 0", Time: t0.Add(2 * time.Minute)},
				{Role: sources.RoleWrote, Text: "/Users/alex/.gemini/antigravity-cli/brain/1234/SESSION_CHECKPOINT.md\nsaved notes", Time: t0.Add(3 * time.Minute)},
				{Role: sources.RoleWrote, Text: "/Users/alex/.claude/plans/migration.md\nsaved plan", Time: t0.Add(4 * time.Minute)},
			},
		}
		ctx := ExtractCompactionContext(s, ExtractOptions{Workspace: "/work/alpha"})
		mods := make([]string, 0, len(ctx.Modified))
		for _, m := range ctx.Modified {
			mods = append(mods, m.Text)
		}
		if len(mods) != 1 || mods[0] != "pkg/retry.go" {
			t.Fatalf("Modified = %v; want [pkg/retry.go]", mods)
		}
		var hasVerified bool
		for _, cp := range ctx.Checkpoint {
			if cp.Status == "in_flight" {
				t.Fatalf("external scratch artifact leaked into in_flight checkpoint: %+v", ctx.Checkpoint)
			}
			if cp.Status == "verified" && cp.Text == "pkg/retry.go" {
				hasVerified = true
			}
		}
		if !hasVerified {
			t.Fatalf("Checkpoint = %+v; want verified pkg/retry.go", ctx.Checkpoint)
		}
	})

	t.Run("workspace inside ~/.agents keeps workspace-relative edits", func(t *testing.T) {
		s := model.Session{
			ID:      "sess-skills-ws",
			Harness: "claude",
			Project: "skills",
			Messages: []model.Message{
				{Role: "user", Text: "Update demo skill.", Time: t0},
				{Role: sources.RoleEdit, Text: "/Users/alex/.agents/skills/demo/SKILL.md\nupdated steps", Time: t0.Add(time.Minute)},
			},
		}
		ctx := ExtractCompactionContext(s, ExtractOptions{Workspace: "/Users/alex/.agents/skills"})
		if len(ctx.Modified) != 1 || ctx.Modified[0].Text != "demo/SKILL.md" {
			t.Fatalf("Modified = %+v; want [demo/SKILL.md]", ctx.Modified)
		}
	})
}

func TestStandingRuleNoiseFilters(t *testing.T) {
	t.Run("russian plural past tense negations rejected while imperatives kept", func(t *testing.T) {
		for _, past := range []string{
			"не страховали ретраи брокера",
			"не проверяли миграцию на копии",
			"не смогли воспроизвести гонку",
			"не прошли smoke проверки",
			"не были готовы к переключению",
			"не шли в прод без флага",
			"не оставлялись старые ветки",
		} {
			if !IsRussianPastTenseNegation(past) {
				t.Errorf("IsRussianPastTenseNegation(%q) = false, want true", past)
			}
			if !IsStandingRuleNoise(past) {
				t.Errorf("IsStandingRuleNoise(%q) = false, want true", past)
			}
		}
		for _, imp := range []string{
			"не удали локальную базу",
			"не перешли старый дамп",
			"не продли токен вручную",
			"не трогай legacy конфиг",
			"не коммить без тестов",
		} {
			if IsRussianPastTenseNegation(imp) {
				t.Errorf("IsRussianPastTenseNegation(%q) = true, want false", imp)
			}
		}
	})

	t.Run("unanchored forget reminders rejected while anchored reminders kept", func(t *testing.T) {
		for _, noisy := range []string{
			"давай, ты не забывай про квартальный KPI",
			"Не забудьте про квартальный бонус и налоги",
			"don't forget about our roadmap target this week",
		} {
			if !IsUnanchoredForgetReminder(noisy) {
				t.Errorf("IsUnanchoredForgetReminder(%q) = false, want true", noisy)
			}
		}
		for _, valid := range []string{
			"не забывай обновлять worker.py перед деплоем",
			"не забывай прогонять тесты перед коммитом",
			"don't forget to run `go test -race` before pushing",
			"не забывай про флаг --strict в сборке",
			"Нет, не пушь пока, не забывай про квартальный KPI",
		} {
			if IsUnanchoredForgetReminder(valid) {
				t.Errorf("IsUnanchoredForgetReminder(%q) = true, want false", valid)
			}
		}
	})

	t.Run("telemetry quotes and severed contrastive infinitives rejected", func(t *testing.T) {
		for _, bad := range []string{
			"Rule: давай, ты не забывай про KPI — 113 раз",
			"- Rule: keep old retry loop (+39 раз без префикса)",
			"Active constraints refresh: check payments-api",
			"recall radar: [experience] abandoned foo",
			"а не стрелять на любой rg по репозиторию",
		} {
			if !IsStandingRuleNoise(bad) {
				t.Errorf("IsStandingRuleNoise(%q) = false, want true", bad)
			}
		}
	})

	t.Run("ordinary markdown bullet list does not bulk-spill non-rule items", func(t *testing.T) {
		turn := "- never commit broken fixtures\n" +
			"- always verify migrations locally\n" +
			"- quarterly budget discussion notes from tuesday"
		rules := ExtractStandingRules(model.Session{
			ID:       "sess-bullets",
			Harness:  "claude",
			Messages: []model.Message{{Role: "user", Text: turn}},
		}, nil)
		for _, r := range rules {
			if strings.Contains(r.Text, "quarterly budget") {
				t.Fatalf("ordinary bullet item spilled into standing rules: %+v", rules)
			}
		}
		if len(rules) != 2 {
			t.Fatalf("got %d rules (%+v), want 2", len(rules), rules)
		}
	})

	t.Run("newest rules survive when exceeding standingRulesMax", func(t *testing.T) {
		msgs := make([]model.Message, 0, 10)
		for i := range 10 {
			msgs = append(msgs, model.Message{Role: "user", Text: "Never touch file_" + string(rune('a'+i)) + ".go in payments-api."})
		}
		rules := ExtractStandingRules(model.Session{ID: "sess-cap", Harness: "claude", Messages: msgs}, nil)
		if len(rules) != standingRulesMax {
			t.Fatalf("len(rules) = %d, want %d", len(rules), standingRulesMax)
		}
		if !strings.Contains(rules[len(rules)-1].Text, "file_j.go") {
			t.Fatalf("newest rule evicted: %+v", rules)
		}
		if strings.Contains(rules[0].Text, "file_a.go") {
			t.Fatalf("oldest rule was not evicted: %+v", rules)
		}
	})

	t.Run("numbered task shorthand and soft hedging without tech anchor rejected", func(t *testing.T) {
		for _, bad := range []string{
			"п 3 доделай и баннер давай обновим тогда но все таки не будем сильно уходить от темы релиза",
			"пункт 2 закрой и давай обновим макет, но не будем слишком углубляться в детали",
			"не будем сильно уходить от сути архитектуры",
			"не будем пока трогать эту тему",
		} {
			if !IsStandingRuleNoise(bad) {
				t.Errorf("IsStandingRuleNoise(%q) = false, want true", bad)
			}
			rules := ExtractStandingRules(model.Session{
				ID:       "sess-hedge",
				Harness:  "claude",
				Messages: []model.Message{{Role: "user", Text: bad}},
			}, nil)
			if len(rules) != 0 {
				t.Errorf("ExtractStandingRules(%q) = %+v, want 0", bad, rules)
			}
		}

		for _, tc := range []struct {
			input       string
			wantContain string
			wantExclude string
		}{
			{
				input:       "баннер давай обновим тогда но все таки никогда не пушь в main без тестов",
				wantContain: "никогда не пушь в main без тестов",
				wantExclude: "баннер",
			},
			{
				input:       "не будем использовать cgo в сборке",
				wantContain: "не будем использовать cgo в сборке",
			},
			{
				input:       "не будем трогать worker_pool.go без миграции",
				wantContain: "не будем трогать worker_pool.go без миграции",
			},
		} {
			if IsStandingRuleNoise(tc.input) {
				t.Errorf("IsStandingRuleNoise(%q) = true, want false", tc.input)
			}
			rules := ExtractStandingRules(model.Session{
				ID:       "sess-hedge-keep",
				Harness:  "claude",
				Messages: []model.Message{{Role: "user", Text: tc.input}},
			}, nil)
			if len(rules) == 0 {
				t.Errorf("ExtractStandingRules(%q) returned empty, want %q", tc.input, tc.wantContain)
				continue
			}
			got := rules[0].Text
			if !strings.Contains(got, tc.wantContain) {
				t.Errorf("ExtractStandingRules(%q)[0] = %q, want substring %q", tc.input, got, tc.wantContain)
			}
			if tc.wantExclude != "" && strings.Contains(got, tc.wantExclude) {
				t.Errorf("ExtractStandingRules(%q)[0] = %q, unexpected substring %q", tc.input, got, tc.wantExclude)
			}
		}
	})
}
