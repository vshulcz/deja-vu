package main

import (
	"strings"
	"testing"
)

// A flag mistyped where the bare `deja sync` form goes must be named as the
// flag, with the near miss, rather than reported as a missing sync form.
func TestSyncFlagTypoNamesNearMiss(t *testing.T) {
	t.Setenv("DEJA_INDEX_DIR", t.TempDir())
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"near miss alone", []string{"--ful"}, `sync: unknown flag "--ful" — did you mean --full?`},
		{"near miss with extra arg", []string{"--ful", "x"}, `sync: unknown flag "--ful" — did you mean --full?`},
		{"unknown flag alone", []string{"--json"}, `sync: unknown flag "--json" — ` + "`deja sync --help`"},
		{"unknown flag with extra arg", []string{"--json", "x"}, `sync: unknown flag "--json" — ` + "`deja sync --help`"},
		{"extra flag after --full", []string{"--full", "--ful"}, `sync: unknown flag "--ful" — did you mean --full?`},
		{"extra word after --full", []string{"--full", "x"}, `sync: unknown flag "x" — ` + "`deja sync --help`"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := runSync(t.TempDir(), tc.args)
			if err == nil {
				t.Fatalf("runSync(%q) succeeded; want error", tc.args)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("runSync(%q) error = %q; want it to contain %q", tc.args, err.Error(), tc.want)
			}
		})
	}
}
