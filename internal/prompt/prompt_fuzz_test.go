package prompt

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPairedClauseSplitPreservesUppercaseInitials(t *testing.T) {
	cases := []struct {
		name       string
		ask        string
		wantLeft   string
		wantRight  string
		wantTemp   bool
		wantOK     bool
		wantEntity bool
	}{
		{
			name:       "Turkish dotted I expands byte length on lower",
			ask:        "İstanbul met Alice when Bob visited Ankara",
			wantLeft:   "İstanbul met Alice",
			wantRight:  "Bob visited Ankara",
			wantTemp:   true,
			wantOK:     true,
			wantEntity: true,
		},
		{
			name:       "Capital sharp S shrinks byte length on lower",
			ask:        "GROẞE Alice when Bob visited Berlin",
			wantLeft:   "GROẞE Alice",
			wantRight:  "Bob visited Berlin",
			wantTemp:   true,
			wantOK:     true,
			wantEntity: true,
		},
		{
			name:       "Expanding and shrinking runes cancel total byte length",
			ask:        "İstanbul ẞ Alice when Bob met Carol",
			wantLeft:   "İstanbul ẞ Alice",
			wantRight:  "Bob met Carol",
			wantTemp:   true,
			wantOK:     true,
			wantEntity: true,
		},
		{
			name:       "Uppercase separator with byte-length shift",
			ask:        "İstanbul Alice AND Bob",
			wantLeft:   "İstanbul Alice",
			wantRight:  "Bob",
			wantTemp:   false,
			wantOK:     true,
			wantEntity: true,
		},
		{
			name:       "Cyrillic temporal separator after dotted I",
			ask:        "İstanbul Алиса когда Боб приехал",
			wantLeft:   "İstanbul Алиса",
			wantRight:  "Боб приехал",
			wantTemp:   true,
			wantOK:     true,
			wantEntity: true,
		},
		{
			name:       "Cyrillic coordination separator after sharp S",
			ask:        "ẞ Алиса и Боб",
			wantLeft:   "ẞ Алиса",
			wantRight:  "Боб",
			wantTemp:   false,
			wantOK:     true,
			wantEntity: true,
		},
		{
			name:   "No separator",
			ask:    "İstanbul Alice visited Berlin",
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			left, right, isTemp, ok := PairedClauseSplit(tc.ask)
			if ok != tc.wantOK || isTemp != tc.wantTemp || left != tc.wantLeft || right != tc.wantRight {
				t.Fatalf("PairedClauseSplit(%q) = (%q, %q, %v, %v), want (%q, %q, %v, %v)",
					tc.ask, left, right, isTemp, ok, tc.wantLeft, tc.wantRight, tc.wantTemp, tc.wantOK)
			}
			if tc.wantOK {
				if !strings.HasPrefix(tc.ask, left) {
					t.Errorf("left %q is not a prefix of %q", left, tc.ask)
				}
				if !strings.HasSuffix(tc.ask, right) {
					t.Errorf("right %q is not a suffix of %q", right, tc.ask)
				}
				if tc.wantEntity && !CarriesMidSentenceEntity(left) {
					t.Errorf("expected CarriesMidSentenceEntity(%q) to be true", left)
				}
			}
		})
	}
}

func TestUnwrapEscapeHandling(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "escaped quote", in: `"a \"b\" c"`, want: `a "b" c`},
		{name: "escaped backslash preserved", in: `"path C:\\dir\\ file"`, want: `path C:\\dir\\ file`},
		{name: "escaped backslash before escaped quote", in: `"a\\\"b"`, want: `a\\"b`},
		{name: "trailing escaped quote rejected", in: `"abc\"`, want: `"abc\"`},
		{name: "unescaped inner quote rejected", in: `"a" and "b"`, want: `"a" and "b"`},
		{name: "whitespace inner rejected", in: `"   "`, want: `"   "`},
		{name: "escaped backslash before closing quote", in: `"abc\\"`, want: `abc\\`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Unwrap(tc.in); got != tc.want {
				t.Fatalf("Unwrap(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func FuzzUnwrap(f *testing.F) {
	seeds := []string{
		"",
		`"`,
		`""`,
		`"   "`,
		`"how did we install vllm?"`,
		` "fix \"foo\" bar now" `,
		`"path C:\\dir\\ is it here"`,
		`"a\\\"b"`,
		`"abc\\"`,
		`"ends escaped \"`,
		`"foo" and "bar"`,
		"\"multi\nline\"",
		`\"not quoted\"`,
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, p string) {
		got := Unwrap(p)
		if utf8.ValidString(p) && !utf8.ValidString(got) {
			t.Fatalf("Unwrap(%q) produced invalid UTF-8: %q", p, got)
		}
		if len(got) > len(p) {
			t.Fatalf("Unwrap(%q) grew input: len %d > %d", p, len(got), len(p))
		}
	})
}

func FuzzPromptEntities(f *testing.F) {
	seeds := []string{
		"",
		"İstanbul met Alice when Bob visited Ankara",
		"GROẞE Alice when Bob visited Berlin",
		"İstanbul ẞ Alice when Bob met Carol",
		"İstanbul Алиса когда Боб приехал",
		"when Alice met Bob",
		"Alice and Bob",
		"Alice и Боб",
		"between Monday and Tuesday",
		"между вчера и сегодня",
		"Alice or Bob before or after Paris",
		"advice about Berlin",
		"what did we decide earlier about Tokyo",
		"\xff when Alice",
		"Alice \xff and Bob",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, ask string) {
		left, right, _, ok := PairedClauseSplit(ask)
		if ok {
			if !strings.HasPrefix(ask, left) {
				t.Fatalf("PairedClauseSplit(%q): left %q is not an exact prefix", ask, left)
			}
			if !strings.HasSuffix(ask, right) {
				t.Fatalf("PairedClauseSplit(%q): right %q is not an exact suffix", ask, right)
			}
			if len(left) == 0 || len(right) == 0 || len(left)+len(right) >= len(ask) {
				t.Fatalf("PairedClauseSplit(%q): invalid split lengths left=%d right=%d total=%d",
					ask, len(left), len(right), len(ask))
			}
			if utf8.ValidString(ask) {
				if !utf8.ValidString(left) {
					t.Fatalf("PairedClauseSplit(%q): left %q is invalid UTF-8", ask, left)
				}
				if !utf8.ValidString(right) {
					t.Fatalf("PairedClauseSplit(%q): right %q is invalid UTF-8", ask, right)
				}
			}
		}

		_ = CarriesMidSentenceEntity(ask)
		_ = MidSentenceEntityTerm(ask, left)
		_ = HasBetweenCue(ask)
		_ = IsDisjunctiveQuery(ask)
		_ = IsOpenAdviceQuery(ask, nil)
		_ = IsFramingModifier(ask)
	})
}
