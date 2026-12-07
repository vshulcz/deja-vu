package main

import (
	"strings"
	"testing"
)

func TestZshCompletionOffersRepoJSON(t *testing.T) {
	script := emittedCompletion(t, "zsh")
	want := "_values 'repo action' candidates add rm init sync on off --json"
	if !strings.Contains(script, want) {
		t.Fatalf("zsh completion for deja repo does not offer --json at CURRENT == 3; want line containing %q", want)
	}
}
