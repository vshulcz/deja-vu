package stats

import (
	"reflect"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/search"
)

func TestBuildFromSummariesParity(t *testing.T) {
	ist := time.FixedZone("UTC+5:30", 5*3600+30*60)
	base := time.Date(2026, 6, 15, 18, 40, 0, 0, time.UTC)

	sessions := []model.Session{
		{
			ID:      "s1",
			Harness: "claude",
			Project: "alex/api",
			Path:    "/Users/alex/api/s1.jsonl",
			Title:   "First session",
			Started: base.Add(-10 * 24 * time.Hour),
			Updated: base.Add(-2 * time.Hour),
			Messages: []model.Message{
				{Role: "user", Text: "picking up work handed off from a previous run\nHow does connection pool retry work?", Time: base.Add(-9 * 24 * time.Hour)},
				{Role: "assistant", Text: "déjà vu: reuse backoff formula (deja:abc12345)", Time: base.Add(-8 * 24 * time.Hour)},
				{Role: "user", Text: "why does build cache invalidate on tag?", Time: base.Add(-24 * time.Hour)},
				{Role: "assistant", Text: "deja:abc12345 mentions tag hash", Time: base.Add(-23 * time.Hour)},
			},
		},
		{
			// Fork/copy carrying identical timestamp for repeated question should not double-count,
			// while a later ask in another session SHOULD count as repeat.
			ID:      "s2",
			Harness: "codex",
			Project: "alex/api",
			Path:    "/Users/alex/api/s2.jsonl",
			Started: base.Add(-3 * 24 * time.Hour),
			Updated: base,
			Messages: []model.Message{
				{Role: "user", Text: "why does build cache invalidate on tag?", Time: base.Add(-24 * time.Hour)},
				{Role: "user", Text: "How does connection pool retry work?", Time: base.Add(-1 * time.Hour)},
				{Role: "user", Text: "為什麼資料庫連接池超時", Time: time.Time{}}, // zero-time CJK question
				{Role: "assistant", Text: "run ssh -i /Users/alex/.ssh/id host on 203.0.113.10\ndéjà vu: fixed (deja:def67890)", Time: base},
			},
		},
		{
			ID:      "s3",
			Harness: "opencode",
			Project: "",
			Path:    "/Users/alex/misc/s3.jsonl",
			Started: base.Add(-2 * time.Hour),
			Updated: base.Add(-30 * time.Minute),
			Messages: []model.Message{
				{Role: "user", Text: "为什么资料库连接池超时", Time: base.Add(-20 * time.Minute)},
				{Role: "assistant", Text: "checked", Time: time.Time{}},
			},
		},
	}

	sums := make([]SessionSummary, len(sessions))
	for i, s := range sessions {
		sums[i] = SummarizeSession(s)
	}
	if !sums[1].HasSSH {
		t.Fatal("expected HasSSH=true on s2")
	}
	if !sums[0].HandoffIn || sums[1].HandoffIn {
		t.Fatalf("unexpected HandoffIn flags: s1=%v s2=%v", sums[0].HandoffIn, sums[1].HandoffIn)
	}

	for _, loc := range []*time.Location{time.UTC, ist} {
		now := base.In(loc)
		want := Build(sessions, now)
		got := BuildFromSummaries(sums, now)
		if !reflect.DeepEqual(want, got) {
			t.Fatalf("loc=%s parity mismatch:\nwant=%+v\ngot=%+v", loc, want, got)
		}
	}

	// Empty corpus parity
	wantEmpty := Build(nil, base.In(ist))
	gotEmpty := BuildFromSummaries(nil, base.In(ist))
	if !reflect.DeepEqual(wantEmpty, gotEmpty) {
		t.Fatalf("empty parity mismatch:\nwant=%+v\ngot=%+v", wantEmpty, gotEmpty)
	}

	// Filter parity across empty, project, and harness filters
	for _, opts := range []search.Options{
		{},
		{Project: "api"},
		{Harness: "claude"},
		{Harness: "codex"},
		{Project: "api", Harness: "claude"},
	} {
		wantFiltered := Build(Filter(sessions, opts), base)
		gotFiltered := BuildFromSummaries(FilterSummaries(sums, opts), base)
		if !reflect.DeepEqual(wantFiltered, gotFiltered) {
			t.Fatalf("filtered parity mismatch (%+v):\nwant=%+v\ngot=%+v", opts, wantFiltered, gotFiltered)
		}
	}
}

func TestFilterSummariesImportedProject(t *testing.T) {
	s := model.Session{Harness: "codex", Project: "imported:alpha", From: "mini"}
	for project, want := range map[string]int{"mini:alpha": 1, "other:alpha": 0, "imported:alpha": 1} {
		opts := search.Options{Project: project}
		raw := Filter([]model.Session{s}, opts)
		cached := FilterSummaries([]SessionSummary{SummarizeSession(s)}, opts)
		if len(raw) != want || len(cached) != want {
			t.Errorf("%q: raw=%d cached=%d, want %d", project, len(raw), len(cached), want)
		}
	}
}

func TestStatsSinceIncludesExactCutoff(t *testing.T) {
	now := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	opts := search.Options{Now: now, Since: time.Hour}
	cut := now.Add(-opts.Since)
	sessions := []model.Session{{ID: "before", Updated: cut.Add(-time.Nanosecond)}, {ID: "at", Updated: cut}}
	sums := []SessionSummary{SummarizeSession(sessions[0]), SummarizeSession(sessions[1])}
	raw, cached := Filter(sessions, opts), FilterSummaries(sums, opts)
	if len(raw) != 1 || len(cached) != 1 || raw[0].ID != "at" || cached[0].ID != "at" {
		t.Fatalf("cutoff %v: raw=%v cached=%v", cut, raw, cached)
	}
}

func TestSummaryTimeFloorDivAndSinceFilter(t *testing.T) {
	if got := utcOrZero(time.Time{}); !got.IsZero() {
		t.Fatalf("utcOrZero(zero) = %v, want zero", got)
	}
	loc := time.FixedZone("UTC+3", 3*3600)
	nonZero := time.Date(2026, 2, 10, 15, 0, 0, 0, loc)
	if got := utcOrZero(nonZero); got.Location() != time.UTC || !got.Equal(nonZero) {
		t.Fatalf("utcOrZero(nonZero) = %v (%v), want UTC equal", got, got.Location())
	}
	if got := floorDiv64(-5, 3); got != -2 {
		t.Fatalf("floorDiv64(-5, 3) = %d, want -2", got)
	}
	if got := floorDiv64(-6, 3); got != -2 {
		t.Fatalf("floorDiv64(-6, 3) = %d, want -2", got)
	}
	if got := floorDiv64(5, 3); got != 1 {
		t.Fatalf("floorDiv64(5, 3) = %d, want 1", got)
	}

	now := time.Now()
	sample := []SessionSummary{
		{Harness: "claude", Project: "/work/app-one", Updated: now.Add(-2 * time.Hour)},
		{Harness: "claude", Project: "/work/app-two", Updated: now.Add(-72 * time.Hour)},
		{Harness: "codex", Project: "/work/app-one", Updated: now.Add(-1 * time.Hour)},
	}
	got := FilterSummaries(sample, search.Options{
		Harness: "claude",
		Project: "app-one",
		Since:   24 * time.Hour,
	})
	if len(got) != 1 || got[0].Project != "/work/app-one" {
		t.Fatalf("FilterSummaries Since got %+v, want only /work/app-one", got)
	}
	if got := FilterSummaries(sample, search.Options{Project: "app"}); len(got) != 0 {
		t.Fatalf("FilterSummaries substring matched %+v", got)
	}
}
