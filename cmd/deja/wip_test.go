package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
)

func TestWIPRejectsInvalidArguments(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"flag typo", []string{"--jsno"}, `wip: unknown flag "--jsno" — did you mean --json?`},
		{"flag typo with value", []string{"--jsno=synthetic-option-value"}, `wip: unknown flag "--jsno=synthetic-option-value" — did you mean --json?`},
		{"unrelated flag with value", []string{"--unrecognized=synthetic-option-value"}, "wip: unknown flag \"--unrecognized=synthetic-option-value\" — `deja wip --help` lists its flags"},
		{"positional argument", []string{"--json", "synthetic-positional-value"}, `wip takes no positional arguments — got "synthetic-positional-value"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := runWIP(t.TempDir(), tc.args, io.Discard)
			if err == nil || err.Error() != tc.want {
				t.Errorf("runWIP(%q) error = %v, want %q", tc.args, err, tc.want)
			}
		})
	}
}

func TestWipForLazyLoadMatchesFullScanAndSkipsNonHandover(t *testing.T) {
	tmp := hermeticEnv(t)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	policyPath := filepath.Join(tmp, "policy.json")
	t.Setenv("DEJA_POLICY_FILE", policyPath)

	demoDir := filepath.Join(claudeRoot, "-Users-alex-demo")
	subDir := filepath.Join(demoDir, "subagents")
	probeOnlyDir := filepath.Join(claudeRoot, "-Users-alex-probeonly")
	for _, d := range []string{demoDir, subDir, probeOnlyDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	now := time.Now().UTC().Truncate(time.Second)
	tRich := now.Add(-15 * time.Minute).Format(time.RFC3339)
	tRichCmd := now.Add(-14 * time.Minute).Format(time.RFC3339)
	tRichDec := now.Add(-13 * time.Minute).Format(time.RFC3339)
	tProbe := now.Add(-5 * time.Minute).Format(time.RFC3339)
	tSub := now.Add(-2 * time.Minute).Format(time.RFC3339)
	tIgn := now.Add(-1 * time.Minute).Format(time.RFC3339)

	// (a) Rich 2+-fact session (oldest in demo, must still win over newer probe/subagent).
	richLines := fmt.Sprintf(
		`{"type":"user","sessionId":"rich-1","cwd":"/Users/alex/demo","timestamp":%q,"message":{"role":"user","content":"fix the retry backoff cap in scheduler.go"}}`+"\n"+
			`{"type":"assistant","sessionId":"rich-1","cwd":"/Users/alex/demo","timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":"e1","name":"Edit","input":{"file_path":"/Users/alex/demo/scheduler.go","old_string":"maxDelay = 5","new_string":"maxDelay = 30"}},{"type":"tool_use","id":"b1","name":"Bash","input":{"command":"go test ./scheduler"}}]}}`+"\n"+
			`{"type":"user","sessionId":"rich-1","cwd":"/Users/alex/demo","timestamp":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"b1","content":[{"type":"text","text":"ok scheduler 0.02s"}]}]}}`+"\n"+
			`{"type":"assistant","sessionId":"rich-1","cwd":"/Users/alex/demo","timestamp":%q,"message":{"role":"assistant","content":"Switched to capping retry backoff at 30s in scheduler.go and verified go test passed."}}`+"\n",
		tRich, tRichCmd, tRichCmd, tRichDec,
	)
	if err := os.WriteFile(filepath.Join(demoDir, "rich-1.jsonl"), []byte(richLines), 0o644); err != nil {
		t.Fatal(err)
	}

	// (b) Newer 1-fact probe (no decision/edit/command -> skipped when rich-1 exists).
	probeLines := fmt.Sprintf(
		`{"type":"user","sessionId":"probe-1","cwd":"/Users/alex/demo","timestamp":%q,"message":{"role":"user","content":"check the router configuration in main.go"}}`+"\n",
		tProbe,
	)
	if err := os.WriteFile(filepath.Join(demoDir, "probe-1.jsonl"), []byte(probeLines), 0o644); err != nil {
		t.Fatal(err)
	}

	// (c) Newest spawned/subagent session (must be skipped at manifest level before reading records).
	subLines := fmt.Sprintf(
		`{"type":"user","isSidechain":true,"sessionId":"subagent-1","cwd":"/Users/alex/demo","timestamp":%q,"message":{"role":"user","content":"investigate background worker logs in scheduler.go"}}`+"\n"+
			`{"type":"assistant","isSidechain":true,"sessionId":"subagent-1","cwd":"/Users/alex/demo","timestamp":%q,"message":{"role":"assistant","content":"Decision: sidechain subagent checked worker logs cleanly."}}`+"\n",
		tSub, tSub,
	)
	if err := os.WriteFile(filepath.Join(subDir, "agent-1.jsonl"), []byte(subLines), 0o644); err != nil {
		t.Fatal(err)
	}

	// (d) Policy-ignored session inside an ignored directory.
	ignoredDir := filepath.Join(claudeRoot, "-Users-alex-demo-ignored")
	if err := os.MkdirAll(ignoredDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ignLines := fmt.Sprintf(
		`{"type":"user","sessionId":"ignored-1","cwd":"/Users/alex/demo","timestamp":%q,"message":{"role":"user","content":"ignored scratch job running on demo"}}`+"\n"+
			`{"type":"assistant","sessionId":"ignored-1","cwd":"/Users/alex/demo","timestamp":%q,"message":{"role":"assistant","content":"Decision: scratch job finished cleanly."}}`+"\n",
		tIgn, tIgn,
	)
	if err := os.WriteFile(filepath.Join(ignoredDir, "ignored-1.jsonl"), []byte(ignLines), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(policyPath, []byte(`{"ignore":["*-Users-alex-demo-ignored*"]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// (e) Separate project with only a 1-fact probe (verifies 1-fact fallback).
	probeOnlyLines := fmt.Sprintf(
		`{"type":"user","sessionId":"probe-only-1","cwd":"/Users/alex/probeonly","timestamp":%q,"message":{"role":"user","content":"check the router configuration in probeonly"}}`+"\n",
		tProbe,
	)
	if err := os.WriteFile(filepath.Join(probeOnlyDir, "probe-only-1.jsonl"), []byte(probeOnlyLines), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	t.Setenv("CLAUDE_PROJECT_DIR", "/Users/alex/demo")
	res, err := wipSessionFor(dir, "", "", policy.ActivationSearch)
	if err != nil {
		t.Fatalf("wipSessionFor demo: %v", err)
	}
	if !res.Found || res.Session.ID != "rich-1" {
		t.Fatalf("wipSessionFor selected (%v, %q), want rich-1", res.Found, res.Session.ID)
	}
	if res.Resume.Asked == "" || res.Resume.Decision == "" || res.Resume.Command == "" || len(res.Resume.Files) == 0 {
		t.Fatalf("expected all 4 resume facts from LoadSessionsByMetas, got %+v", res.Resume)
	}

	// Verify RecentProjectMetasUnder(time.Time{}) + LoadSessionsByMetas skips ignored/subagents and loads all roles.
	metas, err := index.RecentProjectMetasUnder(dir, digest.ProjectNameCandidates("/Users/alex/demo"), "/Users/alex/demo", time.Time{}, wipScan)
	if err != nil {
		t.Fatalf("RecentProjectMetasUnder: %v", err)
	}
	var richMeta []index.SessionMeta
	for _, m := range metas {
		if m.ID == "ignored-1" {
			t.Fatalf("RecentProjectMetasUnder leaked ignored session: %+v", m)
		}
		if m.ID == "rich-1" {
			richMeta = append(richMeta, m)
		}
	}
	if len(richMeta) != 1 {
		t.Fatalf("missing rich-1 meta in %+v", metas)
	}
	loaded, err := index.LoadSessionsByMetas(dir, richMeta)
	if err != nil || len(loaded) != 1 || len(loaded[0].Messages) == 0 {
		t.Fatalf("LoadSessionsByMetas(rich-1) = (%d, %v), want 1 non-empty session", len(loaded), err)
	}

	// Verify fallback to 1-fact session when no 2+-fact session exists.
	t.Setenv("CLAUDE_PROJECT_DIR", "/Users/alex/probeonly")
	fbRes, err := wipSessionFor(dir, "", "", policy.ActivationSearch)
	if err != nil {
		t.Fatalf("wipSessionFor probeonly: %v", err)
	}
	if !fbRes.Found || fbRes.Session.ID != "probe-only-1" {
		t.Fatalf("expected 1-fact fallback probe-only-1, got (%v, %q)", fbRes.Found, fbRes.Session.ID)
	}

	// Verify policy Hidden count parity without loading session bodies.
	if writeErr := os.WriteFile(policyPath, []byte(`{"activations":{"search":{"*":false}}}`), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	t.Setenv("CLAUDE_PROJECT_DIR", "/Users/alex/demo")
	hiddenRes, err := wipSessionFor(dir, "", "", policy.ActivationSearch)
	if err != nil {
		t.Fatalf("wipSessionFor denied policy: %v", err)
	}
	if hiddenRes.Found || hiddenRes.Hidden < 2 {
		t.Fatalf("expected Found=false and Hidden>=2 under deny policy, got %+v", hiddenRes)
	}
}

func TestWipForLargeSessionUsesTailAndBackfillsAsked(t *testing.T) {
	hermeticEnv(t)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	projDir := "/Users/alex/marathon"
	sessDir := filepath.Join(claudeRoot, "-Users-alex-marathon")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatal(err)
	}

	t0 := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	var b strings.Builder
	fmt.Fprintf(&b, `{"type":"user","sessionId":"marathon-1","cwd":%q,"timestamp":%q,"message":{"role":"user","content":"stabilize the background worker pool in worker.go"}}`+"\n", projDir, t0.Format(time.RFC3339))

	// Emit 300 command + tool_result turns (> 600 indexed non-user records) before trailing facts.
	for i := range 300 {
		ts := t0.Add(time.Duration(i+1) * time.Second).Format(time.RFC3339)
		id := fmt.Sprintf("cmd-%d", i)
		fmt.Fprintf(&b, `{"type":"assistant","sessionId":"marathon-1","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":%q,"name":"Bash","input":{"command":"echo step %d"}}]}}`+"\n", projDir, ts, id, i)
		fmt.Fprintf(&b, `{"type":"user","sessionId":"marathon-1","cwd":%q,"timestamp":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"content":[{"type":"text","text":"step %d ok"}]}]}}`+"\n", projDir, ts, id, i)
	}

	// Trailing 5 edited files, final test command, substantive decision, and final short ack ("ok").
	tTail := t0.Add(10 * time.Minute)
	editPaths := []string{
		"/Users/alex/marathon/a.go",
		"/Users/alex/marathon/b.go",
		"/Users/alex/marathon/c.go",
		"/Users/alex/marathon/d.go",
		"/Users/alex/marathon/e.go",
	}
	for i, ep := range editPaths {
		ts := tTail.Add(time.Duration(i) * time.Second).Format(time.RFC3339)
		fmt.Fprintf(&b, `{"type":"assistant","sessionId":"marathon-1","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":"ed-%d","name":"Edit","input":{"file_path":%q,"old_string":"old","new_string":"new"}}]}}`+"\n", projDir, ts, i, ep)
	}
	tCmd := tTail.Add(10 * time.Second).Format(time.RFC3339)
	fmt.Fprintf(&b, `{"type":"assistant","sessionId":"marathon-1","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":"final-cmd","name":"Bash","input":{"command":"go test ./worker"}}]}}`+"\n", projDir, tCmd)
	fmt.Fprintf(&b, `{"type":"user","sessionId":"marathon-1","cwd":%q,"timestamp":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"final-cmd","content":[{"type":"text","text":"ok worker 0.03s"}]}]}}`+"\n", projDir, tCmd)
	tDec := tTail.Add(20 * time.Second).Format(time.RFC3339)
	fmt.Fprintf(&b, `{"type":"assistant","sessionId":"marathon-1","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":"Decided to cap worker pool concurrency at 4 in worker.go and verified go test passed."}}`+"\n", projDir, tDec)
	tAck := tTail.Add(30 * time.Second).Format(time.RFC3339)
	fmt.Fprintf(&b, `{"type":"user","sessionId":"marathon-1","cwd":%q,"timestamp":%q,"message":{"role":"user","content":"ok"}}`+"\n", projDir, tAck)

	if err := os.WriteFile(filepath.Join(sessDir, "marathon-1.jsonl"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	t.Setenv("CLAUDE_PROJECT_DIR", projDir)
	got, err := wipSessionFor(dir, "", "", policy.ActivationSearch)
	if err != nil {
		t.Fatalf("wipSessionFor: %v", err)
	}
	if !got.Found || got.Session.ID != "marathon-1" {
		t.Fatalf("wipSessionFor = (%v, %q), want marathon-1", got.Found, got.Session.ID)
	}

	metas, err := index.RecentProjectMetasUnder(dir, digest.ProjectNameCandidates(projDir), projDir, time.Time{}, wipScan)
	if err != nil || len(metas) == 0 {
		t.Fatalf("RecentProjectMetasUnder: metas=%d err=%v", len(metas), err)
	}
	full, err := index.LoadSessionsByMetas(dir, metas[:1])
	if err != nil || len(full) != 1 {
		t.Fatalf("LoadSessionsByMetas: len=%d err=%v", len(full), err)
	}
	want := digest.ResumeFrom(full[0], index.LooksLikeError)

	if got.Resume.Asked != want.Asked || got.Resume.Asked == "" {
		t.Fatalf("Asked mismatch: got %q, want %q", got.Resume.Asked, want.Asked)
	}
	if got.Resume.Decision != want.Decision || got.Resume.Decision == "" {
		t.Fatalf("Decision mismatch: got %q, want %q", got.Resume.Decision, want.Decision)
	}
	if got.Resume.Command != want.Command || got.Resume.Failed != want.Failed {
		t.Fatalf("Command mismatch: got (%q, %v), want (%q, %v)", got.Resume.Command, got.Resume.Failed, want.Command, want.Failed)
	}
	if !slices.Equal(got.Resume.Files, want.Files) || len(want.Files) != 5 {
		t.Fatalf("Files mismatch: got %v, want %v (5 files)", got.Resume.Files, want.Files)
	}
}

func TestWipBackfillAskedExpandedTailAndFilters(t *testing.T) {
	tmp := hermeticEnv(t)
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	policyPath := filepath.Join(tmp, "policy.json")
	t.Setenv("DEJA_POLICY_FILE", policyPath)

	backfillProj := "/Users/alex/backfillproj"
	backfillDir := filepath.Join(claudeRoot, "-Users-alex-backfillproj")
	fullProj := "/Users/alex/fullproj"
	fullDir := filepath.Join(claudeRoot, "-Users-alex-fullproj")
	for _, d := range []string{backfillDir, fullDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	t0 := time.Now().UTC().Add(-4 * time.Hour).Truncate(time.Second)

	// Session 1: > 500 messages where initial Asked is outside wipTailInitial (500)
	// while tail holds Decision + Command + 5 Files -> exercises wipBackfillAsked.
	var b1 strings.Builder
	fmt.Fprintf(&b1, `{"type":"user","sessionId":"backfill-1","cwd":%q,"timestamp":%q,"message":{"role":"user","content":"design backfill retry budget for queue"}}`+"\n", backfillProj, t0.Format(time.RFC3339))
	for i := range 320 {
		tsU := t0.Add(time.Duration(i*2+1) * time.Second).Format(time.RFC3339)
		tsA := t0.Add(time.Duration(i*2+2) * time.Second).Format(time.RFC3339)
		fmt.Fprintf(&b1, `{"type":"user","sessionId":"backfill-1","cwd":%q,"timestamp":%q,"message":{"role":"user","content":"ok"}}`+"\n", backfillProj, tsU)
		fmt.Fprintf(&b1, `{"type":"assistant","sessionId":"backfill-1","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":"noted"}}`+"\n", backfillProj, tsA)
	}
	tTail := t0.Add(20 * time.Minute)
	for i, name := range []string{"a.go", "b.go", "c.go", "d.go", "e.go"} {
		ts := tTail.Add(time.Duration(i) * time.Second).Format(time.RFC3339)
		fmt.Fprintf(&b1, `{"type":"assistant","sessionId":"backfill-1","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":"bf-ed-%d","name":"Edit","input":{"file_path":%q,"old_string":"old","new_string":"new"}}]}}`+"\n",
			backfillProj, ts, i, filepath.Join(backfillProj, name))
	}
	tCmd := tTail.Add(10 * time.Second).Format(time.RFC3339)
	fmt.Fprintf(&b1, `{"type":"assistant","sessionId":"backfill-1","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":"bf-cmd","name":"Bash","input":{"command":"go test ./queue"}}]}}`+"\n", backfillProj, tCmd)
	fmt.Fprintf(&b1, `{"type":"user","sessionId":"backfill-1","cwd":%q,"timestamp":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"bf-cmd","content":[{"type":"text","text":"ok queue 0.01s"}]}]}}`+"\n", backfillProj, tCmd)
	tDec := tTail.Add(20 * time.Second).Format(time.RFC3339)
	fmt.Fprintf(&b1, `{"type":"assistant","sessionId":"backfill-1","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":"Decided to bound queue retries at 5 in queue.go."}}`+"\n", backfillProj, tDec)
	if err := os.WriteFile(filepath.Join(backfillDir, "backfill-1.jsonl"), []byte(b1.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	// Session 2: > 2500 messages where both wipTailInitial (500) and wipTailExpanded (2500)
	// yield only 1 fact (Asked via backfill), triggering full LoadSessionsByMetas fallback.
	var b2 strings.Builder
	fmt.Fprintf(&b2, `{"type":"user","sessionId":"fullscan-1","cwd":%q,"timestamp":%q,"message":{"role":"user","content":"migrate worker queue schema safely"}}`+"\n", fullProj, t0.Format(time.RFC3339))
	fmt.Fprintf(&b2, `{"type":"assistant","sessionId":"fullscan-1","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":"Decided to run two-phase backfill in schema.go."}}`+"\n", fullProj, t0.Add(time.Second).Format(time.RFC3339))
	fmt.Fprintf(&b2, `{"type":"assistant","sessionId":"fullscan-1","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":[{"type":"tool_use","id":"fs-cmd","name":"Bash","input":{"command":"go test ./migrate"}}]}}`+"\n", fullProj, t0.Add(2*time.Second).Format(time.RFC3339))
	fmt.Fprintf(&b2, `{"type":"user","sessionId":"fullscan-1","cwd":%q,"timestamp":%q,"message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"fs-cmd","content":[{"type":"text","text":"ok migrate 0.02s"}]}]}}`+"\n", fullProj, t0.Add(3*time.Second).Format(time.RFC3339))
	for i := range 1400 {
		tsU := t0.Add(time.Duration(i*2+10) * time.Second).Format(time.RFC3339)
		tsA := t0.Add(time.Duration(i*2+11) * time.Second).Format(time.RFC3339)
		fmt.Fprintf(&b2, `{"type":"user","sessionId":"fullscan-1","cwd":%q,"timestamp":%q,"message":{"role":"user","content":"ok"}}`+"\n", fullProj, tsU)
		fmt.Fprintf(&b2, `{"type":"assistant","sessionId":"fullscan-1","cwd":%q,"timestamp":%q,"message":{"role":"assistant","content":"noted"}}`+"\n", fullProj, tsA)
	}
	if err := os.WriteFile(filepath.Join(fullDir, "fullscan-1.jsonl"), []byte(b2.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	// Explicit project triggers resolveQueryScope + RecentProjectMetasUnder with empty root;
	// tail hits wipBackfillAsked to recover Asked from turn 0.
	bfRes, err := wipSessionFor(dir, backfillProj, "", policy.ActivationSearch)
	if err != nil || !bfRes.Found || bfRes.Session.ID != "backfill-1" {
		t.Fatalf("wipSessionFor(backfillproj) = (%+v, %v), want backfill-1", bfRes, err)
	}
	if bfRes.Resume.Asked == "" {
		t.Fatal("expected wipBackfillAsked to recover non-empty Asked")
	}

	// Harness mismatch skips session via harness filter branch; invalid harness fails scope check.
	codexRes, err := wipSessionFor(dir, backfillProj, "codex", policy.ActivationSearch)
	if err != nil || codexRes.Found {
		t.Fatalf("wipSessionFor(codex) = (%+v, %v), want Found=false", codexRes, err)
	}
	if _, bogusErr := wipSessionFor(dir, backfillProj, "bogus-harness", policy.ActivationSearch); bogusErr == nil {
		t.Fatal("expected error for unrecognized harness")
	}

	// >2500-message session triggers expanded tail -> full LoadSessionsByMetas fallback.
	fullRes, err := wipSessionFor(dir, fullProj, "", policy.ActivationSearch)
	if err != nil || !fullRes.Found || fullRes.Session.ID != "fullscan-1" {
		t.Fatalf("wipSessionFor(fullproj) = (%+v, %v), want fullscan-1", fullRes, err)
	}
	if fullRes.Resume.Decision == "" || fullRes.Resume.Command == "" {
		t.Fatalf("expected full fallback to recover Decision & Command, got %+v", fullRes.Resume)
	}

	// Policy ignore hides ignored sessions at query time.
	if writeErr := os.WriteFile(policyPath, []byte(`{"ignore":["*backfillproj*"]}`), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	ignRes, err := wipSessionFor(dir, backfillProj, "", policy.ActivationSearch)
	if err != nil || ignRes.Found {
		t.Fatalf("wipSessionFor(ignored) = (%+v, %v), want Found=false", ignRes, err)
	}
}
