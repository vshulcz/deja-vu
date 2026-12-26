package main

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/team"
	"github.com/vshulcz/deja-vu/internal/utf8cut"
	"github.com/vshulcz/deja-vu/internal/vault"
)

const teamSessionStartMaxBytes = 1200

func shortTeamCardID(id string) string {
	id = strings.TrimSpace(id)
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func formatTeamHookStaleSuffix(c team.Card) string {
	if !c.Stale {
		return ""
	}
	if len(c.StaleFiles) > 0 {
		return " [stale: " + search.SafeLine(strings.Join(c.StaleFiles, ", ")) + "]"
	}
	return " [stale]"
}

func formatTeamHookCardLine(c team.Card) string {
	return formatTeamHookCardLineBudget(c, 0)
}

func formatTeamHookCardLineBudget(c team.Card, maxBytes int) string {
	prefix := fmt.Sprintf("[team %s] ", c.Kind)
	suffix := fmt.Sprintf(" (team:%s)%s", shortTeamCardID(c.ID), formatTeamHookStaleSuffix(c))
	summary := search.SafeLine(strings.TrimSpace(c.Summary))
	if maxBytes > 0 && len(prefix)+len(summary)+len(suffix) > maxBytes {
		avail := maxBytes - len(prefix) - len(suffix)
		if avail >= 16 {
			summary = strings.TrimSpace(utf8cut.Bytes(summary, avail))
		}
	}
	return prefix + summary + suffix
}

func attachTeamSessionStartMemory(dir, ctxCWD, existingDigest string, servedProjects []string) (string, int, []string) {
	if dir == "" || vault.IsLocked(dir) {
		return existingDigest, 0, servedProjects
	}
	if strings.TrimSpace(ctxCWD) == "" {
		return existingDigest, 0, servedProjects
	}
	cfg, err := team.LoadTeamsConfig()
	if err != nil || len(cfg.Teams) == 0 {
		return existingDigest, 0, servedProjects
	}
	res, err := index.QueryTeamCards(context.Background(), dir, index.TeamQueryOptions{
		Scope:             query.ScopeTeam,
		Mode:              "orient",
		RepoDir:           ctxCWD,
		VerifiedOnly:      false,
		IncludeUnverified: false,
		Limit:             6,
	})
	if err != nil || len(res.Hits) == 0 {
		return existingDigest, 0, servedProjects
	}

	const header = "Team knowledge:\n"
	const footer = "(use context team:<id> or `deja team show team:<id>` for full card)"
	var lines strings.Builder
	count := 0
	for _, h := range res.Hits {
		if h.Status != team.StatusVerified && h.Kind != team.KindHandoff {
			continue
		}
		line := "- " + formatTeamHookCardLine(h.Card) + "\n"
		if len(header)+lines.Len()+len(line)+len(footer) > teamSessionStartMaxBytes {
			if count == 0 {
				avail := teamSessionStartMaxBytes - len(header) - len(footer) - len("- \n")
				clipped := formatTeamHookCardLineBudget(h.Card, avail)
				candidate := "- " + clipped + "\n"
				if len(header)+len(candidate)+len(footer) <= teamSessionStartMaxBytes {
					line = candidate
				} else {
					break
				}
			} else {
				break
			}
		}
		lines.WriteString(line)
		count++
		if pk := strings.TrimSpace(h.ProjectKey); pk != "" && !slices.Contains(servedProjects, pk) {
			servedProjects = append(servedProjects, pk)
		}
	}
	if count == 0 {
		return existingDigest, 0, servedProjects
	}
	block := header + lines.String() + footer
	if strings.TrimSpace(existingDigest) == "" {
		return block, count, servedProjects
	}
	return strings.TrimRight(existingDigest, "\n") + "\n\n" + block, count, servedProjects
}

func teamHookBlameFiles(repoCWD, path string) []string {
	var files []string
	seen := make(map[string]bool)
	add := func(p string) {
		p = filepath.ToSlash(strings.TrimPrefix(strings.TrimSpace(p), "./"))
		if p != "" && p != "." && !seen[p] {
			seen[p] = true
			files = append(files, p)
		}
	}
	absPath := path
	if !filepath.IsAbs(absPath) && repoCWD != "" {
		absPath = filepath.Join(repoCWD, path)
	}
	for _, f := range teamBlameFiles(repoCWD, search.BlameTarget{
		FullPath: filepath.Clean(absPath),
		Base:     filepath.Base(path),
	}) {
		add(f)
	}
	if repoCWD != "" && filepath.IsAbs(absPath) {
		if rel, err := filepath.Rel(repoCWD, filepath.Clean(absPath)); err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			add(rel)
		}
	}
	if !filepath.IsAbs(path) {
		add(path)
	}
	return files
}

func teamFileHookTail(dir, cwd, path string) string {
	if dir == "" || strings.TrimSpace(path) == "" || vault.IsLocked(dir) {
		return ""
	}
	cfg, err := team.LoadTeamsConfig()
	if err != nil || len(cfg.Teams) == 0 {
		return ""
	}
	repoCWD := strings.TrimSpace(cwd)
	if repoCWD == "" && filepath.IsAbs(path) {
		repoCWD = filepath.Dir(filepath.Clean(path))
	}
	if repoCWD == "" {
		return ""
	}
	files := teamHookBlameFiles(repoCWD, path)
	if len(files) == 0 {
		return ""
	}
	res, err := index.QueryTeamCards(context.Background(), dir, index.TeamQueryOptions{
		Scope:             query.ScopeTeam,
		Mode:              "blame",
		RepoDir:           repoCWD,
		Files:             files,
		Kinds:             []string{team.KindGotcha, team.KindFix, team.KindDecision, team.KindTopic},
		IncludeUnverified: false,
		Limit:             1,
	})
	if err != nil || len(res.Hits) == 0 {
		return ""
	}
	line := formatTeamHookCardLineBudget(res.Hits[0].Card, 220)
	return " — " + line
}

func teamFixHookLine(dir, cwd, command, output string) string {
	if dir == "" || strings.TrimSpace(cwd) == "" || strings.TrimSpace(output) == "" || vault.IsLocked(dir) || index.IsInlineOrBareSyntaxFailure(command, output) {
		return ""
	}
	cfg, err := team.LoadTeamsConfig()
	if err != nil || len(cfg.Teams) == 0 {
		return ""
	}
	clamped := clampOutput(output)
	probes := nearErrorProbesFromOutput(clamped)
	if len(probes) == 0 {
		for raw := range strings.SplitSeq(clamped, "\n") {
			trimmed := strings.TrimSpace(raw)
			if len(trimmed) >= 8 {
				probes = append(probes, trimmed)
				break
			}
		}
	}
	if cmd := strings.TrimSpace(command); cmd != "" && len(probes) < 4 {
		probes = append(probes, cmd)
	}
	if len(probes) > 4 {
		probes = probes[:4]
	}
	for _, probe := range probes {
		res, err := index.QueryTeamCards(context.Background(), dir, index.TeamQueryOptions{
			Query:             probe,
			Scope:             query.ScopeTeam,
			Mode:              "fix",
			RepoDir:           cwd,
			Kinds:             []string{team.KindFix, team.KindGotcha},
			IncludeUnverified: false,
			Limit:             1,
		})
		if err != nil || len(res.Hits) == 0 {
			continue
		}
		h := res.Hits[0]
		cmdHint := ""
		if len(h.Commands) > 0 {
			if c := search.SafeLine(strings.TrimSpace(h.Commands[0])); c != "" {
				cmdHint = " -> " + c
			}
		}
		avail := toolAfterMaxBytes - len(cmdHint)
		line := formatTeamHookCardLineBudget(h.Card, avail)
		if cmdHint != "" && len(line)+len(cmdHint) <= toolAfterMaxBytes {
			line += cmdHint
		}
		return line
	}
	return ""
}
