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

// uninstall refuses the install-only flags --force and --no-mcp by name, rather
// than accepting them and ignoring them (#6349). --no-index stays accepted.
func TestUninstallRefusesInstallOnlyFlags(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, arg := range []string{"--force", "--no-mcp"} {
		err := checkInstallFlags("uninstall", []string{"claude", arg}, true)
		if err == nil || !strings.Contains(err.Error(), `unknown flag "`+arg+`"`) {
			t.Errorf("uninstall %s: want unknown flag, got %v", arg, err)
		}
		if err := runInstall(t.TempDir(), []string{"claude", arg}, true); err == nil || !strings.Contains(err.Error(), `unknown flag "`+arg+`"`) {
			t.Errorf("runInstall uninstall %s: want unknown flag, got %v", arg, err)
		}
		if err := checkInstallFlags("install", []string{"claude", arg}, false); err != nil {
			t.Errorf("install %s: refused: %v", arg, err)
		}
	}
	if err := checkInstallFlags("uninstall", []string{"claude", "--no-index"}, true); err != nil {
		t.Errorf("uninstall --no-index: refused: %v", err)
	}
}
