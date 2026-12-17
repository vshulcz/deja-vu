package index

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestIsTestSymbolNameRecognizesFuzzAndExample(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"TestLease", "BenchmarkLease", "FuzzMineEditContext", "ExampleFixPair", "test_helper"} {
		if !isTestSymbolName(name) {
			t.Errorf("isTestSymbolName(%q) = false, want true", name)
		}
	}
	for _, name := range []string{"LeaseStore", "Close", "fixPair", "Helper"} {
		if isTestSymbolName(name) {
			t.Errorf("isTestSymbolName(%q) = true, want false", name)
		}
	}
}

// TestExtractEditWhyMatchesAWindowsPath is the case where the mining host splits paths on "/" and
// the recorded path does not: the assistant names the file, and only the base name reaches it.
func TestExtractEditWhyMatchesAWindowsPath(t *testing.T) {
	t.Parallel()

	ms := []model.Message{
		{Role: roleToolOutput, Text: "FAIL: lease quorum overflow"},
		{Role: "assistant", Text: "The stale cursor in file.go must be reset because the epoch moves forward."},
		{Role: roleEdit, Text: `pkg\mod\file.go` + "\nfunc RenewQuorum() error {"},
	}
	why := extractEditWhy(ms, 0, 2, `pkg\mod\file.go`, "RenewQuorum", "FAIL: lease quorum overflow")
	if !strings.Contains(why, "stale cursor") {
		t.Fatalf("expected the sentence naming the file, got %q", why)
	}
}

// TestSplitCausalCandidatesTracksTheOpeningFence keeps a shorter fence inside a longer one from
// closing it early, and reads tildes as fences too.
func TestSplitCausalCandidatesTracksTheOpeningFence(t *testing.T) {
	t.Parallel()

	text := strings.Join([]string{
		"First sentence. Second sentence.",
		"````markdown",
		"```go",
		"inside the outer fence. still inside.",
		"```",
		"````",
		"After the fence. Done.",
		"~~~",
		"Tilde content. ignored.",
		"~~~",
		"Last one. Fin.",
	}, "\n")

	got := splitCausalCandidates(text)
	want := []string{"First sentence.", "Second sentence.", "After the fence.", "Done.", "Last one.", "Fin."}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("candidates = %q, want %q", got, want)
	}
}

func TestSignificantErrorTermsKeepsTermsOfFiveRunesOrMore(t *testing.T) {
	t.Parallel()

	terms := significantErrorTerms("FAIL: lease quorum overflow at rpc_")
	kept := map[string]bool{}
	for _, term := range terms {
		if n := utf8.RuneCountInString(term); n < 5 {
			t.Errorf("kept %q, which is %d runes", term, n)
		}
		kept[term] = true
	}
	for _, want := range []string{"quorum", "overflow"} {
		if !kept[want] {
			t.Errorf("expected %q among %q", want, terms)
		}
	}
}

func TestClipCausalSentenceCutsInRunesAndClosesCodeSpans(t *testing.T) {
	t.Parallel()

	wide := strings.Repeat("é", 40) + " and the words after the cut"
	clipped := clipCausalSentence(wide, 20)
	if !utf8.ValidString(clipped) {
		t.Fatalf("clipped text is not valid UTF-8: %q", clipped)
	}
	if n := utf8.RuneCountInString(clipped); n > 21 {
		t.Fatalf("clipped text is %d runes, want at most 21: %q", n, clipped)
	}

	coded := "the guard `skipQuorumCheck` must run before the commit because a stale epoch breaks it"
	codedClipped := clipCausalSentence(coded, 30)
	if strings.Count(codedClipped, "`")%2 != 0 {
		t.Fatalf("clipped text leaves an inline code span open: %q", codedClipped)
	}
	if !utf8.ValidString(codedClipped) {
		t.Fatalf("clipped text is not valid UTF-8: %q", codedClipped)
	}
}

// FuzzMineEditContext holds the mined why to what a reader is promised: valid UTF-8, no longer
// than the limit it is clipped to, and never inside an inline code span.
func FuzzMineEditContext(f *testing.F) {
	for _, seed := range []string{
		"",
		"ok",
		"```",
		"````\n```\nstill inside\n```\n````",
		"~~~\n---\n~~~",
		"- Because `RenewQuorum` skipped monotonic epoch validation. Moving on!",
		strings.Repeat("é", 200),
	} {
		f.Add(seed, "pkg/lease_store.go")
	}

	f.Fuzz(func(t *testing.T, text, path string) {
		ms := []model.Message{
			{Role: roleToolOutput, Text: "FAIL: lease quorum overflow"},
			{Role: "assistant", Text: text},
			{Role: roleEdit, Text: path + "\nfunc RenewQuorum() error {"},
		}
		_, why := mineEditContext(ms, 0, 2, path, "FAIL: lease quorum overflow")
		if !utf8.ValidString(why) {
			t.Fatalf("why is not valid UTF-8: %q", why)
		}
		if n := utf8.RuneCountInString(why); n > fixWhyMaxRunes+1 {
			t.Fatalf("why is %d runes, over the %d it is clipped to: %q", n, fixWhyMaxRunes, why)
		}
		if strings.Count(why, "`")%2 != 0 {
			t.Fatalf("why leaves an inline code span open: %q", why)
		}
	})
}
