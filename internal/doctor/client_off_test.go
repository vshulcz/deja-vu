package doctor

import (
	"testing"
)

func TestOffSwitchServerPatternMatch(t *testing.T) {
	cases := []struct {
		pattern string
		name    string
		want    bool
	}{
		{"", "", true},
		{"", "a", false},
		{"*", "", true},
		{"*", "deja", true},
		{"deja*", "deja_deja", true},
		{"*deja*", "my_deja_server", true},
		{"de?a", "deja", true},
		{"de?a", "de日本語a", false},
		{"d?ja", "d日ja", true},
		{"?*", "é", true},
		{"?", "é", true},
		{"??", "é", false},
		{"a*a*a*a*a*a*a*a*a*a*a*a*a*a*b", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", false},
		{"***a***b***", "xxxaayyybzzz", true},
	}
	for _, tc := range cases {
		if got := ServerPatternMatch(tc.pattern, tc.name); got != tc.want {
			t.Errorf("ServerPatternMatch(%q, %q) = %v, want %v", tc.pattern, tc.name, got, tc.want)
		}
	}
}

func TestOffSwitchPiExtensionExcluded(t *testing.T) {
	dir := "/home/user/.pi/agent"
	if got := PiExtensionExcluded([]string{`-.\extensions\deja.ts`}, dir); got != `-.\extensions\deja.ts` {
		t.Fatalf("windows relative exclude: got %q", got)
	}
	if got := PiExtensionExcluded([]string{`-extensions\deja.ts`}, dir); got != `-extensions\deja.ts` {
		t.Fatalf("windows bare relative exclude: got %q", got)
	}
	if got := PiExtensionExcluded([]string{"!*", `+.\extensions\deja.ts`}, dir); got != "" {
		t.Fatalf("windows +override should re-enable: got %q", got)
	}
	if got := PiExtensionExcluded([]string{`!extensions\*.ts`}, dir); got != `!extensions\*.ts` {
		t.Fatalf("windows glob exclude: got %q", got)
	}
	if got := PiExtensionExcluded([]string{`-` + dir + `/extensions/deja.ts`}, dir); got == "" {
		t.Fatalf("absolute exclude should match")
	}
}

func TestOffSwitchGeminiExtensionEnabled(t *testing.T) {
	if !GeminiExtensionEnabled([]string{"!/elsewhere/*"}, "/work/app") {
		t.Fatal("unrelated disable rule should not disable")
	}
	if GeminiExtensionEnabled([]string{"!/work/*"}, "/work/app") {
		t.Fatal("parent wildcard should disable")
	}
	if !GeminiExtensionEnabled([]string{"!/work/*", "/work/app/"}, "/work/app") {
		t.Fatal("exact re-enable should win")
	}
	if GeminiExtensionEnabled([]string{`!/work/*`}, `work\app`) {
		t.Fatal("backslash path should normalize to slash")
	}
}

func TestOffSwitchYAMLQuotes(t *testing.T) {
	if got := YAMLOpenQuote(`"closed"`); got != 0 {
		t.Fatalf("closed double quote: got %d", got)
	}
	if got := YAMLOpenQuote(`"open`); got != '"' {
		t.Fatalf("open double quote: got %d", got)
	}
	if got := YAMLOpenQuote(`'it''s open`); got != '\'' {
		t.Fatalf("open single quote with escape: got %d", got)
	}
	if got := YAMLOpenQuote(`plain`); got != 0 {
		t.Fatalf("unquoted: got %d", got)
	}
	if got := YAMLQuoteEnd(`foo\"bar"`, '"'); got != 8 {
		t.Fatalf("escaped quote end: got %d, want 8", got)
	}
}

func TestOffSwitchTOMLStringOpenAfterQuoteCap(t *testing.T) {
	// Per TOML v1.0, at most 2 extra quotes may precede the closing delimiter (5 total).
	// A 6th quote starts a new string rather than being swallowed into the closing delimiter.
	if got := TOMLStringOpenAfter(`foo"""""""""`, `"""`); got != `"""` {
		t.Fatalf("9 quotes after open basic multiline should re-open basic multiline: got %q", got)
	}
	if got := TOMLStringOpenAfter(`foo"""""`, `"""`); got != "" {
		t.Fatalf("5 quotes should close basic multiline cleanly: got %q", got)
	}
	if got := TOMLStringOpenAfter(`foo'''''''''`, `'''`); got != `'''` {
		t.Fatalf("9 single quotes after open literal multiline should re-open literal multiline: got %q", got)
	}
	if got := TOMLStringOpenAfter(`foo'''''`, `'''`); got != "" {
		t.Fatalf("5 single quotes should close literal multiline cleanly: got %q", got)
	}
	if got := TOMLStringOpenAfter(`a = "hello" # """`, ""); got != "" {
		t.Fatalf("commented triple quote should not open: got %q", got)
	}
	if got := TOMLStringOpenAfter(`a = 'unterminated`, ""); got != "" {
		t.Fatalf("unterminated single-line literal should return empty: got %q", got)
	}
	lines := TOMLCodeLines("a = \"\"\"\ninside = true\n\"\"\"\nb = 1")
	if lines[1] != "" || lines[3] != "b = 1" {
		t.Fatalf("unexpected TOMLCodeLines: %#v", lines)
	}
}
