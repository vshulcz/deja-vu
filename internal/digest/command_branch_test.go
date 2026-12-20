package digest

import (
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func TestHandoffPreservesBranchRunsAfterSilentSwitch(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	sess := model.Session{
		ID:      "atlas-1",
		Harness: "codex",
		Project: "atlas",
		Updated: t0.Add(6 * time.Second),
		Messages: []model.Message{
			{Role: "user", Text: "fix auth refresh tests", Time: t0},
			{Role: sources.RoleCommand, Text: "$ pytest -q  → exit 1", Time: t0.Add(time.Second), Branch: "feat/auth-refresh"},
			{Role: sources.RoleToolOutput, Text: "FAILED", Time: t0.Add(2 * time.Second)},
			{Role: sources.RoleCommand, Text: "$ git switch -q main  → exit 0", Time: t0.Add(3 * time.Second)},
			{Role: sources.RoleCommand, Text: "$ pytest -q  → exit 0", Time: t0.Add(5 * time.Second)},
			{Role: sources.RoleToolOutput, Text: "1 passed", Time: t0.Add(6 * time.Second)},
		},
	}

	ctx := ExtractCompactionContext(sess, ExtractOptions{})
	if len(ctx.Tests) != 2 {
		t.Fatalf("ExtractCompactionContext kept %d test runs (%+v), want 2", len(ctx.Tests), ctx.Tests)
	}
	if ctx.Tests[0].Outcome != "failed" || ctx.Tests[0].Branch != "feat/auth-refresh" || ctx.Tests[0].AfterRefSwitch {
		t.Fatalf("first test = %+v, want failed on feat/auth-refresh", ctx.Tests[0])
	}
	if ctx.Tests[1].Outcome != "passed" || ctx.Tests[1].Branch != "" || !ctx.Tests[1].AfterRefSwitch {
		t.Fatalf("second test = %+v, want passed with unknown branch after ref switch", ctx.Tests[1])
	}

	out := Handoff(sess, 4000)
	if !strings.Contains(out, "[failed] $ pytest -q  → exit 1 (branch feat/auth-refresh)") {
		t.Fatalf("handoff missing failed run with branch:\n%s", out)
	}
	if !strings.Contains(out, "[passed] $ pytest -q  → exit 0 (branch unknown, after ref switch)") {
		t.Fatalf("handoff missing passed run after ref switch:\n%s", out)
	}
}

func TestHandoffMarksCompoundFailedSwitchAndDoesNotCollapse(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name      string
		switchCmd string
		workspace string
		wantCount int
	}{
		{
			name:      "compound switch and false with same exit 0 test runs",
			switchCmd: "$ git switch -q main && false  → exit 1",
			wantCount: 2,
		},
		{
			name:      "compound switch and failing pytest",
			switchCmd: "$ git switch -q main && pytest -q  → exit 1",
			wantCount: 3,
		},
		{
			name:      "dash C matching workspace",
			switchCmd: "$ git -C /atlas switch -q main  → exit 0",
			workspace: "/atlas",
			wantCount: 2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sess := model.Session{
				ID:      "atlas-compound",
				Harness: "codex",
				Project: "atlas",
				Updated: t0.Add(6 * time.Second),
				Messages: []model.Message{
					{Role: "user", Text: "verify auth refresh", Time: t0},
					{Role: sources.RoleCommand, Text: "$ pytest -q  → exit 0", Time: t0.Add(time.Second), Branch: "feat/auth-refresh"},
					{Role: sources.RoleCommand, Text: tc.switchCmd, Time: t0.Add(3 * time.Second)},
					{Role: sources.RoleCommand, Text: "$ pytest -q  → exit 0", Time: t0.Add(5 * time.Second)},
				},
			}
			ctx := ExtractCompactionContext(sess, ExtractOptions{Workspace: tc.workspace})
			if len(ctx.Tests) != tc.wantCount {
				t.Fatalf("kept %d test runs (%+v), want %d", len(ctx.Tests), ctx.Tests, tc.wantCount)
			}
			last := ctx.Tests[len(ctx.Tests)-1]
			if last.Branch != "" || !last.AfterRefSwitch {
				t.Fatalf("last test = %+v, want empty branch with AfterRefSwitch=true", last)
			}
		})
	}
}
