package sources

import (
	"strings"
	"testing"
)

func TestRunOutputVerdict(t *testing.T) {
	cases := []struct {
		name, out, want string
	}{
		// go test
		{"go ok", "ok  \texample.com/pkg\t0.012s", "passed"},
		{"go ok cached", "ok  \texample.com/pkg\t(cached)", "passed"},
		{"go ok over a minute", "ok  \texample.com/pkg\t1m23.456s", "passed"},
		{"go ok over an hour", "ok  \texample.com/pkg\t1h2m3s", "passed"},
		{"go fail", "--- FAIL: TestX (0.00s)\nFAIL\nFAIL\texample.com/pkg\t1m2.5s", "failed"},

		// pytest and unittest
		{"pytest pass", "===== 14 passed in 0.21s =====", "passed"},
		{"pytest fail", "===== 1 failed, 13 passed in 0.21s =====", "failed"},
		{"unittest pass", "..............\n----------------------------------------------------------------------\nRan 14 tests in 0.021s\n\nOK", "passed"},
		{"unittest pass with skips", "Ran 3 tests in 0.001s\n\nOK (skipped=1)", "passed"},
		{"unittest fail", "Ran 14 tests in 0.021s\n\nFAILED (failures=1)", "failed"},

		// Jest, Vitest, node:test
		{"jest pass", "Test Suites: 2 passed, 2 total\nTests:       9 passed, 9 total", "passed"},
		{"jest fail", "Test Suites: 1 failed, 1 passed, 2 total", "failed"},
		{"vitest pass", " Test Files  2 passed (2)\n      Tests  42 passed (42)\n   Start at  19:46:06", "passed"},
		{"vitest fail", " Test Files  1 failed | 33 passed (34)\n      Tests  1 failed | 703 passed (704)", "failed"},
		{"node test tap pass", "# tests 3\n# suites 0\n# pass 3\n# fail 0\n# cancelled 0", "passed"},
		{"node test tap fail", "# tests 3\n# pass 2\n# fail 1", "failed"},
		{"node test spec pass", "ℹ tests 3\nℹ pass 3\nℹ fail 0", "passed"},
		{"node test spec fail", "ℹ tests 3\nℹ pass 2\nℹ fail 1", "failed"},

		// compilers
		{"go compile error", "./main.go:12:5: undefined: foo", "failed"},
		{"tsc error", "src/app.ts(12,5): error TS2322: Type 'string' is not assignable to type 'number'.", "failed"},
		{"tsc error after echo ok", "ok\nsrc/app.tsx(3,1): error TS1005: ';' expected.", "failed"},

		// colors from a terminal
		{"colored go ok", "\x1b[32mok\x1b[0m  \texample.com/pkg\t0.5s", "passed"},
		{"colored vitest fail", "\x1b[2m Test Files \x1b[22m \x1b[1m\x1b[31m1 failed\x1b[39m\x1b[22m\x1b[2m | \x1b[22m\x1b[1m\x1b[32m3 passed\x1b[39m\x1b[22m\x1b[90m (4)\x1b[39m", "failed"},
		{"colored pytest pass", "\x1b[32m===== \x1b[32m\x1b[1m14 passed\x1b[0m\x1b[32m in 0.21s\x1b[0m\x1b[32m =====\x1b[0m", "passed"},

		// not a test run
		{"git push", "To https://github.com/me/app.git\n   c10e92f..3830e85  main -> main\nok main", ""},
		{"script audit", "ok        friends.sh\nNO FALLBACK status-all.sh", ""},
		{"git apply", "ok\nerror: No valid patches in input (allow with \"--allow-empty\")", ""},
		{"bare OK", "OK", ""},
		{"no tests ran", "# tests 0\n# pass 0\n# fail 0", ""},
	}
	for _, c := range cases {
		if got := RunOutputVerdict(c.out); got != c.want {
			t.Errorf("%s: RunOutputVerdict(%q) = %q, want %q", c.name, c.out, got, c.want)
		}
	}
}

// colorLines puts a color code in front of every line and resets it at the end,
// the way a terminal capture keeps a runner's colors.
func colorLines(out string) string {
	lines := strings.Split(out, "\n")
	for i, line := range lines {
		lines[i] = "\x1b[1;32m" + line + "\x1b[0m"
	}
	return strings.Join(lines, "\n")
}

func FuzzRunOutputVerdict(f *testing.F) {
	for _, seed := range []string{
		"ok  \texample.com/pkg\t1m23.456s",
		"Ran 14 tests in 0.021s\n\nOK",
		"Ran 14 tests in 0.021s\n\nFAILED (failures=1)",
		" Test Files  1 failed | 33 passed (34)",
		"# pass 2\n# fail 1",
		"src/app.ts(12,5): error TS2322: x",
		"ok main",
		"\x1b[31mFAIL\x1b[0m\texample.com/pkg",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, out string) {
		got := RunOutputVerdict(out)
		if got != "" && got != "passed" && got != "failed" {
			t.Fatalf("RunOutputVerdict(%q) = %q", out, got)
		}
		if strings.Contains(out, "\x1b") {
			return
		}
		if colored := RunOutputVerdict(colorLines(out)); colored != got {
			t.Fatalf("colors changed the verdict of %q: %q, colored %q", out, got, colored)
		}
	})
}
