package main

import (
	"path/filepath"

	"github.com/vshulcz/deja-vu/internal/sources"
)

func freeHandConfigPath() string {
	return filepath.Join(sources.FreeHandHome(), "config.json")
}

func freeHandAgentsPath() string {
	return filepath.Join(sources.FreeHandHome(), "AGENTS.md")
}

func freeHandSkillPath() string {
	return filepath.Join(sources.FreeHandHome(), "skills", "deja-history", "SKILL.md")
}

var freeHandHookEvents = []struct {
	event string
	cmd   string
}{
	{"on_session_start", "hook-context"},
	{"pre_bash", "hook-tool"},
	{"post_bash", "hook-tool-after"},
	{"post_turn", "hook-session-end"},
}

func installFreeHandAgents(path string, uninstall bool) (installResult, error) {
	return installMCPFencedGuidance(path, 0, nil, uninstall)
}

func installFreeHand(exe string, uninstall bool) (installResult, error) {
	mcpRes, err := wireRegisteredJSONMCP("freehand", exe, uninstall)
	if err != nil {
		return installResult{}, err
	}
	skillRes, err := installSkillFile(freeHandSkillPath(), uninstall)
	if err != nil {
		return installResult{}, err
	}
	agentsRes, err := installFreeHandAgents(freeHandAgentsPath(), uninstall)
	if err != nil {
		return installResult{}, err
	}
	return wroteAll(mcpRes, skillRes, agentsRes), nil
}

func installFreeHandAuto(exe string, uninstall bool) (installResult, error) {
	baseRes, err := installFreeHand(exe, uninstall)
	if err != nil {
		return installResult{}, err
	}
	hookExe := hookExeFor(exe, uninstall)
	cfgPath := freeHandConfigPath()
	results := []installResult{baseRes}
	for _, h := range freeHandHookEvents {
		res, err := installSettingsHookCmd(cfgPath, h.event, "", 30, hookRun(hookExe, h.cmd), uninstall)
		if err != nil {
			return installResult{}, err
		}
		results = append(results, res)
	}
	return wroteAll(results...), nil
}
