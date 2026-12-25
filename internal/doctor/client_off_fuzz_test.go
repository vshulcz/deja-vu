package doctor

import "testing"

func FuzzServerPatternMatch(f *testing.F) {
	f.Add("deja*", "deja_deja")
	f.Add("d?ja", "d日ja")
	f.Add("*a*a*a*a*a*b", "aaaaaaaaaaaaaaaaaaaa")
	f.Add("", "")
	f.Add("?", "é")
	f.Fuzz(func(t *testing.T, pattern, name string) {
		got := ServerPatternMatch(pattern, name)
		// Exact match without wildcards must always return true.
		if pattern == name && !hasWildcard(pattern) && !got {
			t.Fatalf("identical literal %q failed to match itself", pattern)
		}
	})
}

func hasWildcard(s string) bool {
	for _, r := range s {
		if r == '*' || r == '?' {
			return true
		}
	}
	return false
}

func FuzzTOMLCodeLines(f *testing.F) {
	f.Add("a = \"\"\"\ninside\n\"\"\"\nb = 1")
	f.Add("a = '''\ninside\n'''''\nb = 2")
	f.Add(`a = """"""""`)
	f.Add("a = 'literal' # comment")
	f.Add("")
	f.Fuzz(func(t *testing.T, text string) {
		lines := TOMLCodeLines(text)
		// Number of output lines must always equal number of input lines.
		wantLines := 1
		for i := 0; i < len(text); i++ {
			if text[i] == '\n' {
				wantLines++
			}
		}
		if len(lines) != wantLines {
			t.Fatalf("TOMLCodeLines returned %d lines, want %d", len(lines), wantLines)
		}
	})
}
