package index

import (
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestExperienceNoiseRejectsUnitCountsGerundsAndTelemetryBanners(t *testing.T) {
	for _, tok := range []string{"402k", "1600B", "400B", "10x", "16px"} {
		for _, quoted := range []bool{false, true} {
			if isPivotCandidateToken(tok, quoted) {
				t.Fatalf("isPivotCandidateToken(%q, %v) = true, want false for unit/count token", tok, quoted)
			}
		}
	}

	for _, tok := range []string{
		"re-deriving",
		"Re-deriving",
		"pre-computing",
		"re-running",
		"auto-merging",
		"double-checking",
		"short-circuiting",
	} {
		if isPivotCandidateToken(tok, false) {
			t.Fatalf("isPivotCandidateToken(%q, false) = true, want false for unquoted hyphenated gerund", tok)
		}
	}

	if !isPivotCandidateToken("tree-shaking", true) {
		t.Fatalf("isPivotCandidateToken(%q, true) = false, want true when quoted", "tree-shaking")
	}
	for _, tok := range []string{
		"tree-sitter",
		"go-chi",
		"sing-box",
		"go-logging",
		"commons-logging",
		"python-keyring",
	} {
		if !isPivotCandidateToken(tok, false) {
			t.Fatalf("isPivotCandidateToken(%q, false) = false, want true for legitimate hyphenated package", tok)
		}
	}

	lines := nonCodeLines(strings.Join([]string{
		"[cmd direct | exit=0 | 45ms | raw 1600B -> 400B | INCOMPLETE: bounded to 1600B]",
		"[cmd direct (mode=direct, no LLM) | exit=0 | 35ms | raw 3473B -> 1437B | INCOMPLETE: bounded to 1600B]",
		"Use offset index instead of scanning.",
	}, "\n"))
	if len(lines) != 1 || lines[0] != "Use offset index instead of scanning." {
		t.Fatalf("nonCodeLines returned %q, want only non-banner prose line", lines)
	}

	bannerOnlyIdx, bannerOnlyProse := findNearestPivotProse([]model.Message{
		{
			Role: "assistant",
			Text: "[tool run | exit=0 | 45ms | raw 1600B -> 400B | INCOMPLETE: instead of full scan]",
		},
		{Role: roleEdit, Text: "/workspace/idx-worker/store.go\nfunc scan() {}"},
	}, 1, 1, 0, true)
	if bannerOnlyIdx != -1 || bannerOnlyProse != "" {
		t.Fatalf("findNearestPivotProse returned (%d, %q) for banner-only message, want (-1, \"\")", bannerOnlyIdx, bannerOnlyProse)
	}

	dir := t.TempDir()
	t0 := time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)
	noisySession := func(id string, dt time.Duration) model.Session {
		st := t0.Add(dt)
		return model.Session{
			Harness: "claude",
			ID:      id,
			Project: "idx-worker",
			Started: st,
			Updated: st.Add(10 * time.Minute),
			Messages: []model.Message{
				{Role: "user", Text: "investigate slow startup index scan", Time: st},
				{
					Role: "assistant",
					Text: "[cmd direct | exit=0 | 45ms | raw 1600B -> 400B | INCOMPLETE: bounded to 1600B]\n" +
						"Use offset reads instead of 402k scans, rather than re-deriving buckets from 1600B into 400B.",
					Time: st.Add(2 * time.Minute),
				},
				{Role: roleCommand, Text: "go test ./internal/index", Time: st.Add(3 * time.Minute)},
				{Role: roleToolOutput, Text: "ok github.com/vshulcz/deja-vu/internal/index 0.5s", Time: st.Add(3 * time.Minute)},
			},
		}
	}
	pivotSession := model.Session{
		Harness: "claude",
		ID:      "idx-real-pivot-01",
		Project: "idx-worker",
		Started: t0.Add(2 * time.Hour),
		Updated: t0.Add(2*time.Hour + 15*time.Minute),
		Messages: []model.Message{
			{Role: "user", Text: "fix cache lock contention", Time: t0.Add(2 * time.Hour)},
			{
				Role: roleEdit,
				Text: "/workspace/idx-worker/cache.go\nvar mu = NewRwLock()",
				Time: t0.Add(2*time.Hour + 2*time.Minute),
			},
			{Role: roleCommand, Text: "go test ./internal/index", Time: t0.Add(2*time.Hour + 3*time.Minute)},
			{Role: roleToolOutput, Text: "deadlock detected across RwLock upgrade", Time: t0.Add(2*time.Hour + 3*time.Minute)},
			{
				Role: "assistant",
				Text: "Replaced RwLock with Mutex because RwLock upgrade deadlocked under contention.",
				Time: t0.Add(2*time.Hour + 4*time.Minute),
			},
			{
				Role: roleEdit,
				Text: "/workspace/idx-worker/cache.go\nvar mu = NewMutex()",
				Time: t0.Add(2*time.Hour + 5*time.Minute),
			},
			{Role: roleCommand, Text: "go test ./internal/index", Time: t0.Add(2*time.Hour + 6*time.Minute)},
			{Role: roleToolOutput, Text: "PASS", Time: t0.Add(2*time.Hour + 6*time.Minute)},
		},
	}
	writeTestStore(t, dir, noisySession("idx-noise-01", 0), noisySession("idx-noise-02", time.Hour), pivotSession)

	items, err := ProjectExperience(dir, []string{"idx-worker"})
	if err != nil {
		t.Fatalf("ProjectExperience: %v", err)
	}
	var sawRwLock bool
	for _, it := range items {
		sub := strings.ToLower(it.Subject)
		switch sub {
		case "402k", "1600b", "400b", "re-deriving":
			t.Fatalf("unexpected noise experience item extracted: %+v", it)
		case "rwlock":
			if it.Kind == ExperienceAbandoned {
				sawRwLock = true
			}
		}
	}
	if !sawRwLock {
		t.Fatalf("expected real abandoned rwlock pivot in ProjectExperience, got %+v", items)
	}
}
