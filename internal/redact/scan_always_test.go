package redact

import (
	"strings"
	"testing"
)

func TestTextAlwaysIgnoresNoRedactEnv(t *testing.T) {
	t.Setenv("DEJA_NO_REDACT", "1")
	tok := "ghp_" + strings.Repeat("a1B2", 6)
	raw := "use \x1b[31m" + tok + "\x1b[0m to push"

	if got, _ := Text(raw); !strings.Contains(got, tok) {
		t.Fatalf("Text under DEJA_NO_REDACT=1 unexpectedly masked token: %q", got)
	}

	got, counts := TextAlways(raw)
	if strings.Contains(got, tok) {
		t.Fatalf("TextAlways leaked token under DEJA_NO_REDACT=1: %q", got)
	}
	if strings.Contains(got, "\x1b") {
		t.Fatalf("TextAlways left ANSI escape in output: %q", got)
	}
	if !strings.Contains(got, Marker+"github-token]") {
		t.Fatalf("TextAlways output missing github-token marker: %q", got)
	}
	if counts.Total() == 0 {
		t.Fatalf("TextAlways counts = 0, want >= 1")
	}
}
