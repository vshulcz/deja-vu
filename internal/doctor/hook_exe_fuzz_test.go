package doctor

import (
	"path/filepath"
	"strings"
	"testing"
)

func FuzzHookExeMatch(f *testing.F) {
	f.Add(`{"command": "\"/Users/alex/Application Support/bin/deja\" hook-prompt"}`)
	f.Add(`"/opt/my tools/bin/deja" hook-prompt`)
	f.Add(`{"command": "\"C:\\Program Files\\deja\\deja.exe\" hook-prompt"}`)
	f.Add(`const DEJA = "/opt/bin/deja"`)
	f.Add(`"/opt/bin/deja" warmup-status`)
	f.Fuzz(func(t *testing.T, text string) {
		var seen []string
		got := FirstHookExeMatch(text, func(c string) bool {
			seen = append(seen, c)
			return true
		})
		for _, c := range seen {
			if strings.ContainsAny(c, "\"'\n") {
				t.Fatalf("candidate %q carries quoting from %q", c, text)
			}
			if strings.Contains(c, `\`) || !strings.HasPrefix(c, "/") {
				continue
			}
			// The JSON-escaped spelling of a command resolves to the same path.
			esc := `{"command": "\"` + c + `\" hook-prompt"}`
			if want := filepath.FromSlash(c); HookExeIn(esc) != want {
				t.Fatalf("escaped form of %q resolved to %q", c, HookExeIn(esc))
			}
		}
		_ = got
	})
}
