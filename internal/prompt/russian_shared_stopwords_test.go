package prompt

import (
	"slices"
	"testing"

	"github.com/vshulcz/deja-vu/internal/query"
)

func TestRussianRecallDropsSharedFiller(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   string
		want []string
	}{
		{"reported question", "Слушай, глянь, пожалуйста, что там с тестами", []string{"тестами"}},
		{"polite imperatives", "Послушайте, посмотрите эту очередь kafka, подскажите", []string{"kafka", "очередь"}},
		{"pronouns and particles", "Ведь тебе только поэтому наших агентов", []string{"агентов"}},
		{"discourse", "Честно, не помню, но понимаю, что имеет смысл миграция pgbouncer", []string{"pgbouncer", "миграция"}},
		{"related nouns remain", "Слушатель сказителя просмотр дашборда", []string{"слушатель", "сказителя", "просмотр", "дашборда"}},
		{"compound subject", "Гляньте дата-центры", []string{"дата-центры"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Terms(tc.in)
			if !slices.Equal(got, tc.want) {
				t.Errorf("Terms(%q) = %v, want %v", tc.in, got, tc.want)
			}
			rel := query.RelevanceTerms(tc.in)
			for _, w := range tc.want {
				if !slices.Contains(rel, w) {
					t.Errorf("RelevanceTerms(%q) = %v, missing %q", tc.in, rel, w)
				}
			}
		})
	}
}

func TestRussianFillersAreSharedWithSearch(t *testing.T) {
	for _, w := range []string{
		"тебе", "тебя", "тобой", "эту", "этой", "этих", "всех", "наших", "нашим",
		"какую", "ведь", "только", "поэтому", "прямо", "посмотрите",
	} {
		if got := Terms(w + " биллинг"); !slices.Equal(got, []string{"биллинг"}) {
			t.Errorf("Terms with %q = %v, want only the subject", w, got)
		}
		if got := query.RelevanceTerms(w + " биллинг"); !slices.Equal(got, []string{"биллинг"}) {
			t.Errorf("RelevanceTerms with %q = %v, want only the subject", w, got)
		}
	}
	// Prompt-only discourse words and "почему" stay searchable in explicit queries.
	for _, w := range []string{
		"помню", "подскажи", "понимаю", "честно", "имеет", "смысл", "послушай", "гляньте", "почему",
	} {
		if got := Terms(w + " биллинг"); !slices.Equal(got, []string{"биллинг"}) {
			t.Errorf("Terms with %q = %v, want only the subject", w, got)
		}
		if got := query.RelevanceTerms(w + " биллинг"); !slices.Equal(got, []string{w, "биллинг"}) {
			t.Errorf("RelevanceTerms with %q = %v, want %q kept", w, got, w)
		}
	}
	// An explicit search can still name workflow objects that auto-recall skips.
	if got := query.RelevanceTerms("коммиты архитектура"); !slices.Equal(got, []string{"коммиты", "архитектура"}) {
		t.Errorf("explicit search lost its subject: %v", got)
	}
}
