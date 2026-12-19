package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestOrientWindowCitations(t *testing.T) {
	hermeticEnv(t)
	now := time.Now().In(time.FixedZone("east", 8*3600))
	for i, age := range []int{1, 2, 3, 96, 1, 4, 5, 97, 98, 99, 100, 101} {
		project, cmd := "/work/widget", "make widget"
		if i == 3 {
			cmd = "make old"
		}
		if i >= 4 && i < 7 {
			project, cmd = "/work/other", "make other"
		}
		id := fmt.Sprintf("sid%d", i)
		root := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), strings.ReplaceAll(project, "/", "-"))
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		stamp := now.Add(-time.Duration(age) * time.Hour).Format(time.RFC3339)
		rows := fmt.Sprintf(`{"type":"user","sessionId":%[1]q,"cwd":%[2]q,"timestamp":%[3]q,"message":{"role":"user","content":"check this project"}}
{"type":"assistant","sessionId":%[1]q,"cwd":%[2]q,"timestamp":%[3]q,"message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash","id":"task","input":{"command":%[4]q}}]}}
{"type":"user","sessionId":%[1]q,"cwd":%[2]q,"timestamp":%[3]q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"task","is_error":true,"content":"Exit code 2\nzsh:1: command not found: shellcheck\nexit status 127"}]}}
`, id, project, stamp, cmd)
		if i >= 7 {
			rows = strings.ReplaceAll(rows, "shellcheck", "oldcompiler")
		}
		if err := os.WriteFile(filepath.Join(root, id+".jsonl"), []byte(rows), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := captureRun(t, "index"); err != nil {
		t.Fatal(err)
	}
	dir := index.DefaultDir()
	var b bytes.Buffer
	if err := runOrient(dir, []string{"--project", "work/widget", "--json", "--since=1d"}, &b); err != nil {
		t.Fatal(err)
	}
	type item struct {
		SessionID string `json:"session_id"`
		Sessions  int    `json:"sessions"`
	}
	var got struct {
		Text     string `json:"text"`
		Work     []item `json:"recent_work"`
		Friction []item `json:"open_friction"`
		Fixes    []item `json:"recent_fixes"`
		Failures []item `json:"failing_commands"`
	}
	if err := json.Unmarshal(b.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Work) != 3 || got.Work[0].SessionID != "sid0" || strings.Contains(b.String(), "sid3") || strings.Contains(b.String(), "sid4") {
		t.Fatalf("wrong window or project: %s", b.String())
	}
	if len(got.Friction) != 1 || got.Friction[0].Sessions != 3 || got.Friction[0].SessionID != "sid0" || !strings.Contains(got.Text, "shellcheck") {
		t.Fatalf("expected three local failures: %s", b.String())
	}
	if got.Fixes == nil || len(got.Failures) != 1 || got.Failures[0].SessionID != "sid0" {
		t.Fatalf("expected a failing command with no fix: %s", b.String())
	}
	text, err := callMCPTool(dir, "deja", json.RawMessage(`{"mode":"orient","project":"work/widget","since":"24h"}`))
	if err != nil || !strings.Contains(text, got.Text) {
		t.Fatalf("MCP disagreement: %q, %v", text, err)
	}
	// Five older failures outrank shellcheck across all time. The window
	// must be applied before taking the first wall.
	b.Reset()
	if err = runOrient(dir, []string{"--project", "work/widget", "--since=24h", "--limit=1"}, &b); err != nil || !strings.Contains(b.String(), "shellcheck") || strings.Contains(b.String(), "oldcompiler") {
		t.Fatalf("limit before window: %q, %v", b.String(), err)
	}
	// The same error hits two projects. At 150m only two widget sessions
	// and one other session remain, so neither qualifies.
	text, err = callMCPTool(dir, "deja", json.RawMessage(`{"mode":"orient","project":"work","since":"24h"}`))
	if err != nil || strings.Count(text, "shellcheck") != 2 || !strings.Contains(text, "sid0") || !strings.Contains(text, "sid4") {
		t.Fatalf("separate project citations: %q, %v", text, err)
	}
	text, err = callMCPTool(dir, "deja", json.RawMessage(`{"mode":"orient","project":"work","since":"150m"}`))
	if err != nil || strings.Contains(text, "shellcheck") {
		t.Fatalf("two sessions must not qualify: %q, %v", text, err)
	}
	// A short window must not imply there is no history for this project.
	b.Reset()
	if err = runOrient(dir, []string{"--project", "work/widget", "--since", "5m"}, &b); err != nil {
		t.Fatal(err)
	}
	text, err = callMCPTool(dir, "deja", json.RawMessage(`{"mode":"orient","project":"work/widget","since":"5m"}`))
	if err != nil || !strings.Contains(text, "requested time window") || strings.TrimSpace(b.String()) != text {
		t.Fatalf("empty window: CLI %q, MCP %q, %v", b.String(), text, err)
	}
	if _, _, err = mcpOrient(dir, "orient", json.RawMessage(`{"since":"-1d"}`)); err == nil {
		t.Fatal("accepted negative window")
	}
}

func TestOrientCitesVerifiedFix(t *testing.T) {
	dir := seedFailThenFix(t)
	var b bytes.Buffer
	if err := runOrient(dir, []string{"--project", "api", "--json"}, &b); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Fixes []struct {
			SessionID string `json:"session_id"`
			Text      string `json:"text"`
		} `json:"recent_fixes"`
	}
	if err := json.Unmarshal(b.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Fixes) != 1 || (got.Fixes[0].SessionID != "s1" && got.Fixes[0].SessionID != "s2") || !strings.Contains(got.Fixes[0].Text, "go generate") {
		t.Fatal(b.String())
	}
}
