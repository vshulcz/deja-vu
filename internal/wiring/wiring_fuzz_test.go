package wiring_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/wiring"
)

func TestInlineTrailingComments(t *testing.T) {
	for _, tc := range []struct{ line, want string }{
		{`"mcp": {} // empty`, "\"mcp\": {\n} // empty"},
		{`"mcp": {"a": 1}, /* } */`, "\"mcp\": {\n  \"a\": 1\n}, /* } */"},
		{`"mcp": {"a": 1 // c`, "\"mcp\": {\n  \"a\": 1 // c"},
	} {
		got, ok := wiring.OpenInlineBlock([]string{tc.line}, "mcp")
		if !ok || strings.Join(got, "\n") != tc.want {
			t.Errorf("%q expanded to %q, ok=%v", tc.line, got, ok)
		}
	}
}

func FuzzJSONCOpenInlineBlock(f *testing.F) {
	f.Add(`{} // empty`)
	f.Add(`{"a":1} /* c */`)
	f.Fuzz(func(t *testing.T, value string) {
		lines := strings.Split(`"mcp": `+value, "\n")
		got, ok := wiring.OpenInlineBlock(lines, "mcp")
		code, _, _ := wiring.JSONCCodeOf(value, false)
		if strings.HasPrefix(code, "{") && json.Valid([]byte(code)) && !strings.Contains(value, "\n") {
			if !ok {
				return
			}
			again, valid := wiring.OpenInlineBlock(got, "mcp")
			if !valid || !slices.Equal(got, again) {
				t.Fatalf("unstable expansion: %q then %q", got, again)
			}
		}
	})
}

func FuzzTOMLKeyPathAndHeader(f *testing.F) {
	f.Add(`[mcp_servers."a.b"]`)
	f.Fuzz(func(_ *testing.T, line string) {
		wiring.TOMLKeyPath(line)
		key, ok := wiring.TOMLMCPHeader(line, strings.TrimSpace)
		if ok {
			wiring.TOMLKeyPath(key)
		}
	})
}
