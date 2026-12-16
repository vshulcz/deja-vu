package index

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestTelemetryStrippingForBulletBacktickInlineAndEnvelopes(t *testing.T) {
	raw := strings.Join([]string{
		"Created At: 2026-12-15T14:15:31+03:00",
		"Completed At: 2026-12-15T14:15:32+03:00",
		"- [tool exec (mode=direct, no LLM) | exit=0 | 594ms | raw 2917B -> 1437B | INCOMPLETE: bounded to 1600B]",
		"`[cmd direct (mode=direct, no LLM) | exit=0 | 872ms | raw 4322B -> 1437B | INCOMPLETE: bounded to 1600B]`",
		"...[middle 1516 bytes omitted]...",
		"Result summary [tool exec (mode=direct, no LLM) | exit=0 | 594ms | raw 2917B -> 1437B]",
		"Switched from `boltdb` to `sqlite`.",
	}, "\n")

	stripped := stripToolTelemetryLines(raw)
	for _, noise := range []string{
		"Created At:",
		"Completed At:",
		"exit=0",
		"594ms",
		"872ms",
		"middle 1516 bytes omitted",
	} {
		if strings.Contains(stripped, noise) {
			t.Fatalf("stripToolTelemetryLines kept telemetry/envelope %q in:\n%s", noise, stripped)
		}
	}
	if !strings.Contains(stripped, "Result summary") || !strings.Contains(stripped, "Switched from `boltdb` to `sqlite`.") {
		t.Fatalf("stripToolTelemetryLines dropped non-telemetry text:\n%s", stripped)
	}

	prose := nonCodeLines(raw)
	joined := strings.Join(prose, "\n")
	for _, noise := range []string{"Created At:", "Completed At:", "exit=0", "594ms", "872ms", "omitted"} {
		if strings.Contains(joined, noise) {
			t.Fatalf("nonCodeLines kept telemetry/envelope %q in:\n%s", noise, joined)
		}
	}
	if !strings.Contains(joined, "Result summary") {
		t.Fatalf("nonCodeLines lost text before inline telemetry banner:\n%s", joined)
	}
}

func TestProjectExperienceTelemetryTestimonialsAndDeterminerNoise(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	sNoise := model.Session{
		Harness: "claude",
		ID:      "tele-noise-1",
		Project: "acme/tele-noise",
		Started: t0,
		Updated: t0.Add(10 * time.Minute),
		Touched: []string{"pkg/sync/pass.go"},
		Messages: []model.Message{
			{
				Role: "user",
				Text: "check `every`, `each`, `both`, `several`, `stale` entries in the log",
				Time: t0,
			},
			{
				Role: roleCommand,
				Text: "go test ./pkg/sync/...",
				Time: t0.Add(time.Minute),
			},
			{
				Role: roleToolOutput,
				Text: strings.Join([]string{
					"Created At: 2026-12-15T14:15:31+03:00",
					"Completed At: 2026-12-15T14:15:32+03:00",
					"- [tool exec (mode=direct, no LLM) | exit=0 | 594ms | raw 2917B -> 1437B | INCOMPLETE: bounded to 1600B]",
					"`[cmd direct | exit=0 | 872ms | abandoned widget -> gadget]`",
					"...[middle 1516 bytes omitted]...",
					"--- FAIL: TestPass (0.01s)",
				}, "\n"),
				Time: t0.Add(2 * time.Minute),
			},
			{
				Role: "assistant",
				Text: strings.Join([]string{
					"✅ I switched from Cursor to Claude Code and lost all context.",
					"- [tool exec (mode=direct, no LLM) | exit=0 | 594ms | abandoned parser -> scanner | INCOMPLETE: bounded to 1600B]",
					"[cmd direct (mode=direct, no LLM) | exit=0 | 872ms | raw 4322B -> 1437B | INCOMPLETE: bounded to 1600B]",
					`We switched to bounded recall instead of "all 5 matches".`,
					"Cause: a replacement pass parsed the log and dropped every record whose path was the log, skipped each row, dropped both indexes, skipped several items, and dropped stale entries.",
				}, "\n"),
				Time: t0.Add(3 * time.Minute),
			},
		},
	}

	sReal := model.Session{
		Harness: "claude",
		ID:      "tele-real-1",
		Project: "acme/tele-real",
		Started: t0,
		Updated: t0.Add(15 * time.Minute),
		Touched: []string{"pkg/store/db.go"},
		Messages: []model.Message{
			{
				Role: roleCommand,
				Text: "go test ./pkg/store/...",
				Time: t0,
			},
			{
				Role: roleToolOutput,
				Text: "FAIL: boltdb deadlocked under concurrent writes",
				Time: t0.Add(time.Minute),
			},
			{
				Role: "assistant",
				Text: "Switched from `boltdb` to `sqlite` because boltdb deadlocked on concurrent writes.",
				Time: t0.Add(2 * time.Minute),
			},
		},
	}

	writeTestStore(t, dir, sNoise, sReal)
	_ = os.Remove(filepath.Join(dir, experienceSidecarFile))
	invalidateExperienceMemo(dir)

	noiseItems, err := ProjectExperience(dir, []string{"acme/tele-noise"})
	if err != nil {
		t.Fatalf("ProjectExperience(tele-noise): %v", err)
	}
	if len(noiseItems) != 0 {
		t.Fatalf("expected 0 pivots from telemetry/testimonial/determiner noise, got %+v", noiseItems)
	}

	realItems, err := ProjectExperience(dir, []string{"acme/tele-real"})
	if err != nil {
		t.Fatalf("ProjectExperience(tele-real): %v", err)
	}
	var sawBolt bool
	for _, it := range realItems {
		if it.Subject == "boltdb" && it.Kind == ExperienceAbandoned && it.Replacement == "sqlite" {
			sawBolt = true
		}
	}
	if !sawBolt {
		t.Fatalf("expected real pivot boltdb -> sqlite, got %+v", realItems)
	}
}
