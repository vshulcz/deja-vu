package main

import (
	"path/filepath"
	"strings"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// liveRecallBrief constructs a live repository intelligence brief when an agent
// queries `deja recall` with a symbol name, file reference, compiler diagnostic,
// or failing test output, giving all 44 agents live repo facts even with zero history.
func liveRecallBrief(dir, cwd, query string) string {
	return liveRecallBriefScoped(dir, cwd, "", 0, query)
}

func resolveRecallCausalPath(cwd, query string) string {
	if cwd == "" {
		return ""
	}
	cand := strings.TrimSpace(strings.Trim(strings.TrimSpace(query), "\"'`"))
	cand = candidatePathWithoutLine(cand)
	if cand == "" || strings.ContainsAny(cand, " \t\r\n") {
		return ""
	}
	if sources.IsAgentScratchPath(filepath.ToSlash(cand)) {
		return ""
	}
	if filepath.IsAbs(cand) {
		clean := filepath.Clean(cand)
		if sources.IsAgentScratchPath(filepath.ToSlash(clean)) || !fileThere(clean) {
			return ""
		}
		if recallPathWithinRoot(cwd, clean) || recallPathWithinRoot(sources.RepoRoot(cwd), clean) {
			return clean
		}
		return ""
	}
	cleanRel := filepath.ToSlash(filepath.Clean(cand))
	if cleanRel != "." && cleanRel != ".." && !strings.HasPrefix(cleanRel, "../") && !sources.IsAgentScratchPath(cleanRel) {
		disk := filepath.Join(cwd, filepath.FromSlash(cleanRel))
		if !sources.IsAgentScratchPath(filepath.ToSlash(disk)) && fileThere(disk) {
			return disk
		}
	}
	if !policy.SourceHintsOff() && looksLikePromptFileRef(cand) {
		if resolved := orientRepoTree(cwd).resolveRel(cand); resolved != "" && !sources.IsAgentScratchPath(resolved) {
			disk := filepath.Join(cwd, filepath.FromSlash(resolved))
			if !sources.IsAgentScratchPath(filepath.ToSlash(disk)) && fileThere(disk) {
				return disk
			}
		}
	}
	return ""
}

func recallPathWithinRoot(root, target string) bool {
	if root == "" || target == "" {
		return false
	}
	check := func(r, t string) bool {
		rel, err := filepath.Rel(filepath.Clean(r), filepath.Clean(t))
		if err != nil {
			return false
		}
		rel = filepath.ToSlash(rel)
		return rel == "." || (rel != ".." && !strings.HasPrefix(rel, "../"))
	}
	if check(root, target) {
		return true
	}
	rEval, err1 := filepath.EvalSymlinks(root)
	tEval, err2 := filepath.EvalSymlinks(target)
	return err1 == nil && err2 == nil && check(rEval, tEval)
}

func capRecallCausalLine(line string, maxBytes int) string {
	line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "deja: "))
	if line == "" || maxBytes <= 0 {
		return ""
	}
	line = truncateToolLine(line, maxBytes)
	if len(line) <= maxBytes {
		return strings.TrimSpace(line)
	}
	runes := []rune(line)
	for len(runes) > 0 && len(string(runes)) > maxBytes {
		runes = runes[:len(runes)-1]
	}
	return strings.TrimSpace(string(runes))
}

func sameRecallBriefLine(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if a == b || dedupeFact(a) == dedupeFact(b) {
		return true
	}
	_, ta, okA := strings.Cut(a, " — ")
	_, tb, okB := strings.Cut(b, " — ")
	if okA && okB && ta != "" && tb != "" {
		return ta == tb || strings.HasPrefix(ta, tb) || strings.HasPrefix(tb, ta)
	}
	return false
}

func liveRecallBriefScoped(dir, cwd, project string, offset int, query string) string {
	return liveRecallBriefWithScope(dir, cwd, project, offset, query, nil)
}

func liveRecallBriefWithScope(dir, cwd, project string, offset int, query string, preScope *QueryScope) string {
	if policy.SourceHintsOff() || offset > 0 {
		return ""
	}
	if cwd == "" {
		cwd = howCwd()
	}
	query = strings.TrimSpace(query)
	if cwd == "" || query == "" || looksLikeSessionID(query) || !cwdMatchesRecallProject(cwd, project) {
		return ""
	}
	var ps QueryScope
	if preScope != nil {
		ps = *preScope
	} else {
		ps, _ = resolveQueryScope(QueryScopeInput{
			IndexDir:           dir,
			CWD:                cwd,
			Project:            project,
			IncludeLiveLineage: true,
			Activation:         policy.ActivationMCP,
		})
	}
	if ps.ProjectDir != "" {
		cwd = ps.ProjectDir
	}
	var self func(index.SessionMeta, string) bool
	if len(ps.ExcludeIDs) > 0 || len(ps.ExcludeUpTo) > 0 {
		self = func(meta index.SessionMeta, _ string) bool {
			if ps.ExcludeIDs[meta.ID] {
				return true
			}
			cut, ok := ps.ExcludeUpTo[meta.ID]
			return ok && !meta.Updated.After(cut)
		}
	}
	pol := policy.Load()
	var parts []string
	var causal string
	if cp := resolveRecallCausalPath(cwd, query); cp != "" {
		if line := fileHookLineOutsideWithMode(dir, cwd, cp, "", true, self); line != "" {
			causal = capRecallCausalLine(line, 320)
		}
	}
	if causal != "" {
		parts = append(parts, causal)
	}

	if fb, _ := promptFileBriefLine(dir, cwd, query, nil); fb != "" {
		fb = strings.TrimSpace(fb)
		if !sameRecallBriefLine(fb, causal) {
			parts = append(parts, fb)
		}
	}
	if sb, _ := promptSymbolBriefLine(cwd, query, nil); sb != "" {
		sb = strings.TrimSpace(sb)
		if !sameRecallBriefLine(sb, causal) {
			parts = append(parts, sb)
		}
	}
	if len(parts) == 0 {
		if loc, _ := promptTaskTargetsLine(dir, cwd, query, nil, nil); loc != "" && liveLikelyTargetMatchesQuery(loc, query) {
			parts = append(parts, strings.TrimSpace(loc))
		}
	}
	if comp := compilerSymbolSignatureLine(cwd, query, pol); comp != "" {
		parts = append(parts, strings.TrimSpace(comp))
	}
	if fail := failingTestSourceLine(cwd, query, pol); fail != "" {
		parts = append(parts, strings.TrimSpace(fail))
	}

	if len(parts) == 0 {
		return ""
	}
	return "live repo brief: " + strings.Join(parts, " — ")
}

// liveLikelyTargetMatchesQuery drops speculative localized targets whose
// path/stem does not share concrete tokens with the recall query.
func liveLikelyTargetMatchesQuery(loc, query string) bool {
	const prefix = "likely target: "
	rest, ok := strings.CutPrefix(strings.TrimSpace(loc), prefix)
	if !ok {
		return true
	}
	if head, _, hasSep := strings.Cut(rest, " — "); hasSep {
		rest = head
	}
	lowQuery := strings.ToLower(query)
	qTokens := map[string]bool{}
	for _, tok := range extractPromptASCIIWords(lowQuery) {
		if len(tok) >= 3 && !localizeStopWords[tok] {
			qTokens[tok] = true
		}
	}
	for rawTarget := range strings.SplitSeq(rest, ",") {
		rel := strings.TrimSpace(rawTarget)
		if rel == "" {
			continue
		}
		lowRel := strings.ToLower(filepath.ToSlash(rel))
		base := strings.ToLower(filepath.Base(lowRel))
		stem := strings.TrimSuffix(base, filepath.Ext(base))
		if len(stem) >= 4 && (strings.Contains(lowQuery, lowRel) || strings.Contains(lowQuery, base) || strings.Contains(lowQuery, stem)) {
			return true
		}
		var stemMatched int
		var longMatch bool
		seenTok := map[string]bool{}
		for _, tok := range splitTargetStemTokens(stem) {
			if seenTok[tok] || !qTokens[tok] {
				continue
			}
			seenTok[tok] = true
			stemMatched++
			if len(tok) >= 6 {
				longMatch = true
			}
		}
		if stemMatched >= 2 || longMatch {
			return true
		}
	}
	return false
}

func splitTargetStemTokens(stem string) []string {
	parts := strings.FieldsFunc(stem, func(r rune) bool {
		return r == '_' || r == '-' || r == '.' || r == '/'
	})
	var out []string
	for _, p := range parts {
		if len(p) >= 3 && !localizeStopWords[p] {
			out = append(out, p)
		}
	}
	return out
}

func cwdMatchesRecallProject(cwd, project string) bool {
	project = strings.TrimSpace(project)
	if project == "" {
		return true
	}
	if cwd == "" {
		return false
	}
	if index.ProjectInScopeStrict(cwd, project) || index.ProjectInScopeStrict(project, cwd) {
		return true
	}
	if !strings.ContainsAny(project, `/\:`) {
		if strings.EqualFold(filepath.Base(filepath.Clean(cwd)), project) {
			return true
		}
		if root := safeScanRoot(cwd); root != "" && strings.EqualFold(filepath.Base(filepath.Clean(root)), project) {
			return true
		}
	}
	if ps, err := resolveQueryScope(QueryScopeInput{CWD: cwd, Project: project, Activation: policy.ActivationMCP}); err == nil && len(ps.Projects) > 0 {
		if ps.MatchesProject(cwd) {
			return true
		}
		if ps.ProjectDir != "" && (index.ProjectInScopeStrict(cwd, ps.ProjectDir) || index.ProjectInScopeStrict(ps.ProjectDir, cwd)) {
			return true
		}
	}
	return false
}
