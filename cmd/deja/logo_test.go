package main

import (
	"os"
	"testing"
)

func TestBriefAndLogoWantedNilAndRegularFile(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")

	if briefWanted(nil) {
		t.Error("briefWanted(nil) = true, want false")
	}
	if defaultLogoWanted(nil) {
		t.Error("defaultLogoWanted(nil) = true, want false")
	}

	reg, err := os.CreateTemp(t.TempDir(), "regular")
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Close()

	if briefWanted(reg) {
		t.Error("briefWanted(regular file) = true, want false")
	}
	if defaultLogoWanted(reg) {
		t.Error("defaultLogoWanted(regular file) = true, want false")
	}
}
