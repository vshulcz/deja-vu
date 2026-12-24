package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/sources"
)

func readJSONHooksMap(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var root map[string]any
	if err := json.Unmarshal(b, &root); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	hooks, _ := root["hooks"].(map[string]any)
	return hooks
}

func findAutoWiring(t *testing.T, name string) autoWiring {
	t.Helper()
	for _, a := range autoWirings() {
		if a.name == name {
			return a
		}
	}
	t.Fatalf("autoWiring %q not found", name)
	return autoWiring{}
}

func TestInstallNoHookClaudeAndUpgrade(t *testing.T) {
	tmp := hermeticEnv(t)
	t.Setenv("DEJA_INDEX_DIR", filepath.Join(tmp, "idx"))

	if err := run([]string{"install", "--no-index", "--no-hook", "PreToolUse", "claude-auto"}); err != nil {
		t.Fatalf("install claude-auto --no-hook PreToolUse: %v", err)
	}
	claudeSettings := filepath.Join(sources.ClaudeConfigDir(), "settings.json")
	hooks := readJSONHooksMap(t, claudeSettings)
	if _, has := hooks["PreToolUse"]; has {
		t.Fatalf("PreToolUse should be omitted from %s: %v", claudeSettings, hooks)
	}
	for _, ev := range []string{"SessionStart", "UserPromptSubmit", "PostToolUse", "PostToolUseFailure", "PreCompact", "SessionEnd"} {
		if _, has := hooks[ev]; !has {
			t.Fatalf("expected %s present in %s: %v", ev, claudeSettings, hooks)
		}
	}
	st := readWiringState()
	if !slices.Equal(st.NoHooks, []string{"PreToolUse"}) {
		t.Fatalf("NoHooks = %v, want [PreToolUse]", st.NoHooks)
	}
	if got := claudeHookWiringState(); got.state != "wired" || len(got.missing) != 0 {
		t.Fatalf("claudeHookWiringState = %+v, want wired with no missing", got)
	}
	if st.targetsNeedRefresh() {
		t.Fatalf("targetsNeedRefresh = true with intentional --no-hook PreToolUse")
	}

	// Simulate an upgrade refresh and verify the opt-out persists.
	oldVersion := version
	version = "v9.9.9-nohook-test"
	defer func() { version = oldVersion }()
	_ = refreshWiringAfterUpgrade()
	if st = readWiringState(); !slices.Equal(st.NoHooks, []string{"PreToolUse"}) {
		t.Fatalf("NoHooks after upgrade = %v, want [PreToolUse]", st.NoHooks)
	}
	if _, has := readJSONHooksMap(t, claudeSettings)["PreToolUse"]; has {
		t.Fatalf("upgrade refresh restored skipped PreToolUse")
	}

	// Repeatable --no-hook keeps PostToolUse distinct from PostToolUseFailure.
	if err := run([]string{"install", "--no-index", "--no-hook", "PreToolUse", "--no-hook=PostToolUseFailure", "claude-auto"}); err != nil {
		t.Fatalf("repeatable --no-hook: %v", err)
	}
	hooks = readJSONHooksMap(t, claudeSettings)
	if _, has := hooks["PreToolUse"]; has {
		t.Fatalf("PreToolUse should be omitted")
	}
	if _, has := hooks["PostToolUseFailure"]; has {
		t.Fatalf("PostToolUseFailure should be omitted")
	}
	if _, has := hooks["PostToolUse"]; !has {
		t.Fatalf("PostToolUse must remain distinct and present when PostToolUseFailure is skipped")
	}
	if st = readWiringState(); !slices.Equal(st.NoHooks, []string{"PostToolUseFailure", "PreToolUse"}) {
		t.Fatalf("NoHooks = %v, want [PostToolUseFailure PreToolUse]", st.NoHooks)
	}
	if got := claudeHookWiringState(); got.state != "wired" {
		t.Fatalf("claudeHookWiringState = %+v, want wired", got)
	}

	// Reinstall without --no-hook restores omitted events and clears NoHooks.
	if err := run([]string{"install", "--no-index", "claude-auto"}); err != nil {
		t.Fatalf("restore claude-auto: %v", err)
	}
	hooks = readJSONHooksMap(t, claudeSettings)
	for _, ev := range []string{"PreToolUse", "PostToolUse", "PostToolUseFailure"} {
		if _, has := hooks[ev]; !has {
			t.Fatalf("expected %s restored after install without --no-hook", ev)
		}
	}
	if st = readWiringState(); len(st.NoHooks) != 0 {
		t.Fatalf("expected NoHooks cleared on restore, got %v", st.NoHooks)
	}
}

func TestInstallNoHookValidationErrors(t *testing.T) {
	tmp := hermeticEnv(t)
	t.Setenv("DEJA_INDEX_DIR", filepath.Join(tmp, "idx"))

	if err := run([]string{"install", "--no-index", "--no-hook", "BogusEvent", "claude-auto"}); err == nil {
		t.Fatalf("expected error for unknown --no-hook event")
	}
	if err := run([]string{"uninstall", "--no-hook", "PreToolUse", "claude-auto"}); err == nil {
		t.Fatalf("expected error for --no-hook on uninstall")
	}
}

func TestInstallNoHookOtherHarnesses(t *testing.T) {
	t.Run("qwen-auto", func(t *testing.T) {
		tmp := hermeticEnv(t)
		t.Setenv("DEJA_INDEX_DIR", filepath.Join(tmp, "idx"))
		if err := run([]string{"install", "--no-index", "--no-hook", "PostToolUseFailure", "qwen-auto"}); err != nil {
			t.Fatalf("qwen-auto: %v", err)
		}
		settings := filepath.Join(sources.QwenConfigDir(), "settings.json")
		hooks := readJSONHooksMap(t, settings)
		if _, has := hooks["PostToolUseFailure"]; has {
			t.Fatalf("qwen PostToolUseFailure should be omitted: %v", hooks)
		}
		if _, has := hooks["PostToolUse"]; !has {
			t.Fatalf("qwen PostToolUse should remain: %v", hooks)
		}
		if st, _ := autoWiringState(findAutoWiring(t, "qwen")); st != "wired" {
			t.Fatalf("qwen autoWiringState = %q, want wired", st)
		}
	})

	t.Run("codex-auto", func(t *testing.T) {
		tmp := hermeticEnv(t)
		t.Setenv("DEJA_INDEX_DIR", filepath.Join(tmp, "idx"))
		if err := run([]string{"install", "--no-index", "--no-hook", "PreToolUse", "codex-auto"}); err != nil {
			t.Fatalf("codex-auto: %v", err)
		}
		hooksPath := filepath.Join(sources.CodexHome(), "hooks.json")
		hooks := readJSONHooksMap(t, hooksPath)
		if _, has := hooks["PreToolUse"]; has {
			t.Fatalf("codex PreToolUse should be omitted: %v", hooks)
		}
		if _, has := hooks["SessionStart"]; !has {
			t.Fatalf("codex SessionStart should remain: %v", hooks)
		}
		// Re-run after an initial full install to confirm skipped event is retired.
		if err := run([]string{"install", "--no-index", "codex-auto"}); err != nil {
			t.Fatalf("codex-auto full: %v", err)
		}
		if err := run([]string{"install", "--no-index", "--no-hook", "PreToolUse", "codex-auto"}); err != nil {
			t.Fatalf("codex-auto retire PreToolUse: %v", err)
		}
		if _, has := readJSONHooksMap(t, hooksPath)["PreToolUse"]; has {
			t.Fatalf("codex PreToolUse should be retired on reinstall with --no-hook")
		}
	})

	t.Run("kiro-auto", func(t *testing.T) {
		tmp := hermeticEnv(t)
		t.Setenv("DEJA_INDEX_DIR", filepath.Join(tmp, "idx"))
		if err := run([]string{"install", "--no-index", "--no-hook", "SessionStart", "kiro-auto"}); err != nil {
			t.Fatalf("kiro-auto skip SessionStart: %v", err)
		}
		path := kiroGlobalHooksPath()
		text := fileText(t, path)
		if strings.Contains(text, "deja-digest") {
			t.Fatalf("kiro SessionStart (deja-digest) should be omitted:\n%s", text)
		}
		if !strings.Contains(text, "deja-recall") || !strings.Contains(text, "deja-end") {
			t.Fatalf("kiro deja-recall/deja-end should remain:\n%s", text)
		}
		if st, _ := autoWiringState(findAutoWiring(t, "kiro")); st != "installed" {
			t.Fatalf("kiro autoWiringState = %q, want installed", st)
		}
		// Reinstall skipping a second event must still recognize ownership without deja-digest.
		if err := run([]string{"install", "--no-index", "--no-hook", "SessionStart", "--no-hook", "UserPromptSubmit", "kiro-auto"}); err != nil {
			t.Fatalf("kiro-auto skip two: %v", err)
		}
		text = fileText(t, path)
		if strings.Contains(text, "deja-digest") || strings.Contains(text, "deja-recall") {
			t.Fatalf("kiro deja-digest and deja-recall should be omitted:\n%s", text)
		}
		if !strings.Contains(text, "deja-end") {
			t.Fatalf("kiro deja-end should remain:\n%s", text)
		}
		// Uninstall must still remove the file even without the deja-digest marker.
		if err := run([]string{"uninstall", "kiro-auto"}); err != nil {
			t.Fatalf("uninstall kiro-auto: %v", err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("expected %s removed after uninstall, err=%v", path, err)
		}
	})

	t.Run("grok-cursor-copilot-gemini", func(t *testing.T) {
		tmp := hermeticEnv(t)
		t.Setenv("DEJA_INDEX_DIR", filepath.Join(tmp, "idx"))
		for _, tc := range []struct {
			target, skip, absent, present string
			path                          func() string
		}{
			{"grok-auto", "PostToolUse", "PostToolUse", "PreToolUse", grokHooksPath},
			{"cursor-auto", "postToolUseFailure", "postToolUseFailure", "postToolUse", func() string { return filepath.Join(sources.CursorCLIHome(), "hooks.json") }},
			{"copilot-auto", "PreCompact", "PreCompact", "sessionStart", copilotHooksPath},
			{"gemini-auto", "AfterTool", "AfterTool", "BeforeAgent", geminiHooksPath},
		} {
			if err := run([]string{"install", "--no-index", "--no-hook", tc.skip, tc.target}); err != nil {
				t.Fatalf("install %s --no-hook %s: %v", tc.target, tc.skip, err)
			}
			hooks := readJSONHooksMap(t, tc.path())
			if _, has := hooks[tc.absent]; has {
				t.Fatalf("%s: expected %s omitted from %s: %v", tc.target, tc.absent, tc.path(), hooks)
			}
			if _, has := hooks[tc.present]; !has {
				t.Fatalf("%s: expected %s present in %s: %v", tc.target, tc.present, tc.path(), hooks)
			}
		}
	})
}
