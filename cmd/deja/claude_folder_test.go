//go:build !dejabench

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func encodeClaudeFolderBase(repoRoot string) string {
	var b strings.Builder
	for _, r := range repoRoot {
		switch {
		case r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9':
			b.WriteRune(r)
		case r > 0xFFFF:
			b.WriteString("--")
		default:
			b.WriteByte('-')
		}
	}
	enc := b.String()
	if len(enc) > 200 {
		return enc[:200] + "-bench"
	}
	return enc
}

func benchClaudeFolder(claudeRoot, repoRoot string) string {
	return filepath.Join(claudeRoot, encodeClaudeFolderBase(repoRoot))
}

func TestBenchIsRetiredFromUserCLIAndCompletion(t *testing.T) {
	err := retiredCommandError([]string{"bench", "recall"})
	if err == nil || !strings.Contains(err.Error(), "go run ./scripts/bench") {
		t.Fatalf("retiredCommandError(bench) = %v, want pointer to go run ./scripts/bench", err)
	}
	if _, ok := commands["bench"]; ok {
		t.Fatal("bench must not be registered in user-facing commands map")
	}
	if _, ok := commandSpecFor("bench"); ok {
		t.Fatal("bench must not appear in user-facing commandSpecs")
	}
	if _, ok := helpEntryFor("bench"); ok {
		t.Fatal("bench must not appear in user-facing helpEntries")
	}
	for _, shell := range completionTestShells {
		script := emittedCompletion(t, shell)
		if strings.Contains(script, "bench") {
			t.Errorf("%s completion still mentions bench", shell)
		}
	}
}
