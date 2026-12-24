package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHookExeEscapedQuotedPathWithSpaces(t *testing.T) {
	cases := []struct {
		name string
		text string
		want string
	}{
		{"json escaped quotes", `{"command": "\"/Users/alex/Application Support/bin/deja\" hook-prompt"}`, "/Users/alex/Application Support/bin/deja"},
		{"plain double quotes", `"/Users/alex/Application Support/bin/deja" hook-prompt`, "/Users/alex/Application Support/bin/deja"},
		{"single quotes", `'/Users/alex/Application Support/bin/deja' hook-prompt`, "/Users/alex/Application Support/bin/deja"},
		{"retired warmup-status", `"/opt/my tools/bin/deja" warmup-status`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var seen []string
			got := firstHookExeMatch(tc.text, func(c string) bool {
				seen = append(seen, c)
				return true
			})
			if got != filepath.FromSlash(tc.want) {
				t.Errorf("firstHookExeMatch = %q, want %q (match saw %q)", got, tc.want, seen)
			}
			for _, c := range seen {
				if c != tc.want {
					t.Errorf("match received %q, want %q", c, tc.want)
				}
			}

			f := filepath.Join(t.TempDir(), "hooks.json")
			if err := os.WriteFile(f, []byte(tc.text), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := dejaHookCommandIn(f); got != filepath.FromSlash(tc.want) {
				t.Errorf("dejaHookCommandIn = %q, want %q", got, tc.want)
			}
		})
	}
}
