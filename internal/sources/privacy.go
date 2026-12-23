package sources

import (
	"bufio"
	"errors"
	"hash/fnv"
	"hash/maphash"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

// ExcludePath is the primary privacy configuration, kept outside the cache.
func ExcludePath() string {
	return filepath.Join(ConfigDir(), "exclude")
}

var excludeFileCache struct {
	mu        sync.Mutex
	path      string
	exists    bool
	size      int64
	mtimeNano int64
	lines     []string
}

func failClosedExcludeLines() []string {
	return []string{"*", harnessExcludePrefix + "*"}
}

func cachedExcludeLines(path string) []string {
	fi, err := os.Stat(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return failClosedExcludeLines()
		}
	}
	exists := err == nil
	var size, mtimeNano int64
	var modTime time.Time
	if exists {
		size = fi.Size()
		modTime = fi.ModTime()
		mtimeNano = modTime.UnixNano()
	}
	excludeFileCache.mu.Lock()
	if excludeFileCache.path == path &&
		excludeFileCache.exists == exists &&
		excludeFileCache.size == size &&
		excludeFileCache.mtimeNano == mtimeNano &&
		(!exists || time.Since(modTime) > 2*time.Second) {
		lines := excludeFileCache.lines
		excludeFileCache.mu.Unlock()
		return lines
	}
	excludeFileCache.mu.Unlock()

	var lines []string
	if exists {
		f, openErr := os.Open(path)
		if openErr != nil {
			if errors.Is(openErr, fs.ErrNotExist) {
				return nil
			}
			return failClosedExcludeLines()
		}
		defer func() { _ = f.Close() }()
		r := bufio.NewReader(f)
		first := true
		for {
			raw, readErr := r.ReadString('\n')
			if readErr != nil && !errors.Is(readErr, io.EOF) {
				return failClosedExcludeLines()
			}
			if first {
				raw = strings.TrimPrefix(raw, "\ufeff")
				first = false
			}
			line := strings.TrimSpace(raw)
			if line != "" && !strings.HasPrefix(line, "#") {
				lines = append(lines, strings.ToLower(line))
			}
			if errors.Is(readErr, io.EOF) {
				break
			}
		}
	}
	if !exists || time.Since(modTime) > 2*time.Second {
		excludeFileCache.mu.Lock()
		excludeFileCache.path = path
		excludeFileCache.exists = exists
		excludeFileCache.size = size
		excludeFileCache.mtimeNano = mtimeNano
		excludeFileCache.lines = lines
		excludeFileCache.mu.Unlock()
	}
	return lines
}

// ExclusionPatterns reads the project globs the user excluded from the index.
func ExclusionPatterns() []string {
	cached := cachedExcludeLines(ExcludePath())
	env := os.Getenv("DEJA_EXCLUDE_PROJECTS")
	if env == "" {
		return append([]string(nil), cached...)
	}
	out := make([]string, len(cached), len(cached)+4)
	copy(out, cached)
	for pattern := range strings.SplitSeq(env, ",") {
		if pattern = strings.TrimSpace(pattern); pattern != "" {
			out = append(out, strings.ToLower(pattern))
		}
	}
	return out
}

// harnessExcludePrefix marks a line in the exclude file that names a store
// rather than a project.
//
// One file rather than two: the reader already keeps their privacy rules here,
// and a store they will never read is the same kind of rule. `harness:opencode`
// reads as what it is beside the project patterns, and a project that happens
// to be called "harness:something" was never addressable by a pattern anyway.
const harnessExcludePrefix = "harness:"

// ExcludedHarnesses is the set of stores the reader has asked deja not to read.
//
// `deja doctor` reports a store it found but could not read as `needs-sqlite3`
// or `needs-zstd`, which names a package to install. For a harness the reader
// does not use, that is advice for a problem they do not have, and there was no
// way to stop it: the exclude file took project patterns only (#3499).
//
// Exact names, not globs. The set is the twenty-five the loader registers and
// `deja sources` prints them, so there is nothing to match loosely against, and
// a typo that silently matched several stores is worse than one that matches
// none.
//
// The prefix is what keeps the two namespaces apart, in both directions: a
// plain `opencode` line is a project pattern and does not exclude the store of
// that name, and a `harness:opencode` line never reaches the project matcher
// (NewExcluder leaves it out).
func ExcludedHarnesses() map[string]bool {
	out := map[string]bool{}
	for _, pattern := range cachedExcludeLines(ExcludePath()) {
		if name, ok := strings.CutPrefix(pattern, harnessExcludePrefix); ok {
			if name = strings.ToLower(strings.TrimSpace(name)); name != "" {
				out[name] = true
			}
		}
	}
	for pattern := range strings.SplitSeq(os.Getenv("DEJA_EXCLUDE_PROJECTS"), ",") {
		pattern = strings.ToLower(strings.TrimSpace(pattern))
		if name, ok := strings.CutPrefix(pattern, harnessExcludePrefix); ok {
			if name = strings.TrimSpace(name); name != "" {
				out[name] = true
			}
		}
	}
	for name := range strings.SplitSeq(os.Getenv("DEJA_EXCLUDE_HARNESSES"), ",") {
		if name = strings.ToLower(strings.TrimSpace(name)); name != "" {
			out[name] = true
		}
	}
	return out
}

// HarnessExcludedIn reports whether name is in an already-loaded ExcludedHarnesses map.
func HarnessExcludedIn(excluded map[string]bool, name string) bool {
	return len(excluded) > 0 && (excluded["*"] || excluded[strings.ToLower(name)])
}

// HarnessExcluded reports whether this store is one of them.
func HarnessExcluded(name string) bool { return HarnessExcludedIn(ExcludedHarnesses(), name) }

// Excluder answers exclusion questions from patterns read once. Sync imports
// ask per record, and re-opening the exclude file for each one costs seconds
// on a large batch.
type Excluder struct{ patterns []string }

// NewExcluder builds an Excluder from the current project patterns. A
// `harness:` line names a store, not a project, so it is left out here and
// read by ExcludedHarnesses instead.
func NewExcluder() Excluder { return Excluder{patterns: projectPatterns()} }

// projectPatterns is ExclusionPatterns less its `harness:` lines.
func projectPatterns() []string {
	var out []string
	for _, pattern := range ExclusionPatterns() {
		if !strings.HasPrefix(pattern, harnessExcludePrefix) {
			out = append(out, pattern)
		}
	}
	return out
}

// Empty reports whether no pattern is set.
func (e Excluder) Empty() bool { return len(e.patterns) == 0 }

// Match reports whether project matches an exclusion pattern.
func (e Excluder) Match(project string) bool {
	// Sync-imported sessions are stored as "imported:<project>"; a glob
	// written for the local name must still match after the trip.
	project = strings.ToLower(project)
	bare := model.BareProject(project)
	for _, pattern := range e.patterns {
		if pattern == "*" {
			return true
		}
		// The substring test reads the bare name: against "imported:payments"
		// a pattern such as "import" would exclude every imported session.
		if strings.Contains(bare, pattern) {
			return true
		}
		// path.Match, not filepath.Match: a project name is a "/"-separated
		// logical name, not a host path, so a glob must match the same way
		// wherever deja runs — filepath.Match reads "\\" as the separator on
		// windows and would not glob a "/"-joined name there.
		if ok, _ := path.Match(pattern, project); ok {
			return true
		}
		if ok, _ := path.Match(pattern, bare); ok {
			return true
		}
	}
	return false
}

// ExcludedProject reports whether project is excluded.
func ExcludedProject(project string) bool { return NewExcluder().Match(project) }

// ExclusionFingerprint identifies the pattern set in force, so an index can
// record which one it was built under.
//
// The patterns only ever ran at ingest, and nothing noticed when they changed:
// setting one and running `deja index` applied nothing and said nothing, while
// the project stayed searchable and kept going out over sync (#1307). Order and
// case do not matter — the same set written differently is the same set, and a
// reshuffled exclude file is not a reason to tell someone to rebuild.
//
// An excluded store counts however it was named: a `harness:` line and
// DEJA_EXCLUDE_HARNESSES both keep it out of the next rebuild, so both are
// written here as the same `harness:<name>` rule.
func ExclusionFingerprint() string {
	rules := projectPatterns()
	for name := range ExcludedHarnesses() {
		rules = append(rules, harnessExcludePrefix+name)
	}
	// "none" rather than an empty string: an index built with no exclusions has
	// recorded that fact, and a manifest written before this existed has not.
	// Collapsing the two would have kept the note silent in the ordinary case —
	// index first, decide a project is private afterwards.
	if len(rules) == 0 {
		return "none"
	}
	sort.Strings(rules)
	h := fnv.New64a()
	for _, p := range rules {
		_, _ = h.Write([]byte(p))
		_, _ = h.Write([]byte{0})
	}
	return strconv.FormatUint(h.Sum64(), 16)
}

// CountSessions reports how many conversations a slice of parsed transcripts
// amounts to. The index keys a session on harness+id, so two transcripts that
// carry one id are one session there — a harness mid-migration writes the same
// conversation to both its old jsonl store and its new sqlite one, and a
// resumed run continues an id in a second file. Counting records instead makes
// a store read as bigger than what deja holds.
func CountSessions(ss []model.Session) int {
	seen := make(map[string]struct{}, len(ss))
	for _, s := range ss {
		seen[s.Key()] = struct{}{}
	}
	return len(seen)
}

// IsMessageRole says whether a record is a message: something said or printed
// in the conversation, as opposed to the command, file, edit and written-line
// records deja derives from tool calls. Every count of messages uses it, so
// index, sources and stats say one number for one store.
func IsMessageRole(role string) bool {
	switch role {
	case RoleCommand, RoleFiles, RoleEdit, RoleWrote:
		return false
	}
	return true
}

// CountMessages counts the messages in these sessions, by IsMessageRole, the
// way the index keeps them: the same message arriving twice in one session —
// a store's two formats of one conversation — is kept once.
//
// The text is keyed by its hash, as the index's own dedupe keys it. Keyed by
// the text itself the set was a second copy of the corpus: 1.3 GB live at the
// peak of a cold build over a 5 GB store, and the build counts three times.
func CountMessages(ss []model.Session) int {
	type msgKey struct {
		session string
		role    string
		sec     int64
		nsec    int
		text    uint64
	}
	seed := maphash.MakeSeed()
	n := 0
	seen := map[msgKey]struct{}{}
	for _, s := range ss {
		session := s.Key()
		for _, m := range s.Messages {
			if !IsMessageRole(m.Role) {
				continue
			}
			k := msgKey{session, m.Role, m.Time.Unix(), m.Time.Nanosecond(), maphash.String(seed, m.Text)}
			if _, ok := seen[k]; ok {
				continue
			}
			seen[k] = struct{}{}
			n++
		}
	}
	return n
}

// FilterSessions drops the sessions whose project is excluded.
func FilterSessions(ss []model.Session) []model.Session {
	ex := NewExcluder()
	if ex.Empty() {
		return ss
	}
	out := make([]model.Session, 0, len(ss))
	for _, s := range ss {
		if !ex.Match(s.Project) {
			out = append(out, s)
		}
	}
	return out
}
