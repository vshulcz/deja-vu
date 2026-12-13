package search

import (
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestPromptPickerForwardsOrderedTermsToFocus(t *testing.T) {
	mkSess := func(id string) model.Session {
		msgs := make([]model.Message, 20)
		for i := range msgs {
			msgs[i] = model.Message{Role: "user", Text: "common routine chatter"}
		}
		msgs[10] = model.Message{Role: "assistant", Text: "rare_ident and explicit_rare settled"}
		return model.Session{
			ID:       id,
			Harness:  "claude",
			Project:  "/repo",
			Updated:  time.Now().Add(-time.Hour),
			Messages: msgs,
		}
	}

	t.Run("derives IDF order via ordered()", func(t *testing.T) {
		var gotTerms []string
		pk := &PromptPicker{
			Terms:       []string{"common", "rare_ident"},
			Asked:       "what happened with rare_ident in common code",
			IDFOf:       map[string]float64{"common": 0.4, "rare_ident": 4.8},
			TopIDF:      4.8,
			MaxMessages: 10,
			Focus: func(s model.Session, terms []string) model.Session {
				gotTerms = append([]string(nil), terms...)
				return s
			},
			DigestBudget: func(bool) int { return 600 },
		}
		pk.Pick([]model.Session{mkSess("s1")}, []int{2}, []int{1}, []int{1})
		if len(gotTerms) == 0 || gotTerms[0] != "rare_ident" {
			t.Fatalf("Focus received %v, want rare_ident first via p.ordered()", gotTerms)
		}
	})

	t.Run("prefers explicit OrderedTerms", func(t *testing.T) {
		var gotTerms []string
		pk := &PromptPicker{
			Terms:        []string{"common", "rare_ident"},
			OrderedTerms: []string{"explicit_rare", "common"},
			Asked:        "what happened with explicit_rare in common code",
			IDFOf:        map[string]float64{"common": 0.4, "rare_ident": 4.8, "explicit_rare": 4.9},
			TopIDF:       4.9,
			MaxMessages:  10,
			Focus: func(s model.Session, terms []string) model.Session {
				gotTerms = append([]string(nil), terms...)
				return s
			},
			DigestBudget: func(bool) int { return 600 },
		}
		pk.Pick([]model.Session{mkSess("s2")}, []int{2}, []int{1}, []int{1})
		if len(gotTerms) == 0 || gotTerms[0] != "explicit_rare" {
			t.Fatalf("Focus received %v, want explicit_rare first from OrderedTerms", gotTerms)
		}
	})
}
