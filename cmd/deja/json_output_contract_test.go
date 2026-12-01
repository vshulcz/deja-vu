package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

func captureRunBoth(t *testing.T, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	oldOut, oldErr := os.Stdout, os.Stderr
	outR, outW, oerr := os.Pipe()
	if oerr != nil {
		t.Fatal(oerr)
	}
	errR, errW, eerr := os.Pipe()
	if eerr != nil {
		t.Fatal(eerr)
	}
	os.Stdout, os.Stderr = outW, errW
	outDone := make(chan string, 1)
	errDone := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(outR)
		outDone <- string(b)
	}()
	go func() {
		b, _ := io.ReadAll(errR)
		errDone <- string(b)
	}()
	err = run(args)
	_ = outW.Close()
	_ = errW.Close()
	os.Stdout, os.Stderr = oldOut, oldErr
	return <-outDone, <-errDone, err
}

func TestJSONOutputContractShowLargeSessionAndSlice(t *testing.T) {
	tmp := hermeticEnv(t)
	work := filepath.Join(tmp, "work", "large")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)

	claudeStore := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-work-large")
	base := time.Now().Add(-2 * time.Hour).UTC()
	lines := make([]string, 0, 1050)
	for i := range 1050 {
		ts := base.Add(time.Duration(i) * time.Second).Format(time.RFC3339)
		if i%2 == 0 {
			lines = append(lines, fmt.Sprintf(`{"type":"user","sessionId":"large-1050","cwd":"/work/large","timestamp":%q,"message":{"role":"user","content":"turn %04d question about retry"}}`, ts, i))
		} else {
			lines = append(lines, fmt.Sprintf(`{"type":"assistant","sessionId":"large-1050","cwd":"/work/large","timestamp":%q,"message":{"role":"assistant","content":[{"type":"text","text":"turn %04d answer about retry"}]}}`, ts, i))
		}
	}
	writeClaudeFixture(t, filepath.Join(claudeStore, "large-1050.jsonl"), "large-1050", lines)

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	stdout, stderr, err := captureRunBoth(t, "show", "large-1050", "--json")
	if err != nil {
		t.Fatalf("deja show --json: %v\nstderr=%s", err, stderr)
	}
	if strings.Contains(stderr, "--offset") || strings.Contains(stderr, "--limit") {
		t.Fatalf("deja show --json emitted terminal slice hint to stderr: %q", stderr)
	}
	var full sessionJSON
	if uErr := json.Unmarshal([]byte(stdout), &full); uErr != nil {
		t.Fatalf("deja show --json invalid JSON: %v\nout=%s", uErr, stdout[:min(len(stdout), 300)])
	}
	if full.Window.Total != 1050 || full.Window.Returned != 1050 || len(full.Session.Messages) != 1050 {
		t.Fatalf("deja show --json returned total=%d returned=%d msgs=%d, want 1050",
			full.Window.Total, full.Window.Returned, len(full.Session.Messages))
	}

	sliceOut, sliceErr, err := captureRunBoth(t, "show", "large-1050", "--json", "--offset", "10", "--limit", "5")
	if err != nil {
		t.Fatalf("deja show --json --offset 10 --limit 5: %v\nstderr=%s", err, sliceErr)
	}
	var sliced sessionJSON
	if uErr := json.Unmarshal([]byte(sliceOut), &sliced); uErr != nil {
		t.Fatalf("deja show --json slice invalid JSON: %v", uErr)
	}
	if sliced.Window.Offset != 10 || sliced.Window.Limit != 5 || sliced.Window.Total != 1050 ||
		sliced.Window.Returned != 5 || len(sliced.Session.Messages) != 5 || !sliced.Window.Capped {
		t.Fatalf("unexpected slice window: %+v msgs=%d", sliced.Window, len(sliced.Session.Messages))
	}
	if !strings.Contains(sliced.Session.Messages[0].Text, "turn 0010") {
		t.Fatalf("slice offset 10 started at %q, want turn 0010", sliced.Session.Messages[0].Text)
	}

	_, termErr, err := captureRunBoth(t, "show", "large-1050")
	if err != nil {
		t.Fatalf("deja show terminal: %v", err)
	}
	if !strings.Contains(termErr, "--offset") || !strings.Contains(termErr, "--limit") {
		t.Fatalf("terminal show >1000 messages did not emit slice hint: stderr=%q", termErr)
	}
}

func TestJSONOutputContractCommandsEmitValidJSON(t *testing.T) {
	tmp := hermeticEnv(t)
	work := filepath.Join(tmp, "work", "contracts")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)

	target := filepath.Join(work, "worker.go")
	if err := os.WriteFile(target, []byte("package contracts\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	codexStore := filepath.Join(os.Getenv("DEJA_CODEX_ROOT"), "sessions", "2026", "09", "02")
	if err := os.MkdirAll(codexStore, 0o755); err != nil {
		t.Fatal(err)
	}
	ts := time.Now().Add(-3 * time.Hour).UTC().Format(time.RFC3339)
	rollout := strings.Join([]string{
		fmt.Sprintf(`{"timestamp":%q,"type":"session_meta","payload":{"id":"json-contract-1","cwd":%q}}`, ts, work),
		fmt.Sprintf(`{"timestamp":%q,"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"text","text":"tune backoff jitter in worker.go"}]}}`, ts),
		fmt.Sprintf(`{"timestamp":%q,"type":"response_item","payload":{"type":"custom_tool_call","name":"apply_patch","input":"*** Begin Patch\n*** Update File: worker.go\n*** End Patch"}}`, ts),
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(codexStore, "rollout-2026-09-02T10-00-00-json-contract-1.jsonl"), []byte(rollout), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatalf("index.Ensure: %v", err)
	}

	cases := [][]string{
		{"last", "--json"},
		{"search", "backoff", "--json"},
		{"blame", "worker.go", "--json"},
	}
	for _, args := range cases {
		stdout, stderr, err := captureRunBoth(t, args...)
		if err != nil {
			t.Fatalf("%v: err=%v stderr=%s", args, err, stderr)
		}
		if !json.Valid([]byte(stdout)) {
			t.Fatalf("%v did not emit valid JSON on stdout:\n%s", args, stdout)
		}
	}
}
