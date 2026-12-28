package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestMCPDirectReadsEnforceExcludedHarnessesAndProjects(t *testing.T) {
	tmp := hermeticEnv(t)
	claudeRoot := filepath.Join(tmp, "claude")
	t.Setenv("DEJA_CLAUDE_ROOT", claudeRoot)

	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-alpha", "alpha-1.jsonl"), "alpha-1", []string{
		`{"type":"user","sessionId":"alpha-1","cwd":"/work/alpha","timestamp":"2026-07-10T10:00:00Z","message":{"role":"user","content":"alpha ordinary deployment work"}}`,
	})
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-secret-payroll", "secret-1.jsonl"), "secret-1", []string{
		`{"type":"user","sessionId":"secret-1","cwd":"/secret/payroll","timestamp":"2026-07-10T11:00:00Z","message":{"role":"user","content":"confidential payroll export secret-sentinel"}}`,
	})
	// Share prefix "shared-" between an allowed project and an excluded project
	// so PrefixMatchesIn ambiguity counting does not count the excluded session.
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-alpha", "shared-ok.jsonl"), "shared-ok", []string{
		`{"type":"user","sessionId":"shared-ok","cwd":"/work/alpha","timestamp":"2026-07-10T12:00:00Z","message":{"role":"user","content":"shared prefix allowed session"}}`,
	})
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-secret-payroll", "shared-sec.jsonl"), "shared-sec", []string{
		`{"type":"user","sessionId":"shared-sec","cwd":"/secret/payroll","timestamp":"2026-07-10T11:30:00Z","message":{"role":"user","content":"shared prefix excluded payroll session"}}`,
	})

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	t.Run("DEJA_EXCLUDE_PROJECTS blocks context, resources, and show", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "payroll")

		// 1. contextByIDIn (MCP context mode by session ID)
		if text, _, ok := contextByIDIn(dir, "secret-1", "", "claude"); ok || strings.Contains(text, "secret-sentinel") {
			t.Errorf("contextByIDIn leaked excluded project (ok=%v): %q", ok, text)
		}

		// 2. mcpResourceRead (MCP resources/read)
		if _, code, msg := mcpResourceRead(dir, "deja://session/claude:secret-1"); code == 0 {
			t.Errorf("mcpResourceRead served excluded project session (msg=%q)", msg)
		}

		// 3. mcpResourcesList (MCP resources/list)
		res, code, msg := mcpResourcesList(dir)
		if code != 0 {
			t.Fatalf("mcpResourcesList: code=%d msg=%q", code, msg)
		}
		resMap, ok := res.(map[string]any)
		if !ok {
			t.Fatalf("unexpected resources payload: %#v", res)
		}
		items, ok := resMap["resources"].([]map[string]any)
		if !ok {
			t.Fatalf("missing resources slice: %#v", res)
		}
		for _, it := range items {
			uri, _ := it["uri"].(string)
			if strings.Contains(uri, "secret-1") || strings.Contains(uri, "shared-sec") {
				t.Errorf("mcpResourcesList advertised excluded project session: %#v", it)
			}
		}

		// 4. mcpResourceRead ambiguity count excludes excluded-project sibling.
		sharedText := mcpResourceReadText(t, dir, "deja://session/claude:shared-")
		if strings.Contains(sharedText, "sessions match") {
			t.Errorf("mcpResourceRead ambiguity count included excluded project session:\n%s", sharedText)
		}

		// 5. mcpShowTool (MCP show mode)
		var served int
		if out, err := mcpShowTool(dir, json.RawMessage(`{"harness":"claude","session":"secret-1"}`), &served); err == nil || served != 0 || strings.Contains(out, "secret-sentinel") {
			t.Errorf("mcpShowTool leaked excluded project (served=%d err=%v): %q", served, err, out)
		}

		// Control: non-excluded project stays readable across all surfaces.
		if text, _, ok := contextByIDIn(dir, "alpha-1", "", "claude"); !ok || !strings.Contains(text, "alpha ordinary") {
			t.Errorf("contextByIDIn dropped allowed project (ok=%v): %q", ok, text)
		}
		if out, err := mcpShowTool(dir, json.RawMessage(`{"harness":"claude","session":"alpha-1"}`), &served); err != nil || served != 1 || !strings.Contains(out, "alpha ordinary") {
			t.Errorf("mcpShowTool dropped allowed project (served=%d err=%v): %q", served, err, out)
		}
	})
}
