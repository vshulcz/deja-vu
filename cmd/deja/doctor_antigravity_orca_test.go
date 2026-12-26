package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDoctorAntigravityLocationConciseWithOrcaAgyRoots(t *testing.T) {
	tmp := hermeticEnv(t)
	t.Setenv("DEJA_ANTIGRAVITY_ROOT", "")
	home := filepath.Join(tmp, "home")
	geminiRoot := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(geminiRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	orcaRoot := filepath.Join(tmp, "orca")
	for _, hash := range []string{"hash-a", "hash-b", "hash-c"} {
		if err := os.MkdirAll(filepath.Join(orcaRoot, "agy-sessions", hash, "brain"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("DEJA_ORCA_ROOT", orcaRoot)

	got := doctorAntigravityLocation()
	for _, hash := range []string{"hash-a", "hash-b", "hash-c"} {
		if strings.Contains(got, hash) {
			t.Errorf("doctorAntigravityLocation() dumped individual agy-sessions root %q: %q", hash, got)
		}
	}
	if strings.Count(got, string(os.PathListSeparator)) > 1 {
		t.Errorf("doctorAntigravityLocation() should stay concise, got %q", got)
	}
	if want := filepath.Join(orcaRoot, "agy-sessions", "*"); !strings.Contains(got, want) {
		t.Errorf("doctorAntigravityLocation() = %q, want %q", got, want)
	}
	if !strings.Contains(got, geminiRoot) {
		t.Errorf("doctorAntigravityLocation() = %q, want gemini root %q", got, geminiRoot)
	}

	override := filepath.Join(tmp, "custom-agy")
	t.Setenv("DEJA_ANTIGRAVITY_ROOT", override)
	if got := doctorAntigravityLocation(); got != override {
		t.Errorf("doctorAntigravityLocation() with override = %q, want %q", got, override)
	}
}
