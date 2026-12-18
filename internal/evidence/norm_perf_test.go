package evidence

import (
	"fmt"
	"strings"
	"testing"
)

func referenceNorm(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "→ ")
	s = strings.TrimPrefix(s, "- ")
	s = strings.TrimPrefix(s, "…")
	s = strings.TrimSuffix(s, "…")
	s = strings.ReplaceAll(s, "*", "")
	s = strings.ReplaceAll(s, "`", "")
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func TestNormAndNormContainsDifferential(t *testing.T) {
	cases := []struct {
		name string
		s    string
		subs []string
	}{
		{
			name: "empty_and_spaces",
			s:    " \t\n\v\f\r ",
			subs: []string{"", "a", " "},
		},
		{
			name: "affixes_and_markers",
			s:    "  → - …Hello *World* `Code`…  ",
			subs: []string{"hello world code", "→", "code", "hello world "},
		},
		{
			name: "stars_and_backticks",
			s:    " * foo*bar `baz` * qux * ",
			subs: []string{"foobar baz qux", "foo*bar", "bar baz", "baz qux "},
		},
		{
			name: "unicode_and_cjk_spaces",
			s:    "\u00a0\u2003Привет\u3000МИР\u0085資料庫\tTEST\n",
			subs: []string{"привет мир", "мир 資料庫 test", "test"},
		},
		{
			name: "invalid_utf8",
			s:    "  hello \xff WORLD  ",
			subs: []string{"hello", "world", "\ufffd world"},
		},
		{
			name: "only_markers",
			s:    "→ * ` … ",
			subs: []string{"", "a"},
		},
		{
			name: "trailing_space_truncation",
			s:    "prefix   middle",
			subs: []string{"prefix ", "middle ", "prefix middle"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wantNorm := referenceNorm(tc.s)
			if got := Norm(tc.s); got != wantNorm {
				t.Fatalf("Norm(%q) = %q, want %q", tc.s, got, wantNorm)
			}
			for _, sub := range tc.subs {
				wantHas := strings.Contains(wantNorm, sub)
				if gotHas := NormContains(tc.s, sub); gotHas != wantHas {
					t.Fatalf("NormContains(%q, %q) = %v, want %v (norm=%q)", tc.s, sub, gotHas, wantHas, wantNorm)
				}
			}
		})
	}

	// Sweep needle placement across the 4096-byte sliding window boundary.
	const maxTarget = 60
	for padLen := 4030; padLen <= 4110; padLen++ {
		pad := strings.Repeat("aB* ", (padLen+3)/4)[:padLen]
		haystack := fmt.Sprintf("  %s  BOUNDARY   *NEEDLE*  `HERE`   TAIL  ", pad)
		wantNorm := referenceNorm(haystack)
		if got := Norm(haystack); got != wantNorm {
			t.Fatalf("padLen=%d: Norm mismatch at boundary", padLen)
		}
		needles := []string{
			"boundary needle here",
			"boundary needle ",
			"needle here tail",
			"needle here missing",
			"a b ",
			strings.Repeat("ab ", 90) + "boundary needle here", // > 256 bytes fallback
		}
		if len(needles[len(needles)-1]) > maxTarget*6 {
			needles[len(needles)-1] = strings.Repeat("ab ", 90) + "boundary"
		}
		for _, needle := range needles {
			wantHas := strings.Contains(wantNorm, needle)
			if gotHas := NormContains(haystack, needle); gotHas != wantHas {
				t.Fatalf("padLen=%d needle=%q: NormContains=%v, want %v", padLen, needle, gotHas, wantHas)
			}
		}
	}
}

func TestNormContainsZeroAlloc(t *testing.T) {
	chunk := "  UpperCase   *BOLD*   `CODE`   Message   Chunk  \n"
	haystack := strings.Repeat(chunk, (64*1024)/len(chunk)) + " UNIQUE_TARGET_NEEDLE_FOR_ZERO_ALLOC_STREAMING_CHECK_01234567"
	needle := referenceNorm("UNIQUE_TARGET_NEEDLE_FOR_ZERO_ALLOC_STREAMING_CHECK_01234567")
	if len(needle) > 60 {
		needle = string([]rune(needle)[:60])
	}

	allocsHit := testing.AllocsPerRun(10, func() {
		if !NormContains(haystack, needle) {
			t.Fatal("expected NormContains to find needle")
		}
	})
	if allocsHit != 0 {
		t.Fatalf("NormContains hit allocs=%.1f, want 0", allocsHit)
	}

	allocsMiss := testing.AllocsPerRun(10, func() {
		if NormContains(haystack, "absent-needle-value") {
			t.Fatal("unexpected match for absent needle")
		}
	})
	if allocsMiss != 0 {
		t.Fatalf("NormContains miss allocs=%.1f, want 0", allocsMiss)
	}
}

func TestNormContainsAnchorEdgeCases(t *testing.T) {
	pad := strings.Repeat("filler words around ", 20)
	cases := []struct {
		name string
		s    string
		sub  string
	}{
		{
			name: "kelvin_sign_anchor",
			s:    pad + "\u212aebabcafe" + pad,
			sub:  "kebabcafe",
		},
		{
			name: "turkish_capital_i_dot_anchor",
			s:    pad + "\u0130ndexed_item" + pad,
			sub:  "indexed_item",
		},
		{
			name: "markdown_stars_and_backticks_inside_anchor",
			s:    pad + "*bo`un*d`ary" + pad,
			sub:  "boundary",
		},
		{
			name: "kelvin_after_ellipsis",
			s:    pad + "…\u212aebabcafe",
			sub:  "kebabcafe",
		},
		{
			name: "uppercase_needle_no_false_positive",
			s:    pad + "roadmap",
			sub:  "Roadmap",
		},
		{
			name: "absent_anchor_with_individual_letters",
			s:    pad + "r o a d m a p",
			sub:  "roadmap",
		},
		{
			name: "cyrillic_mixed_case_and_markers",
			s:    strings.Repeat("тестовая строка и английский text ", 20) + "*ПРО`ДУК*том реально ПОЛЬЗУЮТСЯ",
			sub:  "продуктом реально пользуются",
		},
		{
			name: "cyrillic_absent",
			s:    strings.Repeat("продуктовые заметки и код на go ", 25),
			sub:  "пользователи ожидают релиз",
		},
		{
			name: "special_unicode_preimages",
			s:    pad + "\u0130nd \u212akb \u1e9eeta \u212bng \u01c5abc \u01c8abc \u01cbabc \u01f2abc \u03f4eta \u2126ega" + pad,
			sub:  "\u00dfeta",
		},
		{
			name: "all_ten_special_unicode_preimages",
			s:    pad + " \u0130ab \u212aab \u1e9eab \u212bab \u01c5ab \u01c8ab \u01cbab \u01f2ab \u03f4ab \u2126ab ",
			sub:  "iab",
		},
		{
			name: "greek_and_cjk",
			s:    strings.Repeat("hello world ", 25) + "Ελληνικά 日本語テスト",
			sub:  "ελληνικά 日本語テスト",
		},
		{
			name: "invalid_utf8_in_haystack_near_anchor",
			s:    pad + "тест\xffпродуктом",
			sub:  "тест\ufffdпродуктом",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := strings.Contains(Norm(tc.s), tc.sub)
			got := NormContains(tc.s, tc.sub)
			if got != want {
				t.Fatalf("NormContains(..., %q) = %v, want %v", tc.sub, got, want)
			}
		})
	}

	specialSubs := []struct {
		hay  string
		sub  string
		want bool
	}{
		{pad + "\u0130bc", "ibc", true},
		{pad + "\u212abc", "kbc", true},
		{pad + "\u1e9ebc", "\u00dfbc", true},
		{pad + "\u212bbc", "\u00e5bc", true},
		{pad + "\u01c5bc", "\u01c6bc", true},
		{pad + "\u01c8bc", "\u01c9bc", true},
		{pad + "\u01cbbc", "\u01ccbc", true},
		{pad + "\u01f2bc", "\u01f3bc", true},
		{pad + "\u03f4bc", "\u03b8bc", true},
		{pad + "\u2126bc", "\u03c9bc", true},
		{strings.Repeat("тест\xff", 60), "тест\ufffdтест", true},
	}
	for i, sc := range specialSubs {
		want := strings.Contains(Norm(sc.hay), sc.sub)
		got := NormContains(sc.hay, sc.sub)
		if want != sc.want || got != want {
			t.Fatalf("special case %d (%q): got=%v want=%v expected=%v", i, sc.sub, got, want, sc.want)
		}
	}

	cyrHaystack := strings.Repeat("Обычный русский текст и ASCII words in log ", 512) + "Продуктом Реально Пользуются Все"
	if allocs := testing.AllocsPerRun(10, func() {
		if !NormContains(cyrHaystack, "продуктом реально пользуются") {
			t.Fatal("expected Cyrillic NormContains hit")
		}
	}); allocs != 0 {
		t.Fatalf("Cyrillic NormContains hit allocs=%.1f, want 0", allocs)
	}
	if allocs := testing.AllocsPerRun(10, func() {
		if NormContains(cyrHaystack, "несуществующая кириллица") {
			t.Fatal("unexpected Cyrillic NormContains hit")
		}
	}); allocs != 0 {
		t.Fatalf("Cyrillic NormContains miss allocs=%.1f, want 0", allocs)
	}
}
