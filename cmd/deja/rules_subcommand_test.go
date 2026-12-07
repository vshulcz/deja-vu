package main

import (
	"strings"
	"testing"
)

// A mistyped subcommand is a subcommand the command does not have, not a flag
// it does not take: the refusal names it as a subcommand and offers the near
// miss, and two subcommands at once are refused as such (#6394).
func TestRulesRefusesAMistypedSubcommandWithTheNearMiss(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"snyc"}, `rules: unknown subcommand "snyc" — did you mean sync?`},
		{[]string{"syn"}, `rules: unknown subcommand "syn" — did you mean sync?`},
		{[]string{"sttaus"}, `rules: unknown subcommand "sttaus" — did you mean status?`},
		{[]string{"canidates"}, `rules: unknown subcommand "canidates" — did you mean candidates?`},
		{[]string{"wat"}, "rules: unknown subcommand \"wat\" — `deja rules --help` lists its subcommands"},
		{[]string{"sync", "snyc"}, `rules: unknown subcommand "snyc" — did you mean sync?`},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			err := runRulesTo(&strings.Builder{}, tc.args)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("runRulesTo(%q) = %v, want %q", tc.args, err, tc.want)
			}
		})
	}
}

func TestRulesRefusesTwoSubcommands(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"sync", "status"}, `rules: one subcommand at a time — got "sync" and "status"`},
		{[]string{"status", "sync"}, `rules: one subcommand at a time — got "status" and "sync"`},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			err := runRulesTo(&strings.Builder{}, tc.args)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("runRulesTo(%q) = %v, want %q", tc.args, err, tc.want)
			}
		})
	}
}

// A dashed token is still a flag, and is refused as one.
func TestRulesRefusesAFlagItDoesNotTake(t *testing.T) {
	for _, arg := range []string{"--json", "-j"} {
		t.Run(arg, func(t *testing.T) {
			err := runRulesTo(&strings.Builder{}, []string{arg})
			want := "rules: unknown flag \"" + arg + "\" — `deja rules --help` lists its flags"
			if err == nil || err.Error() != want {
				t.Fatalf("runRulesTo(%q) = %v, want %q", arg, err, want)
			}
		})
	}
}

// One subcommand is still accepted: `deja rules status` reports where the rules
// file is instead of refusing the word.
func TestRulesStatusStillRuns(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var out strings.Builder
	if err := runRulesTo(&out, []string{"status"}); err != nil {
		t.Fatalf("runRulesTo([status]) = %v, want no error", err)
	}
	if !strings.Contains(out.String(), "is not there") {
		t.Fatalf("runRulesTo([status]) printed %q, want the missing-file message", out.String())
	}
}
