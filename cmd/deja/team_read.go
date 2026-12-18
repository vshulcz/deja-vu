package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/team"
	"github.com/vshulcz/deja-vu/internal/vault"
)

func validateRememberScope(raw string) (string, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch s {
	case "", "personal":
		return "personal", nil
	case "team", "auto":
		return s, nil
	default:
		return "", fmt.Errorf("remember: --scope must be \"personal\", \"team\", or \"auto\" (got %q)", raw)
	}
}

func resolveRememberScope(cwd, rawScope, teamFlag string) (string, error) {
	mode, err := validateRememberScope(rawScope)
	if err != nil {
		return "", err
	}
	if mode != "auto" {
		return mode, nil
	}
	if strings.TrimSpace(teamFlag) != "" {
		return "team", nil
	}
	cfg, err := team.LoadTeamsConfig()
	if err != nil || len(cfg.Teams) == 0 {
		return "personal", nil
	}
	repoDir := teamRepoDirForCWD(cwd)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, ok := team.ResolveTeamForRepo(ctx, cfg, repoDir, ""); ok {
		return "team", nil
	}
	return "personal", nil
}

func parseReadScope(raw string) (string, error) {
	return query.ValidateScope(raw)
}

func teamRepoDirForCWD(cwd string) string {
	dir := strings.TrimSpace(cwd)
	if dir == "" {
		dir = howCwd()
	}
	if dir == "" {
		return ""
	}
	if out, err := gitRun(dir, "rev-parse", "--show-toplevel"); err == nil {
		if top := strings.TrimSpace(out); top != "" {
			return top
		}
	}
	return dir
}

func teamGitRootForCWD(cwd string) string {
	dir := strings.TrimSpace(cwd)
	if dir == "" {
		dir = howCwd()
	}
	if dir == "" {
		return ""
	}
	if out, err := gitRun(dir, "rev-parse", "--show-toplevel"); err == nil {
		return strings.TrimSpace(out)
	}
	return ""
}

func deriveTopicSlug(summary string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(summary)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
			continue
		}
		if r == '/' && b.Len() > 0 {
			s := b.String()
			if s[len(s)-1] != '/' && s[len(s)-1] != '-' {
				b.WriteByte('/')
				prevDash = false
			}
			continue
		}
		if unicode.IsSpace(r) || r == '-' || r == '_' || r == '.' || r == ':' {
			if !prevDash && b.Len() > 0 && b.String()[b.Len()-1] != '/' {
				b.WriteByte('-')
				prevDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-/")
	if len(out) > 48 {
		out = strings.Trim(out[:48], "-/")
	}
	if out == "" {
		return "general"
	}
	return out
}

func matchesCanonicalProject(canonicalKey, override string, manifest *team.Manifest) bool {
	if canonicalKey == "" || override == "" {
		return false
	}
	if strings.EqualFold(canonicalKey, override) {
		return true
	}
	norm := strings.ToLower(strings.TrimSuffix(team.NormalizeRemoteURL(override, nil), ".git"))
	if manifest != nil && norm != "" {
		norm = manifest.ResolveAlias(norm)
	}
	if norm != "" && strings.EqualFold(canonicalKey, norm) {
		return true
	}
	return strings.HasSuffix(strings.ToLower(canonicalKey), "/"+strings.ToLower(strings.TrimPrefix(override, "/")))
}

func rememberTeamCard(dir, cwd, text, projectOverride, kindRaw, topicRaw, bodyRaw, teamOverride string) (team.WriteResult, *team.Entry, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	gitRoot := teamRepoDirForCWD(cwd)
	entry, err := resolveConfiguredTeam(ctx, gitRoot, teamOverride)
	if err != nil {
		return team.WriteResult{}, nil, err
	}

	kind := strings.ToLower(strings.TrimSpace(kindRaw))
	if kind == "" {
		kind = team.KindDecision
	}
	if !team.ValidKind(kind) {
		return team.WriteResult{}, nil, fmt.Errorf("remember: --kind must be decision, gotcha, fix, topic, or handoff (got %q)", kindRaw)
	}

	topicKey := strings.TrimSpace(topicRaw)
	if kind == team.KindTopic && topicKey == "" {
		topicKey = deriveTopicSlug(text)
	}

	ttlDays := 0
	if kind == team.KindHandoff {
		ttlDays = team.DefaultHandoffTTLDays
	}

	manifest, _ := team.LoadManifest(entry.LocalDir)
	projectKey := ""
	actualGitRoot := teamGitRootForCWD(cwd)
	if actualGitRoot != "" {
		projectKey, _, _ = team.ResolveProjectKey(ctx, actualGitRoot, manifest)
	}
	if override := strings.TrimSpace(projectOverride); override != "" {
		// Keep canonical project key when --project aliases this repo.
		if projectKey == "" || !matchesCanonicalProject(projectKey, override, manifest) {
			projectKey = override
		}
	}
	if projectKey == "" && gitRoot != "" {
		projectKey, _, _ = team.ResolveProjectKey(ctx, gitRoot, manifest)
		if projectKey == "" {
			projectKey = sources.ClaudeProjectName(gitRoot)
		}
	}
	if projectKey == "" {
		projectKey = "global"
	}

	status := team.StatusVerified
	var confirmations []string
	if entry.Mode == team.ModeManual {
		status = team.StatusUnverified
	} else if entry.MemberID != "" {
		confirmations = []string{entry.MemberID}
	}

	ev := team.Event{
		Op:            team.OpUpsert,
		TeamID:        entry.ID,
		ProjectKey:    projectKey,
		Author:        entry.MemberID,
		Kind:          kind,
		TopicKey:      topicKey,
		Summary:       strings.TrimSpace(text),
		Body:          strings.TrimSpace(bodyRaw),
		Files:         extractRememberFiles(actualGitRoot, text, bodyRaw),
		Status:        status,
		Confirmations: confirmations,
		TTLDays:       ttlDays,
	}
	res, err := team.AppendEvent(ctx, entry, ev, team.WriteOptions{
		Scrub: team.ScrubOptions{RepoRoot: actualGitRoot},
	})
	if err != nil {
		return team.WriteResult{}, nil, err
	}
	if actualGitRoot != "" && !strings.EqualFold(filepath.Clean(actualGitRoot), filepath.Clean(entry.LocalDir)) {
		_ = team.BindRepoToTeam(ctx, entry.ID, actualGitRoot)
	}
	if !res.Queued {
		if err := index.EnsureTeamIndex(dir, true); err != nil {
			return team.WriteResult{}, nil, err
		}
	}
	return res, entry, nil
}

func queryTeamForMode(dir, queryText, regex, scope, mode, project, cwd string, files []string, limit int) ([]index.TeamHit, []string, error) {
	parsedScope, err := parseReadScope(scope)
	if err != nil {
		return nil, nil, err
	}
	if parsedScope == query.ScopePersonal {
		return nil, nil, nil
	}
	if vault.IsLocked(dir) {
		return nil, nil, nil
	}
	cfg, err := team.LoadTeamsConfig()
	if err != nil || len(cfg.Teams) == 0 {
		return nil, nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	repoDir := teamRepoDirForCWD(cwd)
	res, err := index.QueryTeamCards(ctx, dir, index.TeamQueryOptions{
		Query:             queryText,
		Regex:             regex,
		Scope:             parsedScope,
		Mode:              mode,
		RepoDir:           repoDir,
		Project:           project,
		Files:             files,
		IncludeUnverified: false,
		Limit:             limit,
	})
	if err != nil {
		return nil, nil, err
	}
	return res.Hits, collectTeamHitIDs(res.Hits), nil
}

func collectTeamHitIDs(hits []index.TeamHit) []string {
	if len(hits) == 0 {
		return nil
	}
	ids := make([]string, 0, len(hits))
	for _, h := range hits {
		if h.ID != "" {
			ids = append(ids, "team:"+h.ID)
		}
	}
	return ids
}

func appendUniqueIDs(dst, extra []string) []string {
	for _, id := range extra {
		if id != "" && !slices.Contains(dst, id) {
			dst = append(dst, id)
		}
	}
	return dst
}

func formatTeamHitsSection(header string, hits []index.TeamHit) string {
	if len(hits) == 0 {
		return ""
	}
	var b strings.Builder
	if strings.TrimSpace(header) != "" {
		b.WriteString(strings.TrimSpace(header))
		b.WriteByte('\n')
	}
	hasBody := false
	for _, h := range hits {
		b.WriteString("- ")
		b.WriteString(formatTeamCardSummary(h.Card))
		b.WriteByte('\n')
		if strings.TrimSpace(h.Body) != "" {
			hasBody = true
		}
	}
	if hasBody || strings.Contains(header, "Team knowledge") {
		b.WriteString("(use context or `deja team show team:<id>` for full body)\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func isTeamCardIDQuery(q string) (string, bool) {
	trimmed := strings.TrimSpace(q)
	if len(trimmed) > len("team:") && strings.EqualFold(trimmed[:len("team:")], "team:") {
		return strings.TrimSpace(trimmed[len("team:"):]), true
	}
	if len(trimmed) >= 6 && len(trimmed) <= 64 && !strings.ContainsAny(trimmed, " \t\r\n") {
		isHex := true
		for _, r := range trimmed {
			if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
				isHex = false
				break
			}
		}
		if isHex {
			return strings.ToLower(trimmed), false
		}
	}
	return "", false
}

func lookupTeamCardContext(dir, idOrQuery, cwd string) (*index.TeamEntryRecord, bool, error) {
	prefix, explicitPrefix := isTeamCardIDQuery(idOrQuery)
	if prefix == "" {
		return nil, false, nil
	}
	if vault.IsLocked(dir) {
		return nil, false, nil
	}
	cfg, err := team.LoadTeamsConfig()
	if err != nil || len(cfg.Teams) == 0 {
		if explicitPrefix {
			return nil, false, errors.New("no team configured — run `deja team init` or `deja team join <remote-url>`")
		}
		return nil, false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rec, err := index.LookupTeamCard(ctx, dir, prefix, teamRepoDirForCWD(cwd), "")
	if err != nil {
		if explicitPrefix {
			return nil, false, err
		}
		return nil, false, nil
	}
	return rec, true, nil
}

func teamProjectSlice(projectKey string) []string {
	if strings.TrimSpace(projectKey) == "" {
		return nil
	}
	return []string{projectKey}
}

func teamCardContextBlock(rec *index.TeamEntryRecord) string {
	if rec == nil {
		return ""
	}
	text := strings.TrimRight(formatTeamCardFull(rec.Card), "\n")
	if rec.Stale {
		if len(rec.StaleFiles) > 0 {
			text += fmt.Sprintf("\nwarning: stale — referenced files changed (%s)", strings.Join(rec.StaleFiles, ", "))
		} else {
			text += "\nwarning: stale — referenced files changed since card update"
		}
	}
	return text + "\n"
}

func extractRememberFiles(repoRoot, text, bodyRaw string) []team.FileRef {
	root := strings.TrimSpace(repoRoot)
	if root == "" {
		return nil
	}
	var refs []team.FileRef
	seen := make(map[string]bool)
	for field := range strings.FieldsSeq(text + "\n" + bodyRaw) {
		cand := strings.Trim(field, `"'`+"`()[]{}:,;<>")
		cand = filepath.ToSlash(strings.TrimSpace(cand))
		cand = strings.TrimPrefix(cand, "./")
		if idx := strings.IndexByte(cand, '#'); idx > 0 {
			cand = cand[:idx]
		}
		tryPaths := []string{cand}
		if idx := strings.LastIndexByte(cand, ':'); idx > 0 {
			suffix := cand[idx+1:]
			allDigits := suffix != ""
			for _, r := range suffix {
				if r < '0' || r > '9' {
					allDigits = false
					break
				}
			}
			if allDigits {
				tryPaths = append(tryPaths, cand[:idx])
			}
		}
		for _, c := range tryPaths {
			if c == "" || (!strings.Contains(c, "/") && !strings.Contains(c, ".")) {
				continue
			}
			if strings.HasPrefix(c, "/") || c == ".." || strings.HasPrefix(c, "../") {
				continue
			}
			cleaned := filepath.Clean(filepath.FromSlash(c))
			if filepath.IsAbs(cleaned) || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
				continue
			}
			fi, err := os.Stat(filepath.Join(root, cleaned))
			if err != nil || fi.IsDir() {
				continue
			}
			slash := filepath.ToSlash(cleaned)
			if !seen[slash] {
				seen[slash] = true
				refs = append(refs, team.FileRef{Path: slash})
			}
			break
		}
	}
	return refs
}

func teamBlameFiles(cwd string, target search.BlameTarget) []string {
	var files []string
	seen := make(map[string]bool)
	add := func(p string) {
		p = filepath.ToSlash(strings.TrimSpace(p))
		if p != "" && !seen[p] {
			seen[p] = true
			files = append(files, p)
		}
	}
	if root := teamGitRootForCWD(cwd); root != "" && strings.TrimSpace(target.FullPath) != "" {
		if rel, err := filepath.Rel(root, target.FullPath); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			add(rel)
		}
	}
	add(target.Base)
	return files
}

func queryTeamHandoffHits(dir, readScope, project, cwd string, limit int) ([]index.TeamHit, []string, error) {
	if limit <= 0 {
		limit = 5
	}
	hits, _, err := queryTeamForMode(dir, "", "", readScope, "handoff", project, cwd, nil, max(limit*3, 10))
	if err != nil {
		return nil, nil, err
	}
	var filtered []index.TeamHit
	for _, h := range hits {
		if h.Kind != team.KindHandoff {
			continue
		}
		filtered = append(filtered, h)
		if len(filtered) >= limit {
			break
		}
	}
	return filtered, collectTeamHitIDs(filtered), nil
}
