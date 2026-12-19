package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/sources"
)

func withSkippingGuidance(t *testing.T, v bool) {
	t.Helper()
	prev := skippingGuidance
	skippingGuidance = v
	t.Cleanup(func() { skippingGuidance = prev })
}

func withForceGuidance(t *testing.T, v bool) {
	t.Helper()
	prev := forceGuidance
	forceGuidance = v
	t.Cleanup(func() { forceGuidance = prev })
}

func withSkippingMCP(t *testing.T, v bool) {
	t.Helper()
	prev := skippingMCP
	skippingMCP = v
	t.Cleanup(func() { skippingMCP = prev })
}

func v0256Tier1DropIn(t *testing.T) string {
	t.Helper()
	body := "Use the one `deja` tool on past sessions before debugging, saying something on this machine does not exist, or on \"I already have X\".\n\n" +
		"Mode by action: `blame` before file edits/deletes; `how` before build/test/lint flags; `fix` on verbatim errors; `orient` on a repo; `remember` once on a correction/gotcha; `handoff` to resume; `recall` (1-3 exact terms, then `context`) before your first edit in a task, a plan/review/recommendation, mid-task batched with reads on concrete names, and calling work done. Inline recalled rules and `blame` in plans/subagents. " +
		recallTrustPolicy + "\n\n" +
		"If a hit helps, open with one line: \"déjà vu: <what> — used it (deja:<id>)\"; say nothing if it did not help."
	return "# deja\n\n" + body + "\n"
}

func TestGuidance0260OwnedDropIns(t *testing.T) {
	t.Run("roo drop-in requires host, upgrades fence, respects edits and no-guidance", func(t *testing.T) {
		hermeticEnv(t)
		rules := rooRulesPath()

		// Without any Roo host present, installRoo must not create ~/.roo/rules/deja.md.
		res, err := installRoo("/bin/deja", false)
		if err != nil {
			t.Fatal(err)
		}
		if res.Path != "" {
			t.Fatalf("installRoo without host returned Path = %q, want empty", res.Path)
		}
		if _, statErr := os.Stat(rules); !os.IsNotExist(statErr) {
			t.Fatalf("installRoo without host created %s", rules)
		}

		// Point DEJA_ROO_ROOTS at a real host directory so seen > 0.
		rooHost := filepath.Join(t.TempDir(), "roo-host")
		if mkErr := os.MkdirAll(rooHost, 0o755); mkErr != nil {
			t.Fatal(mkErr)
		}
		t.Setenv("DEJA_ROO_ROOTS", rooHost)

		// Install skill alongside; skill installation must NOT delete ~/.roo/rules/deja.md.
		anotherRun()
		if _, instErr := installRoo("/bin/deja", false); instErr != nil {
			t.Fatal(instErr)
		}
		got, err := os.ReadFile(rules)
		if err != nil {
			t.Fatalf("missing %s after installRoo: %v", rules, err)
		}
		if !strings.Contains(string(got), guidanceBody) || len(got) > 1200 {
			t.Fatalf("unexpected %s content (len=%d):\n%s", rules, len(got), got)
		}

		anotherRun()
		if _, guidErr := installGuidance("roo", false); guidErr != nil {
			t.Fatal(guidErr)
		}
		if _, statErr := os.Stat(rules); statErr != nil {
			t.Fatalf("installGuidance deleted %s: %v", rules, statErr)
		}

		// Legacy pure fenced guidance block is upgraded in place.
		legacyFenced := guidanceStart + "\nlegacy roo guidance\n" + guidanceEnd + "\n"
		if writeErr := os.WriteFile(rules, []byte(legacyFenced), 0o644); writeErr != nil {
			t.Fatal(writeErr)
		}
		anotherRun()
		if _, instErr := installRoo("/bin/deja", false); instErr != nil {
			t.Fatal(instErr)
		}
		upgraded, err := os.ReadFile(rules)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(upgraded), guidanceBody) {
			t.Fatalf("legacy fenced %s was not upgraded:\n%s", rules, upgraded)
		}

		// User edits are preserved on install and uninstall unless --force.
		const custom = "# custom roo rules\nkeep me\n"
		if err := os.WriteFile(rules, []byte(custom), 0o644); err != nil {
			t.Fatal(err)
		}
		anotherRun()
		if _, err := installRoo("/bin/deja", false); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(rules); string(b) != custom {
			t.Fatalf("user-edited %s was overwritten: %q", rules, b)
		}
		anotherRun()
		if _, err := installRoo("/bin/deja", true); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(rules); string(b) != custom {
			t.Fatalf("user-edited %s was deleted on uninstall: %q", rules, b)
		}

		// Unedited drop-in is removed and empty dir pruned on uninstall; skipped under --no-guidance.
		if err := os.RemoveAll(filepath.Dir(rules)); err != nil {
			t.Fatal(err)
		}
		withSkippingGuidance(t, true)
		anotherRun()
		if _, err := installRoo("/bin/deja", false); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(rules); !os.IsNotExist(err) {
			t.Fatalf("--no-guidance wrote %s", rules)
		}
		skippingGuidance = false
		anotherRun()
		if _, err := captureRun(t, "install", "roo", "--no-index"); err != nil {
			t.Fatal(err)
		}
		anotherRun()
		if _, err := captureRun(t, "uninstall", "roo"); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(rules); !os.IsNotExist(err) {
			t.Fatalf("uninstall left %s", rules)
		}
		if _, err := os.Stat(filepath.Dir(rules)); !os.IsNotExist(err) {
			t.Fatalf("uninstall did not prune %s", filepath.Dir(rules))
		}
	})

	t.Run("continue drop-in", func(t *testing.T) {
		hermeticEnv(t)
		rulePath := filepath.Join(sources.ContinueRoot(), "rules", "deja.md")

		// Works even with --no-mcp.
		withSkippingMCP(t, true)
		anotherRun()
		res, err := installContinue("/bin/deja", false)
		if err != nil {
			t.Fatal(err)
		}
		skippingMCP = false
		if res.Path == "" {
			t.Fatalf("expected non-empty result path under --no-mcp")
		}
		got, err := os.ReadFile(rulePath)
		if err != nil {
			t.Fatalf("missing %s: %v", rulePath, err)
		}
		if !strings.Contains(string(got), guidanceBody) || len(got) > 1200 {
			t.Fatalf("unexpected %s (len=%d)", rulePath, len(got))
		}

		// Full install persists created dirs; legacy v0.25.6 drop-in upgrades and uninstall prunes empty dir.
		if err := os.RemoveAll(filepath.Dir(rulePath)); err != nil {
			t.Fatal(err)
		}
		anotherRun()
		if _, err := captureRun(t, "install", "continue", "--no-index"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rulePath, []byte(v0256Tier1DropIn(t)), 0o644); err != nil {
			t.Fatal(err)
		}
		anotherRun()
		if _, err := captureRun(t, "install", "continue", "--no-index"); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(rulePath); !strings.Contains(string(b), "`review`") || strings.Contains(string(b), "`wip`") {
			t.Fatalf("continue v0.25.6 drop-in did not upgrade: %q", b)
		}

		// Uninstall cleans up.
		anotherRun()
		if _, err := captureRun(t, "uninstall", "continue"); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(rulePath); !os.IsNotExist(err) {
			t.Fatalf("uninstall left %s", rulePath)
		}
		if _, err := os.Stat(filepath.Dir(rulePath)); !os.IsNotExist(err) {
			t.Fatalf("uninstall did not prune %s", filepath.Dir(rulePath))
		}

		// --no-guidance skips writing.
		withSkippingGuidance(t, true)
		anotherRun()
		if _, err := installContinue("/bin/deja", false); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(rulePath); !os.IsNotExist(err) {
			t.Fatalf("--no-guidance wrote %s", rulePath)
		}
	})

	t.Run("cline and cline-auto drop-in", func(t *testing.T) {
		hermeticEnv(t)
		rulePath := filepath.Join(sources.ClinePluginsDir(), "rules", "deja.md")

		anotherRun()
		if _, err := installClineMCP("/bin/deja", false); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(rulePath)
		if err != nil {
			t.Fatalf("missing %s after installClineMCP: %v", rulePath, err)
		}
		if !strings.Contains(string(got), guidanceBody) || len(got) > 1200 {
			t.Fatalf("unexpected %s (len=%d)", rulePath, len(got))
		}

		// User edits preserved unless --force.
		const custom = "custom cline rule\n"
		if err := os.WriteFile(rulePath, []byte(custom), 0o644); err != nil {
			t.Fatal(err)
		}
		anotherRun()
		if _, err := installTargetClineAuto("/bin/deja", false); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(rulePath); string(b) != custom {
			t.Fatalf("cline-auto overwrote user-edited %s", rulePath)
		}

		// --force backs up and restores on uninstall.
		withForceGuidance(t, true)
		anotherRun()
		if _, err := installClineMCP("/bin/deja", false); err != nil {
			t.Fatal(err)
		}
		forceGuidance = false
		if b, _ := os.ReadFile(rulePath); !strings.Contains(string(b), guidanceBody) {
			t.Fatalf("--force did not replace %s", rulePath)
		}
		anotherRun()
		if _, err := installTargetClineAuto("/bin/deja", true); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(rulePath); string(b) != custom {
			t.Fatalf("uninstall did not restore backed up %s, got %q", rulePath, b)
		}
	})

	t.Run("trae-ide multi-edition drop-in", func(t *testing.T) {
		hermeticEnv(t)
		home := homeDir()
		for _, e := range traeIDEEditions {
			if err := os.MkdirAll(e.userDir(), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		anotherRun()
		if _, err := installTraeIDE("/bin/deja", false); err != nil {
			t.Fatal(err)
		}
		for _, folder := range []string{".trae", ".trae-cn"} {
			p := filepath.Join(home, folder, "user_rules", "deja.md")
			b, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("missing %s: %v", p, err)
			}
			if !strings.Contains(string(b), guidanceBody) || len(b) > 1200 {
				t.Fatalf("unexpected %s (len=%d)", p, len(b))
			}
		}
		anotherRun()
		if _, err := installTraeIDE("/bin/deja", true); err != nil {
			t.Fatal(err)
		}
		for _, folder := range []string{".trae", ".trae-cn"} {
			p := filepath.Join(home, folder, "user_rules", "deja.md")
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Fatalf("uninstall left %s", p)
			}
		}
	})

	t.Run("cursor and cursor-auto mdc drop-in matches plugin bundle", func(t *testing.T) {
		hermeticEnv(t)
		rulePath := filepath.Join(sources.CursorCLIHome(), "rules", "deja.mdc")

		anotherRun()
		if _, err := installCursor("/bin/deja", false); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(rulePath)
		if err != nil {
			t.Fatalf("missing %s: %v", rulePath, err)
		}
		if !strings.HasPrefix(string(got), "---\n") || !strings.Contains(string(got), "alwaysApply: true") || !strings.Contains(string(got), guidanceBody) {
			t.Fatalf("unexpected cursor .mdc content:\n%s", got)
		}
		if len(got) > 1200 {
			t.Fatalf("cursor .mdc exceeds 1200 bytes (%d)", len(got))
		}
		bundled := repoFile(t, "cursor-plugin/rules/deja.mdc")
		if !bytes.Equal(got, bundled) {
			t.Fatalf("cursor .mdc drifted from cursor-plugin/rules/deja.mdc:\n--- installer ---\n%s\n--- bundle ---\n%s", got, bundled)
		}

		// User edits preserved through cursor-auto install and uninstall.
		const custom = "---\nalwaysApply: true\n---\ncustom cursor rule\n"
		if err := os.WriteFile(rulePath, []byte(custom), 0o644); err != nil {
			t.Fatal(err)
		}
		anotherRun()
		if _, err := installTargetCursorAuto("/bin/deja", false); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(rulePath); string(b) != custom {
			t.Fatalf("cursor-auto overwrote user-edited %s", rulePath)
		}
		anotherRun()
		if _, err := installTargetCursorAuto("/bin/deja", true); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(rulePath); string(b) != custom {
			t.Fatalf("cursor-auto uninstall removed user-edited %s", rulePath)
		}

		// Fresh install -> clean uninstall removes file & dir.
		if err := os.Remove(rulePath); err != nil {
			t.Fatal(err)
		}
		anotherRun()
		if _, err := installTargetCursorAuto("/bin/deja", false); err != nil {
			t.Fatal(err)
		}
		anotherRun()
		if _, err := installTargetCursorAuto("/bin/deja", true); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(rulePath); !os.IsNotExist(err) {
			t.Fatalf("uninstall left %s", rulePath)
		}
	})

	t.Run("gemini-auto GEMINI.md and contextFileName manifest compatibility", func(t *testing.T) {
		hermeticEnv(t)
		extDir := filepath.Join(sources.GeminiHome(), "extensions", geminiExtensionName)
		ctxFile := filepath.Join(extDir, "GEMINI.md")
		manifestFile := filepath.Join(extDir, "gemini-extension.json")

		// --no-guidance omits GEMINI.md and keeps 3-field manifest without contextFileName.
		withSkippingGuidance(t, true)
		anotherRun()
		if _, err := installGeminiExtension("/bin/deja", false); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(ctxFile); !os.IsNotExist(err) {
			t.Fatalf("--no-guidance created %s", ctxFile)
		}
		var m map[string]any
		mb, err := os.ReadFile(manifestFile)
		if err != nil {
			t.Fatal(err)
		}
		if uerr := json.Unmarshal(mb, &m); uerr != nil {
			t.Fatal(uerr)
		}
		if _, has := m["contextFileName"]; has {
			t.Fatalf("3-field --no-guidance manifest unexpectedly set contextFileName: %s", mb)
		}

		// Regular install writes GEMINI.md and sets contextFileName: GEMINI.md.
		skippingGuidance = false
		anotherRun()
		if _, instErr := installGeminiExtension("/bin/deja", false); instErr != nil {
			t.Fatal(instErr)
		}
		cb, err := os.ReadFile(ctxFile)
		if err != nil {
			t.Fatalf("missing %s: %v", ctxFile, err)
		}
		if !strings.Contains(string(cb), guidanceBody) || len(cb) > 1200 {
			t.Fatalf("unexpected %s (len=%d)", ctxFile, len(cb))
		}
		mb, _ = os.ReadFile(manifestFile)
		m = nil
		if uerr := json.Unmarshal(mb, &m); uerr != nil {
			t.Fatal(uerr)
		}
		if m["contextFileName"] != "GEMINI.md" {
			t.Fatalf("contextFileName = %v, want GEMINI.md", m["contextFileName"])
		}

		// User-edited GEMINI.md survives uninstall while hooks & manifest are removed.
		const custom = "# my custom gemini context\n"
		if writeErr := os.WriteFile(ctxFile, []byte(custom), 0o644); writeErr != nil {
			t.Fatal(writeErr)
		}
		anotherRun()
		res, err := installGeminiExtension("/bin/deja", true)
		if err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(ctxFile); err != nil || string(b) != custom {
			t.Fatalf("user-edited %s did not survive uninstall (err=%v, got=%q)", ctxFile, err, b)
		}
		if _, err := os.Stat(manifestFile); !os.IsNotExist(err) {
			t.Fatalf("manifest survived uninstall when user GEMINI.md kept")
		}
		if !strings.Contains(res.Note, "edits") {
			t.Fatalf("expected user-edits note on gemini uninstall, got %q", res.Note)
		}

		// Legacy 3-field manifest still recognized by isOurGeminiManifest / linked uninstall.
		linkedDir := filepath.Join(sources.GeminiHome(), "extensions", "deja-linked-check")
		if err := os.MkdirAll(linkedDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(linkedDir, "gemini-extension.json"), geminiManifest(), 0o644); err != nil {
			t.Fatal(err)
		}
		anotherRun()
		if _, err := geminiLinkedExtension(linkedDir, "/Users/alex/checkout", true); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(linkedDir, "gemini-extension.json")); !os.IsNotExist(err) {
			t.Fatalf("legacy 3-field manifest was not removed on linked uninstall")
		}
	})
}

func TestGuidance0260GuardedFencedFallbacks(t *testing.T) {
	t.Run("zed AGENTS.md fenced block preserves user content and prunes empty", func(t *testing.T) {
		hermeticEnv(t)
		zedCfg := filepath.Join(t.TempDir(), "zed", "settings.json")
		t.Setenv("DEJA_ZED_CONFIG", zedCfg)
		agentsPath := filepath.Join(filepath.Dir(zedCfg), "AGENTS.md")

		fn, ok := installTargetCase("zed")
		if !ok {
			t.Fatal("missing installTargetCase(zed)")
		}
		anotherRun()
		if _, err := fn("/bin/deja", false); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(agentsPath)
		if err != nil {
			t.Fatalf("missing zed AGENTS.md: %v", err)
		}
		if !strings.Contains(string(b), guidanceStart) || !strings.Contains(string(b), guidanceBody) {
			t.Fatalf("missing fenced guidance in zed AGENTS.md:\n%s", b)
		}

		// Preserve user content outside the fence on install and uninstall.
		const userHeader = "# User Zed Rules\n- Keep my rules.\n"
		if writeErr := os.WriteFile(agentsPath, []byte(userHeader+"\n"+string(b)), 0o644); writeErr != nil {
			t.Fatal(writeErr)
		}
		anotherRun()
		if _, instErr := fn("/bin/deja", false); instErr != nil {
			t.Fatal(instErr)
		}
		afterInstall, _ := os.ReadFile(agentsPath)
		if !strings.Contains(string(afterInstall), userHeader) || !strings.Contains(string(afterInstall), guidanceStart) {
			t.Fatalf("user header lost on zed reinstall:\n%s", afterInstall)
		}

		anotherRun()
		if _, instErr := fn("/bin/deja", true); instErr != nil {
			t.Fatal(instErr)
		}
		afterUninstall, err := os.ReadFile(agentsPath)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(afterUninstall), guidanceStart) || !strings.Contains(string(afterUninstall), "Keep my rules.") {
			t.Fatalf("zed uninstall did not strip fence cleanly:\n%s", afterUninstall)
		}

		// Fresh install -> uninstall with only fenced block deletes AGENTS.md completely.
		if err := os.Remove(agentsPath); err != nil {
			t.Fatal(err)
		}
		anotherRun()
		if _, err := fn("/bin/deja", false); err != nil {
			t.Fatal(err)
		}
		anotherRun()
		if _, err := fn("/bin/deja", true); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(agentsPath); !os.IsNotExist(err) {
			t.Fatalf("empty zed AGENTS.md survived uninstall")
		}
	})

	t.Run("ante non-shadowing AGENTS.md guard", func(t *testing.T) {
		hermeticEnv(t)
		anteAgents := filepath.Join(sources.AnteConfigDir(), "AGENTS.md")
		claudeMD := filepath.Join(sources.ClaudeConfigDir(), "CLAUDE.md")

		// Case 1: ~/.claude/CLAUDE.md exists and ~/.ante/AGENTS.md does not -> must NOT create AGENTS.md.
		if err := os.MkdirAll(filepath.Dir(claudeMD), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(claudeMD, []byte("# existing claude instructions\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		anotherRun()
		if _, err := installAnte("/bin/deja", false); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(anteAgents); !os.IsNotExist(err) {
			t.Fatalf("installAnte shadowed %s by creating %s", claudeMD, anteAgents)
		}

		// Case 2: ~/.ante/AGENTS.md already exists even though ~/.claude/CLAUDE.md also exists -> updates fenced block.
		if err := os.MkdirAll(filepath.Dir(anteAgents), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(anteAgents, []byte("# existing ante rules\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		anotherRun()
		if _, err := installAnte("/bin/deja", false); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(anteAgents)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), "# existing ante rules") || !strings.Contains(string(b), guidanceBody) {
			t.Fatalf("installAnte did not update pre-existing %s:\n%s", anteAgents, b)
		}

		// Case 2b: Uninstall strips fence cleanly even when ~/.claude/CLAUDE.md exists.
		anotherRun()
		if _, err := installAnte("/bin/deja", true); err != nil {
			t.Fatal(err)
		}
		after, _ := os.ReadFile(anteAgents)
		if strings.Contains(string(after), guidanceStart) || !strings.Contains(string(after), "# existing ante rules") {
			t.Fatalf("installAnte uninstall failed when CLAUDE.md exists:\n%s", after)
		}

		// Case 3: Neither ~/.claude/CLAUDE.md nor ~/.ante/AGENTS.md exists -> creates ~/.ante/AGENTS.md.
		_ = os.Remove(claudeMD)
		_ = os.Remove(anteAgents)
		anotherRun()
		if _, err := installAnte("/bin/deja", false); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(anteAgents); err != nil || !strings.Contains(string(b), guidanceBody) {
			t.Fatalf("installAnte did not create %s when %s absent (err=%v)", anteAgents, claudeMD, err)
		}
		anotherRun()
		if _, err := installAnte("/bin/deja", true); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(anteAgents); !os.IsNotExist(err) {
			t.Fatalf("empty %s survived ante uninstall", anteAgents)
		}
	})

	t.Run("freehand AGENTS.md fenced block preserves user content and prunes empty", func(t *testing.T) {
		freeHome := filepath.Join(t.TempDir(), "freehand-home")
		t.Setenv("FREEHAND_HOME", freeHome)
		freeAgents := freeHandAgentsPath()
		freeSkill := freeHandSkillPath()
		if err := os.MkdirAll(filepath.Dir(freeAgents), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(freeAgents, []byte("# FreeHand Notes\nKeep me.\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		anotherRun()
		if _, err := installFreeHand("/bin/deja", false); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(freeAgents); err != nil {
			t.Fatal(err)
		} else if !strings.Contains(string(got), "Keep me.") || !strings.Contains(string(got), guidanceBody) {
			t.Fatalf("installFreeHand clobbered or omitted guidance in %s:\n%s", freeAgents, got)
		}
		anotherRun()
		if _, err := installFreeHand("/bin/deja", true); err != nil {
			t.Fatal(err)
		}
		if after, err := os.ReadFile(freeAgents); err != nil {
			t.Fatal(err)
		} else if strings.Contains(string(after), guidanceStart) || !strings.Contains(string(after), "Keep me.") {
			t.Fatalf("installFreeHand uninstall corrupted %s:\n%s", freeAgents, after)
		}

		// Missing AGENTS.md -> created on install, deleted when empty on uninstall.
		_ = os.Remove(freeAgents)
		anotherRun()
		if _, err := installFreeHand("/bin/deja", false); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(freeAgents); err != nil || !strings.Contains(string(b), guidanceBody) {
			t.Fatalf("installFreeHand did not create %s (err=%v)", freeAgents, err)
		}
		anotherRun()
		if _, err := installFreeHand("/bin/deja", true); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(freeAgents); !os.IsNotExist(err) {
			t.Fatalf("empty %s survived freehand uninstall", freeAgents)
		}

		// --no-guidance writes neither freehand AGENTS.md nor SKILL.md.
		if out, err := captureRun(t, "install", "--no-index", "--no-guidance", "freehand"); err != nil {
			t.Fatalf("install --no-guidance freehand failed: %v\n%s", err, out)
		}
		for _, p := range []string{freeAgents, freeSkill} {
			if _, err := os.Stat(p); !os.IsNotExist(err) {
				t.Fatalf("--no-guidance unexpectedly wrote %s", p)
			}
		}
	})
}

func TestGuidance0260NegativeIsolation(t *testing.T) {
	hermeticEnv(t)
	home := homeDir()
	unexpected := []string{
		rooRulesPath(),
		filepath.Join(sources.ContinueRoot(), "rules", "deja.md"),
		filepath.Join(sources.ClinePluginsDir(), "rules", "deja.md"),
		filepath.Join(home, ".trae", "user_rules", "deja.md"),
		filepath.Join(sources.CursorCLIHome(), "rules", "deja.mdc"),
		filepath.Join(filepath.Dir(sources.ZedSettingsPath()), "AGENTS.md"),
		filepath.Join(sources.AnteConfigDir(), "AGENTS.md"),
		freeHandAgentsPath(),
		freeHandSkillPath(),
		filepath.Join(sources.GeminiHome(), "extensions", geminiExtensionName, "GEMINI.md"),
		filepath.Join(sources.ClaudeConfigDir(), "CLAUDE.md"),
		filepath.Join(home, ".codex", "AGENTS.md"),
	}
	for _, tc := range []struct {
		name string
		fn   installTargetFunc
	}{
		{"opencode", installOpencode},
		{"kilocode", installKilocode},
		{"claude-code", installClaude},
		{"codex", installCodex},
		{"gemini", wireRegisteredTarget("gemini")},
		{"qwen", wireRegisteredTarget("qwen")},
	} {
		anotherRun()
		if _, err := tc.fn("/bin/deja", false); err != nil {
			t.Fatalf("%s install failed: %v", tc.name, err)
		}
	}
	for _, p := range unexpected {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("isolated install unexpectedly wrote %s", p)
		}
	}
}

func TestGuidance0260NoMCPSkipsMCPBoundDropInsAndFallbacks(t *testing.T) {
	hermeticEnv(t)
	home := homeDir()

	rooHost := filepath.Join(t.TempDir(), "roo-host")
	if err := os.MkdirAll(rooHost, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_ROO_ROOTS", rooHost)

	zedCfg := filepath.Join(t.TempDir(), "zed", "settings.json")
	t.Setenv("DEJA_ZED_CONFIG", zedCfg)
	t.Setenv("FREEHAND_HOME", filepath.Join(t.TempDir(), "freehand-home"))

	out, err := captureRun(t, "install", "--no-index", "--no-mcp", "cursor", "roo", "cline", "trae-ide", "zed", "ante", "freehand")
	if err != nil {
		t.Fatalf("install --no-mcp failed: %v\n%s", err, out)
	}
	for _, target := range []string{"cursor", "roo", "cline", "trae-ide", "zed", "ante"} {
		want := target + ": skipped MCP (--no-mcp)"
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}

	skippedPaths := []string{
		filepath.Join(sources.CursorCLIHome(), "rules", "deja.mdc"),
		rooRulesPath(),
		filepath.Join(sources.ClinePluginsDir(), "rules", "deja.md"),
		filepath.Join(home, ".trae", "user_rules", "deja.md"),
		filepath.Join(filepath.Dir(zedCfg), "AGENTS.md"),
		filepath.Join(sources.AnteConfigDir(), "AGENTS.md"),
		freeHandAgentsPath(),
	}
	for _, p := range skippedPaths {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("--no-mcp unexpectedly wrote MCP-bound rule file %s", p)
		}
	}
	if _, err := os.Stat(freeHandSkillPath()); err != nil {
		t.Errorf("--no-mcp unexpectedly omitted CLI/MCP-independent skill file %s: %v", freeHandSkillPath(), err)
	}
}

func TestGuidance0260EdgePathsAndMCPPruning(t *testing.T) {
	hermeticEnv(t)

	// isOurDropIn rejects whitespace-only payloads.
	if isOurDropIn([]byte(" \r\n\t "), tier1DropInMarkdown(), retiredTier1DropIns(), true) {
		t.Fatal("isOurDropIn unexpectedly accepted whitespace payload")
	}

	// Install roo, zed, and freehand normally first, then verify --no-mcp prunes existing owned drop-ins.
	rooHost := filepath.Join(t.TempDir(), "roo-host")
	if err := os.MkdirAll(rooHost, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_ROO_ROOTS", rooHost)
	zedCfg := filepath.Join(t.TempDir(), "zed", "settings.json")
	t.Setenv("DEJA_ZED_CONFIG", zedCfg)
	t.Setenv("FREEHAND_HOME", filepath.Join(t.TempDir(), "freehand-home"))

	if out, err := captureRun(t, "install", "--no-index", "roo", "zed", "freehand"); err != nil {
		t.Fatalf("install roo zed freehand failed: %v\n%s", err, out)
	}
	rooPath := rooRulesPath()
	zedRules := filepath.Join(filepath.Dir(zedCfg), "AGENTS.md")
	freeAgents := freeHandAgentsPath()
	for _, p := range []string{rooPath, zedRules, freeAgents} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected %s to exist after install: %v", p, err)
		}
	}
	if out, err := captureRun(t, "install", "--no-index", "--no-mcp", "roo", "zed", "freehand"); err != nil {
		t.Fatalf("install --no-mcp prune failed: %v\n%s", err, out)
	}
	for _, p := range []string{rooPath, zedRules, freeAgents} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("--no-mcp left owned drop-in %s behind", p)
		}
	}

	// filterLinesNotIn preserves unmatched lines and keeps block verbatim when haystack is empty.
	if got := filterLinesNotIn("alpha\nbeta", ""); got != "alpha\nbeta" {
		t.Fatalf("filterLinesNotIn empty haystack = %q, want verbatim", got)
	}
	if got := filterLinesNotIn("keep-line\ndrop-line\n", "drop-line"); got != "keep-line" {
		t.Fatalf("filterLinesNotIn kept %q, want keep-line", got)
	}

	// Empty brief/nudge/convention path helpers return silently / false.
	var buf bytes.Buffer
	emitParentBriefWithoutDigest(filepath.Join(t.TempDir(), "missing-index.db"), &buf, "", "SessionStart", false)
	if buf.Len() != 0 {
		t.Fatalf("emitParentBriefWithoutDigest wrote unexpected bytes: %q", buf.String())
	}
	if err := emitNudgeOnly(&buf, false, "   "); err != nil || buf.Len() != 0 {
		t.Fatalf("emitNudgeOnly blank = (err=%v, buf=%q), want nil/empty", err, buf.String())
	}
	if isRepoConventionPath("   ") {
		t.Fatal("isRepoConventionPath accepted blank path")
	}

	// spawnFileMatchedLiveRulesBlock guards, filtering, dedup, and 2-line cap.
	if got := spawnFileMatchedLiveRulesBlock("", "", "s1", "edit a.go"); got != "" {
		t.Fatalf("empty cwd should yield empty block, got %q", got)
	}
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(repo, "pkg", "auth.go")
	if err := os.MkdirAll(filepath.Dir(targetFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetFile, []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	if got := spawnFileMatchedLiveRulesBlock("", repo, "s1", "explain locking semantics"); got != "" {
		t.Fatalf("prompt without file path should yield empty block, got %q", got)
	}
	idxDir := filepath.Join(t.TempDir(), "index.db")
	if err := os.MkdirAll(idxDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dejaDir := filepath.Join(repo, ".deja")
	if err := os.MkdirAll(dejaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dejaDir, "live_rules.jsonl"), []byte(`{"id":"r-legacy","kind":"rule","text":"Legacy ignored sentinel inside pkg/auth.go","files":["pkg/auth.go"],"date":"2026-11-08","from":"s-cur"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rules := strings.Join([]string{
		`{"id":"r1","kind":"rule","text":"Keep token validation constant time in pkg/auth.go","files":["pkg/auth.go"],"date":"2026-11-01","from":"s-cur"}`,
		`{"id":"r2","kind":"rule","text":"Avoid global mutexes inside pkg/auth.go","files":["pkg/auth.go"],"date":"2026-11-02","from":"s-cur"}`,
		`{"id":"r2-dup","kind":"rule","text":"Avoid global mutexes inside pkg/auth.go","files":["pkg/auth.go"],"date":"2026-11-03","from":"s-cur"}`,
		`{"id":"r3","kind":"rule","text":"Older shadow for r3","files":["pkg/auth.go"],"date":"2026-11-04","from":"s-cur"}`,
		`{"id":"r3","kind":"rule","text":"Never allocate inside pkg/auth.go hot check","files":["pkg/auth.go"],"date":"2026-11-05","from":"s-cur"}`,
		`{"id":"r-otherfile","kind":"rule","text":"Rule for unrelated pkg/other.go","files":["pkg/other.go"],"date":"2026-11-06","from":"s-cur"}`,
		`{"id":"r-bad","kind":"rule","text":"Do not suggest ?: x","files":["pkg/auth.go"],"date":"2026-11-07","from":"s-cur"}`,
		`{"id":"r-glob-other","kind":"rule","text":"Other session rule in pkg/global.go","files":["pkg/global.go"],"date":"2026-11-01","from":"other-sess"}`,
		`{"id":"r-glob-self","kind":"rule","text":"Same session rule in pkg/global.go","files":["pkg/global.go"],"date":"2026-11-02","from":"s-cur"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(idxDir, "live_rules.jsonl"), []byte(rules), 0o644); err != nil {
		t.Fatal(err)
	}
	gotRules := spawnFileMatchedLiveRulesBlock(idxDir, repo, "s-cur", "Inspect pkg/auth.go token validation")
	if strings.Count(gotRules, "\n") != 1 {
		t.Fatalf("expected 2-line capped standing rules, got:\n%s", gotRules)
	}
	if !strings.Contains(gotRules, "Never allocate") || !strings.Contains(gotRules, "Avoid global mutexes") {
		t.Fatalf("missing newest unique standing rules in:\n%s", gotRules)
	}
	if strings.Contains(gotRules, "Legacy ignored sentinel") {
		t.Fatalf("unexpectedly read retired .deja/live_rules.jsonl:\n%s", gotRules)
	}
	gotGlobal := spawnFileMatchedLiveRulesBlock(idxDir, repo, "s-cur", "Inspect pkg/global.go config")
	if !strings.Contains(gotGlobal, "Same session rule") || strings.Contains(gotGlobal, "Other session rule") {
		t.Fatalf("unexpected global session scoping in:\n%s", gotGlobal)
	}
}
