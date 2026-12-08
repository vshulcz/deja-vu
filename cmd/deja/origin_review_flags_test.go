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
		// origin and review quote the whole unknown `--key=value` now that only
		// the value-taking flags split on `=` (#6416, #6417).
		for _, tc := range []struct {
			arg, want string
		}{
			{"--jsno", `unknown flag "--jsno" — did you mean --json?`},
			{"--limt=3", `unknown flag "--limt=3" — did you mean --limit?`},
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

// `--json=false` and `--bogus=1` are refused whole: splitting every `=`-flag
// used to turn the first into a stray `false` revision and strip the suffix
// off the second before the error could quote it (#6416).
func TestOriginQuotesTheWholeUnknownEqFlag(t *testing.T) {
	const hint = "; a revision that starts with a dash goes after `--`"
	for _, tc := range []struct{ arg, want string }{
		{"--json=false", `origin: unknown flag "--json=false" — did you mean --json?`},
		{"--bogus=1", `origin: unknown flag "--bogus=1" — ` + "`deja origin --help` lists its flags"},
	} {
		if _, err := parseOrigin([]string{tc.arg, "HEAD"}); err == nil || err.Error() != tc.want+hint {
			t.Errorf("parseOrigin(%q) = %v, want %q", tc.arg, err, tc.want+hint)
		}
	}
}

// `--json=false` and `--bogus=1` are refused whole: splitting every `=`-flag
// used to turn the first into a stray `false` revision and strip the suffix
// off the second before the error could quote it (#6417).
func TestReviewQuotesTheWholeUnknownEqFlag(t *testing.T) {
	const hint = "; a revision that starts with a dash goes after `--`"
	for _, tc := range []struct{ arg, want string }{
		{"--json=false", `review: unknown flag "--json=false" — did you mean --json?`},
		{"--bogus=1", `review: unknown flag "--bogus=1" — ` + "`deja review --help` lists its flags"},
	} {
		if _, err := parseReview([]string{tc.arg, "HEAD"}); err == nil || err.Error() != tc.want+hint {
			t.Errorf("parseReview(%q) = %v, want %q", tc.arg, err, tc.want+hint)
		}
	}
}
