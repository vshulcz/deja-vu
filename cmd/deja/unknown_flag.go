package main

import (
	"fmt"
	"slices"
	"strings"
)

// The 23 places deja refuses a flag it does not take used to be 23 separate
// sentences, and exactly one of them helped: search names the flag you
// probably meant, because folding a near-miss into the query silently turned a
// working search into "you have no such memory" (#755). Someone who types
// `--limt` at `deja show` has made the same mistake and got less help, and
// search was also the only one that left its own name out of the refusal, so a
// reader could not tell which parser had spoken (#1829).
//
// One sentence, then, in one place: `<command>: unknown flag "x"`, plus the
// near miss when there is one, or where the flags are listed when there is not.

// nearestKnownFlag names the flag a token was probably meant to be, or "" when
// nothing is close enough to be worth guessing at.
//
// Conservative on purpose, and deliberately the rule search has been using:
// the token has to look like a long flag, because an argument that starts with
// a single dash may be a value and a bare word is not a flag at all, and it
// has to be within a prefix or two edits of a real one — a dropped letter, a
// doubled one, a transposition.
func nearestKnownFlag(a string, known []string) string {
	name := flagName(a)
	if !strings.HasPrefix(name, "--") || len([]rune(name)) < 4 {
		return ""
	}
	if slices.Contains(known, a) {
		return ""
	}
	if slices.Contains(known, name) {
		return name
	}
	return nearestTarget(name, known)
}

// unknownSubcommand is how a command refuses a word where it expected one of
// its subcommands: named by the command that refused, with the near miss when
// there is one, and where they are listed when there is not. nearestKnownFlag
// only guesses at tokens that look like long flags, so a mistyped subcommand
// used to come back as `unknown flag "snyc"` with no suggestion at all (#6394);
// a bare word was never a flag. nearestTarget carries the prefix and two-edit
// rule the install targets have always used, but its prefix pass cannot tell
// an exact match from a prefix one — `unknown subcommand "sync"` followed by
// "did you mean sync?" — so exact matches are skipped here, the way
// nearestKnownFlag skips a flag it was handed.
func unknownSubcommand(command, arg string, known []string) error {
	var nearMisses []string
	for _, k := range known {
		if !strings.EqualFold(strings.TrimSpace(k), strings.TrimSpace(arg)) {
			nearMisses = append(nearMisses, k)
		}
	}
	if near := nearestTarget(arg, nearMisses); near != "" {
		return fmt.Errorf("%s: unknown subcommand %q — did you mean %s?", command, arg, near)
	}
	return fmt.Errorf("%s: unknown subcommand %q — `deja %s --help` lists its subcommands", command, arg, strings.Fields(command)[0])
}

// splitKnownValueFlags splits `--flag=value` (and `-o=value`) into two
// arguments before `--` for the flags a command accepts with a value.
func splitKnownValueFlags(args []string, valueFlags ...string) []string {
	out := make([]string, 0, len(args))
	for i, a := range args {
		if a == "--" {
			out = append(out, args[i:]...)
			break
		}
		name, val, ok := strings.Cut(a, "=")
		if ok && slices.Contains(valueFlags, name) {
			out = append(out, name, val)
			continue
		}
		out = append(out, a)
	}
	return out
}

// unknownFlag is how a command refuses a flag it does not take: named by the
// command that refused, so a reader of two refusals side by side knows which
// parser spoke, and carrying the near miss when there is one.
func unknownFlag(command, arg string, known []string) error {
	if near := nearestKnownFlag(arg, known); near != "" {
		return fmt.Errorf("%s: unknown flag %q — did you mean %s?", command, arg, near)
	}
	// Without a near miss the reader still needs the list, and the command's
	// own --help is it.
	return fmt.Errorf("%s: unknown flag %q — `deja %s --help` lists its flags", command, arg, strings.Fields(command)[0])
}
