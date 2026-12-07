package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
)

func mcpWip(dir, name string, raw json.RawMessage) (string, int, error) {
	var a mcpWipArgs
	if err := decodeToolArgs(name, raw, &a); err != nil {
		return "", 0, err
	}
	if err := checkHarness(&a.Harness); err != nil {
		return "", 0, asArgError(err)
	}
	if line := buildingNowForAgent(dir); line != "" {
		return line, 0, nil
	}
	if _, err := index.EnsureForSearchStale(dir, search.Options{Harness: a.Harness}, mcpProgress()); err != nil {
		return "", 0, err
	}
	res, err := wipSessionFor(dir, a.Project, a.Harness, policy.ActivationMCP)
	if err != nil {
		return "", 0, err
	}
	if !res.Found {
		if res.Ignored > 0 {
			return strings.TrimSpace(ignoredHiddenNoteFor("answer", res.Ignored)), 0, nil
		}
		if res.Hidden > 0 {
			return strings.TrimSpace(policyHiddenNote(policy.ActivationMCP, res.Hidden)), 0, nil
		}
		if indexIsEmpty(dir) {
			return emptyIndexHint("no session to pick up"), 0, nil
		}
		return "deja: no session in this project to pick up", 0, nil
	}
	lines := res.Resume.Lines()
	if len(lines) == 0 {
		return "deja: the last session in this project left nothing to pick up", 0, nil
	}
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(safeWIPLine(l))
		b.WriteByte('\n')
	}
	rest := ""
	if !res.Session.Updated.IsZero() {
		rest += search.DisplayDate(res.Session.Updated) + " · "
	}
	rest += search.SafeLine(search.ShortID(res.Session.ID))
	if res.Session.Project != "" {
		rest += " · " + search.SafeLine(res.Session.Project)
	}
	fmt.Fprintf(&b, "from %s · %s", search.HarnessTag(res.Session.Harness, false), rest)
	return frameRecall(strings.TrimSpace(b.String())), 1, nil
}

func mcpReview(dir, name string, raw json.RawMessage) (string, int, error) {
	var a mcpReviewArgs
	if err := decodeToolArgs(name, raw, &a); err != nil {
		return "", 0, err
	}
	if err := checkHarness(&a.Harness); err != nil {
		return "", 0, asArgError(err)
	}
	limit := int(a.Limit)
	if limit < 0 || limit > reviewMaxLimit {
		return "", 0, argErrorf("limit must be 1..%d", reviewMaxLimit)
	}
	if limit == 0 {
		limit = reviewDefaultLimit
	}
	if line := buildingNowForAgent(dir); line != "" {
		return line, 0, nil
	}
	res, err := collectReview(dir, reviewOptions{
		Rev:     strings.TrimSpace(a.Rev),
		Harness: a.Harness,
		Project: a.Project,
		Limit:   limit,
	}, policy.ActivationMCP, func(d, h string) error {
		_, e := index.EnsureForSearchStale(d, search.Options{Harness: h}, mcpProgress())
		return e
	})
	if err != nil {
		return "", 0, err
	}
	servedCount := len(res.Notes)
	for _, f := range res.Files {
		servedCount += len(f.Sessions)
	}
	if servedCount == 0 {
		if res.Ignored > 0 {
			return strings.TrimSpace(ignoredHiddenNoteFor("answer", res.Ignored)), 0, nil
		}
		if res.Hidden > 0 {
			return strings.TrimSpace(policyHiddenNote(policy.ActivationMCP, res.Hidden)), 0, nil
		}
	}
	var b strings.Builder
	printReviewText(&b, res.Target, res.Changed, res.Notes, res.Files)
	text := strings.TrimSpace(b.String())
	if servedCount == 0 {
		return text, 0, nil
	}
	return frameRecall(text), servedCount, nil
}

func mcpOrigin(dir, name string, raw json.RawMessage) (string, int, error) {
	var a mcpOriginArgs
	if err := decodeToolArgs(name, raw, &a); err != nil {
		return "", 0, err
	}
	if err := checkHarness(&a.Harness); err != nil {
		return "", 0, asArgError(err)
	}
	limit := int(a.Limit)
	if limit < 0 || limit > originMaxLimit {
		return "", 0, argErrorf("limit must be 1..%d", originMaxLimit)
	}
	if limit == 0 {
		limit = originDefaultLimit
	}
	if line := buildingNowForAgent(dir); line != "" {
		return line, 0, nil
	}
	results, hidden, ignored, err := collectOrigin(dir, originOptions{
		Rev:     strings.TrimSpace(a.Rev),
		Harness: a.Harness,
		Project: a.Project,
		Limit:   limit,
	}, policy.ActivationMCP, func(d, h string) error {
		_, e := index.EnsureForSearchStale(d, search.Options{Harness: h}, mcpProgress())
		return e
	})
	if err != nil {
		return "", 0, err
	}
	servedCount := 0
	for _, r := range results {
		if r.Session != nil {
			servedCount++
		}
	}
	if servedCount == 0 {
		if ignored > 0 {
			return strings.TrimSpace(ignoredHiddenNoteFor("answer", ignored)), 0, nil
		}
		if hidden > 0 {
			return strings.TrimSpace(policyHiddenNote(policy.ActivationMCP, hidden)), 0, nil
		}
	}
	var b strings.Builder
	printOriginText(&b, results)
	text := strings.TrimSpace(b.String())
	if servedCount == 0 {
		return text, 0, nil
	}
	return frameRecall(text), servedCount, nil
}
