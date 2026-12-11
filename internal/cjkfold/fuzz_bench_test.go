package cjkfold

import (
	"strings"
	"testing"
	"unicode/utf8"
)

var (
	benchASCII            = strings.Repeat("The quick brown fox jumps over the lazy dog --flag=value 1234567890 ", 4)
	benchMixedCyrillicLat = strings.Repeat("hello world — привет мир — mixed Latin and Cyrillic identifier_name ", 4)
	benchCJKTraditional   = strings.Repeat("讀書漢語學習電腦網路開發測試記錄檔案目錄系統設定", 4)
	benchCJKSimplified    = strings.Repeat("读书汉语学习电脑网络开发测试记录档案目录系统设置", 4)
	benchSinkString       string
	benchSinkBool         bool
	benchSinkInt          int
)

func BenchmarkString(b *testing.B) {
	cases := []struct {
		name string
		in   string
	}{
		{"ASCII", benchASCII},
		{"MixedCyrillicLatin", benchMixedCyrillicLat},
		{"CJKTraditional", benchCJKTraditional},
		{"CJKSimplified", benchCJKSimplified},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				benchSinkString = String(tc.in)
			}
		})
	}
}

func BenchmarkHasCJK(b *testing.B) {
	cases := []struct {
		name string
		in   string
	}{
		{"ASCII", benchASCII},
		{"MixedCyrillicLatin", benchMixedCyrillicLat},
		{"CJK", benchCJKTraditional},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				benchSinkBool = HasCJK(tc.in)
			}
		})
	}
}

func BenchmarkCountCJK(b *testing.B) {
	cases := []struct {
		name string
		in   string
	}{
		{"ASCII", benchASCII},
		{"MixedCyrillicLatin", benchMixedCyrillicLat},
		{"CJK", benchCJKTraditional},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				benchSinkInt = CountCJK(tc.in)
			}
		})
	}
}

func TestStringASCIIZeroAllocs(t *testing.T) {
	allocs := testing.AllocsPerRun(100, func() {
		benchSinkString = String(benchASCII)
	})
	if allocs != 0 {
		t.Fatalf("String(ASCII) allocated %.0f times, want 0", allocs)
	}
}

func referenceString(s string) string {
	var changed bool
	runes := []rune(s)
	for i, r := range runes {
		if f := Rune(r); f != r {
			runes[i] = f
			changed = true
		}
	}
	if !changed {
		return s
	}
	return string(runes)
}

func FuzzCJKFoldString(f *testing.F) {
	seeds := []string{
		"",
		"hello world",
		benchASCII,
		"смысл",
		benchMixedCyrillicLat,
		"讀書",
		"漢語",
		"mix 車 and text",
		"only latin and 国 already simplified",
		"ステージングサーバー",
		"한국어 테스트",
		"\xff",
		"\x80\x81",
		"a\xff國b",
		"\xed\xa0\x80讀書",
		"讀\xff書",
		"薴",
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, s string) {
		want := referenceString(s)
		got := String(s)
		if got != want {
			t.Fatalf("String(%x) = %x, want %x", s, got, want)
		}
		// Some Unihan kSimplifiedVariant entries form 2-step chains (e.g. 薴 -> 苧 -> 苎),
		// so String(String(s)) is idempotent iff the reference table is idempotent on s.
		got2 := String(got)
		want2 := referenceString(want)
		if got2 != want2 {
			t.Fatalf("String(String(%x)) = %x, want %x", s, got2, want2)
		}
		if want2 == want && got2 != got {
			t.Fatalf("String(String(%x)) = %x, want %x (not idempotent)", s, got2, got)
		}
		if utf8.ValidString(s) && !utf8.ValidString(got) {
			t.Fatalf("String(%q) produced invalid UTF-8: %x", s, got)
		}
	})
}
