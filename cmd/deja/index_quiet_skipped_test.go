package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIndexQuietReportsSkippedLinesToStderr(t *testing.T) {
	tmp := hermeticEnv(t)
	claudeDir := filepath.Join(tmp, "claude", "-tmp-x")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(tmp, "claude"))

	sid := "11111111-2222-4333-8444-555555555555"
	transcript := filepath.Join(claudeDir, sid+".jsonl")
	body := strings.Join([]string{
		`{"type":"user","sessionId":"` + sid + `","uuid":"u0","parentUuid":null,"timestamp":"2026-11-01T10:00:00Z","cwd":"/tmp/x","message":{"role":"user","content":"q"}}`,
		`{"type":"assistant","sessionId":"` + sid + `","uuid":"u1","parentUuid":"u0","timestamp":"2026-11-01T10:00:01Z","cwd":"/tmp/x","message":{"role":"assistant","content":"a"},"gitBranch":"HEAD"}`,
		`EAD"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(transcript, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	said, err := captureRunStderr(t, "index", "--quiet")
	if !isExitStatus(err, exitPartial) {
		t.Fatalf("got %v, want exit status %d", err, exitPartial)
	}
	want := "deja: claude: 1 line skipped, deja could not read it — `deja doctor` names the file\n"
	if said != want {
		t.Fatalf("stderr = %q, want %q", said, want)
	}

	saidAgain, err := captureRunStderr(t, "index", "--quiet")
	if err != nil {
		t.Fatalf("up-to-date quiet run returned %v, want nil", err)
	}
	if saidAgain != "" {
		t.Fatalf("up-to-date quiet run stderr = %q, want empty", saidAgain)
	}

	loud, err := captureRunStderr(t, "index", "--rebuild")
	if !isExitStatus(err, exitPartial) {
		t.Fatalf("rebuild got %v, want exit status %d", err, exitPartial)
	}
	if !strings.Contains(loud, "1 line skipped, deja could not read it") {
		t.Fatalf("rebuild stderr missing progress skip line:\n%s", loud)
	}
	if strings.Contains(loud, "`deja doctor` names the file") {
		t.Fatalf("non-quiet rebuild should not duplicate quiet skipped line:\n%s", loud)
	}
}

func TestIndexQuietReportsMultipleSkippedNoteLines(t *testing.T) {
	tmp := hermeticEnv(t)
	notes := filepath.Join(tmp, "notes.jsonl")
	t.Setenv("DEJA_NOTES_FILE", notes)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	body := strings.Join([]string{
		`{"ts":"` + now + `","text":"kept note"}`,
		`not json one`,
		`not json two`,
	}, "\n") + "\n"
	if err := os.WriteFile(notes, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	said, err := captureRunStderr(t, "index", "--quiet")
	if !isExitStatus(err, exitPartial) {
		t.Fatalf("got %v, want exit status %d", err, exitPartial)
	}
	want := "deja: your notes: 2 lines skipped, deja could not read them — `deja doctor` names the file\n"
	if said != want {
		t.Fatalf("stderr = %q, want %q", said, want)
	}
}

func TestIndexQuietCleanRunStaysSilent(t *testing.T) {
	tmp := hermeticEnv(t)
	notes := filepath.Join(tmp, "notes.jsonl")
	t.Setenv("DEJA_NOTES_FILE", notes)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if err := os.WriteFile(notes, []byte(`{"ts":"`+now+`","text":"clean note"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	said, err := captureRunStderr(t, "index", "--quiet")
	if err != nil {
		t.Fatalf("clean quiet run returned %v, want nil", err)
	}
	if said != "" {
		t.Fatalf("clean quiet run stderr = %q, want empty", said)
	}
}

func TestSaySkippedFallbackWithoutHarnessMap(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stderr
	os.Stderr = w
	saySkipped(nil, nil, 1)
	os.Stderr = orig
	_ = w.Close()

	buf := make([]byte, 256)
	n, _ := r.Read(buf)
	_ = r.Close()
	got := string(buf[:n])
	want := "deja: 1 line skipped, deja could not read it — `deja doctor` names the file\n"
	if got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
}
