package utf8cut

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestBytesBoundariesAndScripts(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		max  int
		want string
	}{
		{name: "negative", in: "hello", max: -3, want: ""},
		{name: "zero", in: "hello", max: 0, want: ""},
		{name: "empty", in: "", max: 10, want: ""},
		{name: "ascii_exact", in: "hello", max: 5, want: "hello"},
		{name: "ascii_cut", in: "hello", max: 3, want: "hel"},
		// Cyrillic: 2 bytes per rune ("привет" = 12 bytes).
		{name: "cyrillic_mid_rune", in: "привет", max: 5, want: "пр"},
		{name: "cyrillic_exact_rune", in: "привет", max: 4, want: "пр"},
		// CJK: 3 bytes per rune ("中文测试" = 12 bytes).
		{name: "cjk_below_first", in: "中文测试", max: 2, want: ""},
		{name: "cjk_mid_second", in: "中文测试", max: 5, want: "中"},
		{name: "cjk_exact_second", in: "中文测试", max: 6, want: "中文"},
		// 4-byte emoji ("a😀b" = 1 + 4 + 1 bytes).
		{name: "emoji_mid_1", in: "a😀b", max: 2, want: "a"},
		{name: "emoji_mid_3", in: "a😀b", max: 4, want: "a"},
		{name: "emoji_whole", in: "a😀b", max: 5, want: "a😀"},
		// Invalid trailing sequences must never survive at the cut point.
		{name: "trailing_incomplete_2byte", in: "abc\xd0", max: 10, want: "abc"},
		{name: "trailing_incomplete_3byte", in: "abc\xe4\xb8", max: 10, want: "abc"},
		{name: "trailing_invalid_byte_at_cut", in: "abc\xe4\xb8\xff", max: 5, want: "abc"},
		{name: "only_invalid_bytes", in: "\xff\xfe", max: 2, want: ""},
		// Explicit U+FFFD replacement rune (\xef\xbf\xbd) is valid UTF-8 and kept if it fits.
		{name: "valid_replacement_rune_kept", in: "a\ufffdb", max: 4, want: "a\ufffd"},
		{name: "valid_replacement_rune_split", in: "a\ufffdb", max: 3, want: "a"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Bytes(tc.in, tc.max)
			if got != tc.want {
				t.Fatalf("Bytes(%q, %d) = %q (%x), want %q (%x)", tc.in, tc.max, got, got, tc.want, tc.want)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("Bytes(%q, %d) returned invalid UTF-8: %x", tc.in, tc.max, got)
			}
			if tc.max >= 0 && len(got) > tc.max {
				t.Fatalf("Bytes(%q, %d) len = %d > max", tc.in, tc.max, len(got))
			}
		})
	}
}

func TestBytesPropertyAllCutIndices(t *testing.T) {
	t.Parallel()

	samples := []string{
		"",
		"ascii only",
		"Привет, мир! Кириллица",
		"你好世界日本語한국어",
		"a😀b🧪c👩‍💻d",
		"mixed: Пр中😀end",
	}
	for _, s := range samples {
		for n := -1; n <= len(s)+2; n++ {
			got := Bytes(s, n)
			if !utf8.ValidString(got) {
				t.Fatalf("Bytes(%q, %d) invalid UTF-8: %x", s, n, got)
			}
			if n <= 0 && got != "" {
				t.Fatalf("Bytes(%q, %d) = %q, want empty", s, n, got)
			}
			if n > 0 && len(got) > n {
				t.Fatalf("Bytes(%q, %d) exceeded limit: len=%d", s, n, len(got))
			}
			if !strings.HasPrefix(s, got) {
				t.Fatalf("Bytes(%q, %d) = %q is not a prefix of input", s, n, got)
			}
			// Maximal whole-rune prefix: including one more rune would exceed n.
			if n > 0 && len(got) < len(s) {
				_, nextSize := utf8.DecodeRuneInString(s[len(got):])
				if len(got)+nextSize <= n {
					t.Fatalf("Bytes(%q, %d) = %q left room for next rune of %d bytes", s, n, got, nextSize)
				}
			}
		}
	}
}

func TestBytesEllipsis(t *testing.T) {
	t.Parallel()

	if got := BytesEllipsis("hello", 5, "…"); got != "hello" {
		t.Fatalf("untruncated = %q, want hello", got)
	}
	if got := BytesEllipsis("hello world", 8, "…"); got != "hello…" {
		t.Fatalf("truncated = %q, want hello…", got)
	}
	// CJK: 3 bytes per rune; "…" is 3 bytes. max=9 allows 6 bytes (2 runes) + "…".
	if got := BytesEllipsis("中文测试内容", 9, "…"); got != "中文…" {
		t.Fatalf("cjk = %q, want 中文…", got)
	}
	// If room after reserving ellipsis fits no rune, return "".
	if got := BytesEllipsis("😀😀", 5, "…"); got != "" {
		t.Fatalf("tiny room for 4-byte rune = %q, want empty", got)
	}
	if got := BytesEllipsis("abcdef", 3, "…"); got != "" {
		t.Fatalf("room == len(ellipsis) = %q, want empty", got)
	}
	if got := BytesEllipsis("abcdef", 0, "…"); got != "" {
		t.Fatalf("zero max = %q, want empty", got)
	}
}

func TestRunesAndRunesEllipsis(t *testing.T) {
	t.Parallel()

	s := "П😀中x"
	if got := Runes(s, 0); got != "" {
		t.Fatalf("Runes(0) = %q, want empty", got)
	}
	if got := Runes(s, 2); got != "П😀" {
		t.Fatalf("Runes(2) = %q, want П😀", got)
	}
	if got := Runes(s, 10); got != s {
		t.Fatalf("Runes(10) = %q, want %q", got, s)
	}

	if got := RunesEllipsis("", 3, "…"); got != "" {
		t.Fatalf("RunesEllipsis(empty) = %q, want empty", got)
	}
	if got := RunesEllipsis("abcdef", 0, "…"); got != "" {
		t.Fatalf("RunesEllipsis(0) = %q, want empty", got)
	}
	if got := RunesEllipsis(s, 4, "…"); got != s {
		t.Fatalf("RunesEllipsis exact = %q, want %q", got, s)
	}
	if got := RunesEllipsis("П😀中xyz", 3, "…"); got != "П😀…" {
		t.Fatalf("RunesEllipsis(3) = %q, want П😀…", got)
	}
	if got := RunesEllipsis("abcdef", 1, "…"); got != "" {
		t.Fatalf("RunesEllipsis(1, …) = %q, want empty", got)
	}
	if got := RunesEllipsis("abcdef", 2, "..."); got != "" {
		t.Fatalf("RunesEllipsis(2, ...) = %q, want empty", got)
	}
}

func TestTailBytes(t *testing.T) {
	t.Parallel()

	samples := []string{
		"",
		"hello",
		"Привет, мир!",
		"中文测试内容",
		"a😀b🧪c",
		"mixed: Пр中😀end",
	}
	for _, s := range samples {
		for n := -1; n <= len(s)+2; n++ {
			got := TailBytes(s, n)
			if !utf8.ValidString(got) {
				t.Fatalf("TailBytes(%q, %d) invalid UTF-8: %x", s, n, got)
			}
			if n <= 0 && got != "" {
				t.Fatalf("TailBytes(%q, %d) = %q, want empty", s, n, got)
			}
			if n > 0 && len(got) > n {
				t.Fatalf("TailBytes(%q, %d) exceeded limit: len=%d", s, n, len(got))
			}
			if !strings.HasSuffix(s, got) {
				t.Fatalf("TailBytes(%q, %d) = %q is not a suffix of input", s, n, got)
			}
		}
	}

	if got := TailBytes("\x80\x80abc", 10); got != "abc" {
		t.Fatalf("leading continuation bytes = %q, want abc", got)
	}
	if got := TailBytes("a😀b", 4); got != "b" {
		t.Fatalf("TailBytes(a😀b, 4) = %q, want b", got)
	}
	if got := TailBytes("a😀b", 5); got != "😀b" {
		t.Fatalf("TailBytes(a😀b, 5) = %q, want 😀b", got)
	}
}

func TestWordsEllipsis(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		in       string
		maxRunes int
		ellipsis string
		want     string
	}{
		{name: "empty", in: "", maxRunes: 10, ellipsis: "…", want: ""},
		{name: "zero_max", in: "hello", maxRunes: 0, ellipsis: "…", want: ""},
		{name: "negative_max", in: "hello", maxRunes: -2, ellipsis: "…", want: ""},
		{name: "no_room_for_head", in: "hello", maxRunes: 1, ellipsis: "…", want: ""},
		{name: "ascii_untruncated", in: "hello world", maxRunes: 11, ellipsis: "…", want: "hello world"},
		{name: "cyrillic_untruncated", in: "аудит кода", maxRunes: 10, ellipsis: "…", want: "аудит кода"},
		{
			name:     "cyrillic_mid_word_backs_off",
			in:       "надо провести полный аудит по всему проекту и коду в несколько волн",
			maxRunes: 48,
			ellipsis: "…",
			want:     "надо провести полный аудит по всему проекту и…",
		},
		{
			name:     "cyrillic_trims_join_punctuation",
			in:       "надо провести полный аудит по всему проекту, коду и тестам",
			maxRunes: 46,
			ellipsis: "…",
			want:     "надо провести полный аудит по всему проекту…",
		},
		{
			name:     "whitespace_at_cut_trimmed",
			in:       "alpha beta gamma",
			maxRunes: 12,
			ellipsis: "…",
			want:     "alpha beta…",
		},
		{
			name:     "unbroken_cjk_falls_back_to_rune_cut",
			in:       "中文测试内容长句没有空格",
			maxRunes: 5,
			ellipsis: "…",
			want:     "中文测试…",
		},
		{
			name:     "unbroken_long_token_falls_back",
			in:       "prefix/" + strings.Repeat("a", 80),
			maxRunes: 40,
			ellipsis: "…",
			want:     "prefix/" + strings.Repeat("a", 32) + "…",
		},
		{
			name:     "combining_mark_not_split",
			in:       "cafe\u0301 latte",
			maxRunes: 5,
			ellipsis: "…",
			want:     "caf…",
		},
		{
			name:     "emoji_grapheme_not_split",
			in:       "go 🇺🇸 now",
			maxRunes: 5,
			ellipsis: "…",
			want:     "go…",
		},
		{
			name:     "trailing_invalid_bytes_sanitized",
			in:       "аудит кода\xff",
			maxRunes: 20,
			ellipsis: "…",
			want:     "аудит кода",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := WordsEllipsis(tc.in, tc.maxRunes, tc.ellipsis)
			if got != tc.want {
				t.Fatalf("WordsEllipsis(%q, %d, %q) = %q, want %q", tc.in, tc.maxRunes, tc.ellipsis, got, tc.want)
			}
			if !utf8.ValidString(got) {
				t.Fatalf("WordsEllipsis returned invalid UTF-8: %x", got)
			}
			if tc.maxRunes > 0 && utf8.RuneCountInString(got) > tc.maxRunes {
				t.Fatalf("WordsEllipsis rune count %d > %d", utf8.RuneCountInString(got), tc.maxRunes)
			}
		})
	}

	samples := []string{
		"",
		"short ascii",
		"надо провести полный аудит по всему проекту и коду",
		"中文测试内容长句没有空格",
		"a😀b🧪c e\u0301f 🇺🇸 end",
	}
	for _, s := range samples {
		for n := -1; n <= utf8.RuneCountInString(s)+2; n++ {
			got := WordsEllipsis(s, n, "…")
			if !utf8.ValidString(got) {
				t.Fatalf("WordsEllipsis(%q, %d) invalid UTF-8: %x", s, n, got)
			}
			if n <= 0 && got != "" {
				t.Fatalf("WordsEllipsis(%q, %d) = %q, want empty", s, n, got)
			}
			if n > 0 && utf8.RuneCountInString(got) > n {
				t.Fatalf("WordsEllipsis(%q, %d) rune count %d > %d", s, n, utf8.RuneCountInString(got), n)
			}
		}
	}
}
