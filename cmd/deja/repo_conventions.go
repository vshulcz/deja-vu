package main

import "strings"

// repoConventionHubFiles lists single-file repository instruction hubs checked
// for standing-rule drift and filtered from incidental file-link hubs.
var repoConventionHubFiles = []string{
	"CLAUDE.md",
	"AGENTS.md",
	"AGENTS.override.md",
	"AGENTS.local.md",
	"CLAUDE.local.md",
	".claude/CLAUDE.md",
	".claw/CLAUDE.md",
	".cursorrules",
	".windsurfrules",
	".github/copilot-instructions.md",
	".goosehints",
	"CONVENTIONS.md",
	"GEMINI.md",
	".gemini/GEMINI.md",
	"QWEN.md",
	".qwen/QWEN.md",
	"GIGACODE.md",
	".gigacode/GIGACODE.md",
	"GROK.md",
	".grok/GROK.md",
	"CRUSH.md",
	"CODEBUDDY.md",
	".codebuddy/CODEBUDDY.md",
	"DEEPSEEK.md",
	"REASONIX.md",
	"instructions.md",
	".clinerules",
	".roorules",
	".rules",
	".zed/rules.md",
	".junie/guidelines.md",
	".qoder/rules.md",
}

// repoConventionScopedDirSegments lists scoped multi-file rule and memory
// directories excluded from hub file-link noise in experience cards.
var repoConventionScopedDirSegments = []string{
	"/.cursor/rules/",
	"/.aiassistant/rules/",
	"/.claude/rules/",
	"/.windsurf/rules/",
	"/.clinerules/",
	"/.roo/rules/",
	"/.kiro/steering/",
	"/.continue/rules/",
	"/.trae/rules/",
	"/.trae/project_rules/",
	"/.github/instructions/",
	"/.agents/rules/",
	"/.gigacode/rules/",
	"/.deja/",
	"/.claude/projects/",
	"/.qoder/projects/",
}

// isRepoConventionPath reports whether p points to a repository instruction hub,
// scoped rules directory, or agent memory store.
func isRepoConventionPath(p string) bool {
	raw := strings.ToLower(strings.TrimSpace(strings.ReplaceAll(p, "\\", "/")))
	if raw == "" {
		return false
	}
	norm := "/" + strings.TrimLeft(raw, "/")
	for _, hub := range repoConventionHubFiles {
		if strings.HasSuffix(norm, "/"+strings.ToLower(hub)) {
			return true
		}
	}
	for _, seg := range repoConventionScopedDirSegments {
		if strings.Contains(norm, seg) {
			return true
		}
	}
	return false
}
