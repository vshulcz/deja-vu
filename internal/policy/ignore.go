package policy

import (
	"path"
	"strings"

	"github.com/vshulcz/deja-vu/internal/sources"
)

// defaultIgnore is the one directory deja never recalls from without being
// asked: the temp tree a background agent's own runtime makes for itself.
//
// In real-world stores, 207 of the 300 most recent sessions sat under
// .claude/jobs/<id>/tmp with a median of 42 words, and one of them — a one-shot
// transcript of a question — outranked the session that had settled that
// question, because a repeated question matches word for word (#2050).
//
// The system temp directory is deliberately not here. Every Go test's
// t.TempDir() lands under /var/folders on macOS, and a person who starts an
// agent in a mktemp -d is doing real work in a real directory; anyone who wants
// it excluded can say so in the file.
var defaultIgnore = []string{"*/.claude/jobs/*"}

// Ignored reports whether a session recorded at this path, in this project,
// should stay out of recall.
//
// Patterns are shell globs matched against the path and against the project,
// because the harnesses disagree about which one carries the working directory:
// opencode keeps a single database, so its path is the store and the project is
// the directory, while the file-per-session harnesses put the directory in the
// path.
//
// A pattern in the file replaces the default rather than adding to it. Someone
// who writes the key has an opinion about what deja should skip, and silently
// keeping a rule they did not write is the kind of surprise that makes a config
// file untrustworthy — `deja doctor` prints what is in force. That includes
// writing `[]`, which ignores nothing: only an omitted (or null) key, a nil
// slice, means the default (#6885).
func (p Policy) Ignored(sessionPath, project string) bool {
	for _, pat := range p.IgnorePatterns() {
		if matchesAnywhere(pat, sessionPath) || matchesAnywhere(pat, project) {
			return true
		}
	}
	return false
}

// matchesAnywhere is path.Match with the leniency a person expects from a
// directory rule: a bare fragment matches anywhere in the string, so
// "*/.claude/jobs/*" catches the tree wherever the home directory sits.
func matchesAnywhere(pattern, s string) bool {
	if s == "" {
		return false
	}
	// Both sides in the one spelling. A rule is a directory rule and is
	// written with forward slashes; a session path on Windows carries
	// backslashes, and compared as they are the rule matched nothing there —
	// so a tree deja was told not to recall was recalled on every surface
	// (#2808). Normalising the rule too means someone who writes it the
	// Windows way is understood as well.
	pattern = strings.ReplaceAll(pattern, `\`, "/")
	s = strings.ReplaceAll(s, `\`, "/")
	// A rule with a ** segment is answered by the segment walk alone. Falling
	// through to the literal fallback below would read "tmp/**" as the
	// substring "tmp/" and match "notmp/s.jsonl".
	if strings.Contains(pattern, "**") {
		if pat, kind := parseGlobstar(pattern); kind == globstarRule {
			return matchGlobstar(pat, s)
		} else if kind == globstarWildcards {
			return false
		}
	}
	if ok, err := path.Match(pattern, s); err == nil && ok {
		return true
	}
	// A glob only matches the whole string, and a session path is longer than
	// the rule that describes it. Fall back to the literal middle of the
	// pattern, which is what a directory rule means.
	if lit := strings.Trim(pattern, "*"); lit != "" && !strings.ContainsAny(lit, "*?[") {
		if strings.Contains(s, lit) {
			return true
		}
		return strings.Contains(decodeCWDSegments(s), lit)
	}
	return false
}

type globstarKind int

const (
	notGlobstar       globstarKind = iota // no segment is exactly "**"
	globstarWildcards                     // "**" with nothing literal beside it
	globstarRule                          // "**" and at least one literal segment
	globstarMalformed                     // a segment path.Match rejects
)

// parseGlobstar splits a rule on "/" when one of its segments is exactly "**".
//
// A rule that is nothing but wildcards (`**`, `**/*`, `*/**`, `**/***`) has no
// literal to anchor it and would match every path, so it matches nothing, as a
// bare "**" always has. A segment is wildcard-only when it holds none but
// `*`, `?` and `[`. A trailing slash makes a directory rule, as in gitignore:
// `**/tmp/` means everything under tmp, the same as `**/tmp/**`.
//
// Segments are validated once here, so the walk never meets path.ErrBadPattern.
func parseGlobstar(pattern string) ([]string, globstarKind) {
	pat := splitOutsideClasses(pattern)
	star, lit := false, false
	for _, seg := range pat {
		if seg == "**" {
			star = true
		} else if strings.Trim(seg, "*?[") != "" {
			lit = true
		}
	}
	if !star {
		return nil, notGlobstar
	}
	if !lit {
		return nil, globstarWildcards
	}
	for _, seg := range pat {
		if _, err := path.Match(seg, ""); err != nil {
			return nil, globstarMalformed
		}
	}
	if n := len(pat); n > 1 && pat[n-1] == "" {
		pat[n-1] = "**"
	}
	return pat, globstarRule
}

// splitOutsideClasses splits a rule on "/" except inside a [...] class, so
// `**/tmp/[^/]*.jsonl` keeps `[^/]*.jsonl` as one segment instead of being cut
// at the slash in the class and then rejected as malformed, which would
// silently turn the globstar off. An unterminated class runs to the end of the
// rule; path.Match rejects that segment and the rule matches nothing.
func splitOutsideClasses(pattern string) []string {
	var out []string
	start, inClass := 0, false
	for i := range len(pattern) {
		switch c := pattern[i]; {
		case c == '[':
			inClass = true
		case c == ']':
			inClass = false
		case c == '/' && !inClass:
			out = append(out, pattern[start:i])
			start = i + 1
		}
	}
	return append(out, pattern[start:])
}

// matchGlobstar matches the parsed rule against s segment by segment, where a
// "**" segment stands for zero or more whole directories and every other
// segment is a path.Match glob that cannot cross a separator. The rule is a
// fragment, so it may begin at any segment of s or of its decoded spelling.
func matchGlobstar(pat []string, s string) bool {
	if matchSegments(pat, strings.Split(strings.TrimSuffix(s, "/"), "/")) {
		return true
	}
	if d := decodeCWDSegments(s); d != s {
		return matchSegments(pat, strings.Split(strings.TrimSuffix(d, "/"), "/"))
	}
	return false
}

// matchSegments is the usual two-pointer wildcard walk, remembering only the
// last "**" so the cost stays O(len(pat)*len(segs)) and never backtracks
// exponentially. The walk begins with an implicit "**", which is how the rule
// may start at any segment without a loop over the starts.
//
// As in gitignore, a trailing "**" means everything inside: it must take at
// least one segment, so "tmp/**" does not match "tmp" itself. The segments
// were validated by parseGlobstar, so path.Match cannot fail here.
func matchSegments(pat, segs []string) bool {
	pi, si := 0, 0
	starP, starS := -1, 0
	for si < len(segs) {
		if pi < len(pat) && pat[pi] == "**" {
			starP, starS = pi, si
			pi++
			continue
		}
		if pi < len(pat) {
			if ok, _ := path.Match(pat[pi], segs[si]); ok {
				pi++
				si++
				continue
			}
		}
		starS++
		pi, si = starP+1, starS
	}
	// A "**" still unread here would have taken nothing, which for a trailing
	// one is the directory itself rather than what is inside it.
	return pi == len(pat)
}

// decodeCWDSegments spells out the directories a harness folded into one name.
//
// omp, claude and the stores shaped like them record a session under a
// directory whose name is the working directory with its separators replaced by
// dashes — `-.claude-jobs-<id>-tmp-dsh-work`. A directory rule written the way
// a person writes it cannot match that, so the tree deja is told to keep out of
// recall stayed in: In real-world stores, 12 of the 317 rows naming a job
// tree were served, all of them from a harness that encodes this way (#3746).
//
// Only a segment that begins with a dash is decoded, which is what these
// encoders produce because the path they encode begins with a separator. A file
// or directory that merely has dashes in it — `my-jobs-list.jsonl` — is left
// alone, so a rule cannot reach further than the person who wrote it meant.
//
// Claude Code on Windows has no leading separator to turn into a dash; the
// drive's `:\` becomes `--` instead, so `C--Users-alex-src` is
// `C:/Users/alex/src`, with the letter upper-cased so a rule written `C:/Users`
// agrees with a slug written `c--Users`. What follows the drive is decoded
// exactly as the Unix form is, so `C---config` is `C:/.config`.
//
// A drive slug has no leading dash to mark it, and `C--foo-private` is also a
// perfectly ordinary directory name. It is therefore decoded only where the
// code knows it is looking at an encoded project: the directory directly under
// the Claude projects root (see claudeProjectsDir), or a string that is nothing
// but the slug with at least one component after the drive (a project name).
// `/home/u/src/C--foo-private/s.jsonl` stays as it is.
//
// The whole-string form has a known, accepted ambiguity: an unrelated Unix
// project literally named `C--x` is read as `C:/x`. That is the same loss the
// Unix decoding already has — a directory literally named `-home-my-app`, in
// the middle of a path, is read as `/home/my/app` — and both come from an
// encoding that cannot tell a dash from a separator.
//
// The encoding is lossy, and both forms share the loss: `-` stands for `/`, for
// `.` and for a literal dash, so `--` is read as `/.` here as it always was for
// `-home-u--claude`, and `alex--config` cannot be told from `alex/.config`.
func decodeCWDSegments(s string) string {
	if !strings.Contains(s, "/-") && !strings.HasPrefix(s, "-") && !strings.Contains(s, "--") {
		return s
	}
	parts := strings.Split(s, "/")
	root := ""
	for i, seg := range parts {
		last := i == len(parts)-1
		if isDriveSlug(seg) {
			underRoot := false
			if !last && i > 0 {
				if root == "" {
					root = claudeProjectsDir()
				}
				underRoot = parts[i-1] == root
			}
			if len(parts) == 1 || underRoot {
				parts[i] = string(seg[0]&^0x20) + ":" + decodeDashes(seg[2:])
				continue
			}
		}
		if last || !strings.HasPrefix(seg, "-") {
			continue
		}
		parts[i] = decodeDashes(seg)
	}
	return strings.Join(parts, "/")
}

// decodeDashes turns an encoded run into directories. A dot-prefixed directory
// arrives as `--`, since the encoder replaced both the separator and the dot:
// `/.claude` is `--claude`.
func decodeDashes(seg string) string {
	return strings.ReplaceAll(strings.ReplaceAll(seg, "--", "/."), "-", "/")
}

// IgnorePatterns is what is in force, for doctor to print.
func (p Policy) IgnorePatterns() []string {
	if p.Ignore == nil {
		return defaultIgnore
	}
	return p.Ignore
}

// claudeProjectsDir is the name of the directory the Claude loader keeps
// transcripts in: the last element of sources.ClaudeRoot, which honours
// DEJA_CLAUDE_ROOT and CLAUDE_CODE_PROJECT_DIR_NAME exactly as the loader does
// and defaults to `projects`.
func claudeProjectsDir() string {
	return path.Base(strings.ReplaceAll(sources.ClaudeRoot(), `\`, "/"))
}

// isDriveSlug reports whether seg begins with a drive letter and the `--` that
// stands for `:\`, followed by at least one path component, not only dashes.
func isDriveSlug(seg string) bool {
	if len(seg) < 4 || seg[1] != '-' || seg[2] != '-' || strings.Trim(seg[2:], "-") == "" {
		return false
	}
	c := seg[0] | 0x20
	return c >= 'a' && c <= 'z'
}
