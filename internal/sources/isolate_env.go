package sources

import (
	"os"
	"path/filepath"
	"strings"
)

// isolatedHarnessEnvVars lists non-DEJA third-party harness override variables
// read by internal/sources so callers such as benchmarks can isolate runs from
// host session stores.
var isolatedHarnessEnvVars = []string{
	"AIDER_CHAT_HISTORY_FILE",
	"AMP_SETTINGS_FILE",
	"ANTE_HOME",
	"CLAUDE_CODE_PROJECT_DIR_NAME",
	"CLAUDE_CONFIG_DIR",
	"CLAW_CONFIG_HOME",
	"CLINE_DATA_DIR",
	"CLINE_DIR",
	"CLINE_MCP_SETTINGS_PATH",
	"CLINE_SESSION_DATA_DIR",
	"CODEARTS_HOME",
	"CODEBUDDY_CONFIG_DIR",
	"CODEWHALE_HOME",
	"CODEX_HOME",
	"CONTINUE_GLOBAL_DIR",
	"COPILOT_HOME",
	"CURSOR_CONFIG_DIR",
	"DSH_HOME",
	"FREEHAND_HOME",
	"GEMINI_CLI_HOME",
	"GIGACODE_HOME",
	"GJC_CODING_AGENT_DIR",
	"GOOSE_PATH_ROOT",
	"GROK_HOME",
	"HERMES_HOME",
	"JUNIE_HOME",
	"KIMI_CODE_HOME",
	"MIMOCODE_CONFIG_DIR",
	"MIMOCODE_DB",
	"MIMOCODE_HOME",
	"OMNIGENT_DATA_DIR",
	"OPENCLAW_STATE_DIR",
	"OPENCODE_DB",
	"PI_CODING_AGENT_DIR",
	"PI_CODING_AGENT_SESSION_DIR",
	"PI_DESKTOP_DATA_DIR",
	"PRIME_AGENT_CODING_AGENT_DIR",
	"PRIME_AGENT_CODING_AGENT_SESSION_DIR",
	"PRIME_AGENT_SESSION_DIR",
	"REASONIX_HOME",
	"REASONIX_STATE_HOME",
	"SENPI_CODING_AGENT_DIR",
	"TELEAGENT_HOME",
	"TRAECLI_HOME",
	"TRAE_HOME",
	"WORKBUDDY_CONFIG_DIR",
}

func redirectedBaseEnv(root string) map[string]string {
	return map[string]string{
		"HOME":                  root,
		"USERPROFILE":           root,
		"XDG_CONFIG_HOME":       filepath.Join(root, "config"),
		"XDG_DATA_HOME":         filepath.Join(root, "data"),
		"XDG_STATE_HOME":        filepath.Join(root, "state"),
		"XDG_CACHE_HOME":        filepath.Join(root, "cache"),
		"APPDATA":               filepath.Join(root, "appdata"),
		"LOCALAPPDATA":          filepath.Join(root, "localappdata"),
		"FLATPAK_XDG_DATA_HOME": filepath.Join(root, "flatpak-data"),
	}
}

func hasAnyPrefix(key string, prefixes []string) bool {
	for _, prefix := range prefixes {
		if prefix != "" && strings.HasPrefix(key, prefix) {
			return true
		}
	}
	return false
}

// IsolateEnv redirects home/XDG/app-data roots under root, unsets third-party
// harness override variables and DEJA_* variables (except keys matching
// preservePrefixes or supplied in overrides), applies overrides, and returns a
// function that restores the exact previous environment state.
func IsolateEnv(root string, overrides map[string]string, preservePrefixes ...string) func() {
	type savedEnv struct {
		val    string
		exists bool
	}
	saved := make(map[string]savedEnv)
	record := func(key string) {
		if _, seen := saved[key]; seen {
			return
		}
		v, ok := os.LookupEnv(key)
		saved[key] = savedEnv{val: v, exists: ok}
	}

	for _, entry := range os.Environ() {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || !strings.HasPrefix(key, "DEJA_") {
			continue
		}
		if hasAnyPrefix(key, preservePrefixes) {
			continue
		}
		if _, overridden := overrides[key]; overridden {
			continue
		}
		record(key)
		_ = os.Unsetenv(key)
	}
	for _, key := range isolatedHarnessEnvVars {
		if hasAnyPrefix(key, preservePrefixes) {
			continue
		}
		if _, overridden := overrides[key]; overridden {
			continue
		}
		record(key)
		_ = os.Unsetenv(key)
	}
	for key, val := range redirectedBaseEnv(root) {
		if _, overridden := overrides[key]; overridden {
			continue
		}
		record(key)
		_ = os.Setenv(key, val)
	}
	for key, val := range overrides {
		record(key)
		_ = os.Setenv(key, val)
	}

	return func() {
		for key, prev := range saved {
			if prev.exists {
				_ = os.Setenv(key, prev.val)
			} else {
				_ = os.Unsetenv(key)
			}
		}
	}
}
