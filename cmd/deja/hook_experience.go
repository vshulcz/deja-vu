package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/cjkfold"
	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/hookengine"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
)

const experienceRadarMaxBytes = 360

var (
	reExpPkgInstallSegment = regexp.MustCompile(`(?i)(?:^|\s)(?:npm\s+(?:install|i|add)|pnpm\s+(?:add|install|i)|yarn\s+add|bun\s+(?:add|install|i)|pip3?\s+install|uv\s+(?:add|pip\s+install)|poetry\s+add|cargo\s+add|go\s+get|gem\s+install|bundle\s+add|composer\s+require|brew\s+install|apt(?:-get)?\s+install|apk\s+add|dotnet\s+add\s+package)(?:\s|$)`)
	reExpPkgRejectSegment  = regexp.MustCompile(`(?i)(?:^|\s)(?:uninstall|remove|rm|del|delete|purge|why|list|ls|outdated|audit|search|info|show)(?:\s|$)`)
	reExpShellSep          = regexp.MustCompile(`(?:\s*&&\s*|\s*\|\|\s*|;|\||\n)`)
)

func experienceAllowedProjects(cwd string, pol policy.Policy) []string {
	if strings.TrimSpace(cwd) == "" {
		return nil
	}
	cands := digest.ProjectNameCandidates(cwd)
	out := make([]string, 0, len(cands))
	seen := make(map[string]bool, len(cands))
	for _, p := range cands {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		if pol.Allows(policy.ActivationAuto, p) {
			out = append(out, p)
		}
	}
	return out
}

func experienceItemsForCWD(dir, cwd string, pol policy.Policy, persist bool) []index.ExperienceItem {
	if dir == "" || !planIndexReady(dir) {
		return nil
	}
	projs := experienceAllowedProjects(cwd, pol)
	if len(projs) == 0 {
		return nil
	}
	items, err := index.ProjectExperienceMode(dir, projs, persist)
	if err != nil || len(items) == 0 {
		return nil
	}
	return items
}

// experienceRadarBlock formats a compact (<=360B) peripheral memory radar of
// settled project lessons and concepts for SessionStart.
func experienceRadarBlock(dir string, allowedProjects []string) string {
	if dir == "" || len(allowedProjects) == 0 || !planIndexReady(dir) {
		return ""
	}
	items, err := index.ProjectExperience(dir, allowedProjects)
	if err != nil || len(items) == 0 {
		return ""
	}
	const header = "recall radar:"
	var b strings.Builder
	b.WriteString(header)
	added := 0
	for _, it := range items {
		card := index.FormatExperienceCard(it)
		if card == "" {
			continue
		}
		line := "\n- " + card
		if b.Len()+len(line) <= experienceRadarMaxBytes {
			b.WriteString(line)
			added++
			if added >= 3 {
				break
			}
			continue
		}
		if added == 0 {
			budget := experienceRadarMaxBytes - len(header) - len("\n- ")
			if clipped := clipExperienceCardPreserveProv(card, budget); clipped != "" {
				b.WriteString("\n- ")
				b.WriteString(clipped)
				added++
			}
		}
		break
	}
	if added == 0 {
		return ""
	}
	return b.String()
}

func clipExperienceCardPreserveProv(card string, maxBytes int) string {
	if len(card) <= maxBytes {
		return card
	}
	if maxBytes < 24 {
		return ""
	}
	provIdx := strings.LastIndex(card, " (deja:")
	if provIdx < 0 {
		return clipUTF8Bytes(card, maxBytes)
	}
	prov := card[provIdx:]
	headBudget := maxBytes - len(prov) - 3
	if headBudget < 12 {
		return clipUTF8Bytes(card, maxBytes)
	}
	return clipUTF8Bytes(card[:provIdx], headBudget) + "..." + prov
}

func clipUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	b := 0
	for i, r := range s {
		w := utf8.RuneLen(r)
		if b+w > maxBytes {
			return s[:i]
		}
		b += w
	}
	return s
}

func promptExperienceAdvisories(dir, cwd, sessionID, asked string, readOnly bool, seen, skip map[string]bool) []promptAdvisoryItem {
	if dir == "" || cwd == "" || strings.TrimSpace(asked) == "" {
		return nil
	}
	items := experienceItemsForCWD(dir, cwd, policy.Load(), !readOnly)
	if len(items) == 0 {
		return nil
	}
	queryFiles, _ := extractLiveRulePathsAndSymbols(cwd, asked)
	matches := index.MatchExperience(items, index.ExperienceQuery{
		Text:           asked,
		FilePaths:      queryFiles,
		AllowFileMatch: true,
		ExcludeID:      sessionID,
		Limit:          2,
	})
	if len(matches) == 0 {
		return nil
	}
	var out []promptAdvisoryItem
	for _, it := range matches {
		if it.SessionID != "" && skip[it.SessionID] {
			continue
		}
		tok := "exp:" + string(it.Kind) + ":" + it.Subject
		if seen[tok] {
			continue
		}
		card := index.FormatExperienceCard(it)
		if card == "" {
			continue
		}
		out = append(out, promptAdvisoryItem{line: card, tokens: []string{tok}})
	}
	return out
}

func planExperienceFindings(dir, cwd, plan string, pol policy.Policy, projects []string, sessionID string, existing []planFinding, seen map[string]bool) []planFinding {
	if dir == "" || cwd == "" || strings.TrimSpace(plan) == "" || !planIndexReady(dir) {
		return nil
	}
	cands := projects
	if len(cands) == 0 {
		cands = digest.ProjectNameCandidates(cwd)
	}
	allowed := make([]string, 0, len(cands))
	for _, p := range cands {
		p = strings.TrimSpace(p)
		if p != "" && pol.Allows(policy.ActivationAuto, p) {
			allowed = append(allowed, p)
		}
	}
	if len(allowed) == 0 {
		return nil
	}
	items, err := index.ProjectExperience(dir, allowed)
	if err != nil || len(items) == 0 {
		return nil
	}
	queryFiles, _ := extractLiveRulePathsAndSymbols(cwd, plan)
	matches := index.MatchExperience(items, index.ExperienceQuery{
		Text:           plan,
		FilePaths:      queryFiles,
		AllowFileMatch: true,
		ExcludeID:      sessionID,
		Limit:          2,
	})
	var out []planFinding
	for _, it := range matches {
		tok := "plan:exp:" + string(it.Kind) + ":" + it.Subject
		if seen[tok] {
			continue
		}
		lowSub := strings.ToLower(cjkfold.String(it.Subject))
		dup := false
		for _, ex := range existing {
			if strings.Contains(strings.ToLower(cjkfold.String(ex.line)), lowSub) {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		card := index.FormatExperienceCard(it)
		if card == "" {
			continue
		}
		out = append(out, planFinding{line: card, token: tok})
	}
	return out
}

func spawnExperienceBlock(dir, sessionID, cwd, text string) string {
	if dir == "" || cwd == "" || strings.TrimSpace(text) == "" {
		return ""
	}
	items := experienceItemsForCWD(dir, cwd, policy.Load(), true)
	if len(items) == 0 {
		return ""
	}
	queryFiles, _ := extractLiveRulePathsAndSymbols(cwd, text)
	matches := index.MatchExperience(items, index.ExperienceQuery{
		Text:           text,
		FilePaths:      queryFiles,
		AllowFileMatch: true,
		ExcludeID:      sessionID,
		Limit:          2,
	})
	if len(matches) == 0 {
		return ""
	}
	lines := make([]string, 0, len(matches))
	for _, it := range matches {
		if card := index.FormatExperienceCard(it); card != "" {
			lines = append(lines, card)
		}
	}
	return strings.Join(lines, "\n")
}

func webLookupExperienceLine(dir, cwd string, input toolHookInput, used func(string) bool) string {
	if postToolEvent(input.HookEventName) || dir == "" || cwd == "" {
		return ""
	}
	q := strings.TrimSpace(strings.Join([]string{
		input.ToolInput.Query,
		input.ToolInput.Q,
		input.ToolInput.URL,
		input.ToolInput.URI,
	}, " "))
	if q == "" {
		return ""
	}
	items := experienceItemsForCWD(dir, cwd, policy.Load(), true)
	if len(items) == 0 {
		return ""
	}
	matches := index.MatchExperience(items, index.ExperienceQuery{
		Text:      q,
		ExcludeID: input.SessionID,
		Limit:     3,
	})
	for _, it := range matches {
		card := index.FormatExperienceCard(it)
		if card != "" && (used == nil || !used(card)) {
			return card
		}
	}
	return ""
}

func commandExperienceLine(dir, cwd, cmd, self string, used func(string) bool) string {
	line, _ := commandExperienceLookup(dir, cwd, cmd, self, used)
	return line
}

func commandExperienceLookup(dir, cwd, cmd, self string, used func(string) bool) (string, bool) {
	installText := extractPackageInstallSegments(cmd)
	if installText == "" || dir == "" || cwd == "" {
		return "", false
	}
	items := experienceItemsForCWD(dir, cwd, policy.Load(), true)
	if len(items) == 0 {
		return "", false
	}
	abandoned := filterAbandonedExperience(items)
	if len(abandoned) == 0 {
		return "", false
	}
	matches := index.MatchExperience(abandoned, index.ExperienceQuery{
		Text:      installText,
		ExcludeID: self,
		Limit:     3,
	})
	skipped := false
	for _, it := range matches {
		card := index.FormatExperienceCard(it)
		if card == "" {
			continue
		}
		if used != nil && used(card) {
			skipped = true
			continue
		}
		return card, skipped
	}
	return "", skipped
}

func extractPackageInstallSegments(cmd string) string {
	if strings.TrimSpace(cmd) == "" {
		return ""
	}
	segs := reExpShellSep.Split(cmd, -1)
	var kept []string
	for _, seg := range segs {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		if reExpPkgRejectSegment.MatchString(seg) {
			continue
		}
		if reExpPkgInstallSegment.MatchString(seg) {
			kept = append(kept, seg)
		}
	}
	return strings.Join(kept, "\n")
}

func editExperienceLine(dir, cwd, path, oldText, newText, selfID string) string {
	if dir == "" || cwd == "" || strings.TrimSpace(newText) == "" {
		return ""
	}
	items := experienceItemsForCWD(dir, cwd, policy.Load(), true)
	if len(items) == 0 {
		return ""
	}
	abandoned := filterAbandonedExperience(items)
	if len(abandoned) == 0 {
		return ""
	}
	matches := index.MatchExperience(abandoned, index.ExperienceQuery{
		FilePath:  path,
		AddedText: newText,
		ExcludeID: selfID,
		Limit:     4,
	})
	for _, it := range matches {
		if experienceSubjectInText(it.Subject, oldText) {
			continue
		}
		if card := index.FormatExperienceCard(it); card != "" {
			return card
		}
	}
	return ""
}

func filterAbandonedExperience(items []index.ExperienceItem) []index.ExperienceItem {
	var out []index.ExperienceItem
	for _, it := range items {
		if it.Kind == index.ExperienceAbandoned {
			out = append(out, it)
		}
	}
	return out
}

func experienceSubjectInText(subject, text string) bool {
	lowSub := strings.ToLower(cjkfold.String(strings.TrimSpace(subject)))
	if lowSub == "" || strings.TrimSpace(text) == "" {
		return false
	}
	probe := []index.ExperienceItem{{Kind: index.ExperienceAbandoned, Subject: lowSub}}
	return len(index.MatchExperience(probe, index.ExperienceQuery{Text: text, Limit: 1})) > 0
}

func appendExperienceToolLine(line, expLine string) string {
	if expLine == "" {
		return line
	}
	if line == "" {
		return expLine
	}
	if len(line)+1+len(expLine) <= toolHookMaxBytes {
		return line + "\n" + expLine
	}
	return line
}

func toolEditOldNew(cwd, path, rawOldStr, newStr string, ti hookengine.ToolInput) (oldText, newText string) {
	var oldParts []string
	if v := firstNonEmpty(rawOldStr, ti.OldString, ti.OldStr, ti.OldText, ti.OldTextSnake, ti.OldStringCamel, ti.TargetContent, ti.Target, ti.TargetLower); v != "" {
		oldParts = append(oldParts, v)
	}
	var newParts []string
	if v := firstNonEmpty(newStr, ti.NewString, ti.NewStr, ti.NewText, ti.NewTextSnake, ti.NewStringCamel, ti.Content, ti.ContentUpper, ti.FileText, ti.NewSource, ti.ReplacementContent, ti.Replacement, ti.ReplacementLower); v != "" {
		newParts = append(newParts, v)
	}
	for _, ed := range ti.Edits {
		if v := firstNonEmpty(ed.OldString, ed.OldStr, ed.OldText); v != "" {
			oldParts = append(oldParts, v)
		}
		if v := firstNonEmpty(ed.NewString, ed.NewStr, ed.NewText); v != "" {
			newParts = append(newParts, v)
		}
	}
	oldText = strings.Join(oldParts, "\n")
	newText = strings.Join(newParts, "\n")
	if oldText == "" && newText != "" && path != "" {
		diskPath := path
		if !filepath.IsAbs(diskPath) && cwd != "" {
			diskPath = filepath.Join(cwd, diskPath)
		}
		if raw, err := os.ReadFile(diskPath); err == nil && len(raw) > 0 && len(raw) <= 256<<10 {
			oldText = string(raw)
		}
	}
	return oldText, newText
}
