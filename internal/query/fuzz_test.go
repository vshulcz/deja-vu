package query

import (
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/cjkfold"
)

// queryPartsSeeds is the edge-case vocabulary the quote, CJK-compound,
// typographic and token tests already pin down, plus the malformed byte
// sequences a live transcript can carry (truncated Han, lone continuation
// bytes, surrogate halves, BOM-ish prefixes). Fuzzing starts from what the
// suite knows and mutates out from there; the invariants below are what hold
// for every input, not just these.
var queryPartsSeeds = []string{
	// Quoted phrases: complete, empty, unterminated, doubled, nested.
	`find "rate limit" bug`,
	`alpha "   " beta`,
	`foo "bar`,
	`""`,
	`"`,
	`a "b"c" d"`,
	`"rate "limit" x"`,
	`"a "b" c"`,
	`""""`,
	`"x" "x" "x"`,
	`"rate limit`,
	`rate limit"`,

	// Typographic quotes and dashes (#2117).
	"“retry”",
	"«retry»",
	"‘retry’",
	"—retry—",
	"the retry budget…",
	"retry’s budget",
	`retry's budget`,
	"dad|gift",
	"retry-budget retry_budget",
	"--re",

	// CJK compounds, bigrams and script mixing (#337, #492).
	"排查连接池在高并发下的内存泄漏和竞态条件",
	"排查連接池在高並發下的內存泄漏和競態條件",
	"为什么连接池会出现内存泄漏？",
	"为什么不「连接池」会出现？",
	"装订计数",
	"内存泄漏",
	"「内存泄漏」",
	"“内存泄漏”",
	"連接池与连接池",

	// Non-UTF8 and near-UTF8 bytes.
	"\xff",
	"\xff\xfe",
	"\x80abc",
	"abc\x80",
	"\xe4\xb8",         // truncated three-byte Han
	"\xe4\xb8\xad",     // 中
	"\xed\xa0\x80",     // UTF-16 surrogate half, hand-encoded
	"\xf0\x9f\x92\x94", // 💔
	"\"\xff\xfe\"",
	"\"a\xffb\"",
	"\"a\xffb",
	"\x00",
	"a\x00b",

	// Normalisation neighbours: Cyrillic ё, fullwidth, combining marks,
	// zero-width space, a lone variation selector.
	"ЁЖ ёж",
	"ＡＢＣ　ＤＥＦ",
	"a\u0301b",
	"\u200bzero\u200b",
	"\u2764\ufe0f",
	"\t\n\v\f\r ",
	"",
}

// FuzzQueryParts holds every QueryParts promise the issue asks for: no panic
// on arbitrary bytes, determinism, and that each emitted term and phrase is
// usable — valid UTF-8, already lowered, deduped, a substring of the query
// width-folded and lowered, and therefore something a record lowercased the same way can be searched for.
//
// The last check is the one with teeth: a query that no longer matches its own
// text is the #2117 class of bug, where typographic punctuation stayed glued
// to the word and the index held the plain one.
func FuzzQueryParts(f *testing.F) {
	for _, s := range queryPartsSeeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, q string) {
		terms, phrases := QueryParts(q)
		termsAgain, phrasesAgain := QueryParts(q)
		if !slices.Equal(terms, termsAgain) || !slices.Equal(phrases, phrasesAgain) {
			t.Fatalf("QueryParts(%q) is not deterministic:\n terms %q vs %q\nphrases %q vs %q",
				q, terms, termsAgain, phrases, phrasesAgain)
		}

		// QueryParts folds fullwidth forms to ASCII as the index keys them,
		// so a part is a substring of the folded query, not the raw one.
		low := Lower(cjkfold.WidthString(q))
		for _, kind := range []struct {
			name  string
			parts []string
		}{{"term", terms}, {"phrase", phrases}} {
			seen := make(map[string]bool, len(kind.parts))
			for _, part := range kind.parts {
				if part == "" {
					t.Fatalf("QueryParts(%q) emitted an empty %s", q, kind.name)
				}
				if seen[part] {
					t.Fatalf("QueryParts(%q) emitted duplicate %s %q", q, kind.name, part)
				}
				seen[part] = true
				if !utf8.ValidString(part) {
					t.Fatalf("QueryParts(%q) emitted a %s that is not UTF-8: %q", q, kind.name, part)
				}
				if got := Lower(part); got != part {
					t.Fatalf("QueryParts(%q) emitted a %s that is not lowered: %q -> %q", q, kind.name, part, got)
				}
				if !strings.Contains(low, part) {
					t.Fatalf("QueryParts(%q) emitted %s %q not found in Lower(WidthString(q)) %q", q, kind.name, part, low)
				}
			}
		}
		// A term is one word: no whitespace survives tokenisation. A phrase is
		// the quoted run with its edges trimmed, so inner spaces are expected.
		for _, term := range terms {
			if strings.ContainsFunc(term, unicode.IsSpace) {
				t.Fatalf("QueryParts(%q) emitted term %q containing whitespace", q, term)
			}
		}
		for _, phrase := range phrases {
			if strings.TrimSpace(phrase) != phrase {
				t.Fatalf("QueryParts(%q) emitted phrase %q with untrimmed edges", q, phrase)
			}
			if !hasLetterOrDigit(phrase) {
				t.Fatalf("QueryParts(%q) emitted phrase %q with no letter or digit", q, phrase)
			}
		}

		// Every query matches its own text: all parts are substrings of
		// the folded, lowered query, and MatchesParts folds the text the same
		// way. Empty output must still match nothing.
		got := MatchesParts(q, terms, phrases, nil)
		want := len(terms) > 0 || len(phrases) > 0
		if got != want {
			t.Fatalf("MatchesParts(q=%q, terms=%q, phrases=%q) = %v, want %v (self-match)",
				q, terms, phrases, got, want)
		}
	})
}

// matchesPartsSeeds pairs text with the queries that produced the existing
// suite's fixtures: phrase matching, typographic punctuation, CJK compounds,
// variants, and malformed UTF-8 on both sides.
var matchesPartsSeeds = []struct{ text, query string }{
	{"hit the rate limit today", `rate limit`},
	{"rate then limit", `"rate limit"`},
	{"the retry budget", "—retry—"},
	{"the retry budget", "“retry”"},
	{"装订计数在这里", "装订计数"},
	{"排查连接池在高并发下的内存泄漏", "为什么连接池会出现内存泄漏？"},
	{"the color is red", "colour"},
	{"some text", ""},
	{"", ""},
	{"", `"rate limit"`},
	{"\xff\xfe", "\xff"},
	{"abc\x80def", "\x80"},
	{"\xe4\xb8", "中"},
	{"ЁЖ", "ёж"},
	{"a\u0301b", "a\u0301b"},
}

// FuzzMatchesParts holds the other half: arbitrary text against parts cut from
// arbitrary query bytes. It asserts no panic, determinism, order/duplicate
// insensitivity, agreement with an independent containment check, and that a
// variants map only ever adds matches.
func FuzzMatchesParts(f *testing.F) {
	for _, s := range matchesPartsSeeds {
		f.Add(s.text, s.query)
	}
	f.Fuzz(func(t *testing.T, text, q string) {
		terms, phrases := QueryParts(q)

		first := MatchesParts(text, terms, phrases, nil)
		if second := MatchesParts(text, terms, phrases, nil); second != first {
			t.Fatalf("MatchesParts(%q, %q, %q, nil) not deterministic: %v then %v",
				text, terms, phrases, first, second)
		}

		// An independent statement of the contract: every part present, and
		// something to ask for at all.
		low := Lower(text)
		want := true
		for _, term := range terms {
			if !strings.Contains(low, term) {
				want = false
				break
			}
		}
		if want {
			for _, phrase := range phrases {
				if !strings.Contains(low, phrase) {
					want = false
					break
				}
			}
		}
		want = want && (len(terms) > 0 || len(phrases) > 0)
		if first != want {
			t.Fatalf("MatchesParts(%q, terms=%q, phrases=%q, nil) = %v, want %v",
				text, terms, phrases, first, want)
		}

		// Conjunction: order and repetition cannot change the answer.
		revTerms := slices.Clone(terms)
		slices.Reverse(revTerms)
		revPhrases := slices.Clone(phrases)
		slices.Reverse(revPhrases)
		if got := MatchesParts(text, revTerms, revPhrases, nil); got != first {
			t.Fatalf("MatchesParts(%q, reversed parts) = %v, want %v", text, got, first)
		}
		if len(terms) > 0 {
			doubled := append(slices.Clone(terms), terms...)
			if got := MatchesParts(text, doubled, phrases, nil); got != first {
				t.Fatalf("MatchesParts(%q, duplicated terms) = %v, want %v", text, got, first)
			}
		}

		// Empty slices are the same as nil: nothing to look for, no match.
		if MatchesParts(text, []string{}, []string{}, map[string][]string{}) {
			t.Fatalf("MatchesParts(%q, empty parts) matched", text)
		}

		// Variants are alternatives for a term: a term is satisfied by itself
		// or by any variant. Spell that out independently and check the map is
		// read by key, in no order, including keys no term names.
		matchesWith := func(variants map[string][]string) bool {
			for _, term := range terms {
				found := strings.Contains(low, term)
				for _, variant := range variants[term] {
					found = found || strings.Contains(low, variant)
				}
				if !found {
					return false
				}
			}
			for _, phrase := range phrases {
				if !strings.Contains(low, phrase) {
					return false
				}
			}
			return len(terms) > 0 || len(phrases) > 0
		}
		for _, variants := range []map[string][]string{
			nil,
			{},
			// A self-variant adds nothing; an unrelated key is never consulted.
			func() map[string][]string {
				v := map[string][]string{"": {q}, "unrelated": {text}}
				for _, term := range terms {
					v[term] = []string{term}
				}
				return v
			}(),
			func() map[string][]string {
				v := make(map[string][]string, len(terms))
				for _, term := range terms {
					v[term] = []string{"\u0000" + term, term + "\u0000"}
				}
				return v
			}(),
		} {
			if got := MatchesParts(text, terms, phrases, variants); got != matchesWith(variants) {
				t.Fatalf("MatchesParts(%q, terms=%q, phrases=%q, variants=%q) = %v, want %v",
					text, terms, phrases, variants, got, matchesWith(variants))
			}
		}
	})
}
