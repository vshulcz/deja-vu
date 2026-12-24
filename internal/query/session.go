package query

import "strings"

// SessionMatches reports whether a --session selector matches a session.
// Plain selectors match ID or OrigID prefixes; harness:prefix selectors
// restrict the match to that harness.
func SessionMatches(harness, id, origID, want string) bool {
	if want == "" {
		return true
	}
	if strings.HasPrefix(id, want) || (origID != "" && strings.HasPrefix(origID, want)) {
		return true
	}
	h, rest, ok := strings.Cut(want, ":")
	if !ok || h == "" || rest == "" {
		return false
	}
	return strings.EqualFold(harness, h) && (strings.HasPrefix(id, rest) || (origID != "" && strings.HasPrefix(origID, rest)))
}
