package doctor

import (
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

func FuzzServerPatternMatch(f *testing.F) {
	for _, s := range [][2]string{
		{"", ""}, {"deja", "deja"}, {"deja_*", "deja_deja"}, {"d?ja", "déja"},
		{"*a*a*b", "aaaaaaaa"}, {"**?", "é"}, {"\xff?", "\xfe\xff"}, {"d.ja", "deja"},
	} {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, pattern, name string) {
		got := ServerPatternMatch(pattern, name)
		if !ServerPatternMatch("*", name) || !ServerPatternMatch("*"+pattern+"*", pattern) {
			t.Fatalf("a pattern of stars refused %q or %q", name, pattern)
		}
		if len(pattern) > 200 || !utf8.ValidString(pattern) || !utf8.ValidString(name) {
			return
		}
		expr := strings.NewReplacer(`\*`, ".*", `\?`, ".").Replace(regexp.QuoteMeta(pattern))
		if want := regexp.MustCompile(`(?s)\A` + expr + `\z`).MatchString(name); got != want {
			t.Fatalf("ServerPatternMatch(%q, %q) = %v, want %v", pattern, name, got, want)
		}
	})
}

func FuzzTOMLCodeLines(f *testing.F) {
	for _, s := range []string{
		"", "[mcp_servers.deja]\nenabled = false", "a = \"\"\"\n[deja]\n\"\"\"\"\"\n[real]",
		"a = '''\n[deja]\n'''\n[real]", "a = \"x\\\"\"\"\" # \"\"\"\n[real]", "# '''\n[real]", "a = \"\"\"\\",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		in := strings.Split(text, "\n")
		got := TOMLCodeLines(text)
		if len(got) != len(in) {
			t.Fatalf("%d lines in, %d out: %q", len(in), len(got), text)
		}
		multi := strings.Contains(text, `"""`) || strings.Contains(text, "'''")
		for i := range got {
			if got[i] != in[i] && (got[i] != "" || i == 0 || !multi) {
				t.Fatalf("line %d %q came back as %q in %q", i, in[i], got[i], text)
			}
		}
	})
}
