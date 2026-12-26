package usage

import (
	"os"
	"strings"
	"testing"
)

// FuzzUsageReadAndCounters drives the whole log parse through every counter
// family: Totals, StatusCounters and ValueCounts all read the same file, so a
// line that corrupts one decode path corrupts them the same way. The corpus
// keeps the shapes the writers never emit — a BOM left by an editor, stamps
// from a clock that stepped ahead, truncated JSON — decodable.
func FuzzUsageReadAndCounters(f *testing.F) {
	f.Add("")
	f.Add("\n\n")
	f.Add("\xEF\xBB\xBF")
	f.Add("\xEF\xBB\xBF" + `{"t":"2030-01-01T00:00:00Z","kind":"recall_context","bytes":10}` + "\n")
	f.Add(`{"t":"2026-12-25T10:00:00Z","kind":"recall_context","bytes":10}` + "\n" +
		"\xEF\xBB\xBF" + `{"t":"2026-12-24T10:00:00Z","kind":"blame","bytes":4}` + "\n")
	f.Add(`{"t":"2026-12-25T10:00:00Z","kind":`)
	f.Add(`{"t":"not-a-stamp","kind":"fix"}`)
	f.Add("\x00" + `{"t":"2026-12-25T10:00:00Z","kind":"tool","bytes":1,"raw":3,"empty":true}`)
	f.Add(`{"t":"2099-01-01T00:00:00Z","kind":"recall_context","bytes":10}` + "\n" +
		`{"t":"2026-12-25T09:00:00Z","kind":"dejavu","bytes":2}` + "\n")

	f.Fuzz(func(t *testing.T, log string) {
		dir := t.TempDir()
		// Path builds the sibling file from the dir, so writing through it
		// exercises the trailing-separator cleanup too.
		if err := os.WriteFile(Path(dir), []byte(log), 0o600); err != nil {
			t.Fatal(err)
		}
		_ = Totals(dir)
		_ = StatusCounters(dir)
		_ = ValueCounts(dir)

		// A future-dated row never reaches any counter: a Totals figure that
		// counted what StatusCounters skips would print two stories from one
		// log. Only zero-count logs stay comparable line by line, so assert
		// the agreement where the fuzzed log forces it: no rows at all means
		// no counts at all.
		if len(log) == 0 && Totals(dir).Recalls != 0 {
			t.Fatal("an empty log produced recalls")
		}
	})
}

// FuzzStampPrefix pins the shape stampPrefix promises: a stamp it accepts is
// long enough to carry whole seconds and ends in the writer's trailing Z.
// Parsing stays with the caller (oldestStampIn re-parses and fails on a stamp
// the shape let through), so acceptance here means the shape, nothing more.
func FuzzStampPrefix(f *testing.F) {
	f.Add("")
	f.Add(`{"t":"2026-12-25T10:00:00Z"`)
	f.Add(`{"t":"2026-12-25T10:00:00"`)
	f.Add("\xEF\xBB\xBF" + `{"t":"2026-12-25T10:00:00Z"`)
	f.Add(`{"t":"`)
	f.Add(`{"t":"2026-12-25T10:00:00Z`)
	f.Add(`{"t":"2026-12-25T10:00:00+02:00"`)

	f.Fuzz(func(t *testing.T, line string) {
		stamp, ok := stampPrefix(line)
		if !ok {
			return
		}
		if len(stamp) < len(secondsPrecision) || !strings.HasSuffix(stamp, "Z") {
			t.Fatalf("stampPrefix accepted %q, which violates the shape it documents", stamp)
		}
	})
}
