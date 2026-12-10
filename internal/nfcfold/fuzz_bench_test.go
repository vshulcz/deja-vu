package nfcfold

import (
	"strings"
	"testing"
	"unicode/utf8"
)

var (
	benchASCII       = strings.Repeat("The quick brown fox jumps over the lazy dog --flag=value 1234567890 ", 4)
	benchNFCJapanese = strings.Repeat("日本語のパーサーとインデックス設定ファイルを確認する", 4)
	benchNFDLatin    = strings.Repeat("cafe\u0301 nai\u0308ve pin\u0303ata Zu\u0308rich fac\u0327ade ", 4)
	benchNFDKana     = strings.Repeat("\u304b\u3099\u306f\u309a\u30c6\u3099\u30b7\u3099\u30e3\u30a6\u3099\u30cf\u309a\u30fc\u30b5\u30fc ", 4)
	benchNFDHangul   = strings.Repeat("\u1112\u1161\u11ab\u1100\u1173\u11af \u1103\u1166\u110c\u1161\u1107\u1172 ", 4)
	benchSinkString  string
)

func BenchmarkCompose(b *testing.B) {
	cases := []struct {
		name string
		in   string
	}{
		{"ASCII", benchASCII},
		{"NFCJapanese", benchNFCJapanese},
		{"NFDLatin", benchNFDLatin},
		{"NFDKana", benchNFDKana},
		{"NFDHangul", benchNFDHangul},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				benchSinkString = Compose(tc.in)
			}
		})
	}
}

func TestComposeASCIIZeroAllocs(t *testing.T) {
	allocs := testing.AllocsPerRun(100, func() {
		benchSinkString = Compose(benchASCII)
	})
	if allocs != 0 {
		t.Fatalf("Compose(ASCII) allocated %.0f times, want 0", allocs)
	}
}

func TestComposeNoCombiningZeroAllocs(t *testing.T) {
	allocs := testing.AllocsPerRun(100, func() {
		benchSinkString = Compose(benchNFCJapanese)
	})
	if allocs != 0 {
		t.Fatalf("Compose(NFCJapanese) allocated %.0f times, want 0", allocs)
	}
}

func TestComposeKanaVoicedMarks(t *testing.T) {
	cases := []struct {
		name, nfd, nfc string
	}{
		{"hiragana ga", "\u304b\u3099", "\u304c"},
		{"hiragana pa", "\u306f\u309a", "\u3071"},
		{"hiragana vu", "\u3046\u3099", "\u3094"},
		{"hiragana iteration voiced", "\u309d\u3099", "\u309e"},
		{"katakana ga", "\u30ab\u3099", "\u30ac"},
		{"katakana pa", "\u30cf\u309a", "\u30d1"},
		{"katakana vu", "\u30a6\u3099", "\u30f4"},
		{"katakana va", "\u30ef\u3099", "\u30f7"},
		{"katakana iteration voiced", "\u30fd\u3099", "\u30fe"},
		{"apfs filename", "\u30c6\u3099\u30b7\u3099\u30e3\u30a6\u3099_\u30cf\u309a\u30fc\u30b5\u30fc.go", "\u30c7\u30b8\u30e3\u30f4_\u30d1\u30fc\u30b5\u30fc.go"},
	}
	for _, c := range cases {
		if c.nfd == c.nfc {
			t.Fatalf("%s: nfd and nfc are identical bytes", c.name)
		}
		if got := Compose(c.nfd); got != c.nfc {
			t.Errorf("%s: Compose(%+q) = %+q, want %+q", c.name, c.nfd, got, c.nfc)
		}
		if got := Compose(c.nfc); got != c.nfc {
			t.Errorf("%s: Compose(NFC) changed it to %+q", c.name, got)
		}
	}
	if got := Compose("a\u3099"); got != "a\u3099" {
		t.Errorf("non-composable base + U+3099 changed: %+q", got)
	}
	if got := Compose("\u3099\u304b"); got != "\u3099\u304b" {
		t.Errorf("leading U+3099 changed: %+q", got)
	}
}

func TestComposeHangulJamo(t *testing.T) {
	cases := []struct {
		name, nfd, nfc string
	}{
		{"hangul LV", "\u1112\u1161", "\ud558"},
		{"hangul LVT", "\u1112\u1161\u11ab", "\ud55c"},
		{"hangul LV plus T", "\ud558\u11ab", "\ud55c"},
		{"hangul word", "\u1112\u1161\u11ab\u1100\u1173\u11af", "\ud55c\uae00"},
		{"hangul LVT trailing T stays", "\ud55c\u11ab", "\ud55c\u11ab"},
	}
	for _, c := range cases {
		if got := Compose(c.nfd); got != c.nfc {
			t.Errorf("%s: Compose(%+q) = %+q, want %+q", c.name, c.nfd, got, c.nfc)
		}
		if got := Compose(c.nfc); got != c.nfc {
			t.Errorf("%s: Compose(NFC) changed it to %+q", c.name, got)
		}
	}
}

func referenceCompose(s string) string {
	runes := []rune(s)
	out := make([]rune, 0, len(runes))
	changed := false
	for _, r := range runes {
		if len(out) > 0 {
			prev := out[len(out)-1]
			if c, ok := composeHangul(prev, r); ok {
				out[len(out)-1] = c
				changed = true
				continue
			}
			if c, ok := compose[[2]rune{prev, r}]; ok {
				out[len(out)-1] = c
				changed = true
				continue
			}
		}
		out = append(out, r)
	}
	if !changed {
		return s
	}
	return string(out)
}

func FuzzCompose(f *testing.F) {
	seeds := []string{
		"",
		"hello world",
		benchASCII,
		"cafe\u0301",
		"caf\u00e9",
		"\u0065\u0323\u0302",
		"\u0627\u0653",
		"\u304b\u3099",
		"\u306f\u309a",
		"\u30a6\u3099",
		"\u30c6\u3099\u30b7\u3099\u30e3\u30a6\u3099",
		"\u1112\u1161\u11ab\u1100\u1173\u11af",
		"\ud558\u11ab",
		"\ud55c\u11ab",
		"\u0301abc",
		"\u3099\u304b",
		"\xff",
		"a\xff\u304b\u3099b",
		"\xed\xa0\x80cafe\u0301",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, s string) {
		got := Compose(s)
		want := referenceCompose(s)
		if got != want {
			t.Fatalf("Compose(%x) = %x, want %x", s, got, want)
		}
		got2 := Compose(got)
		if got2 != got {
			t.Fatalf("Compose(Compose(%x)) = %x, want %x (not idempotent)", s, got2, got)
		}
		if utf8.ValidString(s) && !utf8.ValidString(got) {
			t.Fatalf("Compose(%q) produced invalid UTF-8: %x", s, got)
		}
	})
}
