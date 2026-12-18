package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFreeHandInstallAutoAndUninstall(t *testing.T) {
	hermeticEnv(t)
	fhHome := filepath.Join(t.TempDir(), ".freehand")
	t.Setenv("FREEHAND_HOME", fhHome)

	if err := os.MkdirAll(filepath.Join(fhHome, "sessions", "s1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fhHome, "sessions", "s1", "transcript.json"), []byte(`[{"role":"user","content":"hello"}]`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfgPath := freeHandConfigPath()
	if err := os.WriteFile(cfgPath, []byte("{\n  \"model\": \"gpt-5\",\n  \"mcp_servers\": {\n    \"other\": {\"command\": \"other-mcp\"}\n  }\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	agentsPath := freeHandAgentsPath()
	if err := os.WriteFile(agentsPath, []byte("# My FreeHand Rules\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	const exe = "/opt/deja/bin/deja"
	res, err := installFreeHandAuto(exe, false)
	if err != nil {
		t.Fatalf("installFreeHandAuto: %v", err)
	}
	if res.Action == "" {
		t.Fatal("expected non-empty Action")
	}

	b, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Model      string                    `json:"model"`
		MCPServers map[string]map[string]any `json:"mcp_servers"`
		Hooks      map[string]any            `json:"hooks"`
	}
	if uerr := json.Unmarshal(b, &cfg); uerr != nil {
		t.Fatal(uerr)
	}
	if cfg.Model != "gpt-5" {
		t.Fatalf("existing model lost: %q", cfg.Model)
	}
	if _, ok := cfg.MCPServers["other"]; !ok {
		t.Fatalf("existing mcp_servers.other clobbered: %s", b)
	}
	if _, ok := cfg.MCPServers["deja"]; !ok {
		t.Fatalf("missing mcp_servers.deja: %s", b)
	}
	for _, ev := range []string{"on_session_start", "pre_bash", "post_bash", "post_turn"} {
		if _, ok := cfg.Hooks[ev]; !ok {
			t.Fatalf("missing hook %q in %s", ev, b)
		}
	}

	if _, serr := os.Stat(freeHandSkillPath()); serr != nil {
		t.Fatalf("missing skill file %s: %v", freeHandSkillPath(), serr)
	}
	ab, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ab), "# My FreeHand Rules") || !strings.Contains(string(ab), guidanceStart) {
		t.Fatalf("AGENTS.md missing user rules or deja guidance block:\n%s", ab)
	}

	// Idempotent second install.
	res2, err := installFreeHandAuto(exe, false)
	if err != nil {
		t.Fatalf("second installFreeHandAuto: %v", err)
	}
	if res2.Action != "unchanged" {
		t.Fatalf("second install Action = %q, want unchanged", res2.Action)
	}

	// deja doctor --sources detects freehand.
	srcOut, err := captureRun(t, "doctor", "--sources")
	if err != nil {
		t.Fatalf("deja doctor --sources: %v", err)
	}
	if !strings.Contains(srcOut, "freehand") {
		t.Fatalf("deja doctor --sources output missing freehand:\n%s", srcOut)
	}

	// Uninstall removes deja MCP, hooks, skill, and guidance block while preserving user config/rules.
	if _, uerr := installFreeHandAuto(exe, true); uerr != nil {
		t.Fatalf("uninstall installFreeHandAuto: %v", uerr)
	}
	bAfter, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(bAfter), "deja") {
		t.Fatalf("config.json still contains deja after uninstall:\n%s", bAfter)
	}
	if !strings.Contains(string(bAfter), `"other"`) || !strings.Contains(string(bAfter), `"gpt-5"`) {
		t.Fatalf("uninstall clobbered existing config.json entries:\n%s", bAfter)
	}
	abAfter, err := os.ReadFile(agentsPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(abAfter), guidanceStart) || !strings.Contains(string(abAfter), "# My FreeHand Rules") {
		t.Fatalf("AGENTS.md after uninstall = %q", abAfter)
	}

	// Uninstalling AGENTS.md created solely by deja removes the empty file;
	// uninstalling when absent is a no-op; malformed config.json surfaces an error.
	soloAgents := filepath.Join(t.TempDir(), "AGENTS.md")
	if r, rerr := installFreeHandAgents(soloAgents, true); rerr != nil || r.Action != "unchanged" {
		t.Fatalf("absent AGENTS.md uninstall = (%+v, %v)", r, rerr)
	}
	if r, rerr := installFreeHandAgents(soloAgents, false); rerr != nil || r.Action != "created" {
		t.Fatalf("solo AGENTS.md install = (%+v, %v)", r, rerr)
	}
	if r, rerr := installFreeHandAgents(soloAgents, true); rerr != nil || r.Action != "removed" {
		t.Fatalf("solo AGENTS.md uninstall = (%+v, %v)", r, rerr)
	}
	if _, serr := os.Stat(soloAgents); !os.IsNotExist(serr) {
		t.Fatalf("expected solo AGENTS.md removed, got err=%v", serr)
	}

	if werr := os.WriteFile(cfgPath, []byte("{broken"), 0o600); werr != nil {
		t.Fatal(werr)
	}
	if _, cerr := installFreeHandAuto(exe, false); cerr == nil {
		t.Fatal("expected error from installFreeHandAuto on malformed config.json")
	}
}
