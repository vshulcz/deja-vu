package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func TestPersonalNoteDecisionForFileRedactsSecretsAndSkipsTombstones(t *testing.T) {
	tmp := hermeticEnv(t)
	clearPersonalNotesMemo()
	t.Cleanup(clearPersonalNotesMemo)

	project := "work/alpha"
	dayKeep := time.Date(2026, 7, 15, 10, 0, 0, 0, time.UTC)
	dayForget := time.Date(2026, 7, 14, 10, 0, 0, 0, time.UTC)

	if err := sources.AppendNoteTagged(project, "connection_drain.go connects via "+fakeDSN, nil, dayKeep); err != nil {
		t.Fatal(err)
	}
	if err := sources.AppendNoteTagged(project, "connection_drain.go forgotten sentinel-hook-forget", nil, dayForget); err != nil {
		t.Fatal(err)
	}

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	forgetSel := "deja:deja-" + dayForget.Local().Format("2006-01-02")
	if res, err := index.Forget(dir, index.ForgetOptions{Session: forgetSel}); err != nil || res.Sessions != 1 {
		t.Fatalf("Forget(%q) = %+v, err=%v; want 1", forgetSel, res, err)
	}

	projs := func() []string { return []string{project} }
	got := personalNoteDecisionForFile("/work/alpha/internal/pool/connection_drain.go", nil, projs, policy.Load())
	if got == "" {
		t.Fatal("expected standing decision for non-forgotten note, got empty")
	}
	if strings.Contains(got, fakePass) {
		t.Errorf("file hook leaked unredacted credential: %q", got)
	}
	if !strings.Contains(got, "[redacted:url-credentials]") {
		t.Errorf("file hook missing redaction marker: %q", got)
	}
	if strings.Contains(got, "sentinel-hook-forget") {
		t.Errorf("file hook resurrected forgotten note: %q", got)
	}

	// Client project scope in policy.json must also gate direct personal notes.
	polPath := filepath.Join(tmp, "policy.json")
	t.Setenv("DEJA_POLICY_FILE", polPath)
	polJSON := `{
		"clients": {
			"client-beta": {"read": true, "write": false, "projects": ["work/beta"]}
		}
	}`
	if err := os.WriteFile(polPath, []byte(polJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	pol := policy.Load()
	sess := newMCPClientSession("hook-file-client-scope")
	sess.setClientName("client-beta")
	withMCPClientSession(sess, func() {
		if denied := personalNoteDecisionForFile("/work/alpha/internal/pool/connection_drain.go", nil, projs, pol); denied != "" {
			t.Errorf("client-scoped policy leaked personal note: %q", denied)
		}
	})
}

func TestPlanLocalDecisionFindingsRedactsSecretsSkipsTombstonesAndEnforcesClientPolicy(t *testing.T) {
	tmp := hermeticEnv(t)
	project := "work/billingapp"
	dayKeep := time.Date(2026, 7, 15, 10, 0, 0, 0, time.UTC)
	dayForget := time.Date(2026, 7, 14, 10, 0, 0, 0, time.UTC)

	if err := sources.AppendNoteTagged(project, "pgxpool connection pool uses "+fakeDSN, nil, dayKeep); err != nil {
		t.Fatal(err)
	}
	if err := sources.AppendNoteTagged(project, "redis eviction policy sentinel-plan-forget", nil, dayForget); err != nil {
		t.Fatal(err)
	}

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	forgetSel := "deja:deja-" + dayForget.Local().Format("2006-01-02")
	if res, err := index.Forget(dir, index.ForgetOptions{Session: forgetSel}); err != nil || res.Sessions != 1 {
		t.Fatalf("Forget(%q) = %+v, err=%v; want 1", forgetSel, res, err)
	}

	steps := []string{
		"1. Configure pgxpool connection pool settings",
		"2. Adjust redis eviction policy settings",
	}
	findings := planLocalDecisionFindings(steps, policy.Policy{}, []string{project}, "viewer-1", nil, map[string]bool{})
	if len(findings) != 1 {
		t.Fatalf("got %d findings (%+v), want 1 non-forgotten finding", len(findings), findings)
	}
	line := findings[0].line
	if strings.Contains(line, fakePass) {
		t.Errorf("plan hook leaked unredacted credential: %q", line)
	}
	if !strings.Contains(line, "[redacted:url-credentials]") {
		t.Errorf("plan hook missing redaction marker: %q", line)
	}
	if strings.Contains(line, "sentinel-plan-forget") {
		t.Errorf("plan hook resurrected forgotten note: %q", line)
	}

	// Client project scope in policy.json must suppress out-of-scope plan notes.
	polPath := filepath.Join(tmp, "policy.json")
	t.Setenv("DEJA_POLICY_FILE", polPath)
	polJSON := `{
		"clients": {
			"client-beta": {"read": true, "write": false, "projects": ["work/beta"]}
		}
	}`
	if err := os.WriteFile(polPath, []byte(polJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	pol := policy.Load()
	sess := newMCPClientSession("hook-plan-client-scope")
	sess.setClientName("client-beta")
	withMCPClientSession(sess, func() {
		if denied := planLocalDecisionFindings(steps, pol, []string{project}, "viewer-2", nil, map[string]bool{}); len(denied) != 0 {
			t.Errorf("client-scoped policy leaked plan notes: %+v", denied)
		}
	})
}

func TestFileHookLineHonorsExcludedHarnessesAndIgnoredPolicy(t *testing.T) {
	tmp := hermeticEnv(t)
	indexDir := filepath.Join(tmp, "index.db")
	t.Setenv("DEJA_INDEX_DIR", indexDir)

	proj := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-work-app")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"fh1", "fh2"} {
		ts := time.Date(2026, 9, 10+i, 10, 0, 0, 0, time.UTC).Format(time.RFC3339)
		lines := []string{
			`{"type":"user","sessionId":"` + id + `","cwd":"/work/app","timestamp":"` + ts + `","message":{"role":"user","content":"update internal/billing/invoice.go"}}`,
			`{"type":"assistant","sessionId":"` + id + `","cwd":"/work/app","timestamp":"` + ts + `","message":{"role":"assistant","content":[{"type":"tool_use","id":"e1","name":"Edit","input":{"file_path":"/work/app/internal/billing/invoice.go","old_string":"a","new_string":"b"}}]}}`,
			`{"type":"assistant","sessionId":"` + id + `","cwd":"/work/app","timestamp":"` + ts + `","message":{"role":"assistant","content":"Decided: invoice.go keeps tax rounding deterministic."}}`,
		}
		if err := os.WriteFile(filepath.Join(proj, id+".jsonl"), []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := index.Ensure(indexDir, "", false, nil); err != nil {
		t.Fatal(err)
	}

	target := "/work/app/internal/billing/invoice.go"
	if baseline := fileHookLineOutside(indexDir, "/work/app", target, nil); !strings.Contains(baseline, "invoice.go") {
		t.Fatalf("expected baseline file hook line before exclusion, got %q", baseline)
	}

	// Harness exclusion must suppress sessions already in the index.
	t.Run("excluded harness", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_HARNESSES", "claude")
		if got := fileHookLineOutside(indexDir, "/work/app", target, nil); got != "" {
			t.Errorf("file hook leaked excluded harness sessions: %q", got)
		}
	})

	// Policy ignore rules must suppress sessions already in the index.
	t.Run("ignored project", func(t *testing.T) {
		polPath := filepath.Join(tmp, "ignore-policy.json")
		t.Setenv("DEJA_POLICY_FILE", polPath)
		if err := os.WriteFile(polPath, []byte(`{"ignore":["work/app"]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := fileHookLineOutside(indexDir, "/work/app", target, nil); got != "" {
			t.Errorf("file hook leaked ignored project sessions: %q", got)
		}
	})
}
