package main

import (
	"os"
	"strings"
	"testing"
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
