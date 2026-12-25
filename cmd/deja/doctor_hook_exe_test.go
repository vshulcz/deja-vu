package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHookExeEscapedQuotedPathWithSpaces(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "Application Support", "bin", "deja")
	jsonExe := strings.ReplaceAll(exe, "\\", "\\\\")
	cases := []struct {
		name string
		text string
		want string
	}{
		{"json escaped quotes", `{"command": "\"` + jsonExe + `\" hook-prompt"}`, exe},
		{"plain double quotes", `"` + exe + `" hook-prompt`, exe},
		{"single quotes", `'` + exe + `' hook-prompt`, exe},
		{"retired warmup-status", `"` + exe + `" warmup-status`, ""},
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
