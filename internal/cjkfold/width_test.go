package cjkfold

import "testing"

func TestWidth(t *testing.T) {
	cases := map[rune]rune{
		'Ａ': 'A', 'ｚ': 'z', '４': '4', '！': '!', '～': '~', '　': ' ',
		'a': 'a', '中': '中', 'ｱ': 'ｱ', '｟': '｟',
	}
	for in, want := range cases {
		if got := Width(in); got != want {
			t.Errorf("Width(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWidthString(t *testing.T) {
	cases := map[string]string{
		"":            "",
		"plain ascii": "plain ascii",
		"中文没有全角":      "中文没有全角",
		"ＡＰＩ返回４０４":    "API返回404",
		"（config）　ok": "(config) ok",
	}
	for in, want := range cases {
		if got := WidthString(in); got != want {
			t.Errorf("WidthString(%q) = %q, want %q", in, got, want)
		}
	}
}
