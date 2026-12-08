package main

import (
	"io"
	"strings"
	"testing"
)

// #6426: a bare wall id is an unexpected argument that names --settle and
// --unsettle, not an unknown flag.
func TestFrictionBarePositionalPointsAtSettleFlags(t *testing.T) {
	err := runFriction(t.TempDir(), []string{"abc123"}, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "unexpected argument") ||
		!strings.Contains(err.Error(), "--settle abc123") || !strings.Contains(err.Error(), "--unsettle abc123") {
		t.Errorf("runFriction(abc123) err = %v, want unexpected argument hinting --settle and --unsettle", err)
	}
	if err := runFriction(t.TempDir(), []string{"--bogus"}, io.Discard); err == nil ||
		!strings.Contains(err.Error(), `friction: unknown flag "--bogus"`) {
		t.Errorf("runFriction(--bogus) err = %v, want unknown flag --bogus", err)
	}
}
