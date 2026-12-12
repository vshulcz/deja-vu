package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestMCPInstructions0260CoversAll11ModesAndProvenance(t *testing.T) {
	generic := mcpInstructions(t.TempDir(), "generic-mcp-client")
	for _, spec := range mcpModeSpecs {
		if !strings.Contains(generic, spec.Mode) {
			t.Errorf("mcpInstructions misses mode %q", spec.Mode)
		}
	}
	const provenance = "déjà vu: <what> — used it (deja:<id>)"
	if !strings.Contains(generic, provenance) {
		t.Errorf("mcpInstructions misses provenance instruction %q", provenance)
	}
	if strings.Contains(generic, "ToolSearch") {
		t.Errorf("generic mcpInstructions unexpectedly includes ToolSearch hint")
	}

	cc := mcpInstructions(t.TempDir(), "claude-code")
	if !strings.Contains(cc, claudeCodeToolSearchHint) {
		t.Errorf("claude-code mcpInstructions misses ToolSearch hint")
	}
	for _, spec := range mcpModeSpecs {
		if !strings.Contains(cc, spec.Mode) {
			t.Errorf("claude-code mcpInstructions misses mode %q", spec.Mode)
		}
	}
	if !strings.Contains(cc, provenance) {
		t.Errorf("claude-code mcpInstructions misses provenance instruction %q", provenance)
	}

	tmp := hermeticEnv(t)
	work := filepath.Join(tmp, "work", "service")
	if err := os.MkdirAll(filepath.Join(work, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-work-service")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	lines := fmt.Sprintf(`{"type":"user","sessionId":"s-0260-1","timestamp":%q,"cwd":%q,"message":{"role":"user","content":"check tests"}}`+"\n"+
		`{"type":"assistant","sessionId":"s-0260-1","timestamp":%q,"cwd":%q,"message":{"role":"assistant","content":"Always run go test -race."}}`+"\n",
		at.Format(time.RFC3339), work, at.Add(time.Minute).Format(time.RFC3339), work)
	if err := os.WriteFile(filepath.Join(store, "s-0260-1.jsonl"), []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)

	base := mcpInstructions(t.TempDir(), "")
	got := mcpInstructions(dir, "")
	trailer := strings.TrimPrefix(got, base)
	if trailer == "" || len(trailer) > 180 {
		t.Errorf("activeProjectInstructionTrailer length = %d (want 1..180): %q", len(trailer), trailer)
	}
}

func TestTier1Guidance0260CoversAll11ModesProvenanceAndLegacyUpgrades(t *testing.T) {
	const provenance = "déjà vu: <what> — used it (deja:<id>)"
	if !strings.Contains(guidanceBody, provenance) {
		t.Errorf("guidanceBody misses provenance rule %q", provenance)
	}
	for _, spec := range mcpModeSpecs {
		if !strings.Contains(guidanceBody, "`"+spec.Mode+"`") {
			t.Errorf("guidanceBody misses mode `%s`", spec.Mode)
		}
	}
	for name, text := range map[string]string{
		"guidanceBody":        guidanceBody,
		"vscode instructions": guidanceText("vscode"),
		"antigravityPlugin":   antigravityPluginRules,
		"kiroSteering":        kiroSteering("deja"),
		"GEMINI.md":           string(repoFile(t, "GEMINI.md")),
		"QWEN.md":             string(repoFile(t, "QWEN.md")),
	} {
		if len(text) > 1200 {
			t.Errorf("%s is %d bytes, want <= 1200", name, len(text))
		}
	}

	// Verify v0.25.6 unedited Tier-1 guidance files remain recognized for clean upgrade/uninstall.
	v0256Tier1 := func(delegateSurface string) string {
		return "Use the one `deja` tool on past sessions before debugging, saying something on this machine does not exist, or on \"I already have X\".\n\n" +
			"Mode by action: `blame` before file edits/deletes; `how` before build/test/lint flags; `fix` on verbatim errors; `orient` on a repo; `remember` once on a correction/gotcha; `handoff` to resume; `recall` (1-3 exact terms, then `context`) before your first edit in a task, a plan/review/recommendation, mid-task batched with reads on concrete names, and calling work done. Inline recalled rules and `blame` in " + delegateSurface + ". " +
			recallTrustPolicy + "\n\n" +
			"If a hit helps, open with one line: \"déjà vu: <what> — used it (deja:<id>)\"; say nothing if it did not help."
	}
	t.Run("vscode v0.25.6 upgrade", func(t *testing.T) {
		hermeticEnv(t)
		v0256 := instructionsFile(v0256Tier1("plans/subagents"))
		if !isOurGuidance([]byte(v0256), "vscode") {
			t.Fatalf("isOurGuidance failed to recognize v0.25.6 vscode instructions")
		}
		dir := filepath.Join(t.TempDir(), "User")
		t.Setenv("DEJA_VSCODE_USER_DIRS", dir)
		path := guidancePath("vscode")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(v0256), 0o644); err != nil {
			t.Fatal(err)
		}
		anotherRun()
		if _, err := guidanceResult("vscode", false); err != nil {
			t.Fatal(err)
		}
		anotherRun()
		if _, err := guidanceResult("vscode", true); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("v0.25.6 vscode instructions survived uninstall")
		}
		if _, err := os.Stat(path + ".bak"); !os.IsNotExist(err) {
			t.Errorf("v0.25.6 vscode backup survived uninstall")
		}
	})

	t.Run("antigravity v0.25.6 upgrade", func(t *testing.T) {
		hermeticEnv(t)
		dir := filepath.Join(antigravityConfigHome(), "plugins", antigravityPluginName)
		rulesPath := filepath.Join(dir, "rules", "AGENTS.md")
		if err := os.MkdirAll(filepath.Dir(rulesPath), 0o755); err != nil {
			t.Fatal(err)
		}
		v0256 := "# deja\n\n" + v0256Tier1("`<plan>`/`invoke_subagent`") + "\n"
		if err := os.WriteFile(rulesPath, []byte(v0256), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := installAntigravityPlugin("/usr/local/bin/deja", false); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(rulesPath)
		if err != nil || string(got) != antigravityPluginRules {
			t.Fatalf("antigravity v0.25.6 not upgraded: err=%v got=%q", err, got)
		}
		if _, err := installAntigravityPlugin("/usr/local/bin/deja", true); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("antigravity plugin dir survived uninstall after v0.25.6 upgrade")
		}
	})

	t.Run("kiro v0.25.6 upgrade", func(t *testing.T) {
		hermeticEnv(t)
		path := kiroSteeringPath()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		v0256 := "---\ninclusion: always\n---\n\n" + v0256Tier1("plans/subagents") + "\nOutside a session: /old/bin/deja search -- \"<query>\".\n"
		if err := os.WriteFile(path, []byte(v0256), 0o644); err != nil {
			t.Fatal(err)
		}
		exe := filepath.Join(t.TempDir(), "deja")
		anotherRun()
		if _, err := installKiro(exe, false); err != nil {
			t.Fatal(err)
		}
		anotherRun()
		if _, err := installKiro(exe, true); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("kiro v0.25.6 steering survived uninstall")
		}
		if _, err := os.Stat(path + ".bak"); !os.IsNotExist(err) {
			t.Errorf("kiro v0.25.6 backup survived uninstall")
		}
	})
}
