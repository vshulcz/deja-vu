package main

import (
	"strings"
	"testing"
)

// A mistyped flag on install or uninstall names the flag it was probably meant
// to be, as every other command does (#6349).
func TestInstallFlagTypoSuggestsNearMiss(t *testing.T) {
	cases := []struct {
		verb      string
		uninstall bool
		arg       string
		want      string
	}{
		{"install", false, "--no-guidanc", "--no-guidance"},
		{"install", false, "--no-mpc", "--no-mcp"},
		{"install", false, "--alll", "--all"},
		{"uninstall", true, "--no-guidanc", "--no-guidance"},
		{"uninstall", true, "--alll", "--all"},
	}
	for _, c := range cases {
		_, _, err := resolveInstallTargets(c.verb, []string{c.arg}, c.uninstall)
		if err == nil {
			t.Errorf("%s %s: no error", c.verb, c.arg)
			continue
		}
		if !strings.Contains(err.Error(), "did you mean "+c.want) {
			t.Errorf("%s %s: want did you mean %s, got %q", c.verb, c.arg, c.want, err.Error())
		}
	}
}
