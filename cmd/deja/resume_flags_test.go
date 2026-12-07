package main

import (
	"bytes"
	"testing"
)

// A mistyped resume flag gets the near miss instead of a bare refusal (#6311).
func TestResumeSuggestsTheNearMissFlag(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())
	for _, tc := range []struct {
		arg, want string
	}{
		{"--exce", `resume: unknown flag "--exce" — did you mean --exec?`},
		{"--writeback", `resume: unknown flag "--writeback" — did you mean --write-back?`},
		{"--ap", `resume: unknown flag "--ap" — did you mean --app?`},
		{"--exce=1", `resume: unknown flag "--exce=1" — did you mean --exec?`},
		{"--nope", "resume: unknown flag \"--nope\" — `deja resume --help` lists its flags"},
		{"-x", "resume: unknown flag \"-x\" — `deja resume --help` lists its flags"},
	} {
		t.Run(tc.arg, func(t *testing.T) {
			var out bytes.Buffer
			err := runResume(t.TempDir(), []string{"abc", tc.arg}, &out)
			if err == nil || err.Error() != tc.want {
				t.Errorf("resume %s = %v, want %q", tc.arg, err, tc.want)
			}
		})
	}
}
