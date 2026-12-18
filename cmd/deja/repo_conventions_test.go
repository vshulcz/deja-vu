package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func allExpectedConventionHubFiles() []string {
	return []string{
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
}

func TestRepoConventionsDriftNote(t *testing.T) {
	t.Run("detects drift across every single-file hub", func(t *testing.T) {
		for _, hub := range allExpectedConventionHubFiles() {
			t.Run(hub, func(t *testing.T) {
				repo := t.TempDir()
				anchor := "CLAUDE.md"
				if hub == "CLAUDE.md" {
					anchor = "AGENTS.md"
				}
				anchorPath := filepath.Join(repo, anchor)
				hubPath := filepath.Join(repo, filepath.FromSlash(hub))
				if err := os.MkdirAll(filepath.Dir(hubPath), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(anchorPath, []byte("- always run tests\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(hubPath, []byte("- run lint before commit\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				got := repoRulesDriftNote(repo)
				if got == "" {
					t.Fatalf("repoRulesDriftNote did not detect drift between %s and %s", anchor, hub)
				}
				if !strings.Contains(got, hub) {
					t.Fatalf("drift note %q did not mention %q", got, hub)
				}
			})
		}
	})

	t.Run("ignores matching bullets and managed deja blocks", func(t *testing.T) {
		repo := t.TempDir()
		claudeBody := "- always run go test\n\n" + guidanceStart + "\n- deja rule A\n" + guidanceEnd + "\n"
		geminiBody := "- always run go test\n\n" + guidanceStart + "\n- deja rule B\n" + guidanceEnd + "\n"
		if err := os.WriteFile(filepath.Join(repo, "CLAUDE.md"), []byte(claudeBody), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "GEMINI.md"), []byte(geminiBody), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := repoRulesDriftNote(repo); got != "" {
			t.Fatalf("unexpected drift when only managed blocks differ: %q", got)
		}
	})

	t.Run("skips directory form .clinerules and scoped rule dirs", func(t *testing.T) {
		repo := t.TempDir()
		if err := os.WriteFile(filepath.Join(repo, "CLAUDE.md"), []byte("- always run go test\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, dirFile := range []string{
			".clinerules/01-style.md",
			".claude/rules/01-go.md",
			".cursor/rules/style.mdc",
		} {
			full := filepath.Join(repo, filepath.FromSlash(dirFile))
			if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, []byte("- different scoped rule\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if got := repoRulesDriftNote(repo); got != "" {
			t.Fatalf("repoRulesDriftNote should skip directory .clinerules and scoped rule dirs, got %q", got)
		}
	})
}

func TestRepoConventionsHubManifestSuppression(t *testing.T) {
	t.Run("suppresses every single-file convention hub relative and absolute", func(t *testing.T) {
		for _, hub := range allExpectedConventionHubFiles() {
			for _, candidate := range []string{
				hub,
				"/Users/alex/repo/" + hub,
				strings.ToLower(hub),
			} {
				if !isHubManifestPath(candidate) {
					t.Fatalf("isHubManifestPath(%q) = false, want true", candidate)
				}
			}
		}
	})

	t.Run("suppresses scoped rule and memory directories", func(t *testing.T) {
		scoped := []string{
			".cursor/rules/style.mdc",
			"/Users/alex/repo/.cursor/rules/style.mdc",
			".aiassistant/rules/arch.md",
			"/Users/alex/repo/.aiassistant/rules/arch.md",
			".claude/rules/tdd.md",
			"/Users/alex/repo/.claude/rules/tdd.md",
			".windsurf/rules/go.md",
			"/Users/alex/repo/.windsurf/rules/go.md",
			".clinerules/01-style.md",
			"/Users/alex/repo/.clinerules/01-style.md",
			".roo/rules/01.md",
			"/Users/alex/repo/.roo/rules/01.md",
			".kiro/steering/tech.md",
			"/Users/alex/repo/.kiro/steering/tech.md",
			".continue/rules/repo.md",
			"/Users/alex/repo/.continue/rules/repo.md",
			".trae/rules/repo.md",
			"/Users/alex/repo/.trae/rules/repo.md",
			".trae/project_rules/go.md",
			"/Users/alex/repo/.trae/project_rules/go.md",
			".github/instructions/api.instructions.md",
			"/Users/alex/repo/.github/instructions/api.instructions.md",
			".agents/rules/shared.md",
			"/Users/alex/repo/.agents/rules/shared.md",
			".gigacode/rules/go.md",
			"/Users/alex/repo/.gigacode/rules/go.md",
			".deja/memory.jsonl",
			"/Users/alex/repo/.deja/memory.jsonl",
			".claude/projects/abc/memory/MEMORY.md",
			"/Users/alex/.claude/projects/abc/memory/MEMORY.md",
			".qoder/projects/abc/memory/note.md",
			"/Users/alex/.qoder/projects/abc/memory/note.md",
		}
		for _, p := range scoped {
			if !isHubManifestPath(p) {
				t.Fatalf("isHubManifestPath(%q) = false, want true", p)
			}
		}
	})

	t.Run("does not suppress normal source and project doc files", func(t *testing.T) {
		normal := []string{
			"cmd/deja/main.go",
			"/Users/alex/repo/internal/engine/search.go",
			"/Users/alex/repo/docs/design.md",
			"/Users/alex/repo/pkg/rules.md",
			"/Users/alex/repo/projects/vm/memory/gc.go",
			"src/instructions_helper.go",
		}
		for _, p := range normal {
			if isHubManifestPath(p) {
				t.Fatalf("isHubManifestPath(%q) = true, want false", p)
			}
		}
	})
}
