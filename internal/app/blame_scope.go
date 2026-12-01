package app

import (
	"path/filepath"
	"strings"

	"github.com/vshulcz/deja-vu/internal/search"
)

// BlameScopeResult summarizes blame hits after restricting to the current
// checkout scope, keeping all hits with OnlyElsewhere set when none match.
type BlameScopeResult struct {
	Filtered      []search.BlameHit
	Elsewhere     int
	OnlyElsewhere bool
}

// TargetInsideCheckout reports whether fullPath resides within cwd (including
// cwd itself) rather than escaping via parent or sibling paths.
func TargetInsideCheckout(cwd, fullPath string) bool {
	if strings.TrimSpace(cwd) == "" || strings.TrimSpace(fullPath) == "" {
		return false
	}
	rel, err := filepath.Rel(cwd, fullPath)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// FilterBlameByScope restricts hits to projects matching scope when matches
// exist, otherwise returning all hits alongside Elsewhere and OnlyElsewhere.
func FilterBlameByScope(hits []search.BlameHit, scope []string) BlameScopeResult {
	if len(scope) == 0 {
		return BlameScopeResult{Filtered: hits}
	}
	var in []search.BlameHit
	for _, h := range hits {
		if ProjectMatches(h.Session.Project, scope) {
			in = append(in, h)
		}
	}
	elsewhere := len(hits) - len(in)
	if len(in) > 0 {
		return BlameScopeResult{
			Filtered:  in,
			Elsewhere: elsewhere,
		}
	}
	return BlameScopeResult{
		Filtered:      hits,
		Elsewhere:     elsewhere,
		OnlyElsewhere: len(hits) > 0,
	}
}
