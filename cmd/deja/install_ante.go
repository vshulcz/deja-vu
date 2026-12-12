package main

import (
	"path/filepath"

	"github.com/vshulcz/deja-vu/internal/sources"
)

func anteSettingsPath() string {
	return filepath.Join(sources.AnteConfigDir(), "settings.json")
}

func installAnte(exe string, uninstall bool) (installResult, error) {
	mcp, err := wireRegisteredJSONMCP("ante", exe, uninstall)
	if err != nil {
		return installResult{}, err
	}
	anteAgents := filepath.Join(sources.AnteConfigDir(), "AGENTS.md")
	claudeMD := filepath.Join(sources.ClaudeConfigDir(), "CLAUDE.md")
	if (uninstall && fileExists(anteAgents)) || (!uninstall && (fileExists(anteAgents) || !fileExists(claudeMD))) {
		fg, err := installMCPFencedGuidance(anteAgents, 0, nil, uninstall)
		if err != nil {
			return installResult{}, err
		}
		return wroteAll(mcp, fg), nil
	}
	return mcp, nil
}
