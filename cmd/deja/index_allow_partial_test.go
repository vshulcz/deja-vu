package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestIndexAllowPartialExitsZeroAndWarns(t *testing.T) {
	hermeticEnv(t)
	claude := os.Getenv("DEJA_CLAUDE_ROOT")
	seedClaude(t, claude, "app", "s1", "the pgbouncer pool kept timing out", "we fixed the retry")
	seedClaude(t, claude, "app", "s2", "the redis pool too", "same fix")
	if _, err := captureRunStderr(t, "index"); err != nil {
		t.Fatalf("clean build: %v", err)
	}

	s2Path := filepath.Join(claude, "-app", "s2.jsonl")
	appendBadLine := func() {
		f, err := os.OpenFile(s2Path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.WriteString("{not json\n")
		_ = f.Close()
	}

	appendBadLine()
	if _, err := captureRunStderr(t, "index"); !isExitStatus(err, exitPartial) {
		t.Fatalf("index without --allow-partial returned %v, want exit status %d", err, exitPartial)
	}

	for _, flag := range []string{"--allow-partial", "-allow-partial"} {
		appendBadLine()
		stderr, err := captureRunStderr(t, "index", flag)
		if err != nil {
			t.Fatalf("index %s after malformed line failed: %v\nstderr:\n%s", flag, err, stderr)
		}
		if !strings.Contains(stderr, "skipped") && !strings.Contains(stderr, "could not be read") {
			t.Fatalf("index %s hid warning on stderr:\n%s", flag, stderr)
		}
	}

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return
	}
	locked := filepath.Join(claude, "-app", "s1.jsonl")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o644) })

	if _, err := captureRunStderr(t, "index"); !isExitStatus(err, exitPartial) {
		t.Fatalf("index without --allow-partial on unreadable file returned %v, want exit status %d", err, exitPartial)
	}
	for _, run := range []string{"first --allow-partial run", "up-to-date --allow-partial rerun"} {
		stderr, err := captureRunStderr(t, "index", "--allow-partial")
		if err != nil {
			t.Fatalf("%s returned %v\nstderr:\n%s", run, err, stderr)
		}
		if !strings.Contains(stderr, "could not be read") {
			t.Fatalf("%s omitted unreadable warning on stderr:\n%s", run, stderr)
		}
	}
}

func TestIndexAllowPartialInHelpAndCompletions(t *testing.T) {
	helpOut, err := captureRun(t, "help", "index")
	if err != nil {
		t.Fatalf("help index: %v", err)
	}
	if !strings.Contains(helpOut, "--allow-partial") {
		t.Errorf("help index omits --allow-partial:\n%s", helpOut)
	}

	checkCompletionDispatch(t, []completionDispatchCase{
		{[]string{"deja", "index", "--"}, []string{"--allow-partial"}, nil},
	})

	for _, tc := range []struct{ shell, token string }{
		{"bash", "--allow-partial"},
		{"zsh", "'--allow-partial["},
		{"fish", "-l allow-partial"},
		{"powershell", "'--allow-partial'"},
	} {
		script := emittedCompletion(t, tc.shell)
		if !strings.Contains(script, tc.token) {
			t.Errorf("%s completion missing %q for index", tc.shell, tc.token)
		}
	}
}
