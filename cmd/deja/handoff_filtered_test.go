package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/sources"
)

func TestHandoffFilteredSkipsNotesAndSpawnedSubagents(t *testing.T) {
	hermeticEnv(t)
	dir := index.DefaultDir()

	claudeDir := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-work-alpha")
	subDir := filepath.Join(claudeDir, "parent-1", "subagents")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	realTS := time.Date(2026, 7, 10, 10, 0, 0, 0, time.UTC)
	noteTS := time.Date(2026, 7, 10, 11, 0, 0, 0, time.UTC)
	subTS := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)

	realBody := `{"type":"user","sessionId":"real-1","cwd":"/work/alpha","timestamp":"` + realTS.Format(time.RFC3339) + `","message":{"role":"user","content":"fix connection pool drain timeout in alpha"}}` + "\n"
	if err := os.WriteFile(filepath.Join(claudeDir, "real-1.jsonl"), []byte(realBody), 0o644); err != nil {
		t.Fatal(err)
	}
	subBody := `{"type":"user","isSidechain":true,"sessionId":"sub-1","cwd":"/work/alpha","timestamp":"` + subTS.Format(time.RFC3339) + `","message":{"role":"user","content":"spawned subagent probe output"}}` + "\n"
	if err := os.WriteFile(filepath.Join(subDir, "agent-sub1.jsonl"), []byte(subBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := sources.AppendNoteTagged("work/alpha", "personal note newer than coding session", nil, noteTS); err != nil {
		t.Fatal(err)
	}
	if err := index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := runHandoff(dir, []string{"--project", "work/alpha"}, &out); err != nil {
		t.Fatalf("handoff --project work/alpha: %v", err)
	}
	if !strings.Contains(out.String(), "connection pool drain timeout") {
		t.Errorf("handoff --project picked non-session instead of real-1:\n%s", out.String())
	}
	if strings.Contains(out.String(), "spawned subagent probe") || strings.Contains(out.String(), "personal note newer") {
		t.Errorf("handoff --project leaked note or subagent:\n%s", out.String())
	}

	// Explicitly asking for --harness deja must still hand off the personal note.
	out.Reset()
	if err := runHandoff(dir, []string{"--project", "work/alpha", "--harness", "deja"}, &out); err != nil {
		t.Fatalf("handoff --project work/alpha --harness deja: %v", err)
	}
	if !strings.Contains(out.String(), "personal note newer than coding session") {
		t.Errorf("explicit --harness deja missed note:\n%s", out.String())
	}
}

func TestHandoffFilteredHonorsVisibilityExcludedAndPolicy(t *testing.T) {
	tmp := hermeticEnv(t)
	dir := index.DefaultDir()

	claudeDir := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-work-alpha")
	secretDir := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-secret-alpha")
	codexDir := filepath.Join(os.Getenv("DEJA_CODEX_ROOT"), "sessions", "2026", "07", "10")
	for _, d := range []string{claudeDir, secretDir, codexDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	t1 := time.Date(2026, 7, 10, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 7, 10, 11, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	t4 := time.Date(2026, 7, 10, 13, 0, 0, 0, time.UTC)

	codexLines := strings.Join([]string{
		`{"timestamp":"` + t1.Format(time.RFC3339) + `","type":"session_meta","payload":{"id":"cx-old","cwd":"/work/alpha"}}`,
		`{"timestamp":"` + t1.Format(time.RFC3339) + `","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"codex fallback session in alpha"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(codexDir, "rollout-2026-07-10-cx-old.jsonl"), []byte(codexLines), 0o644); err != nil {
		t.Fatal(err)
	}

	claudeBody := `{"type":"user","sessionId":"cl-mid","cwd":"/work/alpha","timestamp":"` + t2.Format(time.RFC3339) + `","message":{"role":"user","content":"claude session in work alpha"}}` + "\n"
	if err := os.WriteFile(filepath.Join(claudeDir, "cl-mid.jsonl"), []byte(claudeBody), 0o644); err != nil {
		t.Fatal(err)
	}

	secretBody := `{"type":"user","sessionId":"sec-new","cwd":"/secret/alpha","timestamp":"` + t3.Format(time.RFC3339) + `","message":{"role":"user","content":"confidential payroll export in secret alpha"}}` + "\n"
	if err := os.WriteFile(filepath.Join(secretDir, "sec-new.jsonl"), []byte(secretBody), 0o644); err != nil {
		t.Fatal(err)
	}

	// Import a peer session for work/alpha (stamped "now", newest of all) plus one
	// for an imported-only project so both fallback and all-hidden paths are tested.
	exp := filepath.Join(tmp, "transfer")
	if err := os.MkdirAll(exp, 0o755); err != nil {
		t.Fatal(err)
	}
	r1, err := json.Marshal(index.SyncRecord{Harness: "claude", SessionID: "peer-alpha", Project: "work/alpha", Role: "user", Text: "PEER SECRET in alpha", Time: t4})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := json.Marshal(index.SyncRecord{Harness: "claude", SessionID: "peer-only", Project: "work/onlypeer", Role: "user", Text: "PEER ONLY SECRET", Time: t4})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(exp, "deja-sync-peer.jsonl"), append(append(append(r1, '\n'), r2...), '\n'), 0o644); err != nil {
		t.Fatal(err)
	}

	if err = index.Ensure(dir, "", true, nil); err != nil {
		t.Fatal(err)
	}
	if _, err = captureRun(t, "sync", "import", exp); err != nil {
		t.Fatal(err)
	}

	t.Run("trust policy skips withheld newer imported session and reports all-hidden", func(t *testing.T) {
		polPath := filepath.Join(tmp, "search-local.json")
		if werr := os.WriteFile(polPath, []byte(`{"activations":{"search":{"local":true,"imported":false}}}`), 0o600); werr != nil {
			t.Fatal(werr)
		}
		t.Setenv("DEJA_POLICY_FILE", polPath)

		var out bytes.Buffer
		if herr := runHandoff(dir, []string{"--project", "work/alpha"}, &out); herr != nil {
			t.Fatalf("handoff --project work/alpha under search=local failed: %v", herr)
		}
		if strings.Contains(out.String(), "PEER SECRET") {
			t.Errorf("leaked withheld imported session:\n%s", out.String())
		}
		if !strings.Contains(out.String(), "claude session in work alpha") {
			t.Errorf("expected newest allowed local session cl-mid, got:\n%s", out.String())
		}

		out.Reset()
		herr := runHandoff(dir, []string{"--project", "work/onlypeer"}, &out)
		if herr == nil || !strings.Contains(herr.Error(), "trust policy") {
			t.Errorf("all-hidden project err = %v, want trust policy error", herr)
		}
	})

	t.Run("excluded harness is skipped and not leaked", func(t *testing.T) {
		polPath := filepath.Join(tmp, "search-local-excl.json")
		if werr := os.WriteFile(polPath, []byte(`{"activations":{"search":{"local":true,"imported":false}}}`), 0o600); werr != nil {
			t.Fatal(werr)
		}
		t.Setenv("DEJA_POLICY_FILE", polPath)
		t.Setenv("DEJA_EXCLUDE_HARNESSES", "claude")

		var out bytes.Buffer
		if herr := runHandoff(dir, []string{"--project", "work/alpha"}, &out); herr != nil {
			t.Fatalf("handoff --project work/alpha with claude excluded: %v", herr)
		}
		if strings.Contains(out.String(), "claude session in work alpha") {
			t.Errorf("leaked excluded claude session:\n%s", out.String())
		}
		if !strings.Contains(out.String(), "codex fallback session in alpha") {
			t.Errorf("expected codex fallback session, got:\n%s", out.String())
		}

		out.Reset()
		if herr := runHandoff(dir, []string{"--project", "work/alpha", "--harness", "claude"}, &out); herr == nil {
			t.Errorf("handoff --harness claude leaked excluded harness:\n%s", out.String())
		}
	})

	t.Run("ignored policy entry is skipped and not leaked", func(t *testing.T) {
		polPath := filepath.Join(tmp, "ignore-alpha.json")
		if werr := os.WriteFile(polPath, []byte(`{"ignore":["work/alpha"],"activations":{"search":{"local":true,"imported":false}}}`), 0o600); werr != nil {
			t.Fatal(werr)
		}
		t.Setenv("DEJA_POLICY_FILE", polPath)

		var out bytes.Buffer
		if herr := runHandoff(dir, []string{"--project", "work/alpha"}, &out); herr == nil {
			t.Errorf("handoff --project work/alpha leaked ignored project:\n%s", out.String())
		}
	})

	t.Run("excluded project is skipped for broader project filter", func(t *testing.T) {
		polPath := filepath.Join(tmp, "search-local-proj.json")
		if werr := os.WriteFile(polPath, []byte(`{"activations":{"search":{"local":true,"imported":false}}}`), 0o600); werr != nil {
			t.Fatal(werr)
		}
		t.Setenv("DEJA_POLICY_FILE", polPath)
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "secret")

		var out bytes.Buffer
		if herr := runHandoff(dir, []string{"--project", "alpha"}, &out); herr != nil {
			t.Fatalf("handoff --project alpha with secret excluded failed: %v", herr)
		}
		if strings.Contains(out.String(), "confidential payroll") {
			t.Errorf("leaked excluded project:\n%s", out.String())
		}
		if !strings.Contains(out.String(), "claude session in work alpha") {
			t.Errorf("expected work/alpha session after skipping excluded secret/alpha, got:\n%s", out.String())
		}
	})
}
