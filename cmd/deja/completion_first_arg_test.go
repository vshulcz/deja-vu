package main

import (
	"strings"
	"testing"
)

// At the first argument, bash, fish and PowerShell offer the bare-search flags
// (`deja --json "query"`), but zsh offered only --version and the subcommands.
// This checks the zsh first-argument block itself.
func TestZshFirstArgumentOffersBareSearchFlags(t *testing.T) {
	script := emittedCompletion(t, "zsh")
	start := strings.Index(script, "if (( CURRENT == 2 )); then")
	if start < 0 {
		t.Fatal("zsh completion has no first-argument block")
	}
	end := strings.Index(script[start:], "case \"$words[2]\" in")
	if end < 0 {
		t.Fatal("zsh completion first-argument block has no end")
	}
	block := script[start : start+end]
	for _, flag := range []string{"--json", "--re", "--all", "--no-embed", "--harness", "--project", "--since", "--role", "--session", "--rebuild", "--limit", "--sort"} {
		if !strings.Contains(block, "'"+flag+"[") && !strings.Contains(block, "'"+flag+"=[") {
			t.Errorf("zsh completion at the first argument does not offer %s", flag)
		}
	}
}
