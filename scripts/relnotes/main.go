// Command relnotes prints the CHANGELOG section for one version, so a release
// page opens with what changed rather than with an install command.
//
// The section is already written by hand for every release — a lede paragraph
// and the Added/Changed/Fixed lists with their PR numbers. The release notes
// used to carry none of it: goreleaser's header was the install block and the
// body was a machine-generated list of commit subjects. Whoever landed on the
// page from Homebrew or npm read `curl … | sh` first and never learned what the
// release was.
//
//	go run ./scripts/relnotes 0.18.0        # section body, empty if absent
//	go run ./scripts/relnotes -check        # every released tag has a section
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

const changelogPath = "CHANGELOG.md"

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "relnotes: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("relnotes", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	check := fs.Bool("check", false, "verify every version heading has a body")
	require := fs.String("require", "", "verify and print a required version section")
	path := fs.String("changelog", changelogPath, "path to CHANGELOG.md")
	if err := fs.Parse(args); err != nil {
		return err
	}

	body, err := os.ReadFile(*path)
	if err != nil {
		return err
	}

	if *check {
		return checkSections(string(body))
	}

	if *require != "" {
		var s string
		s, err = requireSection(string(body), *require)
		if err != nil {
			return err
		}
		_, err = fmt.Fprint(stdout, s)
		return err
	}

	if fs.NArg() != 1 {
		return errors.New("usage: relnotes <version>")
	}
	// A missing section is not an error without -require: callers without the
	// flag accept empty output when no entry exists yet.
	_, err = fmt.Fprint(stdout, Section(string(body), fs.Arg(0)))
	return err
}

var versionHeading = regexp.MustCompile(`(?m)^## \[([^\]]+)\]`)

// Section returns the body under `## [version]`, without the heading, trimmed.
func Section(changelog, version string) string {
	version = strings.TrimPrefix(version, "v")
	var out []string
	inside := false
	s := bufio.NewScanner(strings.NewReader(changelog))
	s.Buffer(make([]byte, 4096), 1<<20)
	for s.Scan() {
		line := s.Text()
		if m := versionHeading.FindStringSubmatch(line); m != nil {
			if inside {
				break
			}
			inside = strings.TrimPrefix(m[1], "v") == version
			continue
		}
		if inside {
			out = append(out, line)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

// checkSections reports a version heading with no body or no footer compare
// link. An empty section reads on the release page as a release that did
// nothing, and a missing footer link turns the heading into unlinked text.
func checkSections(changelog string) error {
	var empty, missingLinks []string
	for _, m := range versionHeading.FindAllStringSubmatch(changelog, -1) {
		v := m[1]
		if strings.EqualFold(v, "Unreleased") {
			continue
		}
		if Section(changelog, v) == "" {
			empty = append(empty, v)
		}
		if !hasFooterLink(changelog, v) {
			missingLinks = append(missingLinks, v)
		}
	}
	if len(empty) > 0 && len(missingLinks) > 0 {
		return fmt.Errorf("changelog sections with no body: %s; missing compare links: %s",
			strings.Join(empty, ", "), strings.Join(missingLinks, ", "))
	}
	if len(empty) > 0 {
		return fmt.Errorf("changelog sections with no body: %s", strings.Join(empty, ", "))
	}
	if len(missingLinks) > 0 {
		return fmt.Errorf("changelog sections missing compare links: %s", strings.Join(missingLinks, ", "))
	}
	return nil
}

func hasFooterLink(changelog, version string) bool {
	re := regexp.MustCompile(`(?m)^\[` + regexp.QuoteMeta(version) + `\]:\s+https://github\.com/vshulcz/deja-vu/(?:compare/|releases/tag/)\S+\s*$`)
	return re.MatchString(changelog)
}

func requireSection(changelog, version string) (string, error) {
	if err := checkSections(changelog); err != nil {
		return "", err
	}
	v := strings.TrimPrefix(version, "v")
	s := Section(changelog, v)
	if s == "" {
		return "", fmt.Errorf("CHANGELOG.md has no non-empty section for %s", v)
	}
	return s, nil
}
