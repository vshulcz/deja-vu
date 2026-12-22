package app

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// QueryScopeInput describes raw caller inputs used to resolve project, harness,
// and live-session exclusions consistently across CLI and MCP read paths.
type QueryScopeInput struct {
	IndexDir           string
	CWD                string
	Project            string
	Harness            string
	AllProjects        bool
	RespectGlobalEnv   bool
	IncludeLiveLineage bool
	LiveLineageCut     func(indexDir string) (map[string]bool, map[string]time.Time)
	CompactedCutoff    func(indexDir, sessionID string) (time.Time, bool)
	RemoteProjects     func(indexDir, remote string) []string
	Activation         string
}

// QueryScope holds a normalized project, harness, and live-session filter.
type QueryScope struct {
	CWD             string
	ProjectDir      string
	ExplicitProject string
	Harness         string
	Activation      string
	Projects        []string
	PrimaryProjects []string
	ExcludeIDs      map[string]bool
	ExcludeUpTo     map[string]time.Time
	ExcludeFrom     map[string]time.Time
	Global          bool
}

func appendUniqueScopeProject(dst []string, items ...string) []string {
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" || slices.Contains(dst, item) {
			continue
		}
		dst = append(dst, item)
	}
	return dst
}

func anyExcludedProject(names []string) bool {
	ex := sources.NewExcluder()
	return slices.ContainsFunc(names, ex.Match)
}

func hasWindowsDrivePrefix(s string) bool {
	if len(s) < 3 {
		return false
	}
	c := s[0]
	isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
	return isAlpha && s[1] == ':' && (s[2] == '/' || s[2] == '\\')
}

func pathProjectCandidatesFromString(raw string) []string {
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	if hasWindowsDrivePrefix(cleaned) {
		cleaned = cleaned[2:]
	}
	cleaned = strings.TrimPrefix(cleaned, "//")
	var segs []string
	for part := range strings.SplitSeq(cleaned, "/") {
		part = strings.TrimSpace(part)
		if part == "" || part == "." {
			continue
		}
		segs = append(segs, part)
	}
	if len(segs) == 0 {
		return nil
	}
	var out []string
	if len(segs) >= 2 {
		out = append(out, segs[len(segs)-2]+"/"+segs[len(segs)-1])
	}
	out = append(out, segs[len(segs)-1])
	return out
}

// ResolveProjectInput resolves a raw project flag or path into a cleaned local
// directory (when path-like) and normalized candidate project scope names.
func ResolveProjectInput(project, fallbackCWD string) (string, []string) {
	project = strings.TrimSpace(project)
	if project == "" {
		return "", nil
	}
	fallbackCWD = strings.TrimSpace(fallbackCWD)
	expanded := project
	expandedHome := false
	if project == "~" || strings.HasPrefix(project, "~/") || strings.HasPrefix(project, "~\\") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if project == "~" {
				expanded = home
			} else {
				rel := strings.ReplaceAll(project[2:], "\\", "/")
				expanded = filepath.Join(home, filepath.FromSlash(rel))
			}
			expandedHome = true
		}
	}
	if hasWindowsDrivePrefix(expanded) || strings.HasPrefix(expanded, "\\\\") {
		var dir string
		var names []string
		if runtime.GOOS == "windows" || filepath.IsAbs(expanded) {
			dir = filepath.Clean(expanded)
			names = appendUniqueScopeProject(names, ProjectNamesForDir(dir)...)
		}
		names = appendUniqueScopeProject(names, pathProjectCandidatesFromString(expanded)...)
		names = appendUniqueScopeProject(names, expanded, project)
		return dir, names
	}
	isRelDot := expanded == "." || expanded == ".." ||
		strings.HasPrefix(expanded, "./") || strings.HasPrefix(expanded, "../") ||
		strings.HasPrefix(expanded, ".\\") || strings.HasPrefix(expanded, "..\\")
	isAbsFS := filepath.IsAbs(expanded) || strings.HasPrefix(expanded, "/")
	isExistingSubdir := false
	if !expandedHome && !isRelDot && !isAbsFS && fallbackCWD != "" && strings.ContainsAny(expanded, "/\\") {
		cand := filepath.Join(fallbackCWD, filepath.FromSlash(strings.ReplaceAll(expanded, "\\", "/")))
		if fi, err := os.Stat(cand); err == nil && fi.IsDir() {
			expanded = cand
			isExistingSubdir = true
		}
	}
	if !expandedHome && !isRelDot && !isAbsFS && !isExistingSubdir {
		return "", []string{project}
	}
	if !filepath.IsAbs(expanded) && fallbackCWD != "" {
		expanded = filepath.Join(fallbackCWD, filepath.FromSlash(strings.ReplaceAll(expanded, "\\", "/")))
	}
	dir := filepath.Clean(expanded)
	names := ProjectNamesForDir(dir)
	names = appendUniqueScopeProject(names, sources.ClaudeProjectName(dir), dir, project)
	return dir, names
}

// NormalizeProjectName normalizes a raw project argument or directory path into
// the canonical project label when it resolves to a directory.
func NormalizeProjectName(project, fallbackCWD string) string {
	project = strings.TrimSpace(project)
	if project == "" {
		return ""
	}
	dir, names := ResolveProjectInput(project, fallbackCWD)
	if dir != "" {
		if p := sources.ClaudeProjectName(dir); p != "" {
			return p
		}
		if len(names) > 0 {
			return names[0]
		}
	}
	return project
}

// ProjectNamesForDir returns candidate project names ordered with the directory's
// human-facing label first.
func ProjectNamesForDir(cwd string) []string {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return nil
	}
	names := digest.ProjectNameCandidates(cwd)
	if label := digest.ProjectLabel(cwd); label != "" {
		names = append([]string{label}, slices.DeleteFunc(names, func(name string) bool { return name == label })...)
	}
	return names
}

// ResolveQueryScope normalizes project, harness, global-widening, and
// live-lineage filters from raw caller inputs.
func ResolveQueryScope(in QueryScopeInput) (QueryScope, error) {
	harness := strings.TrimSpace(in.Harness)
	if err := CheckHarness(&harness); err != nil {
		return QueryScope{}, err
	}
	project := strings.TrimSpace(in.Project)
	global := in.AllProjects || (in.RespectGlobalEnv && project == "" && os.Getenv("DEJA_RECALL_GLOBAL") == "1")
	var projectDir string
	var projects []string
	var primaryProjects []string
	if !global {
		if project != "" {
			projectDir, projects = ResolveProjectInput(project, in.CWD)
		} else {
			projects = ProjectNamesForDir(in.CWD)
			if len(projects) > 0 {
				primaryProjects = slices.Clone(projects)
				if in.IndexDir != "" && in.RemoteProjects != nil && !anyExcludedProject(primaryProjects) {
					if rem := sources.RepoRemoteForDir(in.CWD); rem != "" {
						projects = appendUniqueScopeProject(projects, in.RemoteProjects(in.IndexDir, rem)...)
					}
				}
			}
		}
	}
	scope := QueryScope{
		CWD:             in.CWD,
		ProjectDir:      projectDir,
		ExplicitProject: project,
		Harness:         harness,
		Activation:      in.Activation,
		Projects:        projects,
		PrimaryProjects: primaryProjects,
		Global:          global,
	}
	if in.IncludeLiveLineage && in.IndexDir != "" && in.LiveLineageCut != nil {
		scope.ExcludeIDs, scope.ExcludeUpTo = in.LiveLineageCut(in.IndexDir)
		if in.CompactedCutoff != nil && len(scope.ExcludeIDs) > 0 {
			orig := scope.ExcludeIDs
			for id := range orig {
				cutoff, ok := in.CompactedCutoff(in.IndexDir, id)
				if !ok || cutoff.IsZero() {
					continue
				}
				if scope.ExcludeFrom == nil {
					scope.ExcludeFrom = map[string]time.Time{}
					scope.ExcludeIDs = maps.Clone(orig)
				}
				delete(scope.ExcludeIDs, id)
				scope.ExcludeFrom[id] = cutoff
			}
		}
	}
	return scope, nil
}

// CanWidenToMachine reports whether an empty implicit project scope may fall back
// to machine-wide results without overriding an explicit project filter.
func (s QueryScope) CanWidenToMachine() bool {
	return !s.Global && s.ExplicitProject == "" && len(s.Projects) > 0
}

// Name returns a human-readable project label for headings and JSON output.
func (s QueryScope) Name() string {
	return ScopeName(s.Projects)
}

// MatchesProject reports whether recordProject belongs in the resolved scope.
func (s QueryScope) MatchesProject(recordProject string) bool {
	return ProjectMatches(recordProject, s.Projects)
}

// ApplyToSearch copies resolved project, harness, and live-lineage filters into o.
func (s QueryScope) ApplyToSearch(o *search.Options) {
	if o == nil {
		return
	}
	if s.Harness != "" {
		o.Harness = s.Harness
	}
	if len(s.Projects) > 0 {
		o.Projects = slices.Clone(s.Projects)
	}
	if len(s.PrimaryProjects) > 0 {
		o.PrimaryProjects = slices.Clone(s.PrimaryProjects)
	}
	if len(s.ExcludeIDs) > 0 {
		o.ExcludeSessions = s.ExcludeIDs
	}
	if len(s.ExcludeUpTo) > 0 {
		o.ExcludeUpTo = s.ExcludeUpTo
	}
	if len(s.ExcludeFrom) > 0 {
		o.ExcludeFrom = s.ExcludeFrom
	}
}

// ScopeName returns the primary display name for a scope slice, or "" for machine scope.
func ScopeName(scope []string) string {
	if len(scope) == 0 {
		return ""
	}
	return scope[0]
}

// ProjectMatches reports whether recordProject matches any normalized scope name
// case-insensitively, or returns true when projects is empty.
func ProjectMatches(recordProject string, projects []string) bool {
	if len(projects) == 0 {
		return true
	}
	low := strings.ToLower(recordProject)
	for _, name := range projects {
		name = strings.ToLower(strings.TrimSpace(name))
		if name != "" && strings.Contains(low, name) {
			return true
		}
	}
	return false
}

var knownRoles = []string{
	"user", "assistant", "tool", sources.RoleToolOutput,
	sources.RoleFiles, sources.RoleCommand, sources.RoleEdit, sources.RoleSummary,
}

// KnownRoles returns a copy of all message roles accepted by `--role`.
func KnownRoles() []string {
	return slices.Clone(knownRoles)
}

// CheckHarness validates and canonicalizes a harness flag value (rewriting "notes" to "deja").
func CheckHarness(name *string) error {
	if name == nil {
		return nil
	}
	if *name == "notes" {
		*name = "deja"
	}
	if *name == "" || sources.IsKnownHarness(*name) {
		return nil
	}
	return fmt.Errorf("%q is not a harness deja knows — one of: %s", *name, strings.Join(sources.HarnessNames(), ", "))
}

// CheckRole validates a `--role` flag value against KnownRoles.
func CheckRole(role string) error {
	if role == "" {
		return nil
	}
	if slices.Contains(knownRoles, role) {
		return nil
	}
	return fmt.Errorf("%q is not a role deja knows — one of: %s", role, strings.Join(knownRoles, ", "))
}
