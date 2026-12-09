package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/sources"
)

func TestInstallAllAutoTargetsNoMCP(t *testing.T) {
	tmp := hermeticEnv(t)
	t.Setenv("DEJA_INDEX_DIR", filepath.Join(tmp, "idx"))

	// Read-only configs that do not name deja must stay untouched without blocking --no-mcp.
	claudeJSON := sources.ClaudeJSONPath()
	claudeOrig := `{"mcpServers":{"other":{"command":"echo","args":["hi"]}}}` + "\n"
	writeFileMkdir(t, claudeJSON, claudeOrig)
	if err := os.Chmod(claudeJSON, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(claudeJSON, 0o644) })

	grokUser := filepath.Join(sources.GrokHome(), "user-settings.json")
	grokOrig := `{"mcp":{"servers":[{"id":"other","label":"other","enabled":true,"transport":"stdio","command":"echo","args":["hi"]}]}}` + "\n"
	writeFileMkdir(t, grokUser, grokOrig)
	if err := os.Chmod(grokUser, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(grokUser, 0o644) })

	if err := os.MkdirAll(traeIDEUserDir(), 0o755); err != nil {
		t.Fatal(err)
	}

	autoAndHybrid := []string{
		"claude-auto",
		"codex-auto",
		"cursor-auto",
		"gemini-auto",
		"antigravity-auto",
		"opencode-auto",
		"grok-auto",
		"kimi-auto",
		"goose-auto",
		"hermes-auto",
		"openclaw-auto",
		"deepseek-auto",
		"reasonix-auto",
		"continue",
		"cherrystudio",
		"kiro-auto",
		"kilocode-auto",
		"cline-auto",
		"trae-ide-auto",
		"muse-auto",
		"zcode-auto",
		"pi-auto",
		"omp-auto",
		"copilot-auto",
		"clawcode-auto",
	}
	for _, target := range autoAndHybrid {
		if err := run([]string{"install", "--no-index", "--no-mcp", target}); err != nil {
			t.Fatalf("install %s --no-mcp: %v", target, err)
		}
	}

	pureMCP := []string{"claude", "codex", "cursor", "roo"}
	out := captureStdout(t, func() {
		if err := run(append([]string{"install", "--no-index", "--no-mcp"}, pureMCP...)); err != nil {
			t.Fatalf("install pure MCP targets --no-mcp: %v", err)
		}
	})
	for _, target := range pureMCP {
		want := target + ": skipped MCP (--no-mcp)"
		if !strings.Contains(out, want) {
			t.Fatalf("pure MCP output missing %q:\n%s", want, out)
		}
	}

	if got := fileText(t, claudeJSON); got != claudeOrig {
		t.Fatalf("claude.json modified under --no-mcp:\n%s", got)
	}
	if got := fileText(t, grokUser); got != grokOrig {
		t.Fatalf("grok user-settings.json modified under --no-mcp:\n%s", got)
	}

	noDejaMCPPaths := []string{
		filepath.Join(sources.CodexHome(), "config.toml"),
		filepath.Join(sources.CursorCLIHome(), "mcp.json"),
		filepath.Join(sources.GeminiHome(), "settings.json"),
		filepath.Join(antigravityConfigHome(), "mcp_config.json"),
		filepath.Join(opencodeConfigHome(), "opencode", "opencode.json"),
		filepath.Join(sources.KimiConfigDir(), "mcp.json"),
		cherryStudioImportPath(),
		kiroMCPSettingsPath(),
		kilocodeCLIConfigPath(),
		sources.ClineMCPSettingsPath(),
		traeIDEMCPPath(),
		filepath.Join(sources.PiConfigDir(), "mcp.json"),
		filepath.Join(sources.OmpConfigDir(), "mcp.json"),
		copilotMCPConfigPath(),
	}
	for _, p := range noDejaMCPPaths {
		if b, err := os.ReadFile(p); err == nil && strings.Contains(string(b), "deja") {
			t.Fatalf("MCP config %s unexpectedly contains deja under --no-mcp:\n%s", p, b)
		}
	}

	// Shared config files must have hooks/commands/prompts without MCP blocks.
	if b := fileText(t, dshPatchPath()); strings.Contains(b, "mcp-deja") || !strings.Contains(b, "deja-auto") {
		t.Fatalf("unexpected cordis.patch.yml:\n%s", b)
	}
	if b := fileText(t, reasonixInstalledManifest()); strings.Contains(b, `"mcpServers"`) || !strings.Contains(b, `"runtime"`) {
		t.Fatalf("unexpected reasonix-plugin.json:\n%s", b)
	}
	if b := fileText(t, continueConfigPath()); strings.Contains(b, "mcpServers:") || !strings.Contains(b, "prompts:") {
		t.Fatalf("unexpected continue config.yaml:\n%s", b)
	}
	if b := fileText(t, filepath.Join(gooseConfigDir(), "config.yaml")); strings.Contains(b, "extensions:") || !strings.Contains(b, "slash_commands:") {
		t.Fatalf("unexpected goose config.yaml:\n%s", b)
	}
	if b := fileText(t, museSettingsPath()); strings.Contains(b, "mcpServers") || strings.Contains(b, "mcp_servers") || !strings.Contains(b, "hooks") {
		t.Fatalf("unexpected muse settings.json:\n%s", b)
	}
	if b := fileText(t, zcodeConfigPath()); strings.Contains(b, `"mcp"`) || !strings.Contains(b, `"hooks"`) {
		t.Fatalf("unexpected zcode setting.json:\n%s", b)
	}
	if b := fileText(t, filepath.Join(sources.GrokHome(), "config.toml")); strings.Contains(b, "mcp_servers") || !strings.Contains(b, "[ui.status_line]") {
		t.Fatalf("unexpected grok config.toml:\n%s", b)
	}
	if b := fileText(t, filepath.Join(sources.HermesHome(), "config.yaml")); strings.Contains(b, "mcp_servers") || !strings.Contains(b, "plugins:") || !strings.Contains(b, "deja") {
		t.Fatalf("unexpected hermes config.yaml:\n%s", b)
	}
	if b := fileText(t, openclawConfigPath()); strings.Contains(b, `"mcp"`) || !strings.Contains(b, `"plugins"`) {
		t.Fatalf("unexpected openclaw config:\n%s", b)
	}
	if b := fileText(t, clawCodeSettings()); strings.Contains(b, "mcpServers") || !strings.Contains(b, "hooks") {
		t.Fatalf("unexpected clawcode settings.json:\n%s", b)
	}

	// Non-MCP hooks, plugins, extensions, and skills must be wired.
	nonMCPFiles := []string{
		filepath.Join(sources.ClaudeConfigDir(), "settings.json"),
		filepath.Join(sources.CodexHome(), "hooks.json"),
		filepath.Join(opencodeConfigHome(), "opencode", "plugins", "deja.js"),
		gooseHookPath(),
		filepath.Join(sources.HermesHome(), "plugins", "deja", "__init__.py"),
		sharedSkillPath(),
		filepath.Join(sources.PiConfigDir(), "extensions", "deja.ts"),
		filepath.Join(sources.OmpConfigDir(), "extensions", "deja", "index.js"),
		copilotHooksPath(),
	}
	for _, p := range nonMCPFiles {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected non-MCP wiring file %s to exist: %v", p, err)
		}
	}
}

func TestInstallNoMCPSwitchesExistingInstallToHooksOnly(t *testing.T) {
	tmp := hermeticEnv(t)
	t.Setenv("DEJA_INDEX_DIR", filepath.Join(tmp, "idx"))

	claudeJSON := sources.ClaudeJSONPath()
	writeFileMkdir(t, claudeJSON, `{"mcpServers":{"other-tool":{"command":"other"}}}`+"\n")

	ocJSONC := filepath.Join(opencodeConfigHome(), "opencode", "opencode.jsonc")
	writeFileMkdir(t, ocJSONC, "// user config\n{\n  \"mcp\": {\n    \"other-tool\": {\"type\": \"local\", \"command\": [\"other\"]}\n  }\n}\n")

	codexTOML := filepath.Join(sources.CodexHome(), "config.toml")
	writeFileMkdir(t, codexTOML, "[mcp_servers.other-tool]\ncommand = \"other\"\n")

	gooseYAML := filepath.Join(gooseConfigDir(), "config.yaml")
	writeFileMkdir(t, gooseYAML, "extensions:\n  other-tool:\n    cmd: other\n")

	hermesYAML := filepath.Join(sources.HermesHome(), "config.yaml")
	writeFileMkdir(t, hermesYAML, "mcp_servers:\n  other-tool:\n    command: other\n")

	grokUser := filepath.Join(sources.GrokHome(), "user-settings.json")
	writeFileMkdir(t, grokUser, `{"mcp":{"servers":[{"id":"other-tool","label":"other-tool","enabled":true,"transport":"stdio","command":"other","args":[]}]}}`+"\n")

	zcodeCfg := zcodeConfigPath()
	writeFileMkdir(t, zcodeCfg, `{"mcp":{"servers":{"other-tool":{"command":"other"}}}}`+"\n")

	contCfg := continueConfigPath()
	writeFileMkdir(t, contCfg, "mcpServers:\n  - name: other-tool\n    command: other\n")

	targets := []string{
		"claude-auto",
		"opencode-auto",
		"codex-auto",
		"goose-auto",
		"hermes-auto",
		"cherrystudio",
		"deepseek-auto",
		"reasonix-auto",
		"continue",
		"grok-auto",
		"zcode-auto",
	}
	if err := run(append([]string{"install", "--no-index"}, targets...)); err != nil {
		t.Fatalf("initial full install: %v", err)
	}

	// Verify full install wrote deja MCP entries.
	for _, p := range []string{claudeJSON, ocJSONC, codexTOML, gooseYAML, hermesYAML, grokUser, zcodeCfg, contCfg, cherryStudioImportPath(), dshPatchPath(), reasonixInstalledManifest()} {
		if !strings.Contains(fileText(t, p), "deja") {
			t.Fatalf("expected full install to wire %s:\n%s", p, fileText(t, p))
		}
	}

	// Switch existing install to hooks-only via --no-mcp.
	if err := run(append([]string{"install", "--no-index", "--no-mcp"}, targets...)); err != nil {
		t.Fatalf("switch to --no-mcp: %v", err)
	}
	// Idempotent second --no-mcp pass.
	if err := run(append([]string{"install", "--no-index", "--no-mcp"}, targets...)); err != nil {
		t.Fatalf("second --no-mcp pass: %v", err)
	}

	assertSwitchedHooksOnly := func(phase string) {
		t.Helper()
		for _, p := range []string{
			claudeJSON,
			ocJSONC,
			codexTOML,
			grokUser,
		} {
			b, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			if strings.Contains(string(b), "deja") {
				t.Fatalf("[%s] %s still contains deja MCP entry:\n%s", phase, p, b)
			}
			if !strings.Contains(string(b), "other-tool") {
				t.Fatalf("[%s] %s lost sibling other-tool:\n%s", phase, p, b)
			}
		}
		if grokTOML, err := os.ReadFile(filepath.Join(sources.GrokHome(), "config.toml")); err == nil {
			if strings.Contains(string(grokTOML), "mcp_servers") {
				t.Fatalf("[%s] grok config.toml still contains mcp_servers:\n%s", phase, grokTOML)
			}
		}
		zcodeText := fileText(t, zcodeCfg)
		if !strings.Contains(zcodeText, `"other-tool"`) || !strings.Contains(zcodeText, `"hooks"`) || strings.Contains(zcodeText, `"deja":`) {
			t.Fatalf("[%s] zcode config invalid:\n%s", phase, zcodeText)
		}
		hermesCfg := fileText(t, hermesYAML)
		if !strings.Contains(hermesCfg, "other-tool") || !strings.Contains(hermesCfg, "plugins:") {
			t.Fatalf("[%s] hermes config invalid:\n%s", phase, hermesCfg)
		}
		if mcpSection, _, ok := strings.Cut(hermesCfg, "plugins:"); ok && strings.Contains(mcpSection, "deja") {
			t.Fatalf("[%s] hermes still has deja in mcp_servers:\n%s", phase, hermesCfg)
		}
		gooseCfg := fileText(t, gooseYAML)
		if !strings.Contains(gooseCfg, "other-tool") || !strings.Contains(gooseCfg, "slash_commands:") {
			t.Fatalf("[%s] goose config invalid:\n%s", phase, gooseCfg)
		}
		if extSection, _, ok := strings.Cut(gooseCfg, "slash_commands:"); ok && strings.Contains(extSection, "deja") {
			t.Fatalf("[%s] goose still has deja in extensions:\n%s", phase, gooseCfg)
		}
		if _, err := os.Stat(cherryStudioImportPath()); !os.IsNotExist(err) {
			t.Fatalf("[%s] expected %s removed, err=%v", phase, cherryStudioImportPath(), err)
		}
		if b := fileText(t, dshPatchPath()); strings.Contains(b, "mcp-deja") || !strings.Contains(b, "deja-auto") {
			t.Fatalf("[%s] cordis.patch.yml invalid:\n%s", phase, b)
		}
		if b := fileText(t, reasonixInstalledManifest()); strings.Contains(b, `"mcpServers"`) || !strings.Contains(b, `"runtime"`) {
			t.Fatalf("[%s] reasonix-plugin.json invalid:\n%s", phase, b)
		}
		cont := fileText(t, contCfg)
		if !strings.Contains(cont, "other-tool") || !strings.Contains(cont, "prompts:") || !strings.Contains(cont, "name: deja") {
			t.Fatalf("[%s] continue config invalid:\n%s", phase, cont)
		}
		if mcpSection, _, ok := strings.Cut(cont, "prompts:"); ok && strings.Contains(mcpSection, "name: deja") {
			t.Fatalf("[%s] continue still has deja in mcpServers:\n%s", phase, cont)
		}
		for _, p := range []string{
			filepath.Join(sources.ClaudeConfigDir(), "settings.json"),
			filepath.Join(opencodeConfigHome(), "opencode", "plugins", "deja.js"),
			filepath.Join(sources.CodexHome(), "hooks.json"),
			gooseHookPath(),
			filepath.Join(sources.HermesHome(), "plugins", "deja", "__init__.py"),
			sharedSkillPath(),
			zcodeCfg,
		} {
			if _, err := os.Stat(p); err != nil {
				t.Fatalf("[%s] hook/skill %s missing: %v", phase, p, err)
			}
		}
		if !strings.Contains(fileText(t, zcodeCfg), `"hooks"`) {
			t.Fatalf("[%s] zcode hooks missing:\n%s", phase, fileText(t, zcodeCfg))
		}
	}

	assertSwitchedHooksOnly("after --no-mcp")

	st := readWiringState()
	if !st.NoMCP {
		t.Fatalf("wiring state = %+v, want NoMCP=true", st)
	}

	oldVersion := version
	version = "v9.9.9-upgrade-test"
	defer func() { version = oldVersion }()
	_ = refreshWiringAfterUpgrade()
	if st = readWiringState(); st.Version != "v9.9.9-upgrade-test" || !st.NoMCP {
		t.Fatalf("wiring state after upgrade = %+v, want NoMCP=true", st)
	}
	assertSwitchedHooksOnly("after upgrade refresh")
}
