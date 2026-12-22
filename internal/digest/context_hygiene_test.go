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
}
