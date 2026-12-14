package search

import "testing"

// The postings key fullwidth forms as ASCII, so recall ranks a session that
// says ４０４ for a prompt naming 404. The surface check then had to agree, or
// it rejected the session the ranking chose.
func TestTermHitsFoldFullwidthForms(t *testing.T) {
	cases := []struct {
		text  string
		terms []string
		want  int
	}{
		{"the gateway returned ４０４ for ＡＰＩ calls", []string{"404", "api"}, 2},
		{"the gateway returned 404 for api calls", []string{"４０４", "ａｐｉ"}, 2},
		{"ｒｅｄｉｓ timed out", []string{"redis", "postgres"}, 1},
		// Folding does not loosen the word rule: ＲＡＰＩＤ is not api.
		{"ＲＡＰＩＤ recovery", []string{"api"}, 0},
		{"plain ascii", []string{"api"}, 0},
		// Glued to Chinese, where an unspaced neighbour is a word edge.
		{"登录接口返回４０４，ＡＰＩ路由是不是写错了", []string{"404", "api"}, 2},
		// Both folds at once: fullwidth and Traditional in one text.
		{"資料庫回傳５０３", []string{"资料库", "503"}, 2},
	}
	for _, c := range cases {
		if got := TermHitsLowered(lower(c.text), c.terms); got != c.want {
			t.Errorf("TermHitsLowered(%q, %v) = %d, want %d", c.text, c.terms, got, c.want)
		}
	}
}
