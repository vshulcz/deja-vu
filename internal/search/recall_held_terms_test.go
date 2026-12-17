package search

import (
	"slices"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestSessionHeldTermsDifferential(t *testing.T) {
	sessions := []struct {
		name  string
		s     model.Session
		terms []string
	}{
		{
			name: "empty_terms",
			s: model.Session{
				Title:    "alpha beta",
				Messages: []model.Message{{Role: "user", Text: "gamma"}},
			},
			terms: nil,
		},
		{
			name: "title_only_and_order_preservation",
			s: model.Session{
				Title: "Title Alpha Note",
				Messages: []model.Message{
					{Role: "user", Text: "second msg has omega and bikes"},
					{Role: "assistant", Text: "first term indexer appeared later; rapid apis must not match api"},
				},
			},
			terms: []string{"indexed", "", "alpha", "api", "bike", "missing"},
		},
		{
			name: "cyrillic_stem_and_e_inflection",
			s: model.Session{
				Messages: []model.Message{
					{Role: "user", Text: "Индексацию перенесли в фоновый воркер"},
					{Role: "assistant", Text: "it makes the build faster"},
				},
			},
			terms: []string{"индексация", "make", "worker"},
		},
		{
			name: "cjk_and_fullwidth_fold",
			s: model.Session{
				Title: "数据库出现死锁排查",
				Messages: []model.Message{
					{Role: "user", Text: "状态码 ４０４ 且 资料库 报错"},
				},
			},
			terms: []string{"404", "資料庫", "死锁", "500"},
		},
		{
			name: "short_term_whole_word_boundaries",
			s: model.Session{
				Messages: []model.Message{
					{Role: "assistant", Text: "order的redis连接 failed at test"},
				},
			},
			terms: []string{"redis", "order", "test", "fail"},
		},
	}

	for _, tc := range sessions {
		t.Run(tc.name, func(t *testing.T) {
			var want []string
			for _, term := range tc.terms {
				if TextCarriesTerm(tc.s.Title, term) {
					want = append(want, term)
					continue
				}
				for _, m := range tc.s.Messages {
					if TextCarriesTerm(m.Text, term) {
						want = append(want, term)
						break
					}
				}
			}
			got := SessionHeldTerms(tc.s, tc.terms)
			if !slices.Equal(got, want) {
				t.Fatalf("SessionHeldTerms(...) = %v, want %v", got, want)
			}
		})
	}
}
