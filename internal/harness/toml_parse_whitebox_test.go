package harness

// White-box unit tests for unexported helpers in toml_parse.go.
// These run in package harness so they can reach parseTOMLDottedKey and
// unescapeTOMLBasicString directly, covering branches that the public-API
// tests in toml_fuzz_test.go cannot easily exercise in isolation.

import (
	"reflect"
	"testing"
)

func TestParseTOMLDottedKey(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []string
	}{
		// Bare single-segment keys.
		{"a", []string{"a"}},
		{"abc", []string{"abc"}},
		{"a-b_1", []string{"a-b_1"}},
		{"123", []string{"123"}},

		// Double-quoted single-segment keys.
		{`"hello"`, []string{"hello"}},
		{`"a b"`, []string{"a b"}},

		// Single-quoted single-segment keys (no escape processing in TOML).
		{"'hello'", []string{"hello"}},
		{"'a.b'", []string{"a.b"}},
		{"'raw/path'", []string{"raw/path"}},

		// Multi-segment dotted keys.
		{"a.b", []string{"a", "b"}},
		{"a.b.c", []string{"a", "b", "c"}},
		{`"x"."y"`, []string{"x", "y"}},
		{"'p'.'q'", []string{"p", "q"}},
		{`a."b".c`, []string{"a", "b", "c"}},

		// Whitespace around dots.
		{"a . b", []string{"a", "b"}},
		{"  a  .  b  ", []string{"a", "b"}},
		{"a.  b", []string{"a", "b"}},

		// Quoted segment with TOML escape sequences.
		{`"\n"`, []string{"\n"}},
		{`"\t"`, []string{"\t"}},
		{`"\r"`, []string{"\r"}},
		{`"\f"`, []string{"\f"}},
		{`"\b"`, []string{"\b"}},
		{`"\\"`, []string{"\\"}},
		{`"\""`, []string{`"`}},
		{`"\e"`, []string{"\x1b"}},
		{`"A"`, []string{"A"}},
		{`"\U00000041"`, []string{"A"}},
		{`"é"`, []string{"é"}},

		// Empty input returns empty slice (not nil).
		{"", nil},
	} {
		got := parseTOMLDottedKey(tc.in)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("parseTOMLDottedKey(%q) = %v; want %v", tc.in, got, tc.want)
		}
	}
}

func TestParseTOMLDottedKeyErrors(t *testing.T) {
	for _, bad := range []string{
		".",              // leading dot
		".a",             // leading dot
		"a.",             // trailing dot
		"a..b",           // consecutive dots
		`"a""b"`,         // missing dot between quoted segments
		`"a"b`,           // bare character after quoted segment
		"a@b",            // invalid bare key character
		"a b",            // space between bare chars without a dot
		`"bad\qesc"`,     // unknown escape sequence
		`"\uD800"`,       // surrogate
		`"\uD8FF"`,       // surrogate
		`"\u004"`,        // \u with only 3 hex digits
		`"\U0000004"`,    // \U with only 7 hex digits
		`"\uGHIJ"`,       // \u with invalid hex
		`"\UGGGGGGGG"`,   // \U with invalid hex
		"\"unclosed",     // unterminated double-quoted key
		"'unclosed",      // unterminated single-quoted key
		"a\"b\"",         // bare prefix before opening quote
	} {
		if got := parseTOMLDottedKey(bad); got != nil {
			t.Errorf("parseTOMLDottedKey(%q) = %v; want nil", bad, got)
		}
	}
}

func TestUnescapeTOMLBasicString(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
		ok   bool
	}{
		// No escapes - fast path.
		{"hello", "hello", true},
		{"", "", true},
		{" ", " ", true},
		{"é", "é", true}, // multi-byte UTF-8, no backslash

		// All recognised single-character escapes.
		{"\\b", "\b", true},
		{"\\t", "\t", true},
		{"\\n", "\n", true},
		{"\\f", "\f", true},
		{"\\r", "\r", true},
		{"\\\"", "\"", true},
		{"\\\\", "\\", true},
		{"\\e", "\x1b", true},

		// \uXXXX Unicode escapes.
		{"\\u0041", "A", true},
		{"\\u00e9", "é", true},
		{"\\u0000", "\x00", true},

		// \UXXXXXXXX Unicode escapes.
		{"\\U00000041", "A", true},
		{"\\U0001F600", "\U0001F600", true},

		// Mix of literal text and escapes.
		{"hello\\nworld", "hello\nworld", true},
		{"a\\tb", "a\tb", true},
		{"pre\\u0041post", "preApost", true},

		// Errors: unknown escape.
		{"\\q", "", false},
		{"\\z", "", false},

		// Errors: truncated \u (fewer than 4 hex digits).
		{"\\u004", "", false},
		{"\\u", "", false},
		{"\\u00", "", false},

		// Errors: truncated \U (fewer than 8 hex digits).
		{"\\U0000004", "", false},
		{"\\U", "", false},

		// Errors: invalid hex in \u/\U.
		{"\\uGHIJ", "", false},
		{"\\UGGGGGGGG", "", false},

		// Errors: surrogate code points.
		{"\\uD800", "", false},
		{"\\uDFFF", "", false},
		{"\\uD83D", "", false},

		// Errors: code point above MaxRune via \U.
		{"\\U00200000", "", false},

		// Trailing backslash (incomplete escape).
		{"hello\\", "", false},
	} {
		got, ok := unescapeTOMLBasicString(tc.in)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("unescapeTOMLBasicString(%q) = (%q, %v); want (%q, %v)",
				tc.in, got, ok, tc.want, tc.ok)
		}
	}
}
