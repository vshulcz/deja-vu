package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDoctorReportsRecentIndexRunsInTextAndJSON(t *testing.T) {
	tmp := hermeticEnv(t)
	claudeDir := filepath.Join(tmp, "claude", "project")
	if err := os.MkdirAll(claudeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(tmp, "claude"))
	// Clear TestMain's warmup guard so `index --quiet` runs as a foreground CLI pass.
	t.Setenv("DEJA_WARMUP_SENTINEL", "")
	line := `{"type":"user","sessionId":"s1","timestamp":"2026-01-01T00:01:00Z","message":{"role":"user","content":"heron lantern"}}` + "\n"
	if err := os.WriteFile(filepath.Join(claudeDir, "s.jsonl"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}

	// Before any index build, index_runs is omitted from doctor --json.
	beforeJSON, err := captureRun(t, "doctor", "--json")
	if err != nil {
		t.Fatalf("doctor --json before index: %v\n%s", err, beforeJSON)
	}
	var before map[string]any
	err = json.Unmarshal([]byte(beforeJSON), &before)
	if err != nil {
		t.Fatalf("unmarshal before doctor --json: %v", err)
	}
	if _, ok := before["index_runs"]; ok {
		t.Fatalf("expected index_runs omitted before any pass, got %v", before["index_runs"])
	}

	out, runErr := captureRun(t, "index", "--quiet")
	if runErr != nil {
		t.Fatalf("index --quiet: %v\n%s", runErr, out)
	}

	textOut, err := captureRun(t, "doctor")
	if err != nil {
		t.Fatalf("doctor: %v\n%s", err, textOut)
	}
	if !strings.Contains(textOut, "  passes   last ") || !strings.Contains(textOut, "bucket") || !strings.Contains(textOut, "sync") {
		t.Fatalf("doctor text missing passes telemetry line:\n%s", textOut)
	}

	jsonOut, err := captureRun(t, "doctor", "--json")
	if err != nil {
		t.Fatalf("doctor --json: %v\n%s", err, jsonOut)
	}
	var rep doctorReport
	err = json.Unmarshal([]byte(jsonOut), &rep)
	if err != nil {
		t.Fatalf("unmarshal doctor --json: %v", err)
	}
	if len(rep.IndexRuns) == 0 {
		t.Fatalf("doctor --json returned empty index_runs")
	}
	last := rep.IndexRuns[len(rep.IndexRuns)-1]
	if last.Mode != "rebuild" || last.Trigger != "cli:index" || last.Buckets <= 0 || last.Syncs <= 0 {
		t.Fatalf("unexpected last index_run: %+v", last)
	}
}
