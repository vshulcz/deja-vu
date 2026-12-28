package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/vshulcz/deja-vu/internal/app"
	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// mcpHandoff is `deja handoff` for an agent that cannot run a shell command.
// A host reached through MCP alone, with no shell to run `deja handoff` in,
// had the package that continues another session's work only if the person
// copied it in by hand. Measured over a quarter of real
// switches between harnesses, the person never ran the CLI: every handoff was an
// agent calling it through a shell, or building its own export when it had none.
//
// The subject is a session id-prefix, or a harness name for the newest session
// of that harness in this project, or nothing for the newest session here that
// is not being written right now.
func mcpHandoff(dir, name string, raw json.RawMessage) (string, int, error) {
	text, count, _, _, err := mcpHandoffScoped(dir, name, raw)
	return text, count, err
}

func mcpHandoffScoped(dir, name string, raw json.RawMessage) (string, int, []string, []string, error) {
	setActiveDejaDir(dir)
	var a mcpHandoffArgs
	if err := decodeToolArgs(name, raw, &a); err != nil {
		return "", 0, nil, nil, err
	}
	readScope, err := parseReadScope(a.Scope)
	if err != nil {
		return "", 0, nil, nil, asArgError(err)
	}
	sel := strings.TrimSpace(a.Session)
	harness := strings.TrimSpace(a.Harness)
	project := strings.TrimSpace(a.Project)
	if strings.HasPrefix(strings.ToLower(sel), "team:") {
		if readScope == query.ScopePersonal {
			return "", 0, nil, nil, argErrorf("team card selector cannot be combined with scope=personal")
		}
		cwd, _ := mcpWorkingDir()
		rec, ok, tErr := lookupTeamCardContext(dir, sel, cwd)
		if tErr != nil {
			return "", 0, nil, nil, tErr
		}
		if !ok || rec == nil {
			return fmt.Sprintf("deja: no team card matches %q", sel), 0, nil, nil, nil
		}
		block := teamCardContextBlock(rec)
		return frameRecall(handoffPrompt(block)), 1, []string{"team:" + rec.ID}, teamProjectSlice(rec.ProjectKey), nil
	}
	// "continue the claude session" names a harness, not an id.
	if harness == "" && sel != "" && !strings.ContainsAny(sel, " \t\n") && sources.IsKnownHarness(strings.ToLower(sel)) {
		harness, sel = strings.ToLower(sel), ""
	}
	if err := checkHarness(&harness); err != nil {
		return "", 0, nil, nil, asArgError(err)
	}
	var teamHits []index.TeamHit
	var teamIDs []string
	if readScope != query.ScopePersonal {
		cwd, _ := mcpWorkingDir()
		var tErr error
		teamHits, teamIDs, tErr = queryTeamHandoffHits(dir, readScope, project, cwd, 5)
		if tErr != nil {
			return "", 0, nil, nil, tErr
		}
	}
	teamProjects := teamHitProjects(teamHits)
	if readScope == query.ScopeTeam {
		if len(teamHits) == 0 {
			return "deja: no verified team handoff cards for this project", 0, nil, nil, nil
		}
		return frameRecall(handoffPrompt(formatTeamHitsSection("Team handoffs:", teamHits))), len(teamHits), teamIDs, teamProjects, nil
	}
	if line := buildingNowForAgent(dir); line != "" {
		return frameRecall(line), 0, nil, nil, nil
	}
	if _, err := index.EnsureForSearchStale(dir, search.Options{}, mcpProgress()); err != nil {
		return "", 0, nil, nil, err
	}
	s, why := handoffTargetForAgent(dir, sel, harness, project)
	if s.ID == "" {
		if sel == "" && len(teamHits) > 0 {
			return frameRecall(handoffPrompt(formatTeamHitsSection("Team handoffs:", teamHits))), len(teamHits), teamIDs, teamProjects, nil
		}
		return "deja: " + why, 0, nil, nil, nil
	}
	if len(s.Messages) == 0 {
		if full, ok, err := wholeSessionForMCP(dir, s); err == nil && ok {
			s = full
		}
	}
	cwd, _ := mcpWorkingDir()
	cwdScope, _ := resolveQueryScope(QueryScopeInput{CWD: cwd, Activation: policy.ActivationMCP})
	index.MarkUserRules(dir, &s, cwdScope.Projects)
	search.ScrubMessages(&s)
	body := digest.Handoff(s, handoffBudget)
	hits := []search.Hit{{Session: s}}
	attachLifecycles(dir, hits)
	if line := lifecycleLine(hits[0]); line != "" {
		body = line + "\n\n" + body
	}
	count := 1
	var servedIDs, servedProjects []string
	if s.ID != "" {
		servedIDs = append(servedIDs, s.ID)
	}
	if p := strings.TrimSpace(s.Project); p != "" {
		servedProjects = append(servedProjects, p)
	}
	if len(teamHits) > 0 {
		body += "\n\n" + formatTeamHitsSection("Team handoffs:", teamHits)
		count += len(teamHits)
		servedIDs = appendUniqueIDs(servedIDs, teamIDs)
		servedProjects = appendUniqueIDs(servedProjects, teamProjects)
	}
	text := frameRecall(handoffPrompt(body))
	return text, count, servedIDs, servedProjects, nil
}

// handoffTargetForAgent resolves what an agent asked to continue. It never
// blocks on the index lock, the way every MCP read does, and it applies the
// MCP trust policy rather than the CLI's search one.
func handoffTargetForAgent(dir, sel, harness string, projects ...string) (model.Session, string) {
	project := ""
	if len(projects) > 0 {
		project = strings.TrimSpace(projects[0])
	}
	if sel != "" {
		safeSel := neutralizeFrameMarkers(safeForStatusline(sel, mcpResourceNameMax))
		s, ok, err := index.FindByPrefixIn(dir, sel, harness)
		if err != nil || !ok {
			return model.Session{}, fmt.Sprintf("no session matches %q", safeSel)
		}
		if sources.HarnessExcluded(s.Harness) || sources.ExcludedProject(s.Project) || policy.Load().Ignored(s.Path, s.Project) {
			return model.Session{}, fmt.Sprintf("%q is withheld by this machine's trust policy", safeSel)
		}
		kept, _ := policyFilterSessionsCounted(policy.ActivationMCP, []model.Session{s})
		if len(kept) == 0 {
			return model.Session{}, fmt.Sprintf("%q is withheld by this machine's trust policy", safeSel)
		}
		if project != "" {
			cwd, _ := mcpWorkingDir()
			handoffScope, _ := resolveQueryScope(QueryScopeInput{
				IndexDir:   dir,
				CWD:        cwd,
				Project:    project,
				Activation: policy.ActivationMCP,
			})
			if !query.ProjectAnyMatches(kept[0].Project, kept[0].From, handoffScope.Projects) {
				safeProj := neutralizeFrameMarkers(safeForStatusline(project, mcpResourceNameMax))
				return model.Session{}, fmt.Sprintf("session %s is in project %q, not %q", digest.Short(kept[0].ID), kept[0].Project, safeProj)
			}
		}
		return kept[0], ""
	}
	cwd, err := mcpWorkingDir()
	if err != nil && project == "" {
		return model.Session{}, "no working directory to find this project's sessions from"
	}
	// The caller's own session is being written right now, and the newest one
	// here is usually it. A named harness is different: the session it names
	// may have stopped a minute ago on a usage limit, inside the live window,
	// and that is exactly the one wanted.
	pol := policy.Load()
	metas, _ := index.AllMetaShared(dir)
	var newestMeta index.SessionMeta
	handoffScope, _ := resolveQueryScope(QueryScopeInput{
		IndexDir:           dir,
		CWD:                cwd,
		Project:            project,
		IncludeLiveLineage: harness == "",
		Activation:         policy.ActivationMCP,
	})
	names := handoffScope.Projects
	for _, m := range metas {
		var inScope bool
		if project != "" {
			inScope = query.ProjectAnyMatches(m.Project, m.From, names)
		} else {
			inScope = projectMatchesAnyStrict(m.Project, names)
		}
		if !isHandoverMeta(m) || !inScope || app.ShouldExcludeSession(m.ID, m.Updated, handoffScope.ExcludeIDs, handoffScope.ExcludeUpTo) {
			continue
		}
		if harness != "" && !strings.EqualFold(m.Harness, harness) {
			continue
		}
		if !metaVisible(pol, policy.ActivationMCP, m) || sources.ExcludedProject(m.Project) {
			continue
		}
		if newestMeta.ID == "" || m.Updated.After(newestMeta.Updated) || (m.Updated.Equal(newestMeta.Updated) && m.ID > newestMeta.ID) {
			newestMeta = m
		}
	}
	var newest model.Session
	if newestMeta.ID != "" {
		if s, ok, err := index.FindByIdentity(dir, newestMeta.Harness, newestMeta.ID); err == nil && ok && isHandoverSession(s) {
			if kept, _ := policyFilterSessionsCounted(policy.ActivationMCP, []model.Session{s}); len(kept) > 0 {
				newest = kept[0]
			}
		}
	}
	if newest.ID == "" {
		if harness != "" {
			return model.Session{}, fmt.Sprintf("no %s session indexed for this project — pass a session id instead", harness)
		}
		return model.Session{}, "no other session indexed for this project — pass a session id instead"
	}
	return newest, ""
}
