package doctor

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestHookExeMatch(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{"json escaped quotes with spaces", `{"command": "\"/Users/alex/Application Support/bin/deja\" hook-prompt"}`, "/Users/alex/Application Support/bin/deja"},
		{"plain quotes", `"/opt/my tools/bin/deja" hook-prompt`, "/opt/my tools/bin/deja"},
		{"single quotes", `'/opt/my tools/bin/deja' recall`, "/opt/my tools/bin/deja"},
		{"retired warmup-status", `"/opt/my tools/bin/deja" warmup-status`, ""},
		{"unquoted warmup-status", `/opt/bin/deja warmup-status`, ""},
		{"unquoted hook", `/opt/bin/deja hook-prompt`, "/opt/bin/deja"},
		{"prose", `I once built /opt/checkout/deja and it was fine`, ""},
		{"quoted prose", `"see /opt/my tools/deja" for details`, ""},
		{"bound constant", `const DEJA = "/opt/bin/deja"`, "/opt/bin/deja"},
	}
	if runtime.GOOS == "windows" {
		cases = append(cases, []struct {
			name string
			text string
			want string
		}{
			{"windows escaped quoted", `{"command": "\"C:\\Program Files\\deja\\deja.exe\" hook-prompt"}`, `C:\Program Files\deja\deja.exe`},
			{"windows unspaced escaped", `{"command": "C:\\tools\\deja.exe hook-prompt"}`, `C:\tools\deja.exe`},
			{"windows forward slashes", `C:/tools/deja.exe hook-prompt`, `C:/tools/deja.exe`},
		}...)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var seen []string
			got := FirstHookExeMatch(tc.text, func(c string) bool {
				seen = append(seen, c)
				return true
			})
			if tc.want == "" {
				if got != "" {
					t.Fatalf("got %q, want none", got)
				}
				return
			}
			if len(seen) == 0 {
				t.Fatalf("no candidate for %q", tc.text)
			}
			if got == "" || filepath.ToSlash(seen[0]) != filepath.ToSlash(tc.want) {
				t.Errorf("match saw %q (got %q), want %q", seen, got, tc.want)
			}
			if HookExeIn(tc.text) != got {
				t.Errorf("HookExeIn = %q, want %q", HookExeIn(tc.text), got)
			}
		})
	}
}

// The capture is platform independent; only filepath.IsAbs is not.
func TestQuotedDejaCommandCapture(t *testing.T) {
	cases := []struct{ text, want string }{
		{`{"command": "\"C:\\Program Files\\deja\\deja.exe\" hook-prompt"}`, `C:\Program Files\deja\deja.exe`},
		{`{"command": "\"/a b/deja\" hook-prompt"}`, `/a b/deja`},
		{`"C:\\Program Files\\deja.exe" mcp`, `C:\Program Files\deja.exe`},
	}
	for _, tc := range cases {
		m := quotedDejaCommandQuoted.FindStringSubmatch(tc.text)
		if m == nil {
			t.Fatalf("no match in %q", tc.text)
		}
		if got := QuotedPathUnescape.Replace(m[1]); got != tc.want {
			t.Errorf("path = %q, want %q", got, tc.want)
		}
	}
}
