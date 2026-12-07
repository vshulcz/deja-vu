package main

import "testing"

// A mistyped flag gets the near miss, and the refusal still says where a
// revision that starts with a dash goes (#6313).
func TestOriginReviewSuggestTheNearMissFlag(t *testing.T) {
	const hint = "; a revision that starts with a dash goes after `--`"
	for _, cmd := range []struct {
		name  string
		parse func([]string) error
	}{
		{"origin", func(args []string) error { _, err := parseOrigin(args); return err }},
		{"review", func(args []string) error { _, err := parseReview(args); return err }},
	} {
		for _, tc := range []struct {
			arg, want string
		}{
			{"--jsno", `unknown flag "--jsno" — did you mean --json?`},
			{"--limt=3", `unknown flag "--limt" — did you mean --limit?`},
			{"--harnes", `unknown flag "--harnes" — did you mean --harness?`},
			{"--projct", `unknown flag "--projct" — did you mean --project?`},
			{"--nope", "unknown flag \"--nope\" — `deja " + cmd.name + " --help` lists its flags"},
			{"-x", "unknown flag \"-x\" — `deja " + cmd.name + " --help` lists its flags"},
		} {
			t.Run(cmd.name+" "+tc.arg, func(t *testing.T) {
				want := cmd.name + ": " + tc.want + hint
				if err := cmd.parse([]string{tc.arg}); err == nil || err.Error() != want {
					t.Errorf("%s %s = %v, want %q", cmd.name, tc.arg, err, want)
				}
			})
		}
	}
}
