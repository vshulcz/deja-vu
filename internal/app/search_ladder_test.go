package app

import (
	"reflect"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
)

func TestApplySearchLadderAndResult(t *testing.T) {
	variants := map[string][]string{"tok": {"toks"}}
	unread := &query.Unread{Sessions: 2}

	t.Run("exact", func(t *testing.T) {
		var opts search.Options
		got := ApplySearchLadder(&opts, SearchLadderInput{})
		if got != RungExact || opts.Stemmed || opts.Fuzzy || opts.FuzzyVariants != nil {
			t.Fatalf("rung=%v opts=%+v", got, opts)
		}
	})

	t.Run("neighbour", func(t *testing.T) {
		var opts search.Options
		got := ApplySearchLadder(&opts, SearchLadderInput{Neighbour: true, Variants: variants})
		if got != RungNeighbour || !opts.Stemmed || opts.Fuzzy || !reflect.DeepEqual(opts.FuzzyVariants, variants) {
			t.Fatalf("rung=%v opts=%+v", got, opts)
		}
	})

	t.Run("stemmed", func(t *testing.T) {
		var opts search.Options
		got := ApplySearchLadder(&opts, SearchLadderInput{Stemmed: true, Variants: variants})
		if got != RungStemmed || !opts.Stemmed || opts.Fuzzy || !reflect.DeepEqual(opts.FuzzyVariants, variants) {
			t.Fatalf("rung=%v opts=%+v", got, opts)
		}
	})

	t.Run("fuzzy", func(t *testing.T) {
		var opts search.Options
		got := ApplySearchLadder(&opts, SearchLadderInput{Fuzzy: true, Variants: variants})
		if got != RungFuzzy || !opts.Fuzzy || opts.Stemmed || !reflect.DeepEqual(opts.FuzzyVariants, variants) {
			t.Fatalf("rung=%v opts=%+v", got, opts)
		}
	})

	t.Run("close tier propagates variants without ladder flags", func(t *testing.T) {
		var opts search.Options
		got := ApplySearchResult(&opts, SearchLadderInput{
			Tier:     search.TierClose,
			Variants: variants,
			Unread:   unread,
		})
		if got != RungExact || opts.Tier != search.TierClose || opts.Unread != unread || !reflect.DeepEqual(opts.FuzzyVariants, variants) {
			t.Fatalf("rung=%v opts=%+v", got, opts)
		}
	})
}

func TestWithoutScopedSessionsAndUnreadHelpers(t *testing.T) {
	s1 := model.Session{Harness: "codex", ID: "s1"}
	s2 := model.Session{Harness: "codex", ID: "s2"}
	sessions := []model.Session{s1, s2}

	if got := WithoutScopedSessions(sessions, nil); len(got) != 2 {
		t.Fatalf("nil unread returned %d sessions, want 2", len(got))
	}
	if got := WithoutScopedSessions(sessions, &query.Unread{}); len(got) != 2 {
		t.Fatalf("empty scoped returned %d sessions, want 2", len(got))
	}
	got := WithoutScopedSessions(sessions, &query.Unread{
		Scoped: map[string]bool{model.SessionKey("codex", "s1"): true},
	})
	if len(got) != 1 || got[0].ID != "s2" {
		t.Fatalf("filtered = %+v, want [s2]", got)
	}

	if UnreadWithheld(nil) != 0 || UnreadEstimated(nil) || UnreadSessions(nil) != 0 {
		t.Fatalf("nil unread helpers must return zero values")
	}
	u := &query.Unread{Withheld: 4, Estimated: true, Sessions: 7}
	if UnreadWithheld(u) != 4 || !UnreadEstimated(u) || UnreadSessions(u) != 7 {
		t.Fatalf("unread helpers = (%d, %v, %d), want (4, true, 7)", UnreadWithheld(u), UnreadEstimated(u), UnreadSessions(u))
	}
}
