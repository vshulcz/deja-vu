package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestInstallWarmupSummaryFooter(t *testing.T) {
	t.Run("summary true prints next-step commands and repo link", func(t *testing.T) {
		hermeticEnv(t)
		dir := os.Getenv("DEJA_INDEX_DIR")
		t.Setenv("DEJA_NO_AUTO_INDEX", "1")

		stderr := captureStderrText(t, func() {
			installIndexWarmup(dir, 1, 1, 1, true)
		})
		for _, want := range []string{
			"more:",
			"`deja`",
			"`deja handoff --to <agent>`",
			"`deja sync ssh <host>`",
			"github.com/vshulcz/deja-vu",
		} {
			if !strings.Contains(stderr, want) {
				t.Fatalf("installIndexWarmup summary stderr missing %q:\n%s", want, stderr)
			}
		}
	})

	t.Run("summary false suppresses summary footer", func(t *testing.T) {
		hermeticEnv(t)
		dir := os.Getenv("DEJA_INDEX_DIR")
		t.Setenv("DEJA_NO_AUTO_INDEX", "1")

		stderr := captureStderrText(t, func() {
			installIndexWarmup(dir, 1, 1, 1, false)
		})
		if strings.Contains(stderr, "more:") || strings.Contains(stderr, "github.com/vshulcz/deja-vu") {
			t.Fatalf("installIndexWarmup non-summary stderr unexpectedly printed footer:\n%s", stderr)
		}
	})
}

func TestInstallWarmupRepeatSkipsDeniedWalkAndHeavyScans(t *testing.T) {
	hermeticEnv(t)
	dir := os.Getenv("DEJA_INDEX_DIR")
	root := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-w-p")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		id := fmt.Sprintf("s%d", i)
		writeClaudeFixture(t, filepath.Join(root, id+".jsonl"), id, []string{
			`{"type":"user","sessionId":"` + id + `","cwd":"/w/p","timestamp":"2026-07-2` + strconv.Itoa(i) + `T10:00:00Z","message":{"role":"user","content":"deploy it"}}`,
			`{"type":"user","sessionId":"` + id + `","cwd":"/w/p","timestamp":"2026-07-2` + strconv.Itoa(i) + `T10:01:00Z","message":{"role":"user","content":[{"type":"tool_result","content":"zsh: command not found: timeout"}]}}`,
		})
	}
	writeClaudeFixture(t, filepath.Join(root, "ok.jsonl"), "ok", []string{
		`{"type":"user","sessionId":"ok","cwd":"/w/p","timestamp":"2026-07-28T10:00:00Z","message":{"role":"user","content":"all green today"}}`,
	})
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	if runtime.GOOS != "windows" && os.Geteuid() != 0 {
		codexLocked := filepath.Join(os.Getenv("DEJA_CODEX_ROOT"), "locked")
		if err := os.MkdirAll(codexLocked, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(codexLocked, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(codexLocked, 0o755) })
	}

	origChecks := deniedStoreChecks
	deniedWalked := false
	deniedStoreChecks = func() []doctorStoreCheck {
		deniedWalked = true
		return origChecks()
	}
	t.Cleanup(func() { deniedStoreChecks = origChecks })

	t.Setenv("DEJA_NO_AUTO_INDEX", "1")
	stderr := captureStderrText(t, func() {
		installIndexWarmup(dir, 1, 1, 1, true)
	})

	if deniedWalked {
		t.Errorf("deniedStoreCount walked stores despite existing manifest")
	}
	for _, want := range []string{
		"index: already built",
		"deja already knows this machine:",
		`try: deja "something you fixed weeks ago"`,
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("repeat warmup stderr missing %q:\n%s", want, stderr)
		}
	}
	for _, unwanted := range []string{"permission denied", "has hit"} {
		if strings.Contains(stderr, unwanted) {
			t.Errorf("repeat warmup stderr unexpectedly ran/printed %q:\n%s", unwanted, stderr)
		}
	}
}
