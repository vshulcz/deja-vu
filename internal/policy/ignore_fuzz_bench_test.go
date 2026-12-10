package policy

import (
	"path"
	"strings"
	"testing"
)

// A rule with ** stands for any number of whole directories, while a single *
// still stops at a separator (#6511).
func TestGlobstarRules(t *testing.T) {
	for _, c := range []struct {
		name, pattern, subject string
		want                   bool
	}{
		{"leading and trailing globstar, one level", "**/tmp/**", "tmp/x", true},
		// As in gitignore, a trailing /** is what is inside, not the directory.
		{"trailing globstar needs something inside", "tmp/**", "x/tmp", false},
		{"trailing globstar, one file inside", "tmp/**", "x/tmp/s.jsonl", true},
		{"trailing globstar, deep inside", "tmp/**", "x/tmp/a/b/s.jsonl", true},
		{"no substring fallback for a prefix", "tmp/**", "notmp/s.jsonl", false},
		{"no substring fallback for a suffix", "**/tmp", "x/tmpfile/s.jsonl", false},
		{"leading globstar names the last segment", "**/tmp", "a/b/tmp", true},
		{"leading globstar, name in the middle", "**/tmp", "a/tmp/s.jsonl", false},
		{"trailing slash is a directory rule", "**/tmp/", "a/tmp/s.jsonl", true},
		{"trailing slash, deep", "**/tmp/", "/h/a/tmp/b/c.jsonl", true},
		{"trailing slash, the directory itself", "**/tmp/", "a/tmp", false},
		{"trailing slash, name only a prefix", "**/tmp/", "a/tmpx/s.jsonl", false},
		{"trailing slash on the subject", "**/tmp/**", "a/tmp/", false},
		{"only wildcards: globstar and star", "**/*", "a/b/c", false},
		{"only wildcards: star and globstar", "*/**", "a/b/c", false},
		{"only wildcards: globstar and stars", "**/***", "a/b/c", false},
		{"only wildcards: question mark", "**/?/**", "a/b/c", false},
		{"only wildcards: trailing slash", "**/", "a/b/c", false},
		{"only wildcards: two globstars", "**/**", "a/b/c", false},
		{"** inside a segment is an ordinary glob", "x**/tmp", "xy/tmp", true},
		{"** inside a segment stays in it", "x**y", "x/y", false},
		{"a star segment beside a literal", "**/*.jsonl", "a/b/c.jsonl", true},
		{"leading and trailing globstar, deep", "**/tmp/**", "a/b/tmp/c/d.jsonl", true},
		{"absolute path", "**/tmp/**", "/home/u/tmp/c/d.jsonl", true},
		{"no tmp directory", "**/tmp/**", "a/b/temp/c/d.jsonl", false},
		{"tmp only as part of a name", "**/tmp/**", "a/mytmp/c.jsonl", false},
		{"globstar matches zero directories", "vendor/**/cache/*.jsonl", "vendor/cache/x.jsonl", true},
		{"globstar matches several", "vendor/**/cache/*.jsonl", "vendor/a/b/cache/x.jsonl", true},
		{"fragment inside an absolute path", "vendor/**/cache/*.jsonl", "/src/vendor/a/cache/x.jsonl", true},
		{"single star does not cross a separator", "vendor/**/cache/*.jsonl", "vendor/cache/a/x.jsonl", false},
		{"wrong extension", "vendor/**/cache/*.jsonl", "vendor/a/cache/x.json", false},
		{"backslash subject", "**/tmp/**", `C:\Users\u\tmp\s.jsonl`, true},
		{"backslash rule", `vendor\**\cache\*.jsonl`, "vendor/a/cache/x.jsonl", true},
		{"backtracking over repeated names", "**/a/**/b/c", "a/a/a/x/b/b/c", true},
		{"backtracking miss", "**/a/**/b/c", "a/a/a/x/b/b/d", false},
		{"a class holding a slash does not disable globstar", "**/tmp/[^/]*.jsonl", "/h/a/b/tmp/x.jsonl", true},
		{"a class holding a slash, deep miss", "**/tmp/[^/]*.jsonl", "/h/tmp/a/x.jsonl", false},
		{"a class holding a slash, mid-rule", "vendor/[a/]x/**", "vendor/ax/y/z", true},
		{"unterminated class with a slash", "**/[a/b", "x/[a/b", false},
		{"malformed segment matches nothing", "**/[a/**", "x/[a/y", false},
		{"single star rule unchanged", "*/.claude/jobs/*", "/home/u/.claude/jobs/1/tmp", true},
		{"globstar against the decoded directory", "**/.claude/jobs/**", "/h/.claude/projects/-home-u--claude-jobs-9f-tmp/1.jsonl", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := matchesAnywhere(c.pattern, c.subject); got != c.want {
				t.Errorf("matchesAnywhere(%q, %q) = %v, want %v", c.pattern, c.subject, got, c.want)
			}
		})
	}
}

// Claude Code on Windows encodes C:\Users\alex\src as C--Users-alex-src.
func TestWindowsDriveSlugs(t *testing.T) {
	t.Setenv("DEJA_CLAUDE_ROOT", "")
	t.Setenv("CLAUDE_CODE_PROJECT_DIR_NAME", "")
	for _, c := range []struct{ in, want string }{
		{"C--Users-alex-src", "C:/Users/alex/src"},
		{"c--Users-alex-src", "C:/Users/alex/src"},
		{"C---config", "C:/.config"},
		{"C---config-x", "C:/.config/x"},
		{"/h/.claude/projects/c---config/s.jsonl", "/h/.claude/projects/C:/.config/s.jsonl"},
		// Ambiguous by construction, and read as the Unix form reads it.
		{"C--alex--config", "C:/alex/.config"},
		{"-home-alex--config", "-home-alex--config"},
		{"/p/-home-alex--config/s.jsonl", "/p//home/alex/.config/s.jsonl"},
		// An ordinary directory that looks like a slug, anywhere but under a
		// projects root, is left alone.
		{"/home/u/src/C--foo-private/s.jsonl", "/home/u/src/C--foo-private/s.jsonl"},
		{"C--foo-private/s.jsonl", "C--foo-private/s.jsonl"},
		{"/h/.claude/projects/C--foo/s.jsonl", "/h/.claude/projects/C:/foo/s.jsonl"},
		{"projects/C--foo", "projects/C--foo"},
		{"/h/.claude/projects/C--Users-alex-src/s.jsonl", "/h/.claude/projects/C:/Users/alex/src/s.jsonl"},
		{"/h/.claude/projects/C--Users-alex--config-x/s.jsonl", "/h/.claude/projects/C:/Users/alex/.config/x/s.jsonl"},
		// Not a drive: two letters, no letter, a file name, a Unix slug.
		{"CC--x", "CC--x"},
		{"1--x", "1--x"},
		{"/p/C--x.jsonl", "/p/C--x.jsonl"},
		{"/p/C--", "/p/C--"},
		{"C---", "C---"},
		{"/h/.claude/projects/C---/s.jsonl", "/h/.claude/projects/C---/s.jsonl"},
		{"-home-alex", "-home-alex"},
		{"/p/-home-alex/s.jsonl", "/p//home/alex/s.jsonl"},
	} {
		if got := decodeCWDSegments(c.in); got != c.want {
			t.Errorf("decodeCWDSegments(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// The directory a slug must sit under is the one the Claude loader reads.
func TestDriveSlugCustomProjectsDir(t *testing.T) {
	slug := "/h/.claude/sessions/C--Users-alex-src/s.jsonl"
	dec := "/h/.claude/sessions/C:/Users/alex/src/s.jsonl"
	t.Setenv("DEJA_CLAUDE_ROOT", "")
	t.Setenv("CLAUDE_CODE_PROJECT_DIR_NAME", "")
	if got := decodeCWDSegments(slug); got != slug {
		t.Errorf("default dir: decoded %q to %q", slug, got)
	}
	t.Setenv("CLAUDE_CODE_PROJECT_DIR_NAME", " sessions ")
	if got := decodeCWDSegments(slug); got != dec {
		t.Errorf("custom dir name: got %q, want %q", got, dec)
	}
	old := "/h/.claude/projects/C--Users-alex-src/s.jsonl"
	if got := decodeCWDSegments(old); got != old {
		t.Errorf("custom dir name still decoded under projects: %q", got)
	}
	t.Setenv("CLAUDE_CODE_PROJECT_DIR_NAME", "")
	t.Setenv("DEJA_CLAUDE_ROOT", "/data/claude-store")
	custom := "/data/claude-store/C--Users-alex-src/s.jsonl"
	if got := decodeCWDSegments(custom); got != "/data/claude-store/C:/Users/alex/src/s.jsonl" {
		t.Errorf("custom root: got %q", got)
	}
	t.Setenv("DEJA_CLAUDE_ROOT", `D:\store\cc`)
	if got := decodeCWDSegments("/x/cc/C--a-b/s.jsonl"); got != "/x/cc/C:/a/b/s.jsonl" {
		t.Errorf("windows-style root: got %q", got)
	}
	p := Policy{Ignore: []string{"C:/Users/alex/src"}}
	t.Setenv("DEJA_CLAUDE_ROOT", "")
	t.Setenv("CLAUDE_CODE_PROJECT_DIR_NAME", "sessions")
	if !p.Ignored(slug, "") {
		t.Error("rule missed a slug under the custom projects dir")
	}
}

// A drive-dash directory is C:/.config, and a policy rule for it holds.
func TestIgnoredDotConfigDrive(t *testing.T) {
	t.Setenv("DEJA_CLAUDE_ROOT", "")
	t.Setenv("CLAUDE_CODE_PROJECT_DIR_NAME", "")
	p := Policy{Ignore: []string{"C:/.config"}}
	if !p.Ignored("/h/.claude/projects/C---config/s.jsonl", "") {
		t.Error("path under C---config was not ignored")
	}
	if !p.Ignored("", "C---config") {
		t.Error("project C---config was not ignored")
	}
	if p.Ignored("/h/.claude/projects/C---other/s.jsonl", "C---other") {
		t.Error("C---other was ignored")
	}
}

func TestWindowsSlugRules(t *testing.T) {
	t.Setenv("DEJA_CLAUDE_ROOT", "")
	t.Setenv("CLAUDE_CODE_PROJECT_DIR_NAME", "")
	p := Policy{Ignore: []string{"C:/Users/alex/src", "**/vendor/**"}}
	for _, c := range []struct {
		path, project string
		want          bool
	}{
		{"/h/.claude/projects/C--Users-alex-src/s.jsonl", "", true},
		{"", "C--Users-alex-src", true},
		{"/h/.claude/projects/C--Users-bob-src/s.jsonl", "", false},
		{"/h/.claude/projects/CC--Users-alex-src/s.jsonl", "", false},
		{"/h/.claude/projects/C--x-vend-y/s.jsonl", "", false},
		{"/h/.claude/projects/C--x-vendor-y/s.jsonl", "", true},
		{"/h/a/vendor/b/s.jsonl", "", true},
		{"/h/.claude/projects/c--Users-alex-src/s.jsonl", "", true},
	} {
		if got := p.Ignored(c.path, c.project); got != c.want {
			t.Errorf("Ignored(%q, %q) = %v, want %v", c.path, c.project, got, c.want)
		}
	}
}

// An ordinary directory named like a drive slug is not decoded, so a rule for
// the directories it would spell cannot reach it.
func TestDriveLookalikeIsNotDecoded(t *testing.T) {
	t.Setenv("DEJA_CLAUDE_ROOT", "")
	t.Setenv("CLAUDE_CODE_PROJECT_DIR_NAME", "")
	p := Policy{Ignore: []string{"*/private/*"}}
	if p.Ignored("/home/u/src/C--foo-private/s.jsonl", "") {
		t.Error("an ordinary directory was read as a drive slug")
	}
	if !p.Ignored("/h/.claude/projects/C--foo-private/s.jsonl", "") {
		t.Error("a real slug under projects was not decoded")
	}
}

var fuzzPatterns = []string{
	"*/.claude/jobs/*", "**/tmp/**", "vendor/**/cache/*.jsonl", `a\**\b`,
	"C:/Users/alex/src", "[", "**", "", "*/ci-*/repo/*", "tmp/**", "**/tmp/", "**/*",
}

// legacyMatch is matchesAnywhere as it was at HEAD~1, before globstars and
// drive slugs, copied verbatim apart from its name and the normalisation of
// separators, which the caller does for it.
func legacyMatch(pattern, s string) bool {
	if s == "" {
		return false
	}
	if ok, err := path.Match(pattern, s); err == nil && ok {
		return true
	}
	if lit := strings.Trim(pattern, "*"); lit != "" && !strings.ContainsAny(lit, "*?[") {
		return strings.Contains(s, lit) || strings.Contains(legacyDecodeCWDSegments(s), lit)
	}
	return false
}

// legacyDecodeCWDSegments is the HEAD~1 decoder: only leading-dash directories.
func legacyDecodeCWDSegments(s string) string {
	if !strings.Contains(s, "/-") && !strings.HasPrefix(s, "-") {
		return s
	}
	parts := strings.Split(s, "/")
	for i, seg := range parts {
		if i == len(parts)-1 || !strings.HasPrefix(seg, "-") {
			continue
		}
		parts[i] = strings.ReplaceAll(strings.ReplaceAll(seg, "--", "/."), "-", "/")
	}
	return strings.Join(parts, "/")
}

// noDriveDecoding reports that decodeCWDSegments leaves s to the legacy rules:
// no segment is a drive slug, so the oracle applies.
func noDriveDecoding(s string) bool {
	for _, seg := range strings.Split(s, "/") {
		if isDriveSlug(seg) {
			return false
		}
	}
	return true
}

// FuzzPolicyIgnored checks that no pattern or path panics, that spelling
// separators with / or \ never changes the answer, and that a rule without **
// answers as it did before globstars: path.Match on the whole string, or the
// literal fallback.
func FuzzPolicyIgnored(f *testing.F) {
	for _, pat := range fuzzPatterns {
		f.Add(pat, "/home/u/.claude/jobs/1/tmp/x.jsonl", "proj")
		f.Add(pat, "C--Users-alex-src/a/b", "C--Users-alex-src")
		f.Add(pat, "/h/-home-u--claude-jobs-9-tmp/s.jsonl", "")
	}
	f.Fuzz(func(t *testing.T, pat, sessionPath, project string) {
		p := Policy{Ignore: []string{pat}}
		got := p.Ignored(sessionPath, project)

		fwd := func(s string) string { return strings.ReplaceAll(s, `\`, "/") }
		back := func(s string) string { return strings.ReplaceAll(fwd(s), "/", `\`) }
		if !strings.Contains(pat, "**") && noDriveDecoding(fwd(sessionPath)) && noDriveDecoding(fwd(project)) {
			want := legacyMatch(fwd(pat), fwd(sessionPath)) || legacyMatch(fwd(pat), fwd(project))
			if got != want {
				t.Fatalf("rule without ** answered %v, legacy %v: pat=%q path=%q project=%q", got, want, pat, sessionPath, project)
			}
		}
		if g := (Policy{Ignore: []string{fwd(pat)}}).Ignored(fwd(sessionPath), fwd(project)); g != got {
			t.Fatalf("forward-slash spelling changed %v to %v: pat=%q path=%q project=%q", got, g, pat, sessionPath, project)
		}
		if g := (Policy{Ignore: []string{back(pat)}}).Ignored(back(sessionPath), back(project)); g != got {
			t.Fatalf("backslash spelling changed %v to %v: pat=%q path=%q project=%q", got, g, pat, sessionPath, project)
		}
	})
}

// BenchmarkPolicyIgnored measures one Ignored call, with allocations, for the
// default rule, a globstar rule and a Windows drive slug.
func BenchmarkPolicyIgnored(b *testing.B) {
	for _, c := range []struct {
		name string
		p    Policy
		path string
		proj string
	}{
		{"default-hit", Policy{}, "/home/u/.claude/jobs/9f0a/tmp/x.jsonl", "p"},
		{"default-miss", Policy{}, "/home/u/src/app/.claude/projects/-home-u-src-app/s.jsonl", "app"},
		{"globstar-hit", Policy{Ignore: []string{"**/tmp/**"}}, "/home/u/a/b/tmp/c/d.jsonl", "p"},
		{"globstar-miss", Policy{Ignore: []string{"vendor/**/cache/*.jsonl"}}, "/home/u/a/b/c/d/e/f/g.jsonl", "p"},
		{"windows-slug", Policy{Ignore: []string{"C:/Users/alex/src"}}, "/h/.claude/projects/C--Users-alex-src/s.jsonl", "p"},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				c.p.Ignored(c.path, c.proj)
			}
		})
	}
}
