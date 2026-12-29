package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The digest is followed by the command that hands it off. That command named
// only the id prefix, so after `--project beta` it handed off the newest
// session of the current project instead of the one just shown.
func TestThePrintedHandoffCommandKeepsTheFilters(t *testing.T) {
	tmp := hermeticEnv(t)
	for i, name := range []string{"beta", "alpha"} {
		id := fmt.Sprintf("claude-%d", i)
		line := fmt.Sprintf(`{"type":"user","sessionId":%q,"cwd":%q,"timestamp":"2026-03-04T0%d:00:00Z","message":{"role":"user","content":"fix the drain timeout"}}`, id, "/work/"+name, 5+i)
		writeClaudeFixture(t, filepath.Join(tmp, "claude", "-work-"+name, id+".jsonl"), id, []string{line})
	}
	// One agent on PATH, for the footer printed without --to.
	bin := t.TempDir()
	for _, name := range []string{"codex", "codex.exe"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"project", []string{"--project", "work/beta"}, " --project work/beta"},
		{"project and harness", []string{"--project=work/beta", "--harness", "claude"}, " --project work/beta --harness claude"},
		{"harness and id", []string{"claude-0", "--harness", "claude"}, " --harness claude claude-0"},
		{"personal scope", []string{"--scope", "personal", "claude-0"}, " --scope personal claude-0"},
		{"id only", []string{"claude-0"}, " claude-0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := captureRunStderr(t, append([]string{"handoff", "--to", "codex"}, tc.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(got, "claude-0") {
				t.Fatalf("handed off another session:\n%s", got)
			}
			want := "\"$(deja handoff --to codex" + tc.want + ")\"\nor run it now: deja handoff --to codex" + tc.want + " --exec\n"
			if !strings.Contains(got, want) {
				t.Errorf("with --to, want %q in:\n%s", want, got)
			}

			got, err = captureRunStderr(t, append([]string{"handoff"}, tc.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			if want := "\n  deja handoff --to codex" + tc.want + " --exec\n"; !strings.Contains(got, want) {
				t.Errorf("without --to, want %q in:\n%s", want, got)
			}
		})
	}
}

func TestThePrintedHandoffCommandQuotesTheProject(t *testing.T) {
	o := handoffArgs{project: "my app", harness: "claude"}
	if got, want := o.sourceArgs(), " --project 'my app' --harness claude"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
