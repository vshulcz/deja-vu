package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/hookengine"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/jsonout"
	"github.com/vshulcz/deja-vu/internal/redact"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
)

type rulesPromoteJSON struct {
	SchemaVersion  int    `json:"schema_version"`
	N              int    `json:"n"`
	Kind           string `json:"kind"`
	Target         string `json:"target"`
	Path           string `json:"path"`
	Rule           string `json:"rule"`
	DryRun         bool   `json:"dry_run"`
	AlreadyPresent bool   `json:"already_present"`
	Written        bool   `json:"written"`
}

var promoteTargetNames = []string{
	"AGENTS.md",
	"CODING_STANDARDS.md",
	"CLAUDE.md",
	"rules",
	"team",
}

func normalizePromoteTarget(raw string) string {
	t := strings.TrimSpace(raw)
	if t == "AGENTS.md + regression test" {
		return "AGENTS.md"
	}
	if t == "" {
		return "rules"
	}
	return t
}

func validatePromoteTarget(target string) error {
	if strings.ContainsAny(target, `/\`) || strings.Contains(target, "..") {
		return fmt.Errorf("rules promote: invalid --target %q — allowed: %s", target, strings.Join(promoteTargetNames, ", "))
	}
	if slices.Contains(promoteTargetNames, target) {
		return nil
	}
	return fmt.Errorf("rules promote: invalid --target %q — allowed: %s", target, strings.Join(promoteTargetNames, ", "))
}

func normalizeRuleComparisonLine(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "- ")
	s = strings.TrimPrefix(s, "* ")
	s = strings.Join(strings.Fields(s), " ")
	s = strings.TrimRight(s, ".")
	return strings.ToLower(strings.TrimSpace(s))
}

func ruleLineAlreadyPresent(content, ruleText string) bool {
	want := normalizeRuleComparisonLine(ruleText)
	if want == "" {
		return false
	}
	for line := range strings.SplitSeq(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		if normalizeRuleComparisonLine(line) == want {
			return true
		}
	}
	return false
}

func insertUnderStandingRules(existing, ruleText string) string {
	bullet := "- " + strings.TrimSpace(ruleText)
	norm := strings.ReplaceAll(existing, "\r\n", "\n")
	if strings.TrimSpace(norm) == "" {
		return "## Standing Rules\n\n" + bullet + "\n"
	}
	lines := strings.Split(norm, "\n")
	headIdx := -1
	for i, line := range lines {
		if strings.EqualFold(strings.TrimSpace(line), "## Standing Rules") {
			headIdx = i
			break
		}
	}
	if headIdx < 0 {
		trimmed := strings.TrimRight(norm, "\n")
		return trimmed + "\n\n## Standing Rules\n\n" + bullet + "\n"
	}
	sectionEnd := len(lines)
	for i := headIdx + 1; i < len(lines); i++ {
		if strings.HasPrefix(strings.TrimSpace(lines[i]), "#") {
			sectionEnd = i
			break
		}
	}
	insertAfter := headIdx
	for i := headIdx + 1; i < sectionEnd; i++ {
		if strings.TrimSpace(lines[i]) != "" {
			insertAfter = i
		}
	}
	out := make([]string, 0, len(lines)+2)
	out = append(out, lines[:insertAfter+1]...)
	if insertAfter == headIdx && (insertAfter+1 >= len(lines) || strings.TrimSpace(lines[insertAfter+1]) != "") {
		out = append(out, "")
	}
	out = append(out, bullet)
	out = append(out, lines[insertAfter+1:]...)
	res := strings.Join(out, "\n")
	if !strings.HasSuffix(res, "\n") {
		res += "\n"
	}
	return res
}

func parseRuleCandidateIndex(arg string) (int, error) {
	raw := strings.TrimPrefix(strings.TrimSpace(arg), "#")
	if raw == "" {
		return 0, fmt.Errorf("rules promote: expected candidate number like #3, got %q", arg)
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("rules promote: expected positive candidate number like #3, got %q", arg)
	}
	return n, nil
}

func rulesPromoteWriteProject(project, candProject string) string {
	cwdProject := ""
	if cwd := howCwd(); cwd != "" {
		cwdProject = sources.ClaudeProjectName(cwd)
	}
	return firstNonEmpty(strings.TrimSpace(project), strings.TrimSpace(candProject), cwdProject)
}

func validateRulesPromoteAccess(dir, target, project string) error {
	if target != "" {
		if err := validatePromoteTarget(target); err != nil {
			return err
		}
	}
	return checkCLIAccess(dir, "read", project)
}

func enforceRulesPromoteAccess(dir, project, candProject string, dryRun bool) error {
	if candProject != "" && candProject != project {
		if err := checkCLIAccess(dir, "read", candProject); err != nil {
			return err
		}
	}
	if !dryRun {
		if err := checkCLIAccess(dir, "write", rulesPromoteWriteProject(project, candProject)); err != nil {
			return err
		}
	}
	return nil
}

var rulesPromoteFlags = []string{"--project", "--target", "--text", "--since", "--dry-run", "--json"}

func runRulesPromote(dir string, w io.Writer, args []string) error {
	var (
		idx      int
		project  string
		target   string
		textFlag string
		since    time.Duration
		dryRun   bool
		asJSON   bool
	)
	args = splitKnownValueFlags(args, "--project", "--target", "--text", "--since")
	for i := 0; i < len(args); i++ {
		a := args[i]
		if err := retiredFlagError("rules promote", a); err != nil {
			return err
		}
		switch a {
		case "--dry-run":
			dryRun = true
		case "--json":
			asJSON = true
		case "--project", "--target", "--text", "--since":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return fmt.Errorf("rules promote: %s needs value", a)
			}
			i++
			val := strings.TrimSpace(args[i])
			switch a {
			case "--project":
				project = val
			case "--target":
				target = val
			case "--text":
				textFlag = val
			case "--since":
				d, err := parseDur(val)
				if err != nil {
					return err
				}
				since = d
			}
		default:
			if strings.HasPrefix(a, "-") {
				return unknownFlag("rules promote", a, rulesPromoteFlags)
			}
			if idx != 0 {
				return fmt.Errorf("rules promote: expected one candidate number, got extra argument %q", a)
			}
			n, err := parseRuleCandidateIndex(a)
			if err != nil {
				return err
			}
			idx = n
		}
	}
	if idx == 0 {
		return errors.New("rules promote: missing candidate number — usage: `deja rules promote <#n> [--target name] [--dry-run]`")
	}
	if err := validateRulesPromoteAccess(dir, target, project); err != nil {
		return err
	}
	var scope []string
	if project != "" {
		scope = []string{project}
	}
	if err := index.Ensure(dir, "", false, os.Stderr); err != nil {
		return ensureError(dir, err)
	}
	cands, _, err := collectRuleCandidates(dir, since, 0, scope)
	if err != nil {
		return err
	}
	var cand *ruleCandidate
	for i := range cands {
		if cands[i].N == idx {
			cand = &cands[i]
			break
		}
	}
	if cand == nil {
		return fmt.Errorf("rules promote: candidate #%d not found", idx)
	}
	if aerr := enforceRulesPromoteAccess(dir, project, cand.Project, dryRun); aerr != nil {
		return aerr
	}
	ruleText := textFlag
	if ruleText == "" {
		ruleText = cand.DraftRule
	}
	if ruleText == "" {
		ruleText, _ = normalizeRuleCorrectionDraft(firstNonEmpty(cand.fullCorrection, cand.Correction))
	}
	ruleText, _ = redact.Text(ruleText)
	ruleText = search.SafeLine(strings.Join(strings.Fields(ruleText), " "))
	if ruleText == "" {
		return fmt.Errorf("rules promote: candidate #%d produced an empty rule — pass --text", idx)
	}
	if target == "" {
		target = normalizePromoteTarget(cand.Target)
		if err := validatePromoteTarget(target); err != nil {
			target = "rules"
		}
	}

	res := rulesPromoteJSON{
		SchemaVersion: jsonout.Version,
		N:             cand.N,
		Kind:          cand.Kind,
		Target:        target,
		Rule:          ruleText,
		DryRun:        dryRun,
	}

	switch target {
	case "team":
		res.Path = "team"
		if !dryRun {
			wr, entry, err := rememberTeamCard(dir, howCwd(), ruleText, project, "decision", "", "", "")
			if err != nil {
				return err
			}
			res.Written = true
			if entry != nil {
				res.Path = firstNonEmpty(wr.ShardPath, "team:"+entry.ID)
			} else {
				res.Path = firstNonEmpty(wr.ShardPath, "team")
			}
		}
	default:
		var targetPath string
		if target == "rules" {
			targetPath = rulesSourcePath()
		} else {
			cwd := howCwd()
			root := sources.RepoRoot(cwd)
			if root == "" {
				root = cwd
			}
			targetPath = filepath.Join(root, target)
		}
		res.Path = targetPath
		raw, rErr := os.ReadFile(targetPath)
		if rErr != nil && !os.IsNotExist(rErr) {
			return rErr
		}
		existing := string(raw)
		if ruleLineAlreadyPresent(existing, ruleText) {
			res.AlreadyPresent = true
		} else {
			updated := insertUnderStandingRules(existing, ruleText)
			if target == "rules" && len(updated) > rulesMaxBytes {
				return fmt.Errorf("%s would exceed %d bytes limit", shortHome(targetPath), rulesMaxBytes)
			}
			if !dryRun {
				if target == "rules" {
					if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
						return err
					}
				}
				if err := atomicfile.Write(targetPath, []byte(updated), 0o644); err != nil {
					return err
				}
				res.Written = true
			}
		}
	}

	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		return enc.Encode(res)
	}
	action := "promoted"
	switch {
	case res.AlreadyPresent:
		action = "already present"
	case res.DryRun:
		action = "dry-run"
	}
	fmt.Fprintf(w, "rules promote (%s): #%d -> %s (%s): %s\n", action, res.N, res.Target, shortHome(res.Path), res.Rule)
	return nil
}

func ruleAlreadyInStandingFiles(root, ruleText string) bool {
	if root != "" {
		for _, name := range []string{"AGENTS.md", "CODING_STANDARDS.md", "CLAUDE.md"} {
			if raw, err := os.ReadFile(filepath.Join(root, name)); err == nil && ruleLineAlreadyPresent(string(raw), ruleText) {
				return true
			}
		}
	}
	if raw, err := os.ReadFile(rulesSourcePath()); err == nil && ruleLineAlreadyPresent(string(raw), ruleText) {
		return true
	}
	return false
}

func orientRulePromotionNudge(dir, cwd string, projects []string) string {
	if dir == "" || len(projects) == 0 {
		return ""
	}
	cands, _, err := collectRuleCandidates(dir, 90*24*time.Hour, 0, projects)
	if err != nil || len(cands) == 0 {
		return ""
	}
	root := sources.RepoRoot(cwd)
	if root == "" {
		root = cwd
	}
	ledgerKey := "rule-promote:" + hookengine.SeenKey(strings.ToLower(strings.TrimSpace(projects[0])))
	for _, c := range slices.Backward(cands) {
		if c.Kind != "rule" || c.SessionCount < 3 || c.DraftRule == "" {
			continue
		}
		_, fp := normalizeRuleCorrectionDraft(firstNonEmpty(c.fullCorrection, c.Correction))
		if fp == "" {
			fp = ruleCorrectionFingerprint(c.DraftRule)
		}
		if fp == "" {
			continue
		}
		if ruleAlreadyInStandingFiles(root, c.DraftRule) {
			continue
		}
		target := normalizePromoteTarget(c.Target)
		if err := validatePromoteTarget(target); err != nil {
			target = "AGENTS.md"
		}
		token := "rule:" + hookengine.ShortHash(fp)
		if !hookengine.NewLedger(dir).ClaimOnce(ledgerKey, token) {
			continue
		}
		return fmt.Sprintf("promote recurring rule (#%d, %d sessions): %q — run `deja rules promote #%d --target %s`", c.N, c.SessionCount, c.DraftRule, c.N, target)
	}
	return ""
}
