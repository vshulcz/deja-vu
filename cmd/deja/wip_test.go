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
		{"positional argument", []string{"--json", "session"}, `wip takes no positional arguments — got "session"`},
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
