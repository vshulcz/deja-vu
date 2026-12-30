package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestResumeCommandRefusesQoderWorkDesktopTranscript(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("DEJA_QODER_ROOT", "")

	const id = "184b4595-216f-4525-b648-6b888ce9ee3a"
	qwPath := filepath.Join(home, ".qoderwork", "projects", "-tmp-app", id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(qwPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(qwPath, []byte(`{"type":"user","sessionId":"`+id+`","cwd":"/tmp/app"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, cmd, err := resumeCommand(model.Session{Harness: "qoder", ID: id, Path: qwPath}); err == nil || !strings.Contains(err.Error(), "QoderWork") || !strings.Contains(err.Error(), "deja show") {
		t.Fatalf("QoderWork session: cmd=%q err=%v, want QoderWork refusal with deja show hint", cmd, err)
	}

	// Stock Qoder CLI transcript under ~/.qoder/projects still resumes via qodercli -r.
	cliPath := filepath.Join(home, ".qoder", "projects", "-tmp-app", id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(cliPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cliPath, []byte(`{"type":"user","sessionId":"`+id+`","cwd":"/tmp/app"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, cmd, err := resumeCommand(model.Session{Harness: "qoder", ID: id, Path: cliPath})
	if err != nil {
		t.Fatalf("Qoder CLI session: unexpected err %v", err)
	}
	if cmd != "qodercli -r "+id {
		t.Errorf("Qoder CLI cmd = %q, want %q", cmd, "qodercli -r "+id)
	}
}
