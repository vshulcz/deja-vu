package main

import (
	"os"
	"path/filepath"

	"github.com/vshulcz/deja-vu/internal/sources"
)

// Kilo Code takes two of the channels deja has, and neither is Roo's.
//
// The MCP server goes in `<globalStorage>/kilocode.kilo-code/settings/mcp_settings.json`
// — the same file Cline and Roo carry, named by Kilo's own
// `KilocodePaths.vscodeGlobalStorage()` in packages/opencode/src/kilocode/paths.ts.
// One per host, because the same person runs Kilo in VS Code and in Cursor and
// wiring one leaves the other without recall (#3233 is that failure in Roo).
//
// A skill goes in `~/.kilocode/skills/<name>/SKILL.md`. Kilo reads skills from
// `~/.kilocode/skills` and `~/.kilo/skills` as well as the project tree — the
// glob is in the same paths.ts — so the shared manual reaches it without a
// per-project file.
//
// Hooks come from the CLI, which kept opencode's plugin loader (see
// installKilocodeAuto), and that covers the extension too: Kilo 7.x's VS Code
// extension runs its bundled `kilo serve` with the user's XDG_CONFIG_HOME, so
// the same `<config>/kilo/plugins/deja.js` loads there. Measured on VSIX
// 7.8.7: the digest and per-prompt recall reached the model from a session the
// extension's own server ran (#4795).
func kilocodeMCPSettingsPaths() []string {
	roots := sources.KiloRoots()
	out := make([]string, 0, len(roots))
	for _, root := range roots {
		out = append(out, filepath.Join(root, "settings", "mcp_settings.json"))
	}
	return out
}

// kilocodeSkillPath is where Kilo looks for a user-level skill. `.kilocode`
// first: Kilo's own loader lists it before `.kilo`, and writing the one it
// reads first is what a reader will find.
func kilocodeSkillPath() string {
	return filepath.Join(sources.Home(), ".kilocode", "skills", "deja-history", "SKILL.md")
}

func installKilocodeMCPParts(exe string, uninstall bool) ([]installResult, int, error) {
	paths := kilocodeMCPSettingsPaths()
	var results []installResult
	seen := 0
	for _, p := range paths {
		// Only a host Kilo has actually run in: creating the directory would
		// leave settings behind for an editor that does not have the extension.
		if _, err := os.Stat(filepath.Dir(filepath.Dir(p))); err != nil {
			continue
		}
		seen++
		res, err := installMCPJSON(p, exe, uninstall)
		if err != nil {
			return nil, seen, err
		}
		if !uninstall {
			changed, err := rooAllowDejasTool(p)
			if err != nil {
				return nil, seen, err
			}
			if changed && res.Action == "unchanged" {
				res.Action = "updated"
			}
		}
		results = append(results, res)
	}

	// And the CLI, which is a different config from the extension's. Kilo's CLI
	// is OpenCode vendored and keeps `<config>/kilo/kilo.jsonc` with OpenCode's
	// `mcp` block; deja wrote only the extension's settings, so on a CLI-only
	// machine `kilo mcp list` said "No MCP servers configured" while the
	// install reported success (#3672).
	cliRes, err := installKilocodeCLI(exe, uninstall)
	if err != nil {
		return nil, seen, err
	}
	if cliRes.Path != "" {
		results = append(results, cliRes)
	}
	return results, seen, nil
}

func finishKilocodeResult(seen int, results []installResult) installResult {
	out := wroteAll(results...)
	if seen == 0 {
		// Saying nothing here would leave the reader thinking the MCP server is
		// wired in an editor that never had Kilo. The CLI is wired either way,
		// which is the half the old wording denied.
		out.Note = joinNotes(out.Note,
			"no VS Code host has Kilo Code installed, so the extension's settings were not written — the CLI is wired")
	}
	return out
}

func installKilocodeMCP(exe string, uninstall bool) (installResult, error) {
	results, seen, err := installKilocodeMCPParts(exe, uninstall)
	if err != nil {
		return installResult{}, err
	}
	return finishKilocodeResult(seen, results), nil
}

func installKilocode(exe string, uninstall bool) (installResult, error) {
	results, seen, err := installKilocodeMCPParts(exe, uninstall)
	if err != nil {
		return installResult{}, err
	}

	// The skill is a user-level file and this target was asked for by name, so
	// it is written whether or not an editor carries the extension — the CLI is
	// the other half of Kilo and reads the same directory. `--auto` does not
	// come through here unless kilocodeFirstRoot found the store.
	skillRes, err := installKilocodeSkill(uninstall)
	if err != nil {
		return installResult{}, err
	}
	if skillRes.Path != "" {
		results = append(results, skillRes)
	}

	// And the slash command, in the global directory Kilo's workflows doc
	// names. Same file the other markdown-command harnesses get.
	cmdRes, err := installCommandFile("kilocode", exe, uninstall)
	if err != nil {
		return installResult{}, err
	}
	if cmdRes.Path != "" {
		results = append(results, cmdRes)
	}

	return finishKilocodeResult(seen, results), nil
}

// installKilocodeCLI writes the server into Kilo's own CLI config. The
// directory is `<config>/kilo`, the same one its global commands live in, which
// is how `kilo mcp list` finds the entry.
func installKilocodeCLI(exe string, uninstall bool) (installResult, error) {
	return installOpencodeShaped(kilocodeCLIConfigDir(), "kilo", exe, uninstall)
}

// kilocodeCLIConfigDir is the directory Kilo's CLI keeps its config and its
// global commands in.
func kilocodeCLIConfigDir() string {
	return filepath.Join(opencodeConfigHome(), "kilo")
}

// kilocodeCLIConfigPath is the file inside it, in whichever spelling is there.
func kilocodeCLIConfigPath() string {
	plain := filepath.Join(kilocodeCLIConfigDir(), "kilo.json")
	if _, err := os.Stat(plain); err == nil {
		return plain
	}
	return filepath.Join(kilocodeCLIConfigDir(), "kilo.jsonc")
}

// installKilocodeSkill writes the shared manual where Kilo reads it: the
// directory its loader looks in first. The writing itself is the shared
// skill-file installer, which every harness with a skill directory uses.
func installKilocodeSkill(uninstall bool) (installResult, error) {
	return installSkillFile(kilocodeSkillPath(), uninstall)
}

// kilocodeFirstRoot is what says Kilo Code is on this machine: its own
// globalStorage directory, not the editor's, so a VS Code install without the
// extension is not mistaken for a Kilo one.
func kilocodeFirstRoot() string {
	for _, root := range sources.KiloRoots() {
		if _, err := os.Stat(root); err == nil {
			return root
		}
	}
	return filepath.Join(os.DevNull, "kilocode")
}

// installKilocodeAuto is the kilocode target plus a plugin in the CLI's own
// `<config>/kilo/plugins`, which Kilo globs with opencode's loader (#4398).
func installKilocodeAuto(exe string, uninstall bool) (installResult, error) {
	mcp, err := installKilocode(exe, uninstall)
	if err != nil {
		return installResult{}, err
	}
	plugin, err := installOpencodeShapedPlugin(filepath.Join(kilocodeCLIConfigDir(), "plugins"), exe, uninstall, kilocodePluginJS)
	if err != nil {
		return installResult{}, err
	}
	tui, err := installKiloTUI(exe, uninstall)
	if err != nil {
		return installResult{}, err
	}
	return wroteAll(mcp, plugin, tui), nil
}

// kilocodePluginJS is opencode's 1.x plugin whatever opencode is on PATH. Kilo
// CLI 7.8.3 carries the 1.x loader: the 1.x plugin's system transform put the
// digest in front of the model, and the 2.x default export was refused with
// "must default export an object with server()".
func kilocodePluginJS(exe string) string {
	return legacyPluginJSFor("kilocode-auto", exe)
}
