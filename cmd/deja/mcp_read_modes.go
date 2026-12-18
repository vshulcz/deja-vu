package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
)

func mcpBlameOriginScoped(dir, projDir, rev, harness, project string, since time.Duration, limit int, all bool, readScope string) (string, int, []string, []string, error) {
	parsedScope, rErr := parseReadScope(readScope)
	if rErr != nil {
		return "", 0, nil, nil, asArgError(rErr)
	}
	if limit < 0 || limit > originMaxLimit {
		return "", 0, nil, nil, argErrorf("limit must be 1..%d", originMaxLimit)
	}
	if limit == 0 {
		if all {
			limit = originMaxLimit
		} else {
			limit = originDefaultLimit
		}
	}
	var teamHits []index.TeamHit
	var teamIDs []string
	if parsedScope != query.ScopePersonal {
		var tErr error
		teamHits, teamIDs, tErr = queryOriginTeamHits(dir, project, projDir, rev, parsedScope, max(limit, 5))
		if tErr != nil {
			return "", 0, nil, nil, tErr
		}
	}
	if parsedScope == query.ScopeTeam {
		if len(teamHits) == 0 {
			return fmt.Sprintf("No team knowledge mentions %s.", strings.TrimSpace(rev)), 0, nil, nil, nil
		}
		return frameRecall(formatTeamHitsSection("Team knowledge:", teamHits)), len(teamHits), teamIDs, teamHitProjects(teamHits), nil
	}
	results, hidden, ignored, err := collectOriginIn(dir, projDir, originOptions{
		Rev:     strings.TrimSpace(rev),
		Harness: harness,
		Project: project,
		Since:   since,
		Limit:   limit,
	}, policy.ActivationMCP, func(d, h string) error {
		_, e := index.EnsureForSearchStale(d, search.Options{Harness: h}, mcpProgress())
		return e
	})
	if err != nil {
		return "", 0, nil, nil, err
	}
	servedCount := 0
	for _, r := range results {
		if r.Session != nil {
			servedCount++
		}
	}
	if servedCount == 0 && len(teamHits) == 0 {
		if ignored > 0 {
			return strings.TrimSpace(ignoredHiddenNoteFor("answer", ignored)), 0, nil, nil, nil
		}
		if hidden > 0 {
			return strings.TrimSpace(policyHiddenNote(policy.ActivationMCP, hidden)), 0, nil, nil, nil
		}
	}
	var b strings.Builder
	if len(results) > 0 && (servedCount > 0 || len(teamHits) == 0) {
		printOriginText(&b, results)
	}
	if len(teamHits) > 0 {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(formatTeamHitsSection("Team knowledge:", teamHits))
		servedCount += len(teamHits)
	}
	text := strings.TrimSpace(b.String())
	if servedCount == 0 {
		return text, 0, nil, nil, nil
	}
	return frameRecall(text), servedCount, teamIDs, teamHitProjects(teamHits), nil
}

func mcpReviewScoped(dir, name string, raw json.RawMessage) (string, int, []string, []string, error) {
	var a mcpReviewArgs
	if err := decodeToolArgs(name, raw, &a); err != nil {
		return "", 0, nil, nil, err
	}
	readScope, rErr := parseReadScope(a.Scope)
	if rErr != nil {
		return "", 0, nil, nil, asArgError(rErr)
	}
	if err := checkHarness(&a.Harness); err != nil {
		return "", 0, nil, nil, asArgError(err)
	}
	limit := int(a.Limit)
	if limit < 0 || limit > reviewMaxLimit {
		return "", 0, nil, nil, argErrorf("limit must be 1..%d", reviewMaxLimit)
	}
	if limit == 0 {
		limit = reviewDefaultLimit
	}
	if readScope != query.ScopeTeam {
		if line := buildingNowForAgent(dir); line != "" {
			return line, 0, nil, nil, nil
		}
	}
	res, err := collectReview(dir, reviewOptions{
		Rev:     strings.TrimSpace(a.Rev),
		Harness: a.Harness,
		Project: a.Project,
		Scope:   readScope,
		Limit:   limit,
	}, policy.ActivationMCP, func(d, h string) error {
		_, e := index.EnsureForSearchStale(d, search.Options{Harness: h}, mcpProgress())
		return e
	})
	if err != nil {
		return "", 0, nil, nil, err
	}
	servedCount := len(res.Notes) + len(res.TeamCards)
	for _, f := range res.Files {
		servedCount += len(f.Sessions)
	}
	if servedCount == 0 {
		if res.Ignored > 0 {
			return strings.TrimSpace(ignoredHiddenNoteFor("answer", res.Ignored)), 0, nil, nil, nil
		}
		if res.Hidden > 0 {
			return strings.TrimSpace(policyHiddenNote(policy.ActivationMCP, res.Hidden)), 0, nil, nil, nil
		}
	}
	var b strings.Builder
	printReviewTextWithTeam(&b, res.Target, res.Changed, res.Notes, res.TeamCards, res.Files)
	text := strings.TrimSpace(b.String())
	if servedCount == 0 {
		return text, 0, nil, nil, nil
	}
	return frameRecall(text), servedCount, res.TeamIDs, teamHitProjects(res.TeamCards), nil
}
