package sources

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/ospaths"
)

// omp (Oh My Pi, github.com/can1357/oh-my-pi) is a pi-lineage coding agent.
// It keeps pi-format JSONL transcripts under its session root:
//
//	~/.omp/agent/sessions/<encoded-project>/<ISO-timestamp>_<uuid>.jsonl
//
// The transcript shape is the same one pi and OpenClaw write — a `session`
// header line carrying id/timestamp/cwd, then typed `message` events — so the
// shared parsePiShaped reader does the work. omp's project directories use
// Claude Code's single-dash encoding (e.g. `-Code-pleasure-course`), and the
// session header carries a real `cwd`, so the header cwd is promoted to the
// project key (useHeaderCwd=true) rather than decoding the lossy directory
// name.
//
// That root is not the only one. A named profile (`omp --profile <name>`,
// `OMP_PROFILE`) relocates the whole user scope, sessions included, and an
// existing `omp` directory under XDG_DATA_HOME relocates it again — verified by
// running omp 17.4.1 both ways and following where the transcript landed. Under
// XDG the `agent` segment is gone: `$XDG_DATA_HOME/omp/sessions/...`.
//
// Reading only the default profile is the failure deja can least afford: the
// store is there, the sessions are there, and the answer is an empty history
// with nothing said about why.

// OmpConfigDir is the omp configuration directory.
func OmpConfigDir() string { return filepath.Join(Home(), ".omp", "agent") }

// OmpRoot returns the default profile's session root, overridable via
// DEJA_OMP_ROOT. When the override is set it is the only root read: a test or a
// relocated install means that directory and not this machine's profiles.
func OmpRoot() string {
	if p := ompRootOverride(); p != "" {
		return p
	}
	return filepath.Join(OmpConfigDir(), "sessions")
}

// ompRootOverride is DEJA_OMP_ROOT trimmed, with a leading ~ expanded and the
// result cleaned, or "" when the variable is unset or blank. Cleaning matters
// because underOmpRoot appends a separator to the root: a value written with a
// trailing slash would otherwise turn into a "//" prefix no file carries.
func ompRootOverride() string {
	v := strings.TrimSpace(os.Getenv("DEJA_OMP_ROOT"))
	if v == "" {
		return ""
	}
	return filepath.Clean(expandTilde(v))
}

// OmpSessionRoots is every session root omp may write to on this machine: the
// default profile, each named profile, and their XDG counterparts when the user
// has moved omp's data there.
func OmpSessionRoots() []string {
	if p := ompRootOverride(); p != "" {
		return []string{p}
	}
	home := filepath.Join(Home(), ".omp")
	roots := []string{filepath.Join(home, "agent", "sessions")}
	roots = append(roots, ompProfileRoots(filepath.Join(home, "profiles"), "agent")...)
	if xdg := ospaths.XDGDataHome(); xdg != "" {
		base := filepath.Join(xdg, "omp")
		if fi, err := os.Stat(base); err == nil && fi.IsDir() {
			roots = append(roots, filepath.Join(base, "sessions"))
			roots = append(roots, ompProfileRoots(filepath.Join(base, "profiles"), "")...)
		}
	}
	return roots
}

// ompProfileRoots lists the session directory of every named profile under
// dir. The middle segment is "agent" under ~/.omp and empty under XDG, which is
// how omp itself lays the two out.
func ompProfileRoots(dir, middle string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		parts := []string{dir, e.Name()}
		if middle != "" {
			parts = append(parts, middle)
		}
		out = append(out, filepath.Join(append(parts, "sessions")...))
	}
	return out
}

// underOmpRoot reports whether p sits under any session root omp may write to.
// The incremental index classifies a changed file by its path, and matching the
// default root alone left profile and XDG transcripts with no kind: read on a
// full build, then every append skipped until the next one. The roots are only
// listed for a path that names omp at all, since every file the index sees
// passes through here.
func underOmpRoot(p string) bool {
	p = filepath.Clean(p)
	if ompRootOverride() == "" && !strings.Contains(strings.ToLower(p), "omp") {
		return false
	}
	for _, root := range OmpSessionRoots() {
		prefix := filepath.Clean(root)
		if !strings.HasSuffix(prefix, string(filepath.Separator)) {
			prefix += string(filepath.Separator)
		}
		if strings.HasPrefix(p, prefix) {
			return true
		}
	}
	return false
}

// OmpSessionFiles lists transcript files under every omp session root.
func OmpSessionFiles() []string {
	var files []string //nolint:prealloc // each root adds an unknown number of files
	for _, root := range OmpSessionRoots() {
		files = append(files, walkFiles(root, func(p string) bool {
			return strings.EqualFold(filepath.Ext(p), ".jsonl")
		})...)
	}
	return files
}

// LoadOmp loads all omp sessions.
func LoadOmp() []model.Session { return parseFiles(OmpSessionFiles(), ParseOmpFile) }

// ParseOmpFile parses a single omp session transcript.
func ParseOmpFile(path string) ([]model.Session, error) {
	return ParseOmpFileFromOffset(path, 0)
}

// ParseOmpFileFromOffset parses an omp transcript starting at a byte offset.
func ParseOmpFileFromOffset(path string, offset int64) ([]model.Session, error) {
	return parsePiShaped(path, offset, "omp", ompProject(path), true)
}

// ompProject attributes a session to its project directory; the header cwd,
// when the session ran with one, overrides inside parsePiShaped. omp encodes
// the project directory with Claude Code's single-dash scheme, so the same
// decoder pi uses resolves it.
//
// The root passed in does not matter here and is left as the default one: a
// transcript sits directly under its project directory, so projectDir returns
// that directory whether or not the file is under the root it was given. A
// per-root lookup was written first and removed after a mutation showed it
// changed nothing — the same project comes out for a profile session either
// way.
func ompProject(path string) string {
	return claudeProjectName(projectDir(OmpRoot(), path))
}
