package sources

import (
	"regexp"
	"strings"
)

// The verdict lines a test or build runner prints. A runner says how it went
// in a shape it owns, and that shape is what gets read — never the body of the
// output.
var (
	goFailRE = regexp.MustCompile(`(?m)^(--- FAIL: |FAIL[ \t]|FAIL$|# \S+ \[build failed\]|vet: )`)
	// `ok` has to carry what `go test` prints after it — the package and either
	// an elapsed time or `(cached)`. Accepting the bare word read `ok main`
	// from a `git push` and `ok  friends.sh` from a shell script audit as
	// passing test runs, two of sixteen in a hand-read sample.
	// A run of a minute or more prints `1m23.456s` or `1h2m3s`.
	goPassRE = regexp.MustCompile(`(?m)(^ok[ \t]+\S+[ \t]+(\(cached\)|(\d+h)?(\d+m)?[0-9.]+m?s)|^PASS$|^--- PASS: |^\?[ \t]+\S+[ \t]+\[no test files\])`)
	// `FAILED \S+` also covers unittest's `FAILED (failures=1)`.
	pyFailRE = regexp.MustCompile(`(?m)^(=+ .*\b\d+ (failed|error|errors)\b|FAILED \S+)`)
	// pytest's banner, or unittest's `Ran N tests in Xs` followed by `OK`.
	pyPassRE = regexp.MustCompile(`(?m)(^=+ .*\b\d+ passed\b|^Ran \d+ tests? in [0-9.]+s[ \t]*\n[ \t]*\n?OK\b)`)
	// Jest's `Tests:` and `Test Suites:`, Vitest's indented `Test Files` and
	// `Tests` lines, and node:test's `# fail N` (TAP) or `ℹ fail N` (spec).
	jsFailRE = regexp.MustCompile(`(?m)^(Tests:\s+\d+ failed|Test Suites:\s+\d+ failed|[ \t]*(Test Files|Tests)  +\d+ failed\b|(# |ℹ )fail [1-9]\d*$)`)
	jsPassRE = regexp.MustCompile(`(?m)^(Tests:\s+.*\d+ passed|Test Suites:\s+.*\d+ passed|[ \t]*(Test Files|Tests)  +\d+ passed\b|(# |ℹ )pass [1-9]\d*$)`)
	// Cargo's own shapes, not a bare `error:` — that one read `error: No valid
	// patches in input` from a `git apply` as a failing test run.
	rustFailRE  = regexp.MustCompile(`(?m)^(error\[E\d+\]: |error: (could not compile|test failed)|test result: FAILED)`)
	rustPassRE  = regexp.MustCompile(`(?m)^test result: ok\.`)
	wrapPassRE  = regexp.MustCompile(`(?m)^Go test: \d+ passed`)
	compileFail = regexp.MustCompile(`(?m)^\S+\.(go|py|ts|tsx|js|rs|java|kt|swift):\d+:\d+: `)
	// tsc writes `src/app.ts(12,5): error TS2322: `.
	tscFailRE = regexp.MustCompile(`(?m)^\S+\.(ts|tsx|mts|cts|js|jsx)\(\d+,\d+\): error TS\d+: `)
	// A run captured from a terminal keeps its colors, and a color code in
	// front of a verdict line hides it from every `^` above.
	ansiRE = regexp.MustCompile(`\x1b\[[0-9;?]*[\x20-\x2f]*[\x40-\x7e]`)
)

// RunOutputVerdict reads a runner's own verdict out of the output a run left
// behind: "failed", "passed", or "" when the output has no verdict line. A
// compiler error counts as a failure: the suite did not run, which is not a
// pass by any reading.
//
// The order matters. `go build` prints nothing on success, so an agent's own
// `echo ok` in the same pipeline sits above a compile error in the same output
// — the failure has to win.
func RunOutputVerdict(out string) string {
	if strings.Contains(out, "\x1b[") {
		out = ansiRE.ReplaceAllString(out, "")
	}
	switch {
	case goFailRE.MatchString(out), pyFailRE.MatchString(out), jsFailRE.MatchString(out),
		rustFailRE.MatchString(out), compileFail.MatchString(out), tscFailRE.MatchString(out):
		return "failed"
	case goPassRE.MatchString(out), pyPassRE.MatchString(out), jsPassRE.MatchString(out),
		rustPassRE.MatchString(out), wrapPassRE.MatchString(out):
		return "passed"
	}
	return ""
}
