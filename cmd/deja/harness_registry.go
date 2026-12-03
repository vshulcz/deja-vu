package main

import (
	"fmt"
	"path/filepath"
	"sync"

	"github.com/vshulcz/deja-vu/internal/harness"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func stdJSONMCPSpecAt(name, blockKey, path, exe string) harness.Spec {
	command, args := mcpCommandArgs(exe)
	return &harness.JSONMCPSpec{
		HarnessName: name,
		Path:        path,
		BlockKey:    blockKey,
		EntryKey:    "deja",
		Entry:       map[string]any{"command": command, "args": args},
	}
}

func stdJSONMCPSpec(name, blockKey string, pathFn func() string) func(exe string) harness.Spec {
	return func(exe string) harness.Spec {
		return stdJSONMCPSpecAt(name, blockKey, pathFn(), exe)
	}
}

func stdioJSONMCPSpec(name, blockKey string, pathFn func() string) func(exe string) harness.Spec {
	return func(exe string) harness.Spec {
		return &harness.JSONMCPSpec{
			HarnessName: name,
			Path:        pathFn(),
			BlockKey:    blockKey,
			EntryKey:    "deja",
			Entry:       mcpServerEntry(exe),
		}
	}
}

func customMCPSpec(
	name string,
	pathFn func() string,
	wiredFn func(string) bool,
	dupesFn func(string) []string,
	installFn installTargetFunc,
) func(exe string) harness.Spec {
	return func(exe string) harness.Spec {
		return &harness.CustomSpec{
			HarnessName:   name,
			PathFn:        pathFn,
			HasDupesProbe: dupesFn != nil,
			ProbeFn: func(p string) (harness.ProbeResult, error) {
				var keys []string
				if dupesFn != nil {
					keys = dupesFn(p)
				}
				return harness.ProbeResult{
					Path:     p,
					Present:  fileExists(p),
					Wired:    wiredFn(p),
					DejaKeys: keys,
				}, nil
			},
			WireFn: func() (harness.WireResult, error) {
				res, err := installFn(exe, false)
				if err != nil {
					return harness.WireResult{}, err
				}
				return harness.WireResult{Path: res.Path, Action: res.Action, Note: res.Note}, nil
			},
			UnwireFn: func() (harness.UnwireResult, error) {
				res, err := installFn(exe, true)
				if err != nil {
					return harness.UnwireResult{}, err
				}
				return harness.UnwireResult{Path: res.Path, Action: res.Action, Note: res.Note}, nil
			},
		}
	}
}

func traeIDEMCPSpecs(exe string) []harness.Spec {
	editions := traeIDEPresent()
	specs := make([]harness.Spec, 0, len(editions))
	for _, e := range editions {
		specs = append(specs, stdJSONMCPSpecAt("trae-ide", "mcpServers", e.mcpPath(), exe))
	}
	return specs
}

func installReasonixMCP(exe string, uninstall bool) (installResult, error) {
	return installReasonix(exe, uninstall, false)
}

func installZedMCPTarget(exe string, uninstall bool) (installResult, error) {
	return installZedMCP(sources.ZedSettingsPath(), exe, uninstall)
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

func openclawMCPSpec(exe string) harness.Spec {
	cmd, args := exe, []string{"mcp"}
	if exe != "" {
		cmd, args = mcpLaunchCommandArgs(exe)
	}
	ops, _, _ := newCmdHarnessOps(true)
	return &harness.JSONMCPSpec{
		HarnessName: "openclaw",
		Path:        filepath.Join(sources.OpenClawStateDir(), "openclaw.json"),
		BlockKey:    "mcp.servers",
		EntryKey:    "deja",
		Entry:       map[string]any{"command": cmd, "args": args},
		Ops:         ops,
	}
}

func crushMCPSpec(exe string) harness.Spec {
	return &harness.JSONMCPSpec{
		HarnessName: "crush",
		Path:        crushConfigPath(),
		BlockKey:    "mcp",
		EntryKey:    "deja",
		Entry:       mcpServerEntry(exe),
		StrictJSON:  true,
	}
}

func harnessDescriptors() []harness.Descriptor {
	return []harness.Descriptor{
		{
			Name:         "claude-code",
			Aliases:      []string{"claude"},
			AppSentinels: func() []string { return []string{sources.ClaudeConfigDir(), sources.ClaudeJSONPath()} },
			MCPSpec:      stdioJSONMCPSpec("claude-code", "mcpServers", sources.ClaudeJSONPath),
		},
		{
			Name:         "codex",
			AppSentinels: func() []string { return []string{sources.CodexHome()} },
			MCPSpec:      launchTOMLMCPSpec("codex", sources.CodexHome),
		},
		{
			Name:         "opencode",
			AppSentinels: func() []string { return []string{filepath.Join(opencodeConfigHome(), "opencode")} },
			MCPSpec:      customMCPSpec("opencode", doctorOpencodeConfigPath, doctorJSONWiredIn(doctorOpencodeServers), doctorJSONDejaKeysIn(doctorOpencodeServers), installOpencode),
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
		{
			Name:         "grok",
			AppSentinels: func() []string { return []string{sources.GrokRoot()} },
			MCPSpec:      launchTOMLMCPSpec("grok", sources.GrokHome),
		},
		jsonMCPFileDescriptor("qwen", sources.QwenConfigDir, "settings.json"),
		jsonMCPFileDescriptor("gigacode", sources.GigaCodeConfigDir, "settings.json"),
		jsonMCPFileDescriptor("kimi", sources.KimiConfigDir, "mcp.json"),
		{
			Name:         "cline",
			AppSentinels: func() []string { return []string{sources.ClineConfigDir()} },
			MCPSpec:      stdJSONMCPSpec("cline", "mcpServers", sources.ClineMCPSettingsPath),
		},
		{
			Name:         "hermes",
			AppSentinels: func() []string { return []string{sources.HermesHome()} },
			MCPSpec:      hermesMCPSpec,
		},
		jsonMCPFileDescriptor("pi", sources.PiConfigDir, "mcp.json"),
		jsonMCPFileDescriptor("omp", sources.OmpConfigDir, "mcp.json"),
		{
			Name:         "deepseek",
			Aliases:      []string{"dsh"},
			HasAutoAlias: true,
			AppSentinels: func() []string { return []string{sources.DSHHome()} },
			MCPSpec:      customMCPSpec("deepseek", dshPatchPath, doctorDSHWired, nil, installDeepSeekMCP),
		},
		{
			Name:         "openclaw",
			AppSentinels: func() []string { return []string{sources.OpenClawStateDir()} },
			MCPSpec:      openclawMCPSpec,
		},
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
		{
			Name:         "goose",
			AppSentinels: func() []string { return []string{sources.GooseRoot()} },
			MCPSpec:      gooseMCPSpec,
		},
		{
			Name:         "roo",
			AppSentinels: func() []string { return []string{rooFirstRoot()} },
			MCPSpec:      stdJSONMCPSpec("roo", "mcpServers", rooDoctorMCPPath),
		},
		// Kilo Code is keyed on its own globalStorage rather than on the
		// editor's: a VS Code install without the extension is not a Kilo
		// machine, and --auto must not write settings for one.
		{
			Name:         "kilocode",
			AppSentinels: func() []string { return []string{kilocodeFirstRoot()} },
			MCPSpec:      customMCPSpec("kilocode", kilocodeDoctorPath, doctorKilocodeWired, doctorJSONDejaKeysIn(doctorKilocodeServers), installKilocodeMCP),
		},
		{
			Name:         "mimo",
			Aliases:      []string{"mimocode"},
			HasAutoAlias: true,
			AppSentinels: func() []string { return []string{sources.MimoDB()} },
			MCPSpec:      customMCPSpec("mimo", mimoConfigPath, doctorJSONWiredIn(doctorOpencodeServers), doctorJSONDejaKeysIn(doctorOpencodeServers), installMimoMCP),
		},
		jsonMCPDescriptor("omnigent", "mcpServers", sources.OmnigentDB, omnigentMCPPath),
		jsonMCPDescriptor("orca", "mcpServers", sources.OrcaDB, orcaMCPPath),
		// Cherry Studio keeps its servers in its own database, so --auto only
		// writes the import file where the app itself has a store.
		{
			Name:         "cherrystudio",
			AppSentinels: func() []string { return []string{cherryStudioFirstRoot()} },
			MCPSpec:      cherryStudioMCPSpec,
		},
		jsonMCPDescriptor("kiro", "mcpServers", sources.KiroRoot, kiroMCPSettingsPath),
		jsonMCPDescriptor("senpi", "mcpServers", sources.SenpiRoot, senpiMCPPath),
		jsonMCPDescriptor("kimchi", "mcpServers", sources.KimchiRoot, kimchiMCPPath),
		jsonMCPDescriptor("codewhale", "servers", sources.CodeWhaleRoot, codewhaleMCPPath),
		jsonMCPDescriptor("junie", "mcpServers", sources.JunieRoot, junieMCPPath),
		jsonMCPDescriptor("jetbrains", "mcpServers", sources.JetBrainsRoot, jetBrainsMCPPath),
		{
			Name:         "windsurf",
			AppSentinels: func() []string { return []string{filepath.Join(sources.WindsurfRoot(), "cascade")} },
			MCPSpec:      stdJSONMCPSpec("windsurf", "mcpServers", windsurfMCPPath),
		},
		jsonMCPDescriptor("gjc", "mcpServers", sources.GjcRoot, gjcMCPPath),
		{
			Name:         "zcode",
			AppSentinels: func() []string { return []string{sources.ZCodeRoot()} },
			MCPSpec:      customMCPSpec("zcode", zcodeDoctorMCPPath, doctorZCodeWired, doctorJSONDejaKeysIn(doctorMCPServersBlock), installZCode),
		},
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
			MCPSpec:      traeMCPSpec,
		},
		{
			Name:         "muse",
			AppSentinels: func() []string { return []string{sources.MuseRoot()} },
			MCPSpec:      customMCPSpec("muse", museSettingsPath, doctorJSONWiredIn(doctorMuseServers), doctorJSONDejaKeysIn(doctorMuseServers), installMuseMCP),
		},
		// The session store, not the config: deja creates mcp.json and the
		// plugin package itself, so keying on the config would make every
		// machine a MiniMax Code machine after one install.
		{
			Name:         "mcode",
			AppSentinels: func() []string { return []string{sources.McodeRoot()} },
			MCPSpec:      mcodeMCPSpec,
		},
		{
			// The IDE's own globalStorage, not User/: deja writes User/mcp.json.
			Name:         "trae-ide",
			AppSentinels: func() []string { return []string{filepath.Join(traeIDEUserDir(), "globalStorage")} },
			MCPSpecs:     traeIDEMCPSpecs,
		},
		{
			// Reasonix's own config.toml, which it writes on first run.
			Name:         "reasonix",
			AppSentinels: func() []string { return []string{filepath.Join(sources.ReasonixHome(), "config.toml")} },
			MCPSpec:      customMCPSpec("reasonix", reasonixInstalledManifest, doctorJSONWired("mcpServers"), doctorJSONDejaKeys("mcpServers"), installReasonixMCP),
		},
		// Amp's thread store rather than its settings file: deja writes into
		// the settings file.
		{
			Name:         "amp",
			AppSentinels: func() []string { return []string{sources.AmpRoot()} },
			MCPSpec:      ampMCPSpec,
		},
		{
			Name:         "prime",
			AppSentinels: func() []string { return []string{sources.PrimeRoot()} },
			MCPSpec:      primeMCPSpec,
		},
		{
			Name:         "crush",
			AppSentinels: func() []string { return []string{filepath.Join(sources.CrushDataHome(), "projects.json")} },
			MCPSpec:      crushMCPSpec,
		},
		{
			Name:         "continue",
			AppSentinels: func() []string { return []string{filepath.Join(sources.ContinueRoot(), "sessions")} },
			MCPSpec:      customMCPSpec("continue", continueConfigPath, doctorContinueWired, nil, installContinue),
		},
		{
			Name:         "zed",
			AppSentinels: func() []string { return []string{sources.ZedRoot()} },
			MCPSpec:      customMCPSpec("zed", sources.ZedSettingsPath, doctorZedWired, nil, installZedMCPTarget),
		},
		{
			Name:         "devin",
			AppSentinels: func() []string { return []string{filepath.Join(devinConfigDir(), "cli")} },
			MCPSpec:      stdJSONMCPSpec("devin", "mcpServers", devinMCPConfigPath),
		},
		{
			Name:         "vscode",
			AppSentinels: func() []string { return []string{vsCodeFirstRoot()} },
			MCPSpec:      customMCPSpec("vscode", doctorVSCodeMCPPath, doctorJSONWired("servers"), doctorJSONDejaKeys("servers"), installVSCodeMCP),
		},
	}
}

var harnessRegistry = sync.OnceValue(func() *harness.Registry {
	return harness.MustRegistry(harnessDescriptors()...)
})

func runRegisteredMCPSpec(name string, spec harness.Spec, uninstall bool) (installResult, error) {
	switch s := spec.(type) {
	case *harness.JSONMCPSpec:
		return runJSONSpec(s, uninstall)
	case *harness.TOMLMCPSpec:
		return runTOMLSpec(s, uninstall)
	case *harness.YAMLSectionSpec:
		return runYAMLSectionSpec(s, uninstall)
	case *harness.FileAssetSpec:
		return runFileAssetSpec(s, uninstall)
	case *harness.CustomSpec:
		return runCustomSpec(s, uninstall)
	default:
		return installResult{}, fmt.Errorf("harness %q MCP spec has unsupported type %T", name, spec)
	}
}

func wireRegisteredMCP(name, exe string, uninstall bool) (installResult, error) {
	d, ok := harnessRegistry().Lookup(name)
	if !ok {
		return installResult{}, fmt.Errorf("harness %q has no registered MCP spec", name)
	}
	specExe := exe
	if uninstall {
		specExe = ""
	}
	specs := d.AllMCPSpecs(specExe)
	if len(specs) == 0 {
		return installResult{}, fmt.Errorf("harness %q has no registered MCP spec", name)
	}
	if len(specs) == 1 {
		return runRegisteredMCPSpec(name, specs[0], uninstall)
	}
	results := make([]installResult, 0, len(specs))
	for _, spec := range specs {
		res, err := runRegisteredMCPSpec(name, spec, uninstall)
		if err != nil {
			return installResult{}, err
		}
		results = append(results, res)
	}
	return wroteAll(results...), nil
}

func wireRegisteredJSONMCP(name, exe string, uninstall bool) (installResult, error) {
	return wireRegisteredMCP(name, exe, uninstall)
}

func wireRegisteredTarget(name string) installTargetFunc {
	return func(exe string, uninstall bool) (installResult, error) {
		return wireRegisteredMCP(name, exe, uninstall)
	}
}

func doctorMCPRowForSpec(d harness.Descriptor, spec harness.Spec) doctorMCPConfig {
	switch s := spec.(type) {
	case *harness.JSONMCPSpec:
		blockKey := s.BlockKey
		return doctorMCPConfig{
			name:  d.Name,
			path:  s.Path,
			wired: func(p string) bool { return probeDoctorJSONBlockWired(p, blockKey) },
			dupes: func(p string) []string { return probeDoctorJSONBlockKeys(p, blockKey) },
		}
	case *harness.TOMLMCPSpec:
		return doctorMCPConfig{
			name:  d.Name,
			path:  s.Path,
			wired: doctorTOMLWired,
			dupes: doctorTOMLDejaKeys,
		}
	case *harness.YAMLSectionSpec:
		newSpec := d.MCPSpec
		return doctorMCPConfig{
			name:  d.Name,
			path:  s.Path,
			wired: func(p string) bool { return probeDoctorYAMLWired(newSpec, p) },
		}
	case *harness.FileAssetSpec:
		newSpec := d.MCPSpec
		return doctorMCPConfig{
			name:  d.Name,
			path:  s.Path,
			wired: func(p string) bool { return probeDoctorFileAssetWired(newSpec, p) },
		}
	case *harness.CustomSpec:
		row := doctorMCPConfig{
			name:  d.Name,
			path:  s.TargetPath(),
			wired: func(p string) bool { return probeDoctorCustomWired(s, p) },
		}
		if s.HasDupesProbe {
			row.dupes = func(p string) []string { return probeDoctorCustomKeys(s, p) }
		}
		return row
	default:
		panic(fmt.Sprintf("doctorMCPRow: harness %q MCP spec has unsupported type %T", d.Name, spec))
	}
}

func doctorMCPRows(name string) []doctorMCPConfig {
	d, ok := harnessRegistry().Lookup(name)
	if !ok {
		panic(fmt.Sprintf("doctorMCPRows: harness %q has no registered MCP spec", name))
	}
	specs := d.AllMCPSpecs("")
	if len(specs) == 0 {
		panic(fmt.Sprintf("doctorMCPRows: harness %q has no registered MCP spec", name))
	}
	rows := make([]doctorMCPConfig, 0, len(specs))
	for _, spec := range specs {
		rows = append(rows, doctorMCPRowForSpec(d, spec))
	}
	return rows
}

func doctorMCPRow(name string) doctorMCPConfig {
	return doctorMCPRows(name)[0]
}
