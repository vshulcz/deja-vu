package main

import (
	"github.com/vshulcz/deja-vu/internal/app"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
)

// QueryScopeInput describes raw caller inputs used to resolve project, harness,
// and live-session exclusions consistently across CLI and MCP read paths.
type QueryScopeInput = app.QueryScopeInput

// QueryScope holds a normalized project/harness/live-session filter.
type QueryScope = app.QueryScope

func normalizeProjectName(project, fallbackCWD string) string {
	return app.NormalizeProjectName(project, fallbackCWD)
}

func resolveQueryScope(in QueryScopeInput) (QueryScope, error) {
	if in.IncludeLiveLineage && in.LiveLineageCut == nil {
		in.LiveLineageCut = liveLineageCut
	}
	if in.IncludeLiveLineage && in.CompactedCutoff == nil {
		in.CompactedCutoff = index.CompactedCutoff
	}
	if in.RemoteProjects == nil {
		in.RemoteProjects = remoteProjectsForScope(in.CWD)
	}
	return app.ResolveQueryScope(in)
}

func remoteProjectsForScope(cwd string) func(indexDir, remote string) []string {
	return func(indexDir, remote string) []string {
		pol := policy.Load()
		if cwd != "" {
			if pol.Ignored(cwd, "") {
				return nil
			}
			for _, p := range app.ProjectNamesForDir(cwd) {
				if pol.Ignored(cwd, p) {
					return nil
				}
			}
		}
		return index.ProjectsForRemote(indexDir, remote)
	}
}
