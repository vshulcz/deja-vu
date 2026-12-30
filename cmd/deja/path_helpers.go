package main

import (
	"io"
	"path/filepath"
	"strings"

	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// projectScopeHint returns the scope suffix shared between project-filtered views.
func projectScopeHint(scope []string, widened bool) string {
	if name := howScopeName(scope); name != "" {
		return "— in " + name + " only; `--all-projects` looks at every project"
	}
	if widened {
		return "— nothing in this project; these are from other projects"
	}
	return ""
}

// dimFor dims a secondary line when w is a terminal that accepts colour.
func dimFor(w io.Writer, line string) string {
	if search.ColorOK(w) {
		return statDim + line + statReset
	}
	return line
}

// isScratch reports whether p is a transient or generated path to ignore in recall.
func isScratch(p string) bool {
	p = sources.CollapseWorktreePath(p)
	if sources.IsAgentScratchPath(p) {
		return true
	}
	for _, seg := range []string{
		"/node_modules/", "/.git/", "/testdata/fixtures/",
	} {
		if strings.Contains(p, seg) {
			return true
		}
	}
	lower := strings.ToLower(p)
	return strings.HasSuffix(lower, ".output") || strings.HasSuffix(lower, ".log")
}

// trimPath keeps the identifying tail of a path without leading home segments.
func trimPath(p string) string {
	parts := strings.FieldsFunc(filepath.Clean(p), func(r rune) bool {
		return r == '/' || r == '\\'
	})
	if len(parts) > 4 {
		return "…/" + strings.Join(parts[len(parts)-4:], "/")
	}
	return strings.Join(parts, "/")
}

// verbIs keeps singular/plural agreement on file counts.
func verbIs(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}
