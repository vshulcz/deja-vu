package main

import (
	"io"
	"testing"
)

// A mistyped flag gets the near miss every other command offers, and a stray
// word is not reported as a flag (#6312).
func TestSecretsRefusesWhatItDoesNotTake(t *testing.T) {
	withTempStores(t)
	for _, tc := range []struct {
		arg, want string
	}{
		{"--scrb", `secrets: unknown flag "--scrb" — did you mean --scrub?`},
		{"--dry-rn", `secrets: unknown flag "--dry-rn" — did you mean --dry-run?`},
		{"--limt=3", `secrets: unknown flag "--limt=3" — did you mean --limit?`},
		{"--nope", "secrets: unknown flag \"--nope\" — `deja secrets --help` lists its flags"},
		{"-x", "secrets: unknown flag \"-x\" — `deja secrets --help` lists its flags"},
		{"scrub", `secrets: unexpected argument "scrub"`},
		{"", `secrets: unexpected argument ""`},
	} {
		t.Run(tc.arg, func(t *testing.T) {
			err := runSecrets(t.TempDir(), []string{tc.arg}, io.Discard)
			if err == nil || err.Error() != tc.want {
				t.Errorf("runSecrets(%q) = %v, want %q", tc.arg, err, tc.want)
			}
		})
	}
}

// A --limit beside --scrub looked like it bounded the rewrite and was
// silently dropped (#6420); both with and without --dry-run the combination
// is refused instead.
func TestSecretsScrubRefusesLimit(t *testing.T) {
	withTempStores(t)
	for _, args := range [][]string{
		{"--scrub", "--limit", "1"},
		{"--scrub", "--dry-run", "--limit", "1"},
	} {
		err := runSecrets(t.TempDir(), args, io.Discard)
		if err == nil {
			t.Errorf("runSecrets(%v) unexpectedly succeeded", args)
			continue
		}
		if want := "secrets: --scrub does not support --limit; it scrubs every finding"; err.Error() != want {
			t.Errorf("runSecrets(%v) = %v, want %q", args, err, want)
		}
	}
}
