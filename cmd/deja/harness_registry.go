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

func harnessDescriptors() []harness.Descriptor {
	return []harness.Descriptor{
		{
			Name:         "claude-code",
			Aliases:      []string{"claude"},
			AppSentinels: func() []string { return []string{sources.ClaudeConfigDir(), sources.ClaudeJSONPath()} },
		},
		{
			Name:         "codex",
			AppSentinels: func() []string { return []string{sources.CodexHome()} },
		},
		{
			Name:         "opencode",
			AppSentinels: func() []string { return []string{filepath.Join(opencodeConfigHome(), "opencode")} },
		},
		{
			Name:         "cursor",
			AppSentinels: func() []string { return []string{sources.CursorCLIHome()} },
			MCPSpec: stdJSONMCPSpec("cursor", "mcpServers", func() string {
				return filepath.Join(sources.CursorCLIHome(), "mcp.json")
			}),
		},
		{
			Name:         "gemini",
			AppSentinels: func() []string { return []string{filepath.Join(sources.GeminiHome(), "settings.json")} },
			MCPSpec: stdJSONMCPSpec("gemini", "mcpServers", func() string {
				return filepath.Join(sources.GeminiHome(), "settings.json")
			}),
		},
		{
			Name:         "antigravity",
			AppSentinels: func() []string { return []string{antigravityConfigHome()} },
			MCPSpec: stdJSONMCPSpec("antigravity", "mcpServers", func() string {
				return filepath.Join(antigravityConfigHome(), "mcp_config.json")
			}),
		},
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
		{
			Name:         "grok",
			AppSentinels: func() []string { return []string{sources.GrokRoot()} },
		},
		{
			Name:         "qwen",
			AppSentinels: func() []string { return []string{sources.QwenConfigDir()} },
			MCPSpec: stdJSONMCPSpec("qwen", "mcpServers", func() string {
				return filepath.Join(sources.QwenConfigDir(), "settings.json")
			}),
		},
		{
			Name:         "gigacode",
			AppSentinels: func() []string { return []string{sources.GigaCodeConfigDir()} },
			MCPSpec: stdJSONMCPSpec("gigacode", "mcpServers", func() string {
				return filepath.Join(sources.GigaCodeConfigDir(), "settings.json")
			}),
		},
		{
			Name:         "kimi",
			AppSentinels: func() []string { return []string{sources.KimiConfigDir()} },
			MCPSpec: stdJSONMCPSpec("kimi", "mcpServers", func() string {
				return filepath.Join(sources.KimiConfigDir(), "mcp.json")
			}),
		},
		{
			Name:         "cline",
			AppSentinels: func() []string { return []string{sources.ClineConfigDir()} },
		},
		{
			Name:         "hermes",
			AppSentinels: func() []string { return []string{sources.HermesHome()} },
		},
		{
			Name:         "pi",
			AppSentinels: func() []string { return []string{sources.PiConfigDir()} },
			MCPSpec: stdJSONMCPSpec("pi", "mcpServers", func() string {
				return filepath.Join(sources.PiConfigDir(), "mcp.json")
			}),
		},
		{
			Name:         "omp",
			AppSentinels: func() []string { return []string{sources.OmpConfigDir()} },
			MCPSpec: stdJSONMCPSpec("omp", "mcpServers", func() string {
				return filepath.Join(sources.OmpConfigDir(), "mcp.json")
			}),
		},
		{
			Name:         "deepseek",
			Aliases:      []string{"dsh"},
			HasAutoAlias: true,
			AppSentinels: func() []string { return []string{sources.DSHHome()} },
		},
		{
			Name:         "openclaw",
			AppSentinels: func() []string { return []string{sources.OpenClawStateDir()} },
		},
		{
			// aider keeps no config directory: its history file is what says it
			// has been used here. The binary alone would match every machine that
			// merely has it on PATH.
			Name:         "aider",
			AppSentinels: func() []string { return []string{filepath.Join(homeDir(), ".aider.chat.history.md")} },
		},
		{
			// The session store, not the config directory: deja creates the
			// latter itself, which would make every machine look like a Goose
			// machine after one install.
			Name:         "goose",
			AppSentinels: func() []string { return []string{sources.GooseRoot()} },
		},
		{
			Name:         "roo",
			AppSentinels: func() []string { return []string{rooFirstRoot()} },
		},
		{
			// Kilo Code is keyed on its own globalStorage rather than on the
			// editor's: a VS Code install without the extension is not a Kilo
			// machine, and --auto must not write settings for one.
			Name:         "kilocode",
			AppSentinels: func() []string { return []string{kilocodeFirstRoot()} },
		},
		{
			Name:         "mimo",
			Aliases:      []string{"mimocode"},
			HasAutoAlias: true,
			AppSentinels: func() []string { return []string{sources.MimoDB()} },
		},
		{
			Name:         "omnigent",
			AppSentinels: func() []string { return []string{sources.OmnigentDB()} },
			MCPSpec:      stdJSONMCPSpec("omnigent", "mcpServers", omnigentMCPPath),
		},
		{
			Name:         "orca",
			AppSentinels: func() []string { return []string{sources.OrcaDB()} },
			MCPSpec:      stdJSONMCPSpec("orca", "mcpServers", orcaMCPPath),
		},
		{
			// Cherry Studio keeps its servers in its own database, so --auto only
			// writes the import file where the app itself has a store.
			Name:         "cherrystudio",
			AppSentinels: func() []string { return []string{cherryStudioFirstRoot()} },
		},
		{
			Name:         "kiro",
			AppSentinels: func() []string { return []string{sources.KiroRoot()} },
		},
		{
			Name:         "senpi",
			AppSentinels: func() []string { return []string{sources.SenpiRoot()} },
			MCPSpec:      stdJSONMCPSpec("senpi", "mcpServers", senpiMCPPath),
		},
		{
			Name:         "kimchi",
			AppSentinels: func() []string { return []string{sources.KimchiRoot()} },
			MCPSpec:      stdJSONMCPSpec("kimchi", "mcpServers", kimchiMCPPath),
		},
		{
			Name:         "codewhale",
			AppSentinels: func() []string { return []string{sources.CodeWhaleRoot()} },
			MCPSpec:      stdJSONMCPSpec("codewhale", "servers", codewhaleMCPPath),
		},
		{
			Name:         "junie",
			AppSentinels: func() []string { return []string{sources.JunieRoot()} },
			MCPSpec:      stdJSONMCPSpec("junie", "mcpServers", junieMCPPath),
		},
		{
			Name:         "jetbrains",
			AppSentinels: func() []string { return []string{sources.JetBrainsRoot()} },
			MCPSpec:      stdJSONMCPSpec("jetbrains", "mcpServers", jetBrainsMCPPath),
		},
		{
			Name:         "windsurf",
			AppSentinels: func() []string { return []string{filepath.Join(sources.WindsurfRoot(), "cascade")} },
		},
		{
			Name:         "gjc",
			AppSentinels: func() []string { return []string{sources.GjcRoot()} },
			MCPSpec:      stdJSONMCPSpec("gjc", "mcpServers", gjcMCPPath),
		},
		{
			Name:         "zcode",
			AppSentinels: func() []string { return []string{sources.ZCodeRoot()} },
		},
		{
			Name:         "commandcode",
			AppSentinels: func() []string { return []string{commandCodeFirstRoot()} },
			MCPSpec:      stdJSONMCPSpec("commandcode", "mcpServers", commandCodeMCPPath),
		},
		{
			Name:         "clawcode",
			AppSentinels: func() []string { return []string{sources.ClawCodeRoot()} },
			MCPSpec:      stdJSONMCPSpec("clawcode", "mcpServers", clawCodeSettings),
		},
		{
			Name:         "ante",
			AppSentinels: func() []string { return []string{sources.AnteRoot()} },
			MCPSpec:      stdJSONMCPSpec("ante", "mcp_servers", anteSettingsPath),
		},
		{
			Name:         "codebuddy",
			AppSentinels: func() []string { return []string{sources.CodeBuddyRoot()} },
			MCPSpec:      stdJSONMCPSpec("codebuddy", "mcpServers", codeBuddyMCPPath),
		},
		{
			Name:         "workbuddy",
			AppSentinels: func() []string { return []string{filepath.Join(sources.WorkBuddyConfigDir(), "projects")} },
			MCPSpec:      stdJSONMCPSpec("workbuddy", "mcpServers", workBuddyMCPPath),
		},
		{
			Name:         "trae",
			AppSentinels: func() []string { return []string{filepath.Join(sources.TraeRoot(), "sessions")} },
		},
		{
			Name:         "muse",
			AppSentinels: func() []string { return []string{sources.MuseRoot()} },
		},
		{
			// The session store, not the config: deja creates mcp.json and the
			// plugin package itself, so keying on the config would make every
			// machine a MiniMax Code machine after one install.
			Name:         "mcode",
			AppSentinels: func() []string { return []string{sources.McodeRoot()} },
		},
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
		{
			// Amp's thread store rather than its settings file: deja writes into
			// the settings file.
			Name:         "amp",
			AppSentinels: func() []string { return []string{sources.AmpRoot()} },
		},
		{
			Name:         "prime",
			AppSentinels: func() []string { return []string{sources.PrimeRoot()} },
		},
		{
			Name:         "crush",
			AppSentinels: func() []string { return []string{filepath.Join(sources.CrushDataHome(), "projects.json")} },
		},
		{
			Name:         "continue",
			AppSentinels: func() []string { return []string{filepath.Join(sources.ContinueRoot(), "sessions")} },
		},
		{
			Name:         "zed",
			AppSentinels: func() []string { return []string{sources.ZedRoot()} },
		},
		{
			Name:         "devin",
			AppSentinels: func() []string { return []string{filepath.Join(devinConfigDir(), "cli")} },
			MCPSpec:      stdJSONMCPSpec("devin", "mcpServers", devinMCPConfigPath),
		},
		{
			Name:         "vscode",
			AppSentinels: func() []string { return []string{vsCodeFirstRoot()} },
		},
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
