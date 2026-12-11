package main

import (
	"strings"
	"testing"
)

func TestStatsHTMLLayout(t *testing.T) {
	checks := []string{
		"prefers-color-scheme:light",
		"@media print",
		".controls{display:none}",
		"break-inside:avoid",
		"overflow-x:auto",
		"min-width:520px",
		"e.key==='/'",
		"e.key==='Escape'",
	}
	for _, want := range checks {
		if !strings.Contains(statsHTMLSource, want) {
			t.Errorf("statsHTMLSource missing %q", want)
		}
	}
}
