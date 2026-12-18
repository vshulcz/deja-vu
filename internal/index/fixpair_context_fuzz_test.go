package index

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestMineEditContextTestSymbols(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"FuzzDecoder", "ExampleDecoder_Read"} {
		ms := []model.Message{{Role: roleEdit, Text: "codec_test.go\nfunc " + name + "() { decodeFrame() }"}}
		if symbol, _ := mineEditContext(ms, 0, 0, "codec_test.go", ""); symbol != "decodeFrame" {
			t.Errorf("%s: got %q, want decodeFrame", name, symbol)
		}
	}
}

func TestMineEditContextWindowsPath(t *testing.T) {
	t.Parallel()
	const file = "src\\worker\\decoder.go"
	const explanation = "The decoder failed because the final byte was missing."
	ms := []model.Message{{Role: roleEdit, Text: file + "\nreturn nil"}, {Role: "assistant", Text: explanation}}
	if _, why := mineEditContext(ms, 0, 0, file, ""); why != explanation {
		t.Errorf("got %q, want %q", why, explanation)
	}
}

func TestCausalFenceDelimiters(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		block string
		want  []string
	}{
		{"````md\n```go\ninside\n```\n````\nafter", []string{"after"}},
		{"~~~\n```\ninside\n~~~~ \nafter", []string{"after"}},
		{"~~~go\n~~~ not a closer\ninside\n~~~\nafter", []string{"after"}},
		{"before\n````\n```\ninside", []string{"before"}},
		{"~~plain\nafter", []string{"~~plain", "after"}},
	} {
		if got := splitCausalCandidates(tc.block); !slices.Equal(got, tc.want) {
			t.Errorf("splitCausalCandidates(%q) = %q, want %q", tc.block, got, tc.want)
		}
	}
}

func TestCausalClipRunes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		input string
		limit int
		want  string
	}{
		{"漢字語 abcdefghij", 10, "漢字語 abcde…"},
		{"漢字語質問答 abcdefghij", 10, "漢字語質問答…"},
		{"missing `longIdentifier` here", 16, "missing…"},
		{"already `ok`", 12, "already `ok`"},
		{"bad\xffdata", 10, "bad�data"},
	} {
		if got := clipCausalSentence(tc.input, tc.limit); got != tc.want {
			t.Errorf("clipCausalSentence(%q,%d) = %q, want %q", tc.input, tc.limit, got, tc.want)
		}
	}
}

func FuzzMineEditContext(f *testing.F) {
	f.Add("func decodeFrame() {}", "````go\n```\ncode\n````", "échec")
	f.Add("func ExampleDecode() {}", strings.Repeat("漢", 200), "broken")
	f.Add("", "bad\xffdata", "")
	f.Fuzz(func(t *testing.T, body, detail, failure string) {
		const file = "src\\decoder.go"
		ms := []model.Message{
			{Role: roleToolOutput, Text: failure},
			{Role: roleEdit, Text: file + "\n" + body},
			{Role: "assistant", Text: "The decoder failed because it dropped bytes: " + detail},
		}
		sym, why := mineEditContext(ms, 0, 1, file, failure)
		if !utf8.ValidString(sym) || !utf8.ValidString(why) || utf8.RuneCountInString(why) > fixWhyMaxRunes {
			t.Fatalf("invalid edit context: symbol=%q why=%q", sym, why)
		}
	})
}
