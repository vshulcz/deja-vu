package doctor

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOffSwitchServerPattern(t *testing.T) {
	for _, c := range []struct {
		pattern, name string
		want          bool
	}{
		{"", "", true},
		{"", "deja", false},
		{"deja", "deja", true},
		{"deja", "Deja", false},
		{"deja", "deja_deja", false},
		{"deja_*", "deja_deja", true},
		{"*", "", true},
		{"**", "deja", true},
		{"*ja", "deja_deja", true},
		{"d*a*a", "deja", false},
		{"d?ja", "deja", true},
		{"deja?", "deja", false},
		{"d.ja", "deja", false},
		{"d?ja", "déja", true},
		{"d??ja", "déja", false},
		{"*?", "é", true},
		{"*é*", "déjà", true},
		{"\xff", "\xfe", false},
	} {
		if got := ServerPatternMatch(c.pattern, c.name); got != c.want {
			t.Errorf("ServerPatternMatch(%q, %q) = %v, want %v", c.pattern, c.name, got, c.want)
		}
	}
}

// Recursion doubled the work with every `*`, so a pattern like this one in a
// client's config held doctor up for good.
func TestOffSwitchServerPatternManyStars(t *testing.T) {
	done := make(chan bool, 1)
	go func() {
		done <- ServerPatternMatch(strings.Repeat("*a", 40)+"b", strings.Repeat("a", 200))
	}()
	select {
	case got := <-done:
		if got {
			t.Error("matched a name with no b in it")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still matching after 10s")
	}
}

func TestOffSwitchPiExtensionSeparators(t *testing.T) {
	const dir = "/home/x/.pi/agent"
	for _, e := range []string{
		"-extensions/deja.ts",
		"-./extensions/deja.ts",
		`-extensions\deja.ts`,
		`-.\extensions\deja.ts`,
		"-" + dir + "/extensions/deja.ts",
		"-" + strings.ReplaceAll(dir, "/", `\`) + `\extensions\deja.ts`,
		"!extensions/*",
		`!extensions\*`,
		`!.\extensions\deja.*`,
	} {
		if got := PiExtensionExcluded([]string{e}, dir); got != e {
			t.Errorf("PiExtensionExcluded(%q) = %q, want the entry itself", e, got)
		}
	}
	for _, entries := range [][]string{
		{`-extensions\other.ts`},
		{"!*", `+.\extensions\deja.ts`},
	} {
		if got := PiExtensionExcluded(entries, dir); got != "" {
			t.Errorf("PiExtensionExcluded(%q) = %q, want none", entries, got)
		}
	}
}

func TestOffSwitchTOMLClosingQuotes(t *testing.T) {
	for _, q := range []string{`"`, "'"} {
		triple := strings.Repeat(q, 3)
		for _, c := range []struct{ line, open, want string }{
			{"x = " + triple, "", triple},
			{"x = " + triple + triple, "", ""},
			{"end" + triple, triple, ""},
			// One or two quotes before the delimiter are the string's own.
			{"end" + triple + q, triple, ""},
			{"end" + triple + q + q, triple, ""},
			// A third is not: the next three open a string.
			{"end" + triple + q + q + triple, triple, triple},
		} {
			if got := TOMLStringOpenAfter(c.line, c.open); got != c.want {
				t.Errorf("TOMLStringOpenAfter(%q, %q) = %q, want %q", c.line, c.open, got, c.want)
			}
		}
	}
	got := TOMLCodeLines("a = \"\"\"\n[mcp_servers.deja]\n\"\"\"\"\"\n[real]")
	if want := []string{`a = """`, "", "", "[real]"}; !slices.Equal(got, want) {
		t.Errorf("TOMLCodeLines = %q, want %q", got, want)
	}
}
