package termwidth

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

var benchmarkText string
var benchmarkLines []string

func TestCutRightASCIIAllocations(t *testing.T) {
	s := strings.Repeat("prefix/", 64) + "tail"
	for _, tc := range []struct {
		width int
		want  string
	}{
		{-1, ""}, {0, ""}, {3, "ail"}, {4, "tail"}, {len(s), s}, {len(s) + 1, s},
	} {
		if got := CutRight(s, tc.width); got != tc.want {
			t.Errorf("width %d: got %q, want %q", tc.width, got, tc.want)
		}
		allocs := testing.AllocsPerRun(100, func() {
			benchmarkText = CutRight(s, tc.width)
		})
		if allocs != 0 {
			t.Errorf("width %d: ASCII CutRight allocated %.0f times, want zero", tc.width, allocs)
		}
	}
}

func TestWrapAllocationChangesKeepExistingOutput(t *testing.T) {
	for _, tc := range []struct {
		text  string
		width int
		want  []string
	}{
		{"a  b", 80, []string{"a  b"}},
		{"a  b c", 3, []string{"a b", "c"}},
		{"a b c d e f", 3, []string{"a b", "c d", "e f"}},
		{"甲 乙 丙", 5, []string{"甲 乙", "丙"}},
		{"e\u0301 é next", 3, []string{"e\u0301 é", "next"}},
		{"one oversized-word two", 4, []string{"one", "oversized-word", "two"}},
		{"  \t\n", 1, []string{"  \t\n"}},
		{"a  b", 0, []string{"a  b"}},
	} {
		if got := Wrap(tc.text, tc.width); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("Wrap(%q, %d) = %q, want %q", tc.text, tc.width, got, tc.want)
		}
	}
	if got := Indent("one two three four five six", 24, "  > ", "    "); got != "  > one two three four\n    five six" {
		t.Errorf("Indent changed output: %q", got)
	}
	for _, tc := range []struct {
		width int
		want  string
	}{
		{1, ""}, {4, "東京"}, {5, "/東京"}, {99, "über/東京"},
	} {
		if got := CutRight("u\u0308ber/東京", tc.width); got != tc.want {
			t.Errorf("Unicode width %d: got %q, want %q", tc.width, got, tc.want)
		}
	}
}

func TestWrapSingleWordKeepsItsAllocationBudget(t *testing.T) {
	s := strings.Repeat("path", 64)
	allocs := testing.AllocsPerRun(100, func() {
		benchmarkLines = Wrap(s, 20)
	})
	if allocs > 1 {
		t.Errorf("single word allocated %.0f times, want only the result slice", allocs)
	}
}

func BenchmarkCutRightASCII(b *testing.B) {
	s := strings.Repeat("project/path/", 64) + "filename.go"
	b.ReportAllocs()
	for b.Loop() {
		benchmarkText = CutRight(s, 24)
	}
}

func BenchmarkWrapParagraph(b *testing.B) {
	s := strings.Repeat("Keep every Unicode word and path intact. ", 256)
	b.ReportAllocs()
	for b.Loop() {
		benchmarkLines = Wrap(s, 4096)
	}
}

func BenchmarkIndentParagraph(b *testing.B) {
	s := strings.Repeat("Keep every Unicode word and path intact. ", 256)
	b.ReportAllocs()
	for b.Loop() {
		benchmarkText = Indent(s, 80, "> ", "  ")
	}
}

// Whole overlong words are intentional: Wrap never splits a path or identifier.
func assertWrapBudget(t *testing.T, lines []string, width int) {
	t.Helper()
	for _, line := range lines {
		if Columns(line) <= width || strings.TrimSpace(line) == "" {
			continue
		}
		words := strings.Fields(line)
		if len(words) != 1 || Columns(words[0]) <= width {
			t.Fatalf("line %q exceeds width %d without an overlong word", line, width)
		}
	}
}

func FuzzWrapAndCut(f *testing.F) {
	for _, seed := range []struct {
		text  string
		width int
	}{
		{"", 0}, {"a  b c", 3}, {"one oversized-word two", 4}, {"甲 乙 丙", 5},
		{"u\u0308ber/東京", 4}, {"e\u0301 é next", 3}, {"👩\u200d💻 🇯🇵", 1},
		{"  \t\n", 1}, {"```\na long line of code\n```", 20}, {"a\xffb", -1},
	} {
		f.Add(seed.text, seed.width)
	}
	f.Fuzz(func(t *testing.T, s string, rawWidth int) {
		width := rawWidth % 128
		if width < 0 {
			width = -width
		}
		left, right := Cut(s, width), CutRight(s, width)
		lines, text := Wrap(s, width), WrapText(s, width)
		if !utf8.ValidString(s) {
			return
		}
		for _, got := range append([]string{left, right, text}, lines...) {
			if !utf8.ValidString(got) {
				t.Fatalf("valid UTF-8 input produced invalid output %q", got)
			}
		}
		if Columns(left) > width || Columns(right) > width {
			t.Fatalf("cut exceeds width %d: left %q, right %q", width, left, right)
		}
		if width > 0 {
			assertWrapBudget(t, lines, width)
		}
		// Fences and the documented 20-column indent floor stay unchanged.
		// A plain paragraph above that floor must obey the same word budget.
		if width >= 20 {
			plain := "word " + strings.Join(strings.Fields(s), " ")
			assertWrapBudget(t, strings.Split(WrapText(plain, width), "\n"), width)
		}
	})
}
