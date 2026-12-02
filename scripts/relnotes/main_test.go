package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sample = `# Changelog

## [Unreleased]

### Added
- something not out yet

## [0.18.0] - 2026-08-22

Two new harnesses, and a recall path rebuilt.

### Added
- omp is the nineteenth harness (#1455)

## [0.17.3] - 2026-08-19

### Fixed
- a thing (#1400)

[Unreleased]: https://github.com/vshulcz/deja-vu/compare/v0.18.0...HEAD
[0.18.0]: https://github.com/vshulcz/deja-vu/compare/v0.17.3...v0.18.0
[0.17.3]: https://github.com/vshulcz/deja-vu/releases/tag/v0.17.3
`

func TestSectionStopsAtTheNextVersion(t *testing.T) {
	got := Section(sample, "0.18.0")
	if !strings.HasPrefix(got, "Two new harnesses") {
		t.Fatalf("section does not start with the lede:\n%s", got)
	}
	if strings.Contains(got, "0.17.3") || strings.Contains(got, "a thing") {
		t.Fatalf("section ran into the next release:\n%s", got)
	}
	if strings.Contains(got, "not out yet") {
		t.Fatalf("section picked up Unreleased:\n%s", got)
	}
}

// The tag carries a v; the changelog heading does not.
func TestSectionAcceptsATag(t *testing.T) {
	if Section(sample, "v0.18.0") != Section(sample, "0.18.0") {
		t.Fatal("v-prefixed tag returned a different section")
	}
}

// A release cut before its changelog entry lands must not fail the release.
func TestMissingSectionIsEmptyNotAnError(t *testing.T) {
	if got := Section(sample, "9.9.9"); got != "" {
		t.Fatalf("unknown version returned %q", got)
	}
}

// The real file is what ships, so it is the one that has to parse.
func TestTheRepositoryChangelogHasABodyForEveryRelease(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "CHANGELOG.md"))
	if err != nil {
		t.Fatal(err)
	}
	if err := checkSections(string(b)); err != nil {
		t.Fatal(err)
	}
	if s := Section(string(b), "0.18.0"); !strings.Contains(s, "###") {
		t.Fatalf("0.18.0 section looks wrong:\n%s", s)
	}
}

func TestCheckSectionsCatchesEmptyAndMissingLinks(t *testing.T) {
	if err := checkSections(sample); err != nil {
		t.Fatalf("sample changelog with compare and tag links failed: %v", err)
	}

	missingLink := strings.ReplaceAll(sample, "[0.17.3]: https://github.com/vshulcz/deja-vu/releases/tag/v0.17.3\n", "")
	if err := checkSections(missingLink); err == nil || !strings.Contains(err.Error(), "missing compare links: 0.17.3") {
		t.Fatalf("got err %v, want missing compare links: 0.17.3", err)
	}

	emptyBody := strings.Replace(sample, "## [0.18.0]", "## [0.19.0] - 2026-08-23\n\n## [0.18.0]", 1) +
		"[0.19.0]: https://github.com/vshulcz/deja-vu/compare/v0.18.0...v0.19.0\n"
	if err := checkSections(emptyBody); err == nil || !strings.Contains(err.Error(), "no body: 0.19.0") {
		t.Fatalf("got err %v, want no body: 0.19.0", err)
	}

	bothBad := strings.Replace(sample, "## [0.18.0]", "## [0.19.0] - 2026-08-23\n\n## [0.18.0]", 1)
	if err := checkSections(bothBad); err == nil || !strings.Contains(err.Error(), "no body: 0.19.0") || !strings.Contains(err.Error(), "missing compare links: 0.19.0") {
		t.Fatalf("got err %v, want both empty body and missing link for 0.19.0", err)
	}
}

func TestRequireSectionRequiresNonEmptyBodyAndValidLinks(t *testing.T) {
	got, err := requireSection(sample, "v0.18.0")
	if err != nil {
		t.Fatalf("requireSection(v0.18.0): %v", err)
	}
	if !strings.HasPrefix(got, "Two new harnesses") {
		t.Fatalf("unexpected section:\n%s", got)
	}
	if _, err := requireSection(sample, "0.99.0"); err == nil || !strings.Contains(err.Error(), "0.99.0") {
		t.Fatalf("got err %v, want error naming 0.99.0", err)
	}
	missingLink := strings.ReplaceAll(sample, "[0.17.3]: https://github.com/vshulcz/deja-vu/releases/tag/v0.17.3\n", "")
	if _, err := requireSection(missingLink, "0.18.0"); err == nil || !strings.Contains(err.Error(), "0.17.3") {
		t.Fatalf("got err %v, want error naming missing compare link 0.17.3", err)
	}
}

func TestRunCLIModes(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "CHANGELOG.md")
	if err := os.WriteFile(p, []byte(sample), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := run([]string{"-changelog", p, "-check"}, &out); err != nil {
		t.Fatalf("run -check: %v", err)
	}

	out.Reset()
	if err := run([]string{"-changelog", p, "-require", "v0.18.0"}, &out); err != nil {
		t.Fatalf("run -require v0.18.0: %v", err)
	}
	if !strings.HasPrefix(out.String(), "Two new harnesses") {
		t.Fatalf("run -require output = %q", out.String())
	}

	if err := run([]string{"-changelog", p, "-require", "0.99.0"}, &out); err == nil {
		t.Fatal("run -require 0.99.0 succeeded, want error")
	}

	out.Reset()
	if err := run([]string{"-changelog", p, "0.18.0"}, &out); err != nil {
		t.Fatalf("run 0.18.0: %v", err)
	}
	if !strings.HasPrefix(out.String(), "Two new harnesses") {
		t.Fatalf("run positional output = %q", out.String())
	}

	if err := run([]string{"-changelog", p}, &out); err == nil {
		t.Fatal("run without positional arg succeeded, want usage error")
	}
	if err := run([]string{"-changelog", filepath.Join(dir, "missing.md"), "-check"}, &out); err == nil {
		t.Fatal("run on missing file succeeded, want error")
	}
	if err := run([]string{"-unknown-flag"}, &out); err == nil {
		t.Fatal("run with unknown flag succeeded, want flag parse error")
	}
}
