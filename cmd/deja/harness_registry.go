package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/vshulcz/deja-vu/internal/harness"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/wiring"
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
		var path string
		if pathFn != nil {
			path = pathFn()
		}
		return stdJSONMCPSpecAt(name, blockKey, path, exe)
	}
}

func stdioJSONMCPSpec(name, blockKey string, pathFn func() string) func(exe string) harness.Spec {
	return func(exe string) harness.Spec {
		var path string
		if pathFn != nil {
			path = pathFn()
		}
		return &harness.JSONMCPSpec{
			HarnessName: name,
			Path:        path,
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

func opencodeShapedWritePath(dir, base string) string {
	path := filepath.Join(dir, base+".json")
	if _, err := os.Stat(path); err != nil {
		if _, e := os.Stat(filepath.Join(dir, base+".jsonc")); e == nil {
			return filepath.Join(dir, base+".jsonc")
		}
	}
	return path
}

func opencodeShapedMCPSpec(
	name string,
	targetPathFn func() string,
	dir, base, exe string,
	fallbackBlockKeys []string,
) *harness.JSONMCPSpec {
	var path string
	if targetPathFn != nil {
		path = targetPathFn()
	}
	return &harness.JSONMCPSpec{
		HarnessName:       name,
		Path:              path,
		PathFn:            targetPathFn,
		WritePathFn:       func() string { return opencodeShapedWritePath(dir, base) },
		BlockKey:          "mcp",
		NestedServersKey:  "servers",
		FallbackBlockKeys: fallbackBlockKeys,
		EntryKey:          "deja",
		Entry:             map[string]any{"type": "local", "command": []string{exe, "mcp"}},
		EditText: func(old []byte, uninstall bool) ([]byte, string, bool, error) {
			if !configIsJSONC(old) {
				return nil, "", false, nil
			}
			next, note, err := updateOpencodeJSONC(old, exe, uninstall)
			return next, note, true, err
		},
	}
}

func opencodeMCPSpec(exe string) harness.Spec {
	return opencodeShapedMCPSpec(
		"opencode",
		doctorOpencodeConfigPath,
		filepath.Join(opencodeConfigHome(), "opencode"),
		"opencode",
		exe,
		nil,
	)
}

func mimoMCPSpec(exe string) harness.Spec {
	return opencodeShapedMCPSpec(
		"mimo",
		mimoConfigPath,
		sources.MimoConfigDir(),
		"mimocode",
		exe,
		nil,
	)
}

func vsCodeMCPSpecAt(path, exe string) *harness.JSONMCPSpec {
	command, args := mcpCommandArgs(exe)
	return &harness.JSONMCPSpec{
		HarnessName:    "vscode",
		Path:           path,
		BlockKey:       "servers",
		EntryKey:       "deja",
		Entry:          map[string]any{"type": "stdio", "command": command, "args": args},
		DropEmptyBlock: true,
	}
}

func vsCodeMCPSpecs(exe string) []harness.Spec {
	dirs := vsCodeUserDirs()
	if len(dirs) == 0 {
		return []harness.Spec{vsCodeMCPSpecAt(filepath.Join(vsCodeDefaultUserDir(), "mcp.json"), exe)}
	}
	specs := make([]harness.Spec, 0, len(dirs))
	for _, dir := range dirs {
		specs = append(specs, vsCodeMCPSpecAt(filepath.Join(dir, "mcp.json"), exe))
	}
	return specs
}

func rooHostMCPSpec(path, exe string) *harness.JSONMCPSpec {
	command, args := mcpCommandArgs(exe)
	return &harness.JSONMCPSpec{
		HarnessName:        "roo",
		Path:               path,
		BlockKey:           "mcpServers",
		EntryKey:           "deja",
		Entry:              map[string]any{"command": command, "args": args},
		DefaultEntryFields: map[string]any{"alwaysAllow": []any{"deja"}},
	}
}

func rooExistingMCPSettingsPaths() []string {
	var present []string
	for _, p := range rooMCPSettingsPaths() {
		if _, err := os.Stat(filepath.Dir(filepath.Dir(p))); err == nil {
			present = append(present, p)
		}
	}
	return present
}

func rooMCPSpecs(exe string) []harness.Spec {
	paths := rooExistingMCPSettingsPaths()
	if len(paths) == 0 {
		return []harness.Spec{rooHostMCPSpec(rooDoctorMCPPath(), exe)}
	}
	specs := make([]harness.Spec, 0, len(paths))
	for _, p := range paths {
		specs = append(specs, rooHostMCPSpec(p, exe))
	}
	return specs
}

func kilocodeIDEMCPSpec(path, exe string) *harness.JSONMCPSpec {
	command, args := mcpCommandArgs(exe)
	return &harness.JSONMCPSpec{
		HarnessName:        "kilocode",
		Path:               path,
		BlockKey:           "mcpServers",
		EntryKey:           "deja",
		Entry:              map[string]any{"command": command, "args": args},
		DefaultEntryFields: map[string]any{"alwaysAllow": []any{"deja"}},
	}
}

func kilocodeCLIMCPSpec(targetPathFn func() string, exe string) *harness.JSONMCPSpec {
	return opencodeShapedMCPSpec(
		"kilocode",
		targetPathFn,
		kilocodeCLIConfigDir(),
		"kilo",
		exe,
		[]string{"mcpServers"},
	)
}

func kilocodeExistingMCPSettingsPaths() []string {
	var present []string
	for _, p := range kilocodeMCPSettingsPaths() {
		if _, err := os.Stat(filepath.Dir(filepath.Dir(p))); err == nil {
			present = append(present, p)
		}
	}
	return present
}

func kilocodeMCPSpecs(exe string) []harness.Spec {
	paths := kilocodeExistingMCPSettingsPaths()
	if len(paths) == 0 {
		return []harness.Spec{kilocodeCLIMCPSpec(kilocodeDoctorPath, exe)}
	}
	specs := make([]harness.Spec, 0, len(paths)+1)
	for _, p := range paths {
		specs = append(specs, kilocodeIDEMCPSpec(p, exe))
	}
	specs = append(specs, kilocodeCLIMCPSpec(kilocodeCLIConfigPath, exe))
	return specs
}

func museMCPSpec(exe string) harness.Spec {
	path := museSettingsPath()
	command, args := mcpCommandArgs(exe)
	return &harness.JSONMCPSpec{
		HarnessName:             "muse",
		Path:                    path,
		PathFn:                  museSettingsPath,
		BlockKey:                "mcpServers",
		FallbackBlockKeys:       []string{"mcp_servers"},
		RefuseConflictingBlocks: true,
		ConflictError:           museConflictError(path),
		SeedEmptyDoc:            []byte(museSettingsSeed),
		EntryKey:                "deja",
		Entry: map[string]any{
			"type":    "stdio",
			"command": command,
			"args":    args,
			"mode":    "optional",
		},
	}
}

func zedMCPSpecAt(pathFn func() string, exe string) *harness.JSONMCPSpec {
	command, args := mcpCommandArgs(exe)
	want := map[string]any{"command": command, "args": args}
	spec := &harness.JSONMCPSpec{
		HarnessName:        "zed",
		PathFn:             pathFn,
		BlockKey:           zedServerKey,
		EntryKey:           zedServerID,
		LegacyEntryKeys:    []string{zedLegacyServerID},
		DisableRawFallback: true,
		SuppressDupes:      true,
		Entry:              want,
		EditText: func(old []byte, uninstall bool) ([]byte, string, bool, error) {
			curWant := make(map[string]any, len(want)+1)
			maps.Copy(curWant, want)
			note := ""
			if !uninstall {
				note = keepSwitch(zedEntryOnFile(string(old)), curWant)
			}
			entry, err := zedEntryJSON(curWant)
			if err != nil {
				return nil, "", true, err
			}
			if len(strings.TrimSpace(string(old))) == 0 {
				if uninstall {
					return nil, "", true, nil
				}
				fresh := fmt.Sprintf("{\n  %q: {\n    %q: %s\n  }\n}\n", zedServerKey, zedServerID, entry)
				return []byte(fresh), "", true, nil
			}
			next, err := zedSettingsWith(string(old), entry, uninstall)
			if err != nil {
				return nil, "", true, err
			}
			if !uninstall {
				var root map[string]any
				if json.Unmarshal([]byte(jsoncToJSON(next)), &root) == nil {
					servers, _ := root[zedServerKey].(map[string]any)
					note = withOtherDejaEntries(note, servers, zedServerID)
				}
			}
			return []byte(next), note, true, nil
		},
	}
	if pathFn != nil {
		spec.Path = pathFn()
	}
	return spec
}

func zedMCPSpec(exe string) harness.Spec {
	return zedMCPSpecAt(sources.ZedSettingsPath, exe)
}

func installReasonixMCP(exe string, uninstall bool) (installResult, error) {
	return installReasonix(exe, uninstall, false)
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

// gigaCodeAppSentinels names files and directories GigaCode CLI creates on
// install or first launch, never ~/.gigacode itself (which `deja install
// gigacode` creates to write settings.json). Standalone installers unpack to
// $GIGACODE_CLI_ROOT, ~/.local/opt/gigacode-cli, or %LOCALAPPDATA%\gigacode-cli
// without launching GigaCode; offline bundles unpack to ~/.gigacode/{app,bin}.
func gigaCodeAppSentinels() []string {
	cfgDir := sources.GigaCodeConfigDir()
	out := []string{
		filepath.Join(sources.GigaCodeRoot(), "projects"),
		filepath.Join(cfgDir, "audit.log"),
		filepath.Join(cfgDir, "oauth_creds.json"),
		filepath.Join(cfgDir, "google_accounts.json"),
		filepath.Join(cfgDir, "app"),
		filepath.Join(cfgDir, "bin"),
	}
	if cliRoot := strings.TrimSpace(sources.EnvPath("GIGACODE_CLI_ROOT", "")); cliRoot != "" {
		out = append(out, cliRoot)
	}
	if home := homeDir(); home != "" {
		out = append(out, filepath.Join(home, ".local", "opt", "gigacode-cli"))
	}
	if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
		out = append(out, filepath.Join(localAppData, "gigacode-cli"))
	}
	return out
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
			MCPSpec:      opencodeMCPSpec,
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
		{
			Name:         "gigacode",
			AppSentinels: gigaCodeAppSentinels,
			MCPSpec: stdJSONMCPSpec("gigacode", "mcpServers", func() string {
				return filepath.Join(sources.GigaCodeConfigDir(), "settings.json")
			}),
		},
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
			MCPSpecs:     rooMCPSpecs,
		},
		// Kilo Code is keyed on its own globalStorage rather than on the
		// editor's: a VS Code install without the extension is not a Kilo
		// machine, and --auto must not write settings for one.
		{
			Name:         "kilocode",
			AppSentinels: func() []string { return []string{kilocodeFirstRoot()} },
			MCPSpecs:     kilocodeMCPSpecs,
		},
		{
			Name:         "mimo",
			Aliases:      []string{"mimocode"},
			HasAutoAlias: true,
			AppSentinels: func() []string { return []string{sources.MimoDB()} },
			MCPSpec:      mimoMCPSpec,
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
		jsonMCPDescriptor("freehand", "mcp_servers", sources.FreeHandHome, freeHandConfigPath),
		jsonMCPDescriptor("codebuddy", "mcpServers", sources.CodeBuddyRoot, codeBuddyMCPPath),
		// The session store, not the config directory: deja writes
		// settings.json there itself, which would make every machine a Qoder
		// machine after one install.
		jsonMCPDescriptor("qoder", "mcpServers", func() string { return filepath.Join(sources.QoderConfigDir(), "projects") }, qoderSettingsPath),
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
			MCPSpec:      museMCPSpec,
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
			MCPSpec:      customMCPSpec("reasonix", reasonixInstalledManifest, doctorJSONWired("mcpServers"), doctorJSONDejaKeys(), installReasonixMCP),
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
			MCPSpec:      zedMCPSpec,
		},
		{
			Name:         "devin",
			AppSentinels: func() []string { return []string{filepath.Join(devinConfigDir(), "cli")} },
			MCPSpec:      stdJSONMCPSpec("devin", "mcpServers", devinMCPConfigPath),
		},
		{
			Name:         "vscode",
			AppSentinels: func() []string { return []string{vsCodeFirstRoot()} },
			MCPSpecs:     vsCodeMCPSpecs,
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
	ops, _, _ := newCmdHarnessOps(false)
	res, err := wiring.WireRegisteredJSONMCP(harnessRegistry(), name, exe, uninstall, skippingMCP, wiring.JSONMCPRunnerHooks{
		Ops:          ops,
		ReplacedNote: replacedEntryNote,
	})
	if err != nil {
		return installResult{}, err
	}
	return installResult{
		Path:   res.Path,
		Action: res.Action,
		Note:   res.Note,
		also:   res.Also,
	}, nil
}

func wireRegisteredTarget(name string) installTargetFunc {
	return func(exe string, uninstall bool) (installResult, error) {
		return wireRegisteredMCP(name, exe, uninstall)
	}
}

func doctorMCPRowForSpec(d harness.Descriptor, spec harness.Spec) doctorMCPConfig {
	switch s := spec.(type) {
	case *harness.JSONMCPSpec:
		base := *s
		row := doctorMCPConfig{
			name:  d.Name,
			path:  s.TargetPath(),
			wired: func(p string) bool { return probeDoctorJSONSpecWired(&base, p) },
		}
		if !s.SuppressDupes {
			row.dupes = func(p string) []string { return probeDoctorJSONSpecKeys(&base, p) }
		}
		return row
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
