package main

import (
	"path/filepath"
	"runtime"

	"github.com/vshulcz/deja-vu/internal/sources"
)

// Qoder CLI takes MCP servers and hooks the way Claude Code does, in
// ~/.qoder/settings.json (docs/registry/qoder.md): servers under
// "mcpServers", hooks under "hooks" as {Event:[{matcher, hooks:[{type,
// command, timeout}]}]}. The directory follows no environment override, so
// neither does the wiring; DEJA_QODER_ROOT only relocates session reads.

func qoderSettingsPath() string {
	return filepath.Join(sources.QoderConfigDir(), "settings.json")
}

// qoderHookWiring is the events deja installs into Qoder: those the registry
// page verified the CLI to have. PreToolUse is left out, as is anything that
// needs SessionEnd or a failure event: what Qoder does with their output is
// not checked. Stop is the nearest thing to an end of session.
var qoderHookWiring = []struct{ Event, Sub, Matcher string }{
	{"SessionStart", "hook-context", ""},
	{"UserPromptSubmit", "hook-prompt", ""},
	{"PostToolUse", "hook-tool-after", "Bash"},
	{"PreCompact", "hook-precompact", ""},
	{"Stop", "hook-session-end", ""},
}

// qoderHookTimeout is in seconds, as in the Claude settings the CLI migrates.
const qoderHookTimeout = 60

func installQoderHooksIn(path, exe string, uninstall bool) (installResult, error) {
	exe = hookExeFor(exe, uninstall)
	var res installResult
	for i, h := range qoderHookWiring {
		r, err := installSettingsHookCmd(path, h.Event, h.Matcher, qoderHookTimeout, hookCommandQuoteFor(runtime.GOOS, exe)+" "+h.Sub, uninstall)
		if err != nil {
			return installResult{}, err
		}
		if i == 0 || (res.Action == "unchanged" && r.Action != "unchanged") {
			res = r
		}
	}
	return res, nil
}

// installQoderAuto writes the hooks first: a settings file deja refuses should
// leave nothing half-wired (#2745). The MCP entry shares the file.
func installQoderAuto(exe string, uninstall bool) (installResult, error) {
	hooks, err := installQoderHooksIn(qoderSettingsPath(), exe, uninstall)
	if err != nil {
		return installResult{}, err
	}
	mcp, err := wireRegisteredJSONMCP("qoder", exe, uninstall)
	if err != nil {
		return installResult{}, err
	}
	return wroteAll(hooks, mcp), nil
}
