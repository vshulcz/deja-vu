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
