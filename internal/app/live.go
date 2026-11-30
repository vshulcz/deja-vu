package app

import "time"

// ShouldExcludeSession reports whether a session should be withheld from caller-scoped results
// because it is explicitly excluded or has not advanced past its fork shared-prefix cutoff.
func ShouldExcludeSession(id string, updated time.Time, excludeIDs map[string]bool, excludeUpTo map[string]time.Time) bool {
	if id == "" {
		return false
	}
	if excludeIDs[id] {
		return true
	}
	if cut, ok := excludeUpTo[id]; ok && !updated.After(cut) {
		return true
	}
	return false
}

// FilterSliceByLive filters s in place to exclude entries withheld by excludeIDs
// or excludeUpTo, preserving order and reusing s's backing array.
func FilterSliceByLive[T any](s []T, excludeIDs map[string]bool, excludeUpTo map[string]time.Time, meta func(T) (id string, updated time.Time)) []T {
	if len(excludeIDs) == 0 && len(excludeUpTo) == 0 {
		return s
	}
	filtered := s[:0]
	for _, item := range s {
		id, updated := meta(item)
		if ShouldExcludeSession(id, updated, excludeIDs, excludeUpTo) {
			continue
		}
		filtered = append(filtered, item)
	}
	return filtered
}
