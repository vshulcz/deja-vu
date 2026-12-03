package app

import (
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
)

// SearchLadderInput carries retrieval ladder flags and unread metadata without
// pulling internal/index into internal/app.
type SearchLadderInput struct {
	Neighbour bool
	Stemmed   bool
	Fuzzy     bool
	Tier      string
	Variants  map[string][]string
	Unread    *query.Unread
}

// SearchLadderRung identifies which lexical fallback rung answered a search.
type SearchLadderRung int

const (
	// RungExact indicates the exact query rung answered.
	RungExact SearchLadderRung = iota
	// RungNeighbour indicates the co-occurrence neighbour rung answered.
	RungNeighbour
	// RungStemmed indicates the stemmed word-form rung answered.
	RungStemmed
	// RungFuzzy indicates the close-spelling fuzzy rung answered.
	RungFuzzy
)

// ApplySearchLadder propagates search-ladder state from in onto opts and
// reports which rung answered.
func ApplySearchLadder(opts *search.Options, in SearchLadderInput) SearchLadderRung {
	rung := RungExact
	switch {
	case in.Neighbour:
		rung = RungNeighbour
		opts.Stemmed = true
		opts.FuzzyVariants = in.Variants
	case in.Stemmed:
		rung = RungStemmed
		opts.Stemmed = true
		opts.FuzzyVariants = in.Variants
	case in.Fuzzy:
		rung = RungFuzzy
		opts.Fuzzy = true
		opts.FuzzyVariants = in.Variants
	}
	if in.Tier == search.TierClose && opts.FuzzyVariants == nil {
		opts.FuzzyVariants = in.Variants
	}
	return rung
}

// ApplySearchResult copies Tier, Unread metadata, and ladder flags from in
// onto opts and returns the matching rung.
func ApplySearchResult(opts *search.Options, in SearchLadderInput) SearchLadderRung {
	opts.Tier = in.Tier
	opts.Unread = in.Unread
	return ApplySearchLadder(opts, in)
}

// WithoutScopedSessions excludes sessions that retrieval read solely for
// project scoping so they do not enter ranking again.
func WithoutScopedSessions(sessions []model.Session, unread *query.Unread) []model.Session {
	if unread == nil || len(unread.Scoped) == 0 {
		return sessions
	}
	out := make([]model.Session, 0, len(sessions))
	for _, s := range sessions {
		if !unread.Scoped[s.Key()] {
			out = append(out, s)
		}
	}
	return out
}

// UnreadWithheld returns how many matching sessions trust policy kept out of
// the retrieval pool before ranking saw them.
func UnreadWithheld(unread *query.Unread) int {
	if unread == nil {
		return 0
	}
	return unread.Withheld
}

// UnreadEstimated reports whether UnreadSessions was scaled from a sample
// rather than counted per session.
func UnreadEstimated(unread *query.Unread) bool {
	return unread != nil && unread.Estimated
}

// UnreadSessions returns how many matching sessions retrieval left unread.
func UnreadSessions(unread *query.Unread) int {
	if unread == nil {
		return 0
	}
	return unread.Sessions
}
