package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Doctor's Codex store row should not mention the macOS Xcode CodingAssistant
// store when that directory does not exist on disk.
func TestDoctorCodexRowOmitsAbsentXcodeStore(t *testing.T) {
	tmp := hermeticEnv(t)
	home := filepath.Join(tmp, "home")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("DEJA_CODEX_ROOT", "")
	t.Setenv("DEJA_XCODE_CODEX_ROOT", "")
	t.Setenv("DEJA_HOME_ROOTS", "")

	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	doctorHarnessStores(&buf, t.TempDir(), false)

	row := ""
	for line := range strings.SplitSeq(buf.String(), "\n") {
		if strings.HasPrefix(line, "  codex ") {
			row = line
			break
		}
	}
	if row == "" {
		t.Fatalf("no codex row in doctor output:\n%s", buf.String())
	}
	if !strings.Contains(row, "found") {
		t.Fatalf("codex row = %q, want found", row)
	}
	if strings.Contains(row, "CodingAssistant") {
		t.Errorf("codex row = %q, should not mention absent CodingAssistant store", row)
	}
}
