package main

import "testing"

// A mistyped flag gets the near miss; without one the refusal keeps saying
// where a path that starts with a dash goes, and --limit keeps its own hint
// (#6346).
func TestBlameSuggestsTheNearMissFlag(t *testing.T) {
	for _, tc := range []struct {
		arg, want string
	}{
		{"--attibution", `blame: unknown flag "--attibution" — did you mean --attribution?`},
		{"--all-project", `blame: unknown flag "--all-project" — did you mean --all-projects?`},
		{"--jsno", `blame: unknown flag "--jsno" — did you mean --json?`},
		{"--allprojects", `blame: unknown flag "--allprojects" — did you mean --all-projects?`},
		{"--json=x", `blame: unknown flag "--json=x" — did you mean --json?`},
		{"--git-ntoe", `blame: unknown flag "--git-ntoe" — did you mean --git-note?`},
		{"--harnes=claude", `blame: unknown flag "--harnes=claude" — did you mean --harness?`},
		{"--snice", `blame: unknown flag "--snice" — did you mean --since?`},
		{"--limit", `blame: unknown flag "--limit" — it takes --all to show every session`},
		{"--limit=5", `blame: unknown flag "--limit=5" — it takes --all to show every session`},
		{"--nope", "blame: unknown flag \"--nope\"; a path or question that starts with a dash goes after `--`"},
		{"-json", "blame: unknown flag \"-json\"; a path or question that starts with a dash goes after `--`"},
		{"-report.md", "blame: unknown flag \"-report.md\"; a path or question that starts with a dash goes after `--`"},
	} {
		t.Run(tc.arg, func(t *testing.T) {
			_, _, _, err := parseBlame([]string{tc.arg, "main.go"})
			if err == nil || err.Error() != tc.want {
				t.Errorf("parseBlame(%q) = %v, want %q", tc.arg, err, tc.want)
			}
		})
	}
}
