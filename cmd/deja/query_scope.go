package main

import "github.com/vshulcz/deja-vu/internal/app"

// QueryScopeInput describes raw caller inputs used to resolve project, harness,
// and live-session exclusions consistently across CLI and MCP read paths.
type QueryScopeInput = app.QueryScopeInput

// QueryScope holds a normalized project/harness/live-session filter.
type QueryScope = app.QueryScope

func resolveProjectInput(project, fallbackCWD string) (string, []string) {
	return app.ResolveProjectInput(project, fallbackCWD)
}

func normalizeProjectName(project, fallbackCWD string) string {
	return app.NormalizeProjectName(project, fallbackCWD)
}

func projectNamesForDir(cwd string) []string {
	return app.ProjectNamesForDir(cwd)
}

func resolveQueryScope(in QueryScopeInput) (QueryScope, error) {
	if in.IncludeLiveLineage && in.LiveLineageCut == nil {
		in.LiveLineageCut = liveLineageCut
	}
	return app.ResolveQueryScope(in)
}
