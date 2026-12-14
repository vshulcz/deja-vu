package app

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestHowEntryFailureMetricsAndNote(t *testing.T) {
	tests := []struct {
		name      string
		entry     HowEntry
		wantEvery bool
		wantHigh  bool
		wantNote  string
	}{
		{
			name:  "no outcomes recorded",
			entry: HowEntry{Runs: 3, Outcomes: 0, Failures: 0},
		},
		{
			name:      "partial failures under half",
			entry:     HowEntry{Runs: 3, Outcomes: 3, Failures: 1},
			wantEvery: false,
			wantHigh:  false,
			wantNote:  "",
		},
		{
			name:      "exact half fails is high fail rate",
			entry:     HowEntry{Runs: 2, Outcomes: 2, Failures: 1},
			wantEvery: false,
			wantHigh:  true,
			wantNote:  "",
		},
		{
			name:      "single run failed",
			entry:     HowEntry{Runs: 1, Outcomes: 1, Failures: 1, ExitCode: 2},
			wantEvery: true,
			wantHigh:  true,
			wantNote:  " · the one run recorded here failed (exit 2)",
		},
		{
			name:      "multiple runs same non-zero exit",
			entry:     HowEntry{Runs: 4, Outcomes: 4, Failures: 4, ExitCode: 1},
			wantEvery: true,
			wantHigh:  true,
			wantNote:  " · every run recorded here failed (exit 1)",
		},
		{
			name:      "multiple runs mixed non-zero exits",
			entry:     HowEntry{Runs: 3, Outcomes: 3, Failures: 3, ExitCode: 2, MixedExit: true},
			wantEvery: true,
			wantHigh:  true,
			wantNote:  " · every run recorded here failed",
		},
		{
			name:      "incomplete outcomes cannot claim failed every time",
			entry:     HowEntry{Runs: 4, Outcomes: 2, Failures: 2, ExitCode: 1},
			wantEvery: false,
			wantHigh:  true,
			wantNote:  "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.entry.FailedEveryTime(); got != tc.wantEvery {
				t.Fatalf("FailedEveryTime() = %v, want %v", got, tc.wantEvery)
			}
			if got := tc.entry.HighFailRate(); got != tc.wantHigh {
				t.Fatalf("HighFailRate() = %v, want %v", got, tc.wantHigh)
			}
			if got := tc.entry.FailureNote(); got != tc.wantNote {
				t.Fatalf("FailureNote() = %q, want %q", got, tc.wantNote)
			}
		})
	}
}

func TestHowCommandLinesAndTruncation(t *testing.T) {
	if got := FirstCommandLine("go test -run \"Pool  Size\"\nsecond line"); got != `go test -run "Pool  Size"` {
		t.Fatalf("FirstCommandLine preserved spacing failed: %q", got)
	}
	if got := FirstCommandLine("\nleading"); got != "\nleading" {
		t.Fatalf("FirstCommandLine leading newline = %q", got)
	}
	short := strings.Repeat("a", 80)
	if got := HowScreenCommand(short); got != short {
		t.Fatalf("HowScreenCommand(80) altered string: %q", got)
	}
	long := strings.Repeat("ü", 85)
	gotLong := HowScreenCommand(long)
	wantLong := strings.Repeat("ü", 80) + "…"
	if gotLong != wantLong {
		t.Fatalf("HowScreenCommand(85 runes) = %q, want %q", gotLong, wantLong)
	}
}

func TestHowCommandMentionsAndDirectMatch(t *testing.T) {
	mentionCases := []struct {
		low  string
		term string
		want bool
	}{
		{"go test ./...", "", false},
		{"golangci-lint run ./...", "go", false},
		{"golangci-lint run ./...", "lint", true},
		{"/usr/local/bin/go version", "go", true},
		{"ls node_modules", "node", true},
		{"go test -run 'pool  size'", "pool size", true},
		{"go test --race ./...", "--race", true},
		{"go test ./...", "missing flag", false},
		{"gopher go", "go", true},
	}
	for _, tc := range mentionCases {
		if got := CommandMentions(tc.low, tc.term); got != tc.want {
			t.Errorf("CommandMentions(%q, %q) = %v, want %v", tc.low, tc.term, got, tc.want)
		}
	}

	directCases := []struct {
		cmd   string
		terms []string
		want  bool
	}{
		{"go test ./...", nil, true},
		{"$ cd /Users/alex/repo && pytest -q", []string{"pytest"}, true},
		{"export ENV=1; source .venv/bin/activate && . ./env.sh; pytest -q", []string{"pytest"}, true},
		{"cd /Users/alex/repo", []string{"pytest"}, false},
		{"make build && pytest -q", []string{"pytest"}, false},
		{"go test ./...; echo done", []string{"go", "test"}, true},
	}
	for _, tc := range directCases {
		if got := HowDirectMatch(tc.cmd, tc.terms); got != tc.want {
			t.Errorf("HowDirectMatch(%q, %q) = %v, want %v", tc.cmd, tc.terms, got, tc.want)
		}
	}
}

func TestHowSortHowEntriesAllTieBreakers(t *testing.T) {
	tNow := time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	entries := []HowEntry{
		{Command: "$ cd /tmp && go test ./...", Runs: 5, Sessions: map[string]bool{"s1": true, "s2": true, "s3": true}, Last: tNow},
		{Command: "$ go test ./b", Runs: 1, Sessions: map[string]bool{"s1": true}, Last: tNow},
		{Command: "$ go test ./a", Runs: 1, Sessions: map[string]bool{"s1": true}, Last: tNow},
		{Command: "$ go test ./newer", Runs: 1, Sessions: map[string]bool{"s1": true}, Last: tNow.Add(time.Hour)},
		{Command: "$ go test ./more-sessions", Runs: 2, Sessions: map[string]bool{"s1": true, "s2": true}, Last: tNow.Add(-time.Hour)},
		{Command: "$ go test ./high-fail", Runs: 3, Outcomes: 2, Failures: 1, Sessions: map[string]bool{"s1": true, "s2": true, "s3": true, "s4": true}, Last: tNow},
		{Command: "$ go test ./always-fail", Runs: 1, Outcomes: 1, Failures: 1, ExitCode: 1, Sessions: map[string]bool{"s1": true, "s2": true, "s3": true, "s4": true, "s5": true}, Last: tNow},
	}

	SortHowEntries(entries, []string{"go", "test"})

	// Direct vs wrapped: both "$ cd /tmp && go test ./..." and "$ go test ./a" count as direct
	// because cd prefixes are unwrapped, so test indirect pipeline separately too.
	wantOrder := []string{
		"$ cd /tmp && go test ./...",
		"$ go test ./more-sessions",
		"$ go test ./newer",
		"$ go test ./a",
		"$ go test ./b",
		"$ go test ./high-fail",
		"$ go test ./always-fail",
	}
	for i, want := range wantOrder {
		if entries[i].Command != want {
			t.Fatalf("entries[%d] = %q, want %q", i, entries[i].Command, want)
		}
	}

	indirect := []HowEntry{
		{Command: "$ make build && pytest -q", Runs: 4, Sessions: map[string]bool{"s1": true, "s2": true, "s3": true}, Last: tNow},
		{Command: "$ pytest -q", Runs: 1, Sessions: map[string]bool{"s1": true}, Last: tNow},
	}
	SortHowEntries(indirect, []string{"pytest"})
	if indirect[0].Command != "$ pytest -q" {
		t.Fatalf("expected direct match first, got %q", indirect[0].Command)
	}

	noTerms := []HowEntry{
		{Command: "$ zeta", Sessions: map[string]bool{"s1": true}},
		{Command: "$ alpha", Sessions: map[string]bool{"s1": true}},
	}
	SortHowEntries(noTerms, nil)
	if noTerms[0].Command != "$ alpha" {
		t.Fatalf("expected alphabetical tie-break when terms empty, got %q", noTerms[0].Command)
	}
}

func TestHowWriteEntriesAndCapNote(t *testing.T) {
	when := time.Date(2026, 5, 2, 10, 0, 0, 0, time.Local)
	entries := []HowEntry{
		{Command: "$ go test ./...", Runs: 1, Sessions: map[string]bool{"s1": true}, Last: when},
		{Command: "$ go vet ./...", Runs: 2, Sessions: map[string]bool{"s1": true, "s2": true}, Outcomes: 2, Failures: 2, ExitCode: 1},
		{Command: "$ skipped by limit", Runs: 1, Sessions: map[string]bool{"s3": true}},
	}

	var mcpBuf bytes.Buffer
	WriteHowEntries(&mcpBuf, entries, 2, ", last ", HowRenderOptions{})
	mcpOut := mcpBuf.String()
	if !strings.Contains(mcpOut, "$ go test ./...\n  ran once in 1 session, last 2026-05-02\n") {
		t.Fatalf("unexpected MCP output:\n%s", mcpOut)
	}
	if !strings.Contains(mcpOut, "$ go vet ./...\n  ran 2 times in 2 sessions · every run recorded here failed (exit 1)\n") {
		t.Fatalf("unexpected MCP second row:\n%s", mcpOut)
	}
	if strings.Contains(mcpOut, "skipped by limit") {
		t.Fatalf("limit did not truncate output:\n%s", mcpOut)
	}

	var ttyBuf bytes.Buffer
	WriteHowEntries(&ttyBuf, entries[:1], 1, " · last ", HowRenderOptions{
		Human:             true,
		StripDollarPrompt: true,
		Color:             true,
		BoldPrefix:        "<B>",
		DimPrefix:         "<D>",
		ResetSuffix:       "</>",
	})
	ttyOut := ttyBuf.String()
	if !strings.Contains(ttyOut, "<B>go test ./...</>\n<D>  ran once in 1 session · last ") {
		t.Fatalf("unexpected TTY output:\n%s", ttyOut)
	}

	if got := HowCapNote(2, 5, "raise --limit"); got != "" {
		t.Fatalf("HowCapNote(2, 5) = %q, want empty", got)
	}
	if got := HowCapNote(5, 2, "raise --limit"); got != "showing 2 of 5 — raise --limit" {
		t.Fatalf("HowCapNote(5, 2) = %q", got)
	}
}

func TestCollapseHowScreenEntries(t *testing.T) {
	sharedPrefix := "go test -race ./internal/index -run ^(TestEachRecordInRolesWhereAndForKeysInRoles|TestReplace"
	cmdA := sharedPrefix + "|TestAlpha)$"
	cmdB := sharedPrefix + "|TestBeta)$"
	t1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(3 * time.Hour)
	tShort := t1.Add(time.Hour)

	s1 := map[string]bool{"sess-a": true, "sess-shared": true}
	s2 := map[string]bool{"sess-b": true, "sess-shared": true}
	entries := []HowEntry{
		{
			Command:  cmdA,
			Runs:     2,
			Sessions: s1,
			Last:     t1,
			Outcomes: 2,
			Failures: 1,
			ExitCode: 1,
		},
		{
			Command:  "go vet ./...",
			Runs:     1,
			Sessions: map[string]bool{"sess-c": true},
			Last:     tShort,
			Outcomes: 1,
		},
		{
			Command:  cmdB,
			Runs:     3,
			Sessions: s2,
			Last:     t2,
			Outcomes: 3,
			Failures: 2,
			ExitCode: 2,
		},
	}

	got := CollapseHowScreenEntries(entries)
	if len(got) != 2 {
		t.Fatalf("len(CollapseHowScreenEntries) = %d, want 2 (%+v)", len(got), got)
	}
	if len(s1) != 2 || s1["sess-b"] || len(s2) != 2 || s2["sess-a"] {
		t.Fatalf("CollapseHowScreenEntries mutated caller session maps: s1=%v s2=%v", s1, s2)
	}
	merged := got[0]
	if merged.Runs != 5 || len(merged.Sessions) != 3 || !merged.Last.Equal(t2) {
		t.Fatalf("unexpected merged counts/sessions/last: %+v", merged)
	}
	if merged.Outcomes != 5 || merged.Failures != 3 || !merged.MixedExit {
		t.Fatalf("unexpected merged failure stats: %+v", merged)
	}
	if got[1].Command != "go vet ./..." {
		t.Fatalf("got[1].Command = %q, want go vet ./...", got[1].Command)
	}

	var buf bytes.Buffer
	WriteHowEntries(&buf, entries, 8, ", last ", HowRenderOptions{})
	out := buf.String()
	truncated := HowScreenCommand(cmdA)
	if n := strings.Count(out, truncated); n != 1 {
		t.Fatalf("expected truncated screen command %q once, counted %d in:\n%s", truncated, n, out)
	}
	if !strings.Contains(out, "ran 5 times in 3 sessions") {
		t.Fatalf("expected merged run/session summary in rendered output:\n%s", out)
	}
}
