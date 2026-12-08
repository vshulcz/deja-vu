package main

import (
	"strings"
	"testing"
)

// A word `deja repo` does not dispatch on is a subcommand it does not have, not
// a flag it does not take: the refusal says so and offers the near miss (#6395).
func TestRepoRefusesAMistypedSubcommandWithTheNearMiss(t *testing.T) {
	for _, tc := range []struct {
		arg  string
		want string
	}{
		{"canidates", `repo: unknown subcommand "canidates" — did you mean candidates?`},
		{"ad", `repo: unknown subcommand "ad" — did you mean add?`},
		{"syn", `repo: unknown subcommand "syn" — did you mean sync?`},
		{"delet", `repo: unknown subcommand "delet" — did you mean delete?`},
		{"gotca", `repo: unknown subcommand "gotca" — did you mean gotcha?`},
		{"wat", "repo: unknown subcommand \"wat\" — `deja repo --help` lists its subcommands"},
	} {
		t.Run(tc.arg, func(t *testing.T) {
			err := runRepo(t.TempDir(), []string{tc.arg})
			if err == nil || err.Error() != tc.want {
				t.Fatalf("runRepo(%q) = %v, want %q", tc.arg, err, tc.want)
			}
		})
	}
}

// A dashed token is still a flag, and is refused as one: with the near miss when
// there is one, and with the flags list when there is not.
func TestRepoRefusesAFlagItDoesNotTake(t *testing.T) {
	for _, tc := range []struct {
		arg  string
		want string
	}{
		{"--jsn", `repo: unknown flag "--jsn" — did you mean --json?`},
		{"--limit", "repo: unknown flag \"--limit\" — `deja repo --help` lists its flags"},
	} {
		t.Run(tc.arg, func(t *testing.T) {
			err := runRepo(t.TempDir(), []string{tc.arg})
			if err == nil || err.Error() != tc.want {
				t.Fatalf("runRepo(%q) = %v, want %q", tc.arg, err, tc.want)
			}
		})
	}
}

// A typo after a valid subcommand is still that subcommand's business, not a
// list-command refusal: `deja repo add canidates` must not be read as `deja repo
// canidates`.
func TestRepoDispatchesTheFirstWordOnly(t *testing.T) {
	err := runRepo(t.TempDir(), []string{"add", "canidates"})
	if err == nil {
		t.Fatal("runRepo([add canidates]) = nil, want the add command to refuse it")
	}
	if strings.Contains(err.Error(), "did you mean candidates?") {
		t.Fatalf("runRepo([add canidates]) = %v, want add's own refusal", err)
	}
}

// A subcommand behind a flag used to reach runRepoList as a stray word and be
// refused as an unknown subcommand naming the very subcommand deja has. It is
// an order mistake, and the refusal now says so (#6395 review).
func TestRepoRefusesAMisplacedSubcommandCleanly(t *testing.T) {
	for _, tc := range []struct {
		args []string
	}{
		{[]string{"--json", "candidates"}},
		{[]string{"--json", "sync"}},
		{[]string{"--json", "add"}},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			err := runRepo(t.TempDir(), tc.args)
			if err == nil {
				t.Fatalf("runRepo(%q) = nil, want a refusal", tc.args)
			}
			if !strings.Contains(err.Error(), "comes first") {
				t.Fatalf("runRepo(%q) = %v, want the order refusal", tc.args, err)
			}
			if strings.Contains(err.Error(), "did you mean") {
				t.Fatalf("runRepo(%q) = %v, must not suggest the word itself", tc.args, err)
			}
		})
	}
}
