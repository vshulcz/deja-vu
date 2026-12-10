package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/sources"
)

func TestNoGuidanceSkipsStandaloneSkillSteeringAndCommandInstallers(t *testing.T) {
	assertAbsent := func(t *testing.T, paths ...string) {
		t.Helper()
		for _, p := range paths {
			if p == "" {
				continue
			}
			if _, err := os.Stat(p); err == nil {
				t.Errorf("--no-guidance unexpectedly wrote %s", p)
			}
		}
	}

	t.Run("windsurf", func(t *testing.T) {
		hermeticEnv(t)
		if _, err := captureRun(t, "install", "windsurf", "--no-index", "--no-guidance"); err != nil {
			t.Fatal(err)
		}
		row := doctorMCPRow("windsurf")
		if !row.wired(row.path) {
			t.Fatalf("windsurf MCP not wired at %s", row.path)
		}
		assertAbsent(t, windsurfRulesPath(), commandFilePath("windsurf"))
	})

	t.Run("kiro", func(t *testing.T) {
		hermeticEnv(t)
		if _, err := captureRun(t, "install", "kiro", "--no-index", "--no-guidance"); err != nil {
			t.Fatal(err)
		}
		row := doctorMCPRow("kiro")
		if !row.wired(row.path) {
			t.Fatalf("kiro MCP not wired at %s", row.path)
		}
		assertAbsent(t, kiroSteeringPath(), commandFilePath("kiro"))
	})

	t.Run("cherrystudio", func(t *testing.T) {
		hermeticEnv(t)
		out, err := captureRun(t, "install", "cherrystudio", "--no-index", "--no-guidance")
		if err != nil {
			t.Fatal(err)
		}
		row := doctorMCPRow("cherrystudio")
		if !row.wired(row.path) {
			t.Fatalf("cherrystudio MCP not wired at %s", row.path)
		}
		assertAbsent(t, sharedSkillPath())
		if strings.Contains(out, "Settings -> Skills") || strings.Contains(out, "also created") {
			t.Errorf("cherrystudio --no-guidance unexpectedly printed skill note:\n%s", out)
		}
	})

	t.Run("trae-ide", func(t *testing.T) {
		home := filepath.Join(hermeticEnv(t), "home")
		skills := make([]string, 0, len(traeIDEEditions))
		for _, e := range traeIDEEditions {
			if err := os.MkdirAll(filepath.Join(traeIDEAppDir(e.app), "User"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(home, e.dataFolder), 0o755); err != nil {
				t.Fatal(err)
			}
			skills = append(skills, filepath.Join(home, e.dataFolder, "skills", "deja-history", "SKILL.md"))
		}
		if _, err := captureRun(t, "install", "trae-ide", "--no-index", "--no-guidance"); err != nil {
			t.Fatal(err)
		}
		for _, row := range doctorMCPRows("trae-ide") {
			if !row.wired(row.path) {
				t.Fatalf("trae-ide MCP not wired at %s", row.path)
			}
		}
		assertAbsent(t, skills...)
	})

	t.Run("kilocode", func(t *testing.T) {
		base := hermeticEnv(t)
		kiloRoot := filepath.Join(base, "Code", "User", "globalStorage", "kilocode.kilo-code")
		if err := os.MkdirAll(kiloRoot, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEJA_KILO_ROOTS", kiloRoot)
		if _, err := captureRun(t, "install", "kilocode", "--no-index", "--no-guidance"); err != nil {
			t.Fatal(err)
		}
		for _, row := range doctorMCPRows("kilocode") {
			if !row.wired(row.path) {
				t.Fatalf("kilocode MCP not wired at %s", row.path)
			}
		}
		assertAbsent(t, kilocodeSkillPath(), commandFilePath("kilocode"))
	})

	t.Run("claude-code", func(t *testing.T) {
		hermeticEnv(t)
		if _, err := captureRun(t, "install", "claude-code", "--no-index", "--no-guidance"); err != nil {
			t.Fatal(err)
		}
		row := doctorMCPRow("claude-code")
		if !row.wired(row.path) {
			t.Fatalf("claude-code MCP not wired at %s", row.path)
		}
		assertAbsent(t, filepath.Join(sources.ClaudeConfigDir(), "commands", "deja.md"))
	})

	t.Run("vscode", func(t *testing.T) {
		hermeticEnv(t)
		userDir := vsCodeDefaultUserDir()
		if err := os.MkdirAll(userDir, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEJA_VSCODE_USER_DIRS", userDir)
		if _, err := captureRun(t, "install", "vscode", "--no-index", "--no-guidance"); err != nil {
			t.Fatal(err)
		}
		for _, row := range doctorMCPRows("vscode") {
			if !row.wired(row.path) {
				t.Fatalf("vscode MCP not wired at %s", row.path)
			}
		}
		assertAbsent(t, filepath.Join(userDir, "prompts", "deja.prompt.md"))
	})

	t.Run("plugin-bundle-stays-intact", func(t *testing.T) {
		hermeticEnv(t)
		if _, err := captureRun(t, "install", "cline-auto", "--no-index", "--no-guidance"); err != nil {
			t.Fatal(err)
		}
		for _, p := range []string{
			filepath.Join(sources.ClinePluginsDir(), "deja", "package.json"),
			filepath.Join(sources.ClinePluginsDir(), "deja", "index.js"),
		} {
			if _, err := os.Stat(p); err != nil {
				t.Fatalf("plugin bundle file missing under --no-guidance at %s: %v", p, err)
			}
		}
	})
}

func TestNoGuidancePersistsAcrossUpgradeRefresh(t *testing.T) {
	hermeticEnv(t)
	restoreTemp := exeIsTemporary
	exeIsTemporary = func(string) bool { return false }
	t.Cleanup(func() { exeIsTemporary = restoreTemp })

	userDir := vsCodeDefaultUserDir()
	if err := os.MkdirAll(userDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_VSCODE_USER_DIRS", userDir)

	if _, err := captureRun(t, "install", "windsurf", "kiro", "claude-code", "vscode", "--no-index", "--no-guidance"); err != nil {
		t.Fatal(err)
	}
	st := readWiringState()
	if !st.NoGuidance {
		t.Fatalf("readWiringState().NoGuidance = false, want true")
	}

	st.Version = "0.0.1"
	writeWiringFixture(t, st)
	if rewired := refreshWiringAfterUpgrade(); len(rewired) == 0 && len(stuckWiring) > 0 {
		t.Fatalf("refreshWiringAfterUpgrade stuck: %v", stuckWiring)
	}

	for _, p := range []string{
		windsurfRulesPath(),
		kiroSteeringPath(),
		commandFilePath("kiro"),
		filepath.Join(sources.ClaudeConfigDir(), "commands", "deja.md"),
		filepath.Join(userDir, "prompts", "deja.prompt.md"),
	} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("upgrade refresh wrote guidance %s when NoGuidance was recorded", p)
		}
	}

	after := readWiringState()
	if !after.NoGuidance {
		t.Fatalf("after refresh, NoGuidance = false, want true")
	}
	if after.Version != version {
		t.Fatalf("after refresh, Version = %q, want %q", after.Version, version)
	}

	// Running an explicit install without --no-guidance clears NoGuidance and writes guidance again.
	if _, err := captureRun(t, "install", "windsurf", "--no-index"); err != nil {
		t.Fatal(err)
	}
	if readWiringState().NoGuidance {
		t.Fatalf("explicit install without --no-guidance kept NoGuidance = true")
	}
	if _, err := os.Stat(windsurfRulesPath()); err != nil {
		t.Fatalf("windsurf rules not written on normal install: %v", err)
	}
}

func TestAutoWiringsMultiHookDoctorAndUpgradeRefresh(t *testing.T) {
	restoreTemp := exeIsTemporary
	exeIsTemporary = func(string) bool { return false }
	t.Cleanup(func() { exeIsTemporary = restoreTemp })

	cases := []struct {
		target      string
		rowName     string
		missingHook string
	}{
		{"cursor-auto", "cursor", "hook-session-end"},
		{"gemini-auto", "gemini", "hook-prompt"},
		{"goose-auto", "goose", "hook-goose-prompt"},
		{"copilot-auto", "copilot", "hook-session-end"},
		{"kiro-auto", "kiro", "hook-session-end"},
		{"devin-auto", "devin", "hook-session-end"},
		{"trae-auto", "trae", "hook-session-end"},
		{"trae-ide-auto", "trae-ide", "hook-precompact"},
		{"zcode-auto", "zcode", "hook-prompt --strict"},
		{"clawcode-auto", "clawcode", "hook-tool-after"},
		{"commandcode-auto", "commandcode", "hook-tool-after"},
		{"junie-auto", "junie", "hook-session-end"},
		{"kimi-auto", "kimi", "hook-mcp-call"},
		{"amp-auto", "amp", "hook-session-end"},
		{"antigravity-auto", "antigravity", "hook-session-end --json"},
		{"grok-auto", "grok", "hook-session-end"},
		{"codebuddy-auto", "codebuddy", "hook-session-end"},
		{"workbuddy-auto", "workbuddy", "hook-session-end"},
		{"qwen-auto", "qwen", "hook-session-end"},
		{"gigacode-auto", "gigacode", "hook-session-end"},
		{"muse-auto", "muse", "hook-session-end"},
		{"omnigent-auto", "omnigent", "hook-session-end"},
		{"orca-auto", "orca", "hook-session-end"},
	}

	for _, tc := range cases {
		t.Run(tc.target, func(t *testing.T) {
			home := filepath.Join(hermeticEnv(t), "home")
			if tc.rowName == "trae-ide" {
				for _, e := range traeIDEEditions {
					if err := os.MkdirAll(filepath.Join(traeIDEAppDir(e.app), "User"), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.MkdirAll(filepath.Join(home, e.dataFolder), 0o755); err != nil {
						t.Fatal(err)
					}
				}
			}

			if _, err := captureRun(t, "install", tc.target, "--no-index"); err != nil {
				t.Fatal(err)
			}

			var row autoWiring
			found := false
			for _, a := range autoWirings() {
				if a.name == tc.rowName {
					row = a
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("autoWirings missing %q", tc.rowName)
			}

			stateBefore, _ := autoWiringState(row)
			if stateBefore == "missing" || stateBefore == "stale" {
				t.Fatalf("%s state after fresh install = %q, want wired/installed", tc.rowName, stateBefore)
			}

			hookPath := row.path()
			orig, err := os.ReadFile(hookPath)
			if err != nil {
				t.Fatalf("read %s (%s): %v", tc.rowName, hookPath, err)
			}
			if !strings.Contains(string(orig), tc.missingHook) {
				t.Fatalf("%s (%s) lacks expected hook %q:\n%s", tc.rowName, hookPath, tc.missingHook, orig)
			}
			degraded := strings.ReplaceAll(string(orig), tc.missingHook, "hook-removed-test")
			if err := os.WriteFile(hookPath, []byte(degraded), 0o600); err != nil {
				t.Fatal(err)
			}

			if state, _ := autoWiringState(row); state != "stale" {
				t.Fatalf("%s missing %q: autoWiringState = %q, want stale", tc.rowName, tc.missingHook, state)
			}

			var docBuf bytes.Buffer
			doctorAutoRecall(&docBuf)
			docOut := docBuf.String()
			wantDiag := "no " + tc.missingHook + " call"
			if !strings.Contains(docOut, wantDiag) {
				t.Fatalf("doctorAutoRecall missing %q:\n%s", wantDiag, docOut)
			}

			st := readWiringState()
			if !st.targetsNeedRefresh() {
				t.Fatalf("%s targetsNeedRefresh() = false when hook is stale", tc.target)
			}

			refreshWiringAfterUpgrade()
			if state, _ := autoWiringState(row); state == "stale" || state == "missing" {
				t.Fatalf("%s after refreshWiringAfterUpgrade still %q", tc.rowName, state)
			}
			if readWiringState().targetsNeedRefresh() {
				t.Fatalf("%s targetsNeedRefresh() still true after repair", tc.target)
			}
		})
	}

	resolvedRunningExe := func() (string, string) {
		invoked, _ := runningExe()
		invoked, _ = filepath.Abs(invoked)
		exe := invoked
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		return exe, stableExe(invoked, exe)
	}

	t.Run("missing-files-do-not-trigger-refresh", func(t *testing.T) {
		hermeticEnv(t)
		exe, _ := resolvedRunningExe()
		writeWiringFixture(t, wiringState{
			Version: version,
			Exe:     exe,
			Targets: []string{"cursor-auto", "claude-auto", "codex-auto"},
		})
		if readWiringState().targetsNeedRefresh() {
			t.Fatal("targetsNeedRefresh() = true for missing hook configs, want false")
		}
	})

	t.Run("claude-out-of-date-triggers-refresh", func(t *testing.T) {
		hermeticEnv(t)
		withStatsStores(t)
		writeClaudeSettings(t, "SessionStart")
		if got := claudeHookWiringState().state; got != "out of date" {
			t.Fatalf("claudeHookWiringState = %q, want out of date", got)
		}
		exe, _ := resolvedRunningExe()
		writeWiringFixture(t, wiringState{
			Version: version,
			Exe:     exe,
			Targets: []string{"claude-auto"},
		})
		if !readWiringState().targetsNeedRefresh() {
			t.Fatal("targetsNeedRefresh() = false for out of date claude-auto, want true")
		}
		refreshWiringAfterUpgrade()
		if got := claudeHookWiringState().state; got != "wired" {
			t.Fatalf("claudeHookWiringState after refresh = %q, want wired", got)
		}
		if readWiringState().targetsNeedRefresh() {
			t.Fatal("targetsNeedRefresh() still true after claude-auto repair")
		}
	})

	t.Run("codex-out-of-date-triggers-refresh", func(t *testing.T) {
		hermeticEnv(t)
		withStatsStores(t)
		exe, write := resolvedRunningExe()
		home := sources.CodexHome()
		if err := os.MkdirAll(home, 0o755); err != nil {
			t.Fatal(err)
		}
		hooksPath := filepath.Join(home, "hooks.json")
		cfgPath := filepath.Join(home, "config.toml")
		if _, err := installCodexHooksAt(write, hooksPath, cfgPath, codexHookWiring[:1], false); err != nil {
			t.Fatal(err)
		}
		pin := "[hooks.state." + strconv.Quote(hooksPath+":session_start:0:0") + "]\ntrusted_hash = \"sha256:abc\"\n"
		if err := os.WriteFile(cfgPath, []byte(pin), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := codexHookWiringState().state; got != "out of date" {
			t.Fatalf("codexHookWiringState = %q, want out of date", got)
		}
		writeWiringFixture(t, wiringState{
			Version: version,
			Exe:     exe,
			Targets: []string{"codex-auto"},
		})
		if !readWiringState().targetsNeedRefresh() {
			t.Fatal("targetsNeedRefresh() = false for out of date codex-auto, want true")
		}
		refreshWiringAfterUpgrade()
		st := codexHookWiringState()
		if st.state != "wired" || len(st.missing) != 0 {
			t.Fatalf("codexHookWiringState after refresh = %+v, want state=wired missing=nil", st)
		}
		if readWiringState().targetsNeedRefresh() {
			t.Fatal("targetsNeedRefresh() still true after codex-auto repair")
		}
	})
}
