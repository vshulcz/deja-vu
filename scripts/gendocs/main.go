// Command gendocs renders synced blocks across README.md, translated root
// READMEs (docs/readme/README.*.md), and active extension docs, and checks
// source-hash parity, required metrics, heading structure, and locale hygiene.
//
//	go run ./scripts/gendocs
//	go run ./scripts/gendocs -stamp
//	go run ./scripts/gendocs -check
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type rootLocale struct {
	Code string `json:"code"`
	File string `json:"file"`
	Name string `json:"name"`
}

type extLocale struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

type badgesBundle struct {
	Website      string `json:"website"`
	LiveDemo     string `json:"live_demo"`
	Docs         string `json:"docs"`
	DocsURL      string `json:"docs_url"`
	Benchmarks   string `json:"benchmarks"`
	Compare      string `json:"compare"`
	Architecture string `json:"architecture"`
}

type installHeroBundle struct {
	Comment string `json:"comment"`
	Caption string `json:"caption"`
}

type metricsBundle struct {
	RecallTitle string `json:"recall_title"`
	RecallValue string `json:"recall_value"`
	RecallSub   string `json:"recall_sub"`
	TokenTitle  string `json:"token_title"`
	TokenValue  string `json:"token_value"`
	TokenSub    string `json:"token_sub"`
	SpeedTitle  string `json:"speed_title"`
	SpeedValue  string `json:"speed_value"`
	SpeedSub    string `json:"speed_sub"`
}

type compareBundle struct {
	Heading     string   `json:"heading"`
	Headers     []string `json:"headers"`
	Deja        []string `json:"deja"`
	ClaudeMem   []string `json:"claude_mem"`
	MemPalace   []string `json:"mempalace"`
	AgentMemory []string `json:"agentmemory"`
	Mem0        []string `json:"mem0"`
	Footnote    string   `json:"footnote"`
}

type matrixBundle struct {
	Summary string   `json:"summary"`
	Headers []string `json:"headers"`
	Paste   string   `json:"paste"`
	Legend  string   `json:"legend"`
}

type packagesBundle struct {
	Headers []string `json:"headers"`
}

type localeBundle struct {
	Badges      badgesBundle      `json:"badges"`
	InstallHero installHeroBundle `json:"install_hero"`
	Metrics     metricsBundle     `json:"metrics"`
	Compare     compareBundle     `json:"compare"`
	Matrix      matrixBundle      `json:"matrix"`
	Packages    packagesBundle    `json:"packages"`
}

type i18nConfig struct {
	RootLocales     []rootLocale            `json:"root_locales"`
	ExtLocales      []extLocale             `json:"ext_locales"`
	RequiredMetrics []string                `json:"required_metrics"`
	ForbiddenTokens []string                `json:"forbidden_tokens"`
	Strings         map[string]localeBundle `json:"strings"`
}

type registryEntry struct {
	ID           string `json:"id"`
	DisplayName  string `json:"display_name"`
	Capabilities struct {
		MCP     bool   `json:"mcp"`
		Auto    bool   `json:"auto"`
		Skill   bool   `json:"skill"`
		Command bool   `json:"command"`
		Resume  bool   `json:"resume"`
		Handoff string `json:"handoff"`
		Prereq  string `json:"prereq"`
	} `json:"capabilities"`
	Gaps map[string]struct {
		State string `json:"state"`
	} `json:"gaps"`
}

type registry struct {
	Harnesses []registryEntry `json:"harnesses"`
}

// Keep aligned with featuredRosterIDs in scripts/genmatrix/main.go so README.md
// receives identical matrix output from both generators.
var featuredRosterIDs = []string{
	"claude", "codex", "cursor", "opencode", "gemini",
	"antigravity", "openclaw", "hermes", "zed",
}

var (
	sourceStampRe     = regexp.MustCompile(`<!--\s*source-sha256:\s*([0-9a-f]+)\s*-->`)
	markerBlockRe     = regexp.MustCompile(`(?s)<!--\s*([a-z0-9-]+):start\s*-->.*?<!--\s*[a-z0-9-]+:end\s*-->`)
	imgSrcRe          = regexp.MustCompile(`(?:src|srcset)="([^"]+)"`)
	doubleH2Re        = regexp.MustCompile(`^##\s+##\s+`)
	npmHarnessCountRe = regexp.MustCompile(`(?i)(?:for|across)\s+([^.]+?)(?:,)?\s+and\s+(\d+)\s+more`)
)

func main() {
	check := flag.Bool("check", false, "verify synced blocks, source stamps, headings, metrics, and locales without modifying files")
	stamp := flag.Bool("stamp", false, "update source-sha256 stamps on translated documents after syncing blocks")
	flag.Parse()

	if err := run(".", *check, *stamp); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if *check {
		fmt.Println("gendocs: all multilingual docs and generated blocks are in sync")
	} else {
		fmt.Println("gendocs: synced multilingual blocks")
	}
}

func run(root string, check, stamp bool) error {
	cfg, reg, err := loadInputs(root)
	if err != nil {
		return err
	}

	var errs []string
	if err := syncRootDocs(root, cfg, reg, check, stamp, &errs); err != nil {
		return err
	}
	if err := syncExtDocs(root, cfg, check, stamp, &errs); err != nil {
		return err
	}
	if check {
		checkNpmHarnessCount(root, reg, &errs)
		checkLandingHreflang(root, &errs)
	}
	if len(errs) > 0 {
		return fmt.Errorf("gendocs found %d issue(s):\n  - %s", len(errs), strings.Join(errs, "\n  - "))
	}
	return nil
}

func loadInputs(root string) (i18nConfig, registry, error) {
	var cfg i18nConfig
	cfgBytes, err := os.ReadFile(filepath.Join(root, "docs", "readme", "i18n.json"))
	if err != nil {
		return cfg, registry{}, fmt.Errorf("read i18n.json: %w", err)
	}
	if uerr := json.Unmarshal(cfgBytes, &cfg); uerr != nil {
		return cfg, registry{}, fmt.Errorf("parse i18n.json: %w", uerr)
	}

	var reg registry
	regBytes, err := os.ReadFile(filepath.Join(root, "docs", "registry", "registry.json"))
	if err != nil {
		return cfg, reg, fmt.Errorf("read registry.json: %w", err)
	}
	if uerr := json.Unmarshal(regBytes, &reg); uerr != nil {
		return cfg, reg, fmt.Errorf("parse registry.json: %w", uerr)
	}

	return cfg, reg, nil
}

func syncRootDocs(root string, cfg i18nConfig, reg registry, check, stamp bool, errs *[]string) error {
	enPath := filepath.Join(root, "README.md")
	enBytes, err := os.ReadFile(enPath)
	if err != nil {
		return err
	}
	enText := string(enBytes)

	if enBundle, ok := cfg.Strings["en"]; ok {
		updated, blockErrs := applyRootBlocks(enText, "en", "README.md", cfg.RootLocales, enBundle, reg)
		*errs = append(*errs, blockErrs...)
		if check {
			if updated != enText {
				*errs = append(*errs, "README.md generated blocks differ from `go run ./scripts/gendocs`")
			}
			*errs = append(*errs, checkDocContent("README.md", enText, cfg.RequiredMetrics, cfg.ForbiddenTokens, true)...)
		} else if updated != enText {
			if err := os.WriteFile(enPath, []byte(updated), 0o644); err != nil {
				return err
			}
			enText = updated
		}
	}

	enHash := sourceHash(enText)
	enH2Count := countTopLevelH2(enText)

	for _, loc := range cfg.RootLocales {
		if loc.Code == "en" {
			continue
		}
		bundle, ok := cfg.Strings[loc.Code]
		if !ok {
			*errs = append(*errs, fmt.Sprintf("i18n.json missing strings bundle for %q", loc.Code))
			continue
		}
		p := filepath.Join(root, filepath.FromSlash(loc.File))
		raw, err := os.ReadFile(p)
		if err != nil {
			*errs = append(*errs, fmt.Sprintf("%s: %v", loc.File, err))
			continue
		}
		orig := string(raw)
		updated, blockErrs := applyRootBlocks(orig, loc.Code, loc.File, cfg.RootLocales, bundle, reg)
		*errs = append(*errs, blockErrs...)
		if stamp {
			updated = upsertSourceStamp(updated, enHash)
		}

		if check {
			if updated != orig {
				*errs = append(*errs, loc.File+" generated blocks differ from `go run ./scripts/gendocs`")
			}
			gotHash, ok := extractSourceStamp(orig)
			if !ok {
				*errs = append(*errs, loc.File+" missing `<!-- source-sha256: ... -->` stamp (run `go run ./scripts/gendocs -stamp`)")
			} else if gotHash != enHash {
				*errs = append(*errs, fmt.Sprintf("%s source-sha256 %s != README.md %s (sync prose, then run `go run ./scripts/gendocs -stamp`)", loc.File, gotHash, enHash))
			}
			if gotH2 := countTopLevelH2(orig); gotH2 != enH2Count {
				*errs = append(*errs, fmt.Sprintf("%s has %d top-level `## ` sections; README.md has %d", loc.File, gotH2, enH2Count))
			}
			*errs = append(*errs, checkDocContent(loc.File, orig, cfg.RequiredMetrics, cfg.ForbiddenTokens, true)...)
		} else if updated != orig {
			if err := os.WriteFile(p, []byte(updated), 0o644); err != nil {
				return err
			}
		}
	}
	return nil
}

func applyRootBlocks(text, code, filePath string, locales []rootLocale, bundle localeBundle, reg registry) (string, []string) {
	var errs []string
	blocks := []struct {
		name    string
		content string
	}{
		{"lang-switcher", renderRootSwitcher(filePath, locales)},
		{"badges", renderBadgesBlock(filePath, bundle.Badges)},
		{"install-hero", renderInstallHero(bundle.InstallHero)},
		{"metrics", renderMetricsBlock(bundle.Metrics)},
		{"compare", renderCompareBlock(bundle.Compare, len(rosterNames(reg)))},
		{"matrix", renderMatrixBlock(reg, bundle.Matrix)},
		{"packages", renderPackagesBlock(filePath, bundle.Packages)},
	}
	out := text
	for _, b := range blocks {
		next, err := replaceMarker(filePath, out, b.name, b.content)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s (%s): %v", filePath, code, err))
			continue
		}
		out = next
	}
	return out, errs
}

func syncExtDocs(root string, cfg i18nConfig, check, stamp bool, errs *[]string) error {
	extRoot := filepath.Join(root, "extensions")
	entries, err := os.ReadDir(extRoot)
	if err != nil {
		return err
	}
	activeCodes := make(map[string]bool, len(cfg.ExtLocales))
	expectedLocales := make([]string, 0, len(cfg.ExtLocales))
	for _, l := range cfg.ExtLocales {
		activeCodes[l.Code] = true
		expectedLocales = append(expectedLocales, l.Code)
	}
	expectedLocalesList := strings.Join(expectedLocales, ", ")

	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		extName := e.Name()
		readmePath := filepath.Join(extRoot, extName, "README.md")
		rawReadme, err := os.ReadFile(readmePath)
		if err != nil {
			continue
		}
		readmeRel := "extensions/" + extName + "/README.md"
		origReadme := string(rawReadme)
		updatedReadme, err := replaceMarker(readmeRel, origReadme, "ext-lang-switcher", renderExtReadmeSwitcher(extName, cfg.ExtLocales))
		switch {
		case err != nil:
			*errs = append(*errs, err.Error())
		case check:
			if updatedReadme != origReadme {
				*errs = append(*errs, readmeRel+" `ext-lang-switcher` differs from `go run ./scripts/gendocs`")
			}
			*errs = append(*errs, checkDocContent(readmeRel, origReadme, nil, cfg.ForbiddenTokens, false)...)
		case updatedReadme != origReadme:
			if err := os.WriteFile(readmePath, []byte(updatedReadme), 0o644); err != nil {
				return err
			}
			origReadme = updatedReadme
		}

		srcHash := sourceHash(origReadme)
		docsDir := filepath.Join(extRoot, extName, "docs")
		if check {
			docEntries, err := os.ReadDir(docsDir)
			if err != nil {
				*errs = append(*errs, fmt.Sprintf("extensions/%s/docs: %v", extName, err))
			} else {
				for _, de := range docEntries {
					if de.IsDir() || filepath.Ext(de.Name()) != ".md" {
						continue
					}
					code := strings.TrimSuffix(de.Name(), ".md")
					if !activeCodes[code] {
						*errs = append(*errs, fmt.Sprintf("extensions/%s/docs/%s is not an active locale (expected only %s)", extName, de.Name(), expectedLocalesList))
					}
				}
			}
		}

		for _, loc := range cfg.ExtLocales {
			docRel := "extensions/" + extName + "/docs/" + loc.Code + ".md"
			docPath := filepath.Join(docsDir, loc.Code+".md")
			rawDoc, err := os.ReadFile(docPath)
			if err != nil {
				*errs = append(*errs, fmt.Sprintf("%s: %v", docRel, err))
				continue
			}
			origDoc := string(rawDoc)
			updatedDoc, err := replaceMarker(docRel, origDoc, "ext-lang-switcher", renderExtDocSwitcher(loc.Code, cfg.ExtLocales))
			if err != nil {
				*errs = append(*errs, err.Error())
				continue
			}
			if stamp {
				updatedDoc = upsertSourceStamp(updatedDoc, srcHash)
			}
			if check {
				if updatedDoc != origDoc {
					*errs = append(*errs, docRel+" `ext-lang-switcher` differs from `go run ./scripts/gendocs`")
				}
				gotHash, ok := extractSourceStamp(origDoc)
				if !ok {
					*errs = append(*errs, docRel+" missing `<!-- source-sha256: ... -->` stamp (run `go run ./scripts/gendocs -stamp`)")
				} else if gotHash != srcHash {
					*errs = append(*errs, fmt.Sprintf("%s source-sha256 %s != %s %s (sync translation, then run `go run ./scripts/gendocs -stamp`)", docRel, gotHash, readmeRel, srcHash))
				}
				*errs = append(*errs, checkDocContent(docRel, origDoc, nil, cfg.ForbiddenTokens, false)...)
			} else if updatedDoc != origDoc {
				if err := os.WriteFile(docPath, []byte(updatedDoc), 0o644); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func replaceMarker(path, text, tag, content string) (string, error) {
	start := "<!-- " + tag + ":start -->"
	end := "<!-- " + tag + ":end -->"
	i := strings.Index(text, start)
	j := strings.Index(text, end)
	if i < 0 || j < 0 || j < i {
		return text, fmt.Errorf("%s: markers %q/%q not found", path, start, end)
	}
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	return text[:i+len(start)] + "\n" + content + text[j:], nil
}

func readmeHref(from, to string) string {
	up := strings.Repeat("../", strings.Count(from, "/"))
	if strings.Contains(from, "/") && filepath.Dir(from) == filepath.Dir(to) {
		return filepath.Base(to)
	}
	return up + to
}

func rootRelPrefix(filePath string) string {
	return strings.Repeat("../", strings.Count(filePath, "/"))
}

func renderRootSwitcher(current string, locales []rootLocale) string {
	var b strings.Builder
	b.WriteString(`<p align="center">`)
	for i, l := range locales {
		if i > 0 {
			b.WriteString(" | ")
		}
		if l.File == current {
			b.WriteString(l.Name)
			continue
		}
		b.WriteString(`<a href="` + readmeHref(current, l.File) + `">` + l.Name + `</a>`)
	}
	b.WriteString("</p>\n")
	return b.String()
}

func renderBadgesBlock(filePath string, b badgesBundle) string {
	prefix := rootRelPrefix(filePath)
	licenseHref := prefix + "LICENSE"
	archHref := prefix + "docs/ARCHITECTURE.md"
	if strings.HasPrefix(filePath, "docs/readme/") {
		archHref = "../ARCHITECTURE.md"
	}
	return fmt.Sprintf(`<p align="center">
  <a href="https://trendshift.io/repositories/83640" target="_blank"><img src="https://trendshift.io/api/badge/trendshift/repositories/83640/daily?language=Go" alt="vshulcz/deja-vu — #1 Go Repository Of The Day on Trendshift" width="250" height="55"></a>
</p>

<p align="center">
  <a href="https://github.com/vshulcz/deja-vu/actions/workflows/ci.yml"><img src="https://github.com/vshulcz/deja-vu/actions/workflows/ci.yml/badge.svg?branch=main&event=push" alt="CI"></a>
  <a href="https://app.codecov.io/gh/vshulcz/deja-vu"><img src="https://codecov.io/gh/vshulcz/deja-vu/graph/badge.svg?branch=main" alt="Coverage"></a>
  <a href="https://goreportcard.com/report/github.com/vshulcz/deja-vu"><img src="https://goreportcard.com/badge/github.com/vshulcz/deja-vu" alt="Go Report Card"></a>
  <a href="https://github.com/vshulcz/deja-vu/releases"><img src="https://img.shields.io/github/v/release/vshulcz/deja-vu" alt="Release"></a>
  <a href="%s"><img src="https://img.shields.io/badge/license-MIT-blue.svg" alt="MIT License"></a>
  &middot;
  <a href="https://vshulcz.github.io/deja-vu/">%s</a> &middot; <a href="https://vshulcz.github.io/deja-vu/view/">%s</a> &middot; <a href="%s">%s</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/benchmarks.html">%s</a> &middot; <a href="https://vshulcz.github.io/deja-vu/guide/compare.html">%s</a> &middot; <a href="%s">%s</a>
</p>
`, licenseHref, b.Website, b.LiveDemo, b.DocsURL, b.Docs, b.Benchmarks, b.Compare, archHref, b.Architecture)
}

func renderInstallHero(h installHeroBundle) string {
	return fmt.Sprintf("```sh\nbrew install deja-vu && deja install --auto\nnpx @vshulcz/deja-vu install --auto                # %s\nsh -c 'installer=$(curl -fsSL https://raw.githubusercontent.com/vshulcz/deja-vu/main/install.sh) && sh -c \"$installer\" install.sh --install-auto'\n```\n\n<sub>%s</sub>\n",
		h.Comment, h.Caption)
}

func renderMetricsBlock(m metricsBundle) string {
	return fmt.Sprintf(`<table align="center">
<tr>
<td align="center" width="33%%">%s<br>%s<br><sub>%s</sub></td>
<td align="center" width="33%%">%s<br>%s<br><sub>%s</sub></td>
<td align="center" width="33%%">%s<br>%s<br><sub>%s</sub></td>
</tr>
</table>
`, m.RecallTitle, m.RecallValue, m.RecallSub,
		m.TokenTitle, m.TokenValue, m.TokenSub,
		m.SpeedTitle, m.SpeedValue, m.SpeedSub)
}

func renderCompareBlock(c compareBundle, harnessCount int) string {
	countStr := strconv.Itoa(harnessCount)
	dejaCols := make([]string, len(c.Deja))
	for i, col := range c.Deja {
		dejaCols[i] = strings.ReplaceAll(col, "{{harnesses}}", countStr)
	}
	var b strings.Builder
	b.WriteString("### " + c.Heading + "\n\n")
	b.WriteString("<p align=\"center\">\n")
	b.WriteString("  <a href=\"https://vshulcz.github.io/deja-vu/guide/day-zero.html\">\n")
	b.WriteString("    <picture>\n")
	b.WriteString("      <source media=\"(prefers-color-scheme: dark)\" srcset=\"https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison-dark.png\">\n")
	b.WriteString("      <source media=\"(prefers-color-scheme: light)\" srcset=\"https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png\">\n")
	b.WriteString("      <img src=\"https://raw.githubusercontent.com/vshulcz/deja-vu/main/assets/benchmark-comparison.png\" alt=\"Day-zero recall, cold index build time, MCP schema overhead, and repeat-task token spend across coding-agent memory tools\" width=\"100%\">\n")
	b.WriteString("    </picture>\n")
	b.WriteString("  </a>\n")
	b.WriteString("</p>\n\n")
	b.WriteString("| " + strings.Join(c.Headers, " | ") + " |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- |\n")
	rows := []struct {
		name string
		cols []string
	}{
		{"**deja-vu**", dejaCols},
		{"[claude-mem](https://github.com/thedotmack/claude-mem)", c.ClaudeMem},
		{"[MemPalace](https://github.com/MemPalace/mempalace)", c.MemPalace},
		{"[agentmemory](https://github.com/rohitg00/agentmemory)", c.AgentMemory},
		{"[Mem0](https://github.com/mem0ai/mem0)", c.Mem0},
	}
	for _, r := range rows {
		b.WriteString("| " + r.name + " | " + strings.Join(r.cols, " | ") + " |\n")
	}
	b.WriteString("\n<sub>" + c.Footnote + "</sub>\n")
	return b.String()
}

func rosterNames(r registry) []string {
	byID := make(map[string]registryEntry, len(r.Harnesses))
	for _, e := range r.Harnesses {
		if e.ID != "deja" {
			byID[e.ID] = e
		}
	}
	seen := make(map[string]bool, len(featuredRosterIDs))
	names := make([]string, 0, len(byID))
	for _, id := range featuredRosterIDs {
		if e, ok := byID[id]; ok {
			names = append(names, e.DisplayName)
			seen[id] = true
		}
	}
	for _, e := range r.Harnesses {
		if e.ID != "deja" && !seen[e.ID] {
			names = append(names, e.DisplayName)
		}
	}
	return names
}

func gapMark(e registryEntry, capability string, have bool) string {
	if have {
		return "✅"
	}
	switch e.Gaps[capability].State {
	case "impossible":
		return "✕"
	case "blocked":
		return "⚠"
	case "todo":
		return "—"
	default:
		return "?"
	}
}

func handoffMark(kind, pasteLabel string) string {
	switch kind {
	case "exec":
		return "✅"
	case "paste":
		return pasteLabel
	default:
		return "—"
	}
}

func renderMatrixBlock(r registry, m matrixBundle) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s.\n\n", strings.Join(rosterNames(r), " &middot; "))
	b.WriteString("<details>\n<summary>" + m.Summary + "</summary>\n\n")
	b.WriteString("| " + strings.Join(m.Headers, " | ") + " |\n")
	b.WriteString("| --- | :-: | :-: | :-: | :-: | :-: | :-: | --- |\n")
	for _, e := range r.Harnesses {
		if e.ID == "deja" {
			continue
		}
		prereq := e.Capabilities.Prereq
		if prereq == "" {
			prereq = "—"
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %s |\n",
			e.DisplayName,
			gapMark(e, "mcp", e.Capabilities.MCP),
			gapMark(e, "auto", e.Capabilities.Auto),
			gapMark(e, "skill", e.Capabilities.Skill),
			gapMark(e, "command", e.Capabilities.Command),
			gapMark(e, "resume", e.Capabilities.Resume),
			handoffMark(e.Capabilities.Handoff, m.Paste),
			prereq)
	}
	b.WriteString("\n" + m.Legend + "\n\n</details>\n")
	return b.String()
}

func renderPackagesBlock(filePath string, p packagesBundle) string {
	prefix := rootRelPrefix(filePath)
	rows := [][3]string{
		{"opencode", "npm `opencode-deja`", "`opencode plugin add opencode-deja`"},
		{"DeepSeek Harness", "npm `dsh-deja`", "`dsh plugin --profile web add dsh-deja`"},
		{"Zed", "`deja-context-server`", "Zed → Extensions → deja"},
		{"Kimi Code", "plugin `deja`", "`/plugins install https://github.com/vshulcz/deja-vu`"},
		{"Gemini CLI", "extension `@vshulcz/deja`", "`gemini extensions install https://github.com/vshulcz/deja-vu`"},
		{"Antigravity", "plugin `deja-vu` ([`antigravity-plugin/`](" + prefix + "antigravity-plugin/))", "`agy plugin install deja-vu`"},
		{"Codex CLI", "plugin `deja-vu`", "`codex plugin marketplace add https://github.com/vshulcz/deja-vu` then `codex plugin add deja-vu@deja-vu`"},
		{"Grok Build", "plugin `deja`", "`grok plugin marketplace add vshulcz/deja-vu` then `grok plugin install deja`"},
		{"OpenClaw", "ClawHub &amp; npm `@vshulcz/openclaw-deja`", "`openclaw plugins install clawhub:@vshulcz/openclaw-deja`"},
		{"pi (and omp)", "npm `@vshulcz/pi-deja`", "`pi install npm:@vshulcz/pi-deja`"},
		{"Hermes", "memory provider `deja-memory`", "`hermes plugins install vshulcz/deja-vu/extensions/hermes`"},
		{"Magpie", "npm `@vshulcz/magpie-deja`", "`magpie plugin add @vshulcz/magpie-deja`"},
		{"Orca", "v2 `trusted-worker` plugin `deja`", "`Orca → Plugins → extensions/orca`"},
		{"CodeWhale", "bundle `deja-vu`", "`/plugin install extensions/codewhale`"},
		{"VS Code / Cursor / Windsurf", "status extension `vshulcz.deja-status`", "`code --install-extension vshulcz.deja-status`"},
		{"JetBrains IDEs", "[JetBrains Marketplace](https://plugins.jetbrains.com/plugin/35998-deja-vu-cross-agent-ai-session-memory)", "`idea installPlugins com.github.vshulcz.deja-vu`"},
		{"Neovim", "`lazy.nvim` &amp; CodeCompanion ([`extensions/nvim/`](" + prefix + "extensions/nvim/))", "`{ \"vshulcz/deja-vu\", opts = {} }`"},
		{"tmux", "TPM popup &amp; status (`deja.tmux`)", "`set -g @plugin 'vshulcz/deja-vu'`"},
		{"Raycast", "[Raycast Store](https://www.raycast.com/vshulcz/deja-vu)", "`open raycast://extensions/vshulcz/deja-vu`"},
		{"Spec Kit", "Spec Kit extension", "`specify extension add deja-vu --from https://github.com/vshulcz/deja-vu/releases/latest/download/deja-spec-kit.zip`"},
		{"CC Switch", "1-click import (`ccswitch://`)", "[Add MCP to CC Switch](ccswitch://v1/import?resource=mcp&apps=claude,codex,gemini,opencode&config=eyJtY3BTZXJ2ZXJzIjp7ImRlamEiOnsiY29tbWFuZCI6Im5weCIsImFyZ3MiOlsiLXkiLCJAdnNodWxjei9kZWphLXZ1Iiwic2VydmUiXX19fQ==)"},
	}
	var b strings.Builder
	b.WriteString("| " + strings.Join(p.Headers, " | ") + " |\n")
	b.WriteString("| --- | --- | --- |\n")
	for _, r := range rows {
		fmt.Fprintf(&b, "| %s | %s | %s |\n", r[0], r[1], r[2])
	}
	return b.String()
}

func renderExtReadmeSwitcher(extName string, extLocales []extLocale) string {
	parts := make([]string, 0, len(extLocales)+1)
	parts = append(parts, "English")
	for _, l := range extLocales {
		parts = append(parts, fmt.Sprintf("[%s](https://github.com/vshulcz/deja-vu/blob/main/extensions/%s/docs/%s.md)", l.Name, extName, l.Code))
	}
	return strings.Join(parts, " | ") + "\n"
}

func renderExtDocSwitcher(currentCode string, extLocales []extLocale) string {
	parts := make([]string, 0, len(extLocales)+1)
	parts = append(parts, "[English](../README.md)")
	for _, l := range extLocales {
		if l.Code == currentCode {
			parts = append(parts, l.Name)
			continue
		}
		parts = append(parts, fmt.Sprintf("[%s](%s.md)", l.Name, l.Code))
	}
	return strings.Join(parts, " | ") + "\n"
}

func stripGeneratedAndStamp(text string) string {
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	norm = markerBlockRe.ReplaceAllStringFunc(norm, func(match string) string {
		// Extract tag name so only edits outside generated blocks move the source hash.
		firstLine, _, _ := strings.Cut(match, "\n")
		tag := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(firstLine, "<!--"), "-->"))
		tag = strings.TrimSuffix(tag, ":start")
		return "<!-- generated:" + strings.TrimSpace(tag) + " -->"
	})
	norm = sourceStampRe.ReplaceAllString(norm, "")
	return strings.TrimSpace(norm)
}

func sourceHash(englishText string) string {
	sum := sha256.Sum256([]byte(stripGeneratedAndStamp(englishText)))
	return hex.EncodeToString(sum[:8])
}

func extractSourceStamp(text string) (string, bool) {
	m := sourceStampRe.FindStringSubmatch(text)
	if len(m) < 2 {
		return "", false
	}
	return m[1], true
}

func upsertSourceStamp(text, hash string) string {
	stamp := "<!-- source-sha256: " + hash + " -->"
	if sourceStampRe.MatchString(text) {
		return sourceStampRe.ReplaceAllString(text, stamp)
	}
	return strings.TrimRight(text, "\n") + "\n\n" + stamp + "\n"
}

func countTopLevelH2(text string) int {
	n := 0
	inFence := false
	for line := range strings.SplitSeq(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			continue
		}
		if !inFence && strings.HasPrefix(line, "## ") && !strings.HasPrefix(line, "### ") {
			n++
		}
	}
	return n
}

func checkDocContent(path, text string, required, forbidden []string, checkAbsImages bool) []string {
	var errs []string
	for _, token := range required {
		if !strings.Contains(text, token) {
			errs = append(errs, fmt.Sprintf("%s missing required metric token %q", path, token))
		}
	}
	for _, token := range forbidden {
		if strings.Contains(text, token) {
			errs = append(errs, fmt.Sprintf("%s contains forbidden stale token %q", path, token))
		}
	}
	inFence := false
	for idx, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			continue
		}
		if !inFence && doubleH2Re.MatchString(line) {
			errs = append(errs, fmt.Sprintf("%s:%d has broken double heading %q", path, idx+1, strings.TrimSpace(line)))
		}
	}
	if checkAbsImages {
		for _, m := range imgSrcRe.FindAllStringSubmatch(text, -1) {
			src := m[1]
			if !strings.HasPrefix(src, "https://") && !strings.HasPrefix(src, "data:") {
				errs = append(errs, fmt.Sprintf("%s has non-absolute image URL %q", path, src))
			}
		}
	}
	return errs
}

func checkNpmHarnessCount(root string, reg registry, errs *[]string) {
	p := filepath.Join(root, "npm", "package.json")
	raw, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		*errs = append(*errs, fmt.Sprintf("read npm/package.json: %v", err))
		return
	}
	var pkg struct {
		Description string `json:"description"`
	}
	if err = json.Unmarshal(raw, &pkg); err != nil {
		*errs = append(*errs, fmt.Sprintf("parse npm/package.json: %v", err))
		return
	}
	m := npmHarnessCountRe.FindStringSubmatch(pkg.Description)
	if len(m) < 3 {
		*errs = append(*errs, fmt.Sprintf("npm/package.json description %q does not declare '<listed>, and N more' harness count", pkg.Description))
		return
	}
	listed := 0
	for item := range strings.SplitSeq(m[1], ",") {
		if strings.TrimSpace(item) != "" {
			listed++
		}
	}
	rest, err := strconv.Atoi(m[2])
	if err != nil {
		*errs = append(*errs, fmt.Sprintf("npm/package.json invalid extra harness count %q: %v", m[2], err))
		return
	}
	total := listed + rest
	if want := len(reg.Harnesses); total != want {
		*errs = append(*errs, fmt.Sprintf("npm/package.json description advertises %d harnesses (%d named + %d more); registry.json has %d", total, listed, rest, want))
	}
}

func checkLandingHreflang(root string, errs *[]string) {
	indexPath := filepath.Join(root, "docs", "index.html")
	if _, err := os.Stat(indexPath); os.IsNotExist(err) {
		return
	}
	requiredLinks := []string{
		`hreflang="en" href="https://vshulcz.github.io/deja-vu/"`,
		`hreflang="ru" href="https://vshulcz.github.io/deja-vu/ru/"`,
		`hreflang="zh-Hans" href="https://vshulcz.github.io/deja-vu/zh/"`,
		`hreflang="x-default" href="https://vshulcz.github.io/deja-vu/"`,
	}
	for _, rel := range []string{"docs/index.html", "docs/ru/index.html", "docs/zh/index.html"} {
		body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			*errs = append(*errs, fmt.Sprintf("%s missing or unreadable for landing hreflang check: %v", rel, err))
			continue
		}
		text := string(body)
		for _, want := range requiredLinks {
			if !strings.Contains(text, want) {
				*errs = append(*errs, fmt.Sprintf("%s missing %s", rel, want))
			}
		}
	}
}
