package main

import (
	"io"
	"testing"
)

func TestWIPRejectsInvalidArguments(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want string
	}{
		{"flag typo", []string{"--jsno"}, `wip: unknown flag "--jsno" — did you mean --json?`},
		{"flag typo with value", []string{"--jsno=synthetic-option-value"}, `wip: unknown flag "--jsno=synthetic-option-value" — did you mean --json?`},
		{"unrelated flag with value", []string{"--unrecognized=synthetic-option-value"}, "wip: unknown flag \"--unrecognized=synthetic-option-value\" — `deja wip --help` lists its flags"},
		{"positional argument", []string{"--json", "synthetic-positional-value"}, `wip takes no positional arguments — got "synthetic-positional-value"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := runWIP(t.TempDir(), tc.args, io.Discard)
			if err == nil || err.Error() != tc.want {
				t.Errorf("runWIP(%q) error = %v, want %q", tc.args, err, tc.want)
			}
		})
	}
}
