package main

import "testing"

func TestIsScratchMatchesTransientSuffixesCaseInsensitively(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"build/output.log", true},
		{"build/Output.LOG", true},
		{"build/OUTPUT.OUTPUT", true},
		{"build/notes.md", false},
		{"src/logger.go", false},
	}
	for _, tt := range tests {
		if got := isScratch(tt.path); got != tt.want {
			t.Errorf("isScratch(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
}
