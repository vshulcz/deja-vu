package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func TestActiveProjectInstructionTrailerHidesExcludedProject(t *testing.T) {
	root := hermeticEnv(t)
	cwd := filepath.Join(root, "work", "privateproj")
	if err := os.MkdirAll(filepath.Join(cwd, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(cwd)
	line := fmt.Sprintf(`{"type":"user","sessionId":"priv-inst","timestamp":"2026-01-02T03:04:05Z","cwd":%q,"message":{"role":"user","content":"private session"}}`, cwd)
	writeClaudeFixture(t, filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "privateproj", "priv-inst.jsonl"), "priv-inst", []string{line})
	dir := index.DefaultDir()
	if err := index.Ensure(dir, "claude", true, nil); err != nil {
		t.Fatal(err)
	}

	proj := sources.ClaudeProjectName(cwd)
	t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
	if got := activeProjectInstructionTrailer(dir, ""); !strings.Contains(got, "Active project: "+proj) {
		t.Fatalf("precondition: expected Active project trailer for %q, got %q", proj, got)
	}

	t.Setenv("DEJA_EXCLUDE_PROJECTS", proj)
	if got := activeProjectInstructionTrailer(dir, ""); got != "" {
		t.Fatalf("activeProjectInstructionTrailer leaked excluded project %q: %q", proj, got)
	}
}
