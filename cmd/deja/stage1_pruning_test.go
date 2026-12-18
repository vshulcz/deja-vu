package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

func seedStage1ProjectStore(t *testing.T, work string) string {
	t.Helper()
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	if claudeRoot == "" {
		tmp := hermeticEnv(t)
		claudeRoot = filepath.Join(tmp, "claude")
	}
	store := filepath.Join(claudeRoot, "-work-app")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	lines := strings.Join([]string{
		`{"type":"user","sessionId":"s1-alpha","cwd":` + jsonString(work) + `,"timestamp":"` + now.Add(-20*time.Minute).Format(time.RFC3339) + `","message":{"role":"user","content":"why does retry backoff storm on pool timeout?"}}`,
		`{"type":"assistant","sessionId":"s1-alpha","cwd":` + jsonString(work) + `,"timestamp":"` + now.Add(-19*time.Minute).Format(time.RFC3339) + `","message":{"role":"assistant","content":"Added bounded jitter and closed idle connections in worker.go before retry."}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(store, "s1-alpha.jsonl"), []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestStage1RetiredCommandsReturnMigrationErrorsAndNeverFallThroughToSearch(t *testing.T) {
	tmp := hermeticEnv(t)
	work := filepath.Join(tmp, "work", "app")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	seedStage1ProjectStore(t, work)

	cases := []struct {
		args        []string
		wantReplace string
	}{
		{[]string{"repo"}, "team"},
		{[]string{"repo", "--help"}, "team"},
		{[]string{"promote"}, "remember"},
		{[]string{"status"}, "doctor"},
		{[]string{"audit"}, "doctor"},
		{[]string{"sources"}, "doctor --sources"},
		{[]string{"warmup"}, "index"},
		{[]string{"warmup-status"}, "hook-ext --op warmup-status"},
		{[]string{"share"}, "handoff"},
		{[]string{"trail"}, "blame"},
		{[]string{"origin"}, "blame"},
		{[]string{"wip"}, "handoff"},
		{[]string{"aider"}, "install aider"},
		{[]string{"goose"}, "install goose"},
		{[]string{"brief"}, "orient"},
		{[]string{"tests"}, "how"},
		{[]string{"files"}, "blame"},
		{[]string{"view"}, "show"},
		{[]string{"recap"}, "orient"},
		{[]string{"friction"}, "fix"},
		{[]string{"check"}, "review"},
		{[]string{"shell"}, "doctor --verify"},
		{[]string{"shell", "-c", "echo hi"}, "doctor --verify"},
		{[]string{"-c", "echo hi"}, "doctor --verify"},
		{[]string{"-lc", "echo hi"}, "doctor --verify"},
		{[]string{"-l", "-c", "echo hi"}, "doctor --verify"},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.args, "_"), func(t *testing.T) {
			out, _, err := captureRunBoth(t, tc.args...)
			if err == nil {
				t.Fatalf("run(%v) succeeded with stdout=%q, want migration error", tc.args, out)
			}
			if out != "" {
				t.Fatalf("run(%v) printed stdout=%q (fell through to search/help); err=%v", tc.args, out, err)
			}
			if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tc.wantReplace)) {
				t.Errorf("run(%v) err = %q, want guidance naming %q", tc.args, err.Error(), tc.wantReplace)
			}
		})
	}
}

func TestStage1FramedWorksLeadingAndTrailingBeforeDashDash(t *testing.T) {
	tmp := hermeticEnv(t)
	work := filepath.Join(tmp, "work", "app")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "worker.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	seedStage1ProjectStore(t, work)

	parityCases := [][]string{
		{"search", "retry", "--framed"},
		{"--framed", "search", "retry"},
		{"search", "--framed", "--", "retry"},
		{"recall", "retry", "--framed"},
		{"--framed", "recall", "retry"},
		{"ctx", "s1-alpha", "--framed"},
		{"--framed", "ctx", "s1-alpha"},
		{"show", "s1-alpha", "--framed"},
		{"fix", "pool timeout", "--framed"},
		{"how", "worker.go", "--framed"},
		{"blame", "worker.go", "--framed"},
		{"handoff", "s1-alpha", "--framed"},
	}
	for _, args := range parityCases {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			out, _, err := captureRunBoth(t, args...)
			if err != nil {
				t.Fatalf("run(%v) error: %v", args, err)
			}
			if !strings.Contains(out, recallFrameHeader) || !strings.Contains(out, recallFrameFooter) {
				t.Fatalf("run(%v) not framed:\n%s", args, out)
			}
		})
	}

	// Literal "--framed" after "--" must be searched, not interpreted as the framing flag.
	litOut, _, err := captureRunBoth(t, "search", "--", "--framed")
	if err != nil {
		t.Fatalf("search -- --framed error: %v", err)
	}
	if strings.Contains(litOut, recallFrameHeader) {
		t.Fatalf("search -- --framed unexpectedly framed literal query:\n%s", litOut)
	}
}

func TestStage1BareDejaNonTUIPointerAndReleaseNoticeSuppression(t *testing.T) {
	tmp := hermeticEnv(t)
	work := filepath.Join(tmp, "work", "app")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	dir := seedStage1ProjectStore(t, work)

	t.Setenv("DEJA_TUI", "0")
	out, _, err := captureRunBoth(t)
	if err != nil {
		t.Fatalf("bare deja error: %v", err)
	}
	for _, want := range []string{"deja orient", "deja stats", "deja handoff", "deja <query>"} {
		if !strings.Contains(out, want) {
			t.Errorf("bare deja pointer missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "deja brief") {
		t.Errorf("bare deja pointer still references retired deja brief:\n%s", out)
	}

	oldVersion := version
	version = "0.26.0"
	defer func() { version = oldVersion }()
	if err := writeReleaseStamp(dir+".release", releaseStamp{
		Looked: time.Now().Unix(),
		Latest: "0.99.0",
	}); err != nil {
		t.Fatal(err)
	}
	if n := startReleaseNotice([]string{"recall", "--framed", "retry"}, true, dir, time.Now(), func(string) error { return nil }); n != nil {
		t.Error("startReleaseNotice should return nil when --framed is active")
	}
	if n := startReleaseNotice([]string{"stats", "--json"}, true, dir, time.Now(), func(string) error { return nil }); n != nil {
		t.Error("startReleaseNotice should return nil when --json is active")
	}
}
