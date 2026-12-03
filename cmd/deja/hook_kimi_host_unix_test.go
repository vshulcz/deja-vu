//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKimiHostUnixParsers(t *testing.T) {
	t.Run("kimiLinuxAncestorsFrom walks fake /proc tree with parens and symlinks", func(t *testing.T) {
		procRoot := t.TempDir()
		exeTarget := filepath.Join(t.TempDir(), "Kimi Code")
		if err := os.WriteFile(exeTarget, []byte("bin"), 0o755); err != nil {
			t.Fatal(err)
		}

		// PID 200 (helper) -> PPID 150 (Kimi Code with spaces & parens) -> PPID 100 (missing stat)
		p200 := filepath.Join(procRoot, "200")
		p150 := filepath.Join(procRoot, "150")
		for _, d := range []string{p200, p150} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(p200, "stat"), []byte("200 (node (worker)) S 150 1 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p200, "cmdline"), []byte("node\x00/opt/kimi/agent.js\x00"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p150, "stat"), []byte("150 (Kimi Code) S 100 1 1\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(exeTarget, filepath.Join(p150, "exe")); err != nil {
			t.Fatal(err)
		}

		anc := kimiLinuxAncestorsFrom(procRoot, 200, 8)
		if len(anc) != 2 {
			t.Fatalf("len(anc) = %d, want 2: %+v", len(anc), anc)
		}
		if len(anc[0].args) != 2 || anc[0].args[1] != "/opt/kimi/agent.js" {
			t.Fatalf("anc[0].args = %v, want [node /opt/kimi/agent.js]", anc[0].args)
		}
		if anc[1].exe != exeTarget {
			t.Fatalf("anc[1].exe = %q, want %q", anc[1].exe, exeTarget)
		}

		// Stops cleanly on malformed stat and cycle guard.
		pBad := filepath.Join(procRoot, "300")
		if err := os.MkdirAll(pBad, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pBad, "stat"), []byte("300 broken-stat\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := kimiLinuxAncestorsFrom(procRoot, 300, 4); len(got) != 0 {
			t.Fatalf("malformed stat returned %+v, want empty", got)
		}
	})

	t.Run("parseKimiPSOutput walks ancestors and tolerates blank or bad lines", func(t *testing.T) {
		psOut := strings.Join([]string{
			"",
			"malformed",
			"abc 1 /bin/badpid",
			"100 1 /Applications/Kimi Code.app/Contents/MacOS/Kimi Code --flag",
			"200 100 /bin/zsh -il",
			"300 200 node /tmp/hook.js",
		}, "\n")

		anc := parseKimiPSOutput([]byte(psOut), 300, 8)
		if len(anc) != 3 {
			t.Fatalf("len(anc) = %d, want 3: %+v", len(anc), anc)
		}
		if !strings.Contains(anc[2].cmdLine, "Kimi Code.app") {
			t.Fatalf("anc[2].cmdLine = %q, want Kimi Code.app", anc[2].cmdLine)
		}

		// Missing PID stops immediately.
		if got := parseKimiPSOutput([]byte(psOut), 999, 4); len(got) != 0 {
			t.Fatalf("missing pid returned %+v, want empty", got)
		}

		// Cycle stops at depth / seen check.
		cyclic := "10 10 /bin/loop\n"
		if got := parseKimiPSOutput([]byte(cyclic), 10, 8); len(got) != 1 {
			t.Fatalf("cyclic ps output returned %d entries, want 1", len(got))
		}
	})

	t.Run("cutSpaceField handles leading whitespace and single tokens", func(t *testing.T) {
		if f, rest, ok := cutSpaceField("   "); ok || f != "" || rest != "" {
			t.Fatalf("cutSpaceField(spaces) = (%q, %q, %v), want empty false", f, rest, ok)
		}
		if f, rest, ok := cutSpaceField("123"); ok || f != "123" || rest != "" {
			t.Fatalf("cutSpaceField(single) = (%q, %q, %v), want (123, '', false)", f, rest, ok)
		}
		f, rest, ok := cutSpaceField("  42\t  /usr/bin/kimi --help")
		if !ok || f != "42" || rest != "/usr/bin/kimi --help" {
			t.Fatalf("cutSpaceField(normal) = (%q, %q, %v)", f, rest, ok)
		}
	})
}
