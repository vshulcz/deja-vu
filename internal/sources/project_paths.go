package sources

import (
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/vshulcz/deja-vu/internal/model"
)

// A Claude session takes its project from the directory the transcript lives in,
// which is the directory the agent was started from. Start it from a home
// directory — as anyone running one agent across several repositories does — and
// every session on the machine lands in a single bucket named after that home.
//
// Measured on a real corpus: every Claude session carried one project name, so
// `--project` could not separate seven repositories, and the file relevance work
// in #542 collided across all of them.
//
// The paths a session touched say where the work actually was. Of the sessions
// with project-shaped paths, 8 of 9 have one dominant repository.

// projectFromPaths returns the repository most of a session's file activity
// happened in, or "" when there is no clear winner. A majority is required
// rather than a plurality on purpose: a session that genuinely spans two repos
// should keep its directory-derived name instead of being filed under whichever
// one it touched marginally more.
func projectFromPaths(ms []model.Message) string {
	counts := map[string]int{}
	total := 0
	for _, m := range ms {
		if m.Role != RoleFiles {
			continue
		}
		for p := range strings.SplitSeq(m.Text, "\n") {
			if proj, ok := repoProjectForFile(p); ok {
				counts[proj]++
				total++
			}
		}
	}
	if total < 3 {
		return "" // too little evidence to override anything
	}
	return majorityProject(counts, total)
}

func repoProjectForFile(p string) (string, bool) {
	p = CollapseWorktreePath(strings.TrimSpace(p))
	if p == "" || !filepath.IsAbs(p) || agentScratch(p) {
		return "", false
	}
	root := repoRoot(filepath.Dir(p))
	if root == "" {
		return "", false
	}
	proj := cwdProjectName(root)
	if isHomeOrEmptyProject(proj) {
		return "", false
	}
	return proj, true
}

func majorityProject(counts map[string]int, total int) string {
	best, n := "", 0
	for r, c := range counts {
		if c > n {
			best, n = r, c
		}
	}
	if total == 0 || float64(n) < 0.6*float64(total) {
		return ""
	}
	return best
}

func resolveFallbackProject(s *model.Session) {
	if s == nil || s.Harness == "deja" || !isHomeOrEmptyProject(s.Project) {
		return
	}
	if p := projectFromPaths(s.Messages); p != "" {
		s.Project = p
		s.ProjectFromDir = false
		return
	}
	if p := handoffProject(s.Messages); p != "" {
		s.Project = p
		s.ProjectFromDir = false
		return
	}
	if !hasRole(s.Messages, RoleFiles) {
		if p := projectFromWorkRecords(s.Messages); p != "" {
			s.Project = p
			s.ProjectFromDir = false
			return
		}
	}
	if p := projectFromCommandCD(s.Messages); p != "" {
		s.Project = p
		s.ProjectFromDir = false
	}
}

func hasRole(ms []model.Message, role string) bool {
	for _, m := range ms {
		if m.Role == role {
			return true
		}
	}
	return false
}

func projectFromWorkRecords(ms []model.Message) string {
	counts := map[string]int{}
	total := 0
	for _, m := range ms {
		if m.Role != RoleWrote && m.Role != RoleEdit {
			continue
		}
		pathLine, _, _ := strings.Cut(m.Text, "\n")
		if proj, ok := repoProjectForFile(pathLine); ok {
			counts[proj]++
			total++
		}
	}
	return majorityProject(counts, total)
}

func projectFromCommandCD(ms []model.Message) string {
	counts := map[string]int{}
	total := 0
	for _, m := range ms {
		if m.Role != RoleCommand {
			continue
		}
		cmd := strings.TrimSpace(strings.TrimPrefix(m.Text, "$ "))
		rest := cmd
		switch {
		case strings.HasPrefix(rest, "cd "):
			rest = rest[3:]
		case rest == "cd":
			continue
		case strings.HasPrefix(rest, "cd\t"):
			rest = rest[3:]
		case strings.HasPrefix(rest, "cd --"):
			rest = rest[5:]
		case strings.HasPrefix(rest, "cd -P "):
			rest = rest[6:]
		case strings.HasPrefix(rest, "cd -L "):
			rest = rest[6:]
		case strings.HasPrefix(rest, "cd /d "):
			rest = rest[6:]
		case strings.HasPrefix(rest, "pushd "):
			rest = rest[6:]
		case strings.HasPrefix(rest, "pushd\t"):
			rest = rest[6:]
		default:
			continue
		}
		dir := parseCommandArgToken(rest)
		if dir == "" {
			continue
		}
		dir = CollapseWorktreePath(dir)
		if !filepath.IsAbs(dir) || agentScratch(dir+string(filepath.Separator)) {
			continue
		}
		root := repoRoot(dir)
		if root == "" {
			continue
		}
		proj := cwdProjectName(root)
		if !isHomeOrEmptyProject(proj) {
			counts[proj]++
			total++
		}
	}
	return majorityProject(counts, total)
}

func parseCommandArgToken(s string) string {
	s = strings.TrimLeft(s, " \t")
	if s == "" {
		return ""
	}
	if q := s[0]; q == '\'' || q == '"' {
		// Find the closing quote, respecting backslash escapes.
		closeQ := -1
		for i := 1; i < len(s); i++ {
			if s[i] == '\\' && i+1 < len(s) && s[i+1] == q {
				i++ // skip escaped quote
				continue
			}
			if s[i] == q {
				closeQ = i
				break
			}
		}
		if closeQ >= 0 {
			return s[1:closeQ]
		}
		return ""
	}
	// Handle backslash-escaped space in unquoted tokens.
	s = strings.ReplaceAll(s, `\ `, " ")
	// Handle escaped backslashes: \\" -> " and \\\\ -> \\
	// Only unescape outside of any remaining quote context.
	// Scan for \\ pairs and replace with single \.
	var buf strings.Builder
	i := 0
	for i < len(s) {
		if s[i] == '\\' && i+1 < len(s) && s[i+1] == '\\' {
			buf.WriteByte('\\')
			i += 2
			continue
		}
		buf.WriteByte(s[i])
		i++
	}
	s = buf.String()
	end := strings.IndexAny(s, " \t\r\n;&|")
	if end < 0 {
		return s
	}
	return s[:end]
}

// IsAgentScratchPath reports whether p points into agent scratch, memory,
// cache, or harness metadata directories rather than a user repository file.
// Paths inside `.<dir>/worktrees/<name>` checkouts (excluding `.git`) have that
// worktree prefix stripped before matching harness dot-directories.
func IsAgentScratchPath(p string) bool {
	s := stripWorktreeSegmentsForScratch(slashed(p))
	s = strings.ToLower(s)
	// Match /claude-<digits>/ scratch directories case-insensitively.
	// (e.g. /tmp/claude-1000/, /home/username/.claude/claude-501/).
	// Check for /claude- followed by one or more digits and then / or end-of-string.
	if strings.Contains(s, "/claude-") {
		idx := strings.Index(s, "/claude-")
		rest := s[idx+8:] // after "/claude-"
		// consume digits
		i := 0
		for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
			i++
		}
		if i > 0 && (i == len(rest) || rest[i] == '/') {
			return true
		}
	}
	for _, seg := range []string{
		"/.claude/", "/.gemini/", "/.agents/", "/.codex/",
		"/.qoder/", "/.cursor/", "/.windsurf/", "/.kiro/",
		"/.roo/", "/.cline/", "/.zcode/", "/.codebuddy/", "/.trae/",
		"/scratchpad/", "/tasks/", "/.cache/",
		"/.opencode/", "/.openclaw/", "/.hermes/", "/.goose/",
		"/.kimi/", "/.grok/", "/.devin/", "/.crush/",
	} {
		if strings.Contains(s, seg) {
			return true
		}
	}
	return false
}

func stripWorktreeSegmentsForScratch(s string) string {
	const needle = "/worktrees/"
	for {
		w := strings.Index(s, needle)
		if w <= 0 {
			return s
		}
		dotStart := strings.LastIndexByte(s[:w], '/')
		if dotStart < 0 {
			return s
		}
		if !isWorktreeDotDir(s[dotStart+1 : w]) {
			// Skip past this non-dot worktrees segment so later matches still normalize.
			return s[:w+len(needle)] + stripWorktreeSegmentsForScratch(s[w+len(needle):])
		}
		s = s[:dotStart] + s[w+len(needle)-1:]
	}
}

// agentScratch drops the agent's own working area. A scratch clone under
// ~/.claude can hold more edits than the repository it was cloned from, and
// naming a session after it would be worse than the directory-derived name it
// replaces — measured: one session came out as `scratchpad/deja-push` instead
// of `goprojects/deja-vu`.
// The markers name the agent's own areas rather than a location. Excluding all
// of /tmp would be simpler and wrong: a repository can live there, and it is
// still that person's project.
func agentScratch(p string) bool {
	return IsAgentScratchPath(p)
}

// IsHomeOrEmptyProject reports whether p names no project or only a user's
// home directory ("Users/<name>" or "home/<name>"), where an agent launched
// from ~ starts before opening a repository.
func IsHomeOrEmptyProject(p string) bool {
	return isHomeOrEmptyProject(p)
}

func isHomeOrEmptyProject(p string) bool {
	if p == "" || p == "-" || p == "root" || p == "/root" {
		return true
	}
	parts := strings.Split(p, "/")
	return len(parts) == 2 && (strings.EqualFold(parts[0], "Users") || strings.EqualFold(parts[0], "home")) && parts[1] != ""
}

// resolveHomeOrEmptyProject refines s.Project when the session started with no
// project or in a user's home directory ("Users/<name>" or "home/<name>"):
// first from the repository most of its file activity touched, then from a
// `deja handoff` opening prompt.
func resolveHomeOrEmptyProject(s *model.Session) {
	if !isHomeOrEmptyProject(s.Project) {
		return
	}
	if p := projectFromPaths(s.Messages); p != "" {
		s.Project = p
		return
	}
	if p := handoffProject(s.Messages); p != "" {
		s.Project = p
		return
	}
	s.ProjectFromDir = true
}

// resolveDirProject refines a directory-derived s.Project using the files the
// session actually touched, or a handoff prompt when the directory was a home
// folder. Sets ProjectFromDir when the directory name remains in force.
func resolveDirProject(s *model.Session) {
	if p := projectFromPaths(s.Messages); p != "" {
		s.Project = p
		return
	}
	if isHomeOrEmptyProject(s.Project) {
		if p := handoffProject(s.Messages); p != "" {
			s.Project = p
			return
		}
	}
	s.ProjectFromDir = true
}

// handoffProject extracts the source project from a `deja handoff` opening
// prompt when a handed-off session was started from a home directory and has
// not yet touched enough files to name its repository.
func handoffProject(ms []model.Message) string {
	const marker = " session (project "
	for _, m := range ms {
		if m.Role != "user" {
			continue
		}
		if !strings.Contains(m.Text, "handed off from a ") {
			continue
		}
		_, rest, ok := strings.Cut(m.Text, marker)
		if !ok {
			continue
		}
		proj, _, ok := strings.Cut(rest, ",")
		if !ok {
			continue
		}
		proj = strings.TrimSpace(proj)
		if !isHomeOrEmptyProject(proj) {
			return proj
		}
	}
	return ""
}

var repoRootCache sync.Map

// RepoRoot is the checkout dir sits in, or "" when it is not in one. Exported
// for the index, which needs to know whether a caller's directory is a
// repository before treating everything under it as one project's work
// (#2040).
func RepoRoot(dir string) string {
	if !allowImplicitRepoCwd(dir) {
		return ""
	}
	return repoRoot(dir)
}

// repoRoot walks up until it finds a .git, which is what makes a directory a
// project rather than a folder. Cached because one session touches the same few
// directories hundreds of times.
func repoRoot(dir string) string {
	if dir == "" || dir == "/" {
		return ""
	}
	if v, ok := repoRootCache.Load(dir); ok {
		root, _ := v.(string)
		return root
	}
	root := ""
	// Stop when the parent stops changing rather than on "/": on Windows the
	// walk ends at `D:\`, whose parent is itself, and a unix-root check spins
	// there until the process is killed.
	for d := dir; d != "." && d != ""; {
		if fi, err := os.Stat(filepath.Join(d, ".git")); err == nil && (fi.IsDir() || fi.Mode().IsRegular()) {
			root = d
			break
		}
		up := filepath.Dir(d)
		if up == d {
			break
		}
		d = up
	}
	repoRootCache.Store(dir, root)
	return root
}
