package main

import (
	"fmt"
	"path/filepath"
	"sync"

	"github.com/vshulcz/deja-vu/internal/harness"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func stdJSONMCPSpec(name, blockKey string, pathFn func() string) func(exe string) harness.Spec {
	return func(exe string) harness.Spec {
		command, args := mcpCommandArgs(exe)
		return &harness.JSONMCPSpec{
			HarnessName: name,
			Path:        pathFn(),
			BlockKey:    blockKey,
			EntryKey:    "deja",
			Entry:       map[string]any{"command": command, "args": args},
		}
	}
}

func onlySentinel(name string, sentinelFn func() string) harness.Descriptor {
	return harness.Descriptor{
		Name:         name,
		AppSentinels: func() []string { return []string{sentinelFn()} },
	}
}

func jsonMCPDescriptor(name, blockKey string, sentinelFn, mcpPathFn func() string) harness.Descriptor {
	return harness.Descriptor{
		Name:         name,
		AppSentinels: func() []string { return []string{sentinelFn()} },
		MCPSpec:      stdJSONMCPSpec(name, blockKey, mcpPathFn),
	}
}

func jsonMCPFileDescriptor(name string, dirFn func() string, file string) harness.Descriptor {
	return jsonMCPDescriptor(name, "mcpServers", dirFn, func() string {
		return filepath.Join(dirFn(), file)
	})
}

func harnessDescriptors() []harness.Descriptor {
	return []harness.Descriptor{
		{
			Name:         "claude-code",
			Aliases:      []string{"claude"},
			AppSentinels: func() []string { return []string{sources.ClaudeConfigDir(), sources.ClaudeJSONPath()} },
		},
		onlySentinel("codex", sources.CodexHome),
		{
			Name:         "opencode",
			AppSentinels: func() []string { return []string{filepath.Join(opencodeConfigHome(), "opencode")} },
		},
		jsonMCPFileDescriptor("cursor", sources.CursorCLIHome, "mcp.json"),
		{
			Name:         "gemini",
			AppSentinels: func() []string { return []string{filepath.Join(sources.GeminiHome(), "settings.json")} },
			MCPSpec: stdJSONMCPSpec("gemini", "mcpServers", func() string {
				return filepath.Join(sources.GeminiHome(), "settings.json")
			}),
		},
		jsonMCPFileDescriptor("antigravity", antigravityConfigHome, "mcp_config.json"),
		{
			Name:         "copilot",
			AppSentinels: func() []string { return []string{sources.CopilotHome()} },
			MCPSpec: func(exe string) harness.Spec {
				command, args := mcpCommandArgs(exe)
				return &harness.JSONMCPSpec{
					HarnessName: "copilot",
					Path:        copilotMCPConfigPath(),
					BlockKey:    "mcpServers",
					EntryKey:    "deja",
					Entry:       map[string]any{"type": "local", "command": command, "args": args, "tools": []string{"*"}},
				}
			},
		},
		onlySentinel("grok", sources.GrokRoot),
		jsonMCPFileDescriptor("qwen", sources.QwenConfigDir, "settings.json"),
		jsonMCPFileDescriptor("gigacode", sources.GigaCodeConfigDir, "settings.json"),
		jsonMCPFileDescriptor("kimi", sources.KimiConfigDir, "mcp.json"),
		onlySentinel("cline", sources.ClineConfigDir),
		onlySentinel("hermes", sources.HermesHome),
		jsonMCPFileDescriptor("pi", sources.PiConfigDir, "mcp.json"),
		jsonMCPFileDescriptor("omp", sources.OmpConfigDir, "mcp.json"),
		{
			Name:         "deepseek",
			Aliases:      []string{"dsh"},
			HasAutoAlias: true,
			AppSentinels: func() []string { return []string{sources.DSHHome()} },
		},
		onlySentinel("openclaw", sources.OpenClawStateDir),
		{
			// aider keeps no config directory: its history file is what says it
			// has been used here. The binary alone would match every machine that
			// merely has it on PATH.
			Name:         "aider",
			AppSentinels: func() []string { return []string{filepath.Join(homeDir(), ".aider.chat.history.md")} },
		},
		// The session store, not the config directory: deja creates the
		// latter itself, which would make every machine look like a Goose
		// machine after one install.
		onlySentinel("goose", sources.GooseRoot),
		onlySentinel("roo", rooFirstRoot),
		// Kilo Code is keyed on its own globalStorage rather than on the
		// editor's: a VS Code install without the extension is not a Kilo
		// machine, and --auto must not write settings for one.
		onlySentinel("kilocode", kilocodeFirstRoot),
		{
			Name:         "mimo",
			Aliases:      []string{"mimocode"},
			HasAutoAlias: true,
			AppSentinels: func() []string { return []string{sources.MimoDB()} },
		},
		jsonMCPDescriptor("omnigent", "mcpServers", sources.OmnigentDB, omnigentMCPPath),
		jsonMCPDescriptor("orca", "mcpServers", sources.OrcaDB, orcaMCPPath),
		// Cherry Studio keeps its servers in its own database, so --auto only
		// writes the import file where the app itself has a store.
		onlySentinel("cherrystudio", cherryStudioFirstRoot),
		onlySentinel("kiro", sources.KiroRoot),
		jsonMCPDescriptor("senpi", "mcpServers", sources.SenpiRoot, senpiMCPPath),
		jsonMCPDescriptor("kimchi", "mcpServers", sources.KimchiRoot, kimchiMCPPath),
		jsonMCPDescriptor("codewhale", "servers", sources.CodeWhaleRoot, codewhaleMCPPath),
		jsonMCPDescriptor("junie", "mcpServers", sources.JunieRoot, junieMCPPath),
		jsonMCPDescriptor("jetbrains", "mcpServers", sources.JetBrainsRoot, jetBrainsMCPPath),
		{
			Name:         "windsurf",
			AppSentinels: func() []string { return []string{filepath.Join(sources.WindsurfRoot(), "cascade")} },
		},
		jsonMCPDescriptor("gjc", "mcpServers", sources.GjcRoot, gjcMCPPath),
		onlySentinel("zcode", sources.ZCodeRoot),
		jsonMCPDescriptor("commandcode", "mcpServers", commandCodeFirstRoot, commandCodeMCPPath),
		jsonMCPDescriptor("clawcode", "mcpServers", sources.ClawCodeRoot, clawCodeSettings),
		jsonMCPDescriptor("ante", "mcp_servers", sources.AnteRoot, anteSettingsPath),
		jsonMCPDescriptor("codebuddy", "mcpServers", sources.CodeBuddyRoot, codeBuddyMCPPath),
		{
			Name:         "workbuddy",
			AppSentinels: func() []string { return []string{filepath.Join(sources.WorkBuddyConfigDir(), "projects")} },
			MCPSpec:      stdJSONMCPSpec("workbuddy", "mcpServers", workBuddyMCPPath),
		},
		{
			Name:         "trae",
			AppSentinels: func() []string { return []string{filepath.Join(sources.TraeRoot(), "sessions")} },
		},
		onlySentinel("muse", sources.MuseRoot),
		// The session store, not the config: deja creates mcp.json and the
		// plugin package itself, so keying on the config would make every
		// machine a MiniMax Code machine after one install.
		onlySentinel("mcode", sources.McodeRoot),
		{
			// The IDE's own globalStorage, not User/: deja writes User/mcp.json.
			Name:         "trae-ide",
			AppSentinels: func() []string { return []string{filepath.Join(traeIDEUserDir(), "globalStorage")} },
		},
		{
			// Reasonix's own config.toml, which it writes on first run.
			Name:         "reasonix",
			AppSentinels: func() []string { return []string{filepath.Join(sources.ReasonixHome(), "config.toml")} },
		},
		// Amp's thread store rather than its settings file: deja writes into
		// the settings file.
		onlySentinel("amp", sources.AmpRoot),
		onlySentinel("prime", sources.PrimeRoot),
		{
			Name:         "crush",
			AppSentinels: func() []string { return []string{filepath.Join(sources.CrushDataHome(), "projects.json")} },
		},
		{
			Name:         "continue",
			AppSentinels: func() []string { return []string{filepath.Join(sources.ContinueRoot(), "sessions")} },
		},
		onlySentinel("zed", sources.ZedRoot),
		{
			Name:         "devin",
			AppSentinels: func() []string { return []string{filepath.Join(devinConfigDir(), "cli")} },
			MCPSpec:      stdJSONMCPSpec("devin", "mcpServers", devinMCPConfigPath),
		},
		onlySentinel("vscode", vsCodeFirstRoot),
	}
}

var harnessRegistry = sync.OnceValue(func() *harness.Registry {
	return harness.MustRegistry(harnessDescriptors()...)
})

func wireRegisteredJSONMCP(name, exe string, uninstall bool) (installResult, error) {
	d, ok := harnessRegistry().Lookup(name)
	if !ok || d.MCPSpec == nil {
		return installResult{}, fmt.Errorf("harness %q has no registered MCP spec", name)
	}
	spec := d.MCPSpec(exe)
	js, ok := spec.(*harness.JSONMCPSpec)
	if !ok {
		return installResult{}, fmt.Errorf("harness %q MCP spec is %T, want *harness.JSONMCPSpec", name, spec)
	}
	return runJSONMCPSpec(js.Path, js.BlockKey, js.Entry, uninstall, false)
}

func wireRegisteredTarget(name string) installTargetFunc {
	return func(exe string, uninstall bool) (installResult, error) {
		return wireRegisteredJSONMCP(name, exe, uninstall)
	}
}

func doctorMCPRow(name string) doctorMCPConfig {
	d, ok := harnessRegistry().Lookup(name)
	if !ok || d.MCPSpec == nil {
		panic(fmt.Sprintf("doctorMCPRow: harness %q has no registered MCP spec", name))
	}
	js, ok := d.MCPSpec("").(*harness.JSONMCPSpec)
	if !ok {
		panic(fmt.Sprintf("doctorMCPRow: harness %q MCP spec is %T, want *harness.JSONMCPSpec", name, d.MCPSpec("")))
	}
	return doctorMCPConfig{
		name:  d.Name,
		path:  js.Path,
		wired: doctorJSONWired(js.BlockKey),
		dupes: doctorJSONDejaKeys(js.BlockKey),
	}
}
