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
	root := mainRepoRoot(filepath.Dir(p))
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
		word, rest := firstField(cmd)
		if !strings.EqualFold(word, "cd") && !strings.EqualFold(word, "pushd") {
			continue
		}
		rest, ok := consumeCommandFlags(rest)
		if !ok {
			continue
		}
		dir := parseCommandArgToken(rest)
		if dir == "" {
			continue
		}
		dir = CollapseWorktreePath(dir)
		if !isAbsolutePath(dir) || agentScratch(dir+string(filepath.Separator)) {
			continue
		}
		root := mainRepoRoot(dir)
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

// firstField trims leading blanks and splits off the first space/tab
// delimited field. Tokenizing the command word and any leading flags this
// way avoids brittle prefix matches: "cd --help" is one field, not the
// "--" flag followed by a directory named "help".
func firstField(s string) (string, string) {
	s = strings.TrimLeft(s, " \t")
	if s == "" {
		return "", ""
	}
	if i := strings.IndexAny(s, " \t"); i >= 0 {
		return s[:i], s[i:]
	}
	return s, ""
}

// consumeCommandFlags drops leading cd/pushd options and returns the rest
// of the command, starting at the directory argument. The second result is
// false when there is no directory argument: a bare "cd", "cd -" (previous
// directory), or a lone "--" suffix. Known flags are "--", combined
// single-dash -L/-P style options (e.g. "-LP"), and the Windows "/d" flag
// in either case — but "/d" only when an argument follows it, so a POSIX
// directory literally named "/d" still parses as itself. Any other leading
// field, including an unknown option like "--help", is left in place as
// the would-be directory; a following path is then not mistaken for it.
func consumeCommandFlags(rest string) (string, bool) {
	for {
		rest = strings.TrimLeft(rest, " \t")
		if rest == "" {
			return "", false
		}
		tok, after := firstField(rest)
		switch {
		case tok == "--":
			after = strings.TrimLeft(after, " \t")
			if after == "" {
				return "", false
			}
			return after, true
		case tok == "-":
			return "", false
		case isDashCDOption(tok):
			rest = after
		case strings.EqualFold(tok, "/d") && strings.TrimLeft(after, " \t") != "":
			rest = after
		default:
			return rest, true
		}
	}
}

// isDashCDOption reports whether tok is a combined single-dash cd option
// made only of the -L/-P letters (plus bash's -e and -@), such as "-P" or
// "-LP". Long "--" options are not consumed here.
func isDashCDOption(tok string) bool {
	if len(tok) < 2 || tok[0] != '-' || tok[1] == '-' {
		return false
	}
	for i := 1; i < len(tok); i++ {
		switch tok[i] {
		case 'L', 'P', 'e', '@':
		default:
			return false
		}
	}
	return true
}

func parseCommandArgToken(s string) string {
	s = strings.TrimLeft(s, " \t")
	if s == "" {
		return ""
	}
	if s[0] == '\'' {
		// POSIX single quotes have no backslash escapes: a backslash is
		// literal, so 'C:\repo\' ends at the final quote and yields
		// C:\repo\ rather than an unterminated string.
		if i := strings.IndexByte(s[1:], '\''); i >= 0 {
			return s[1 : 1+i]
		}
		return ""
	}
	if s[0] == '"' {
		// Inside double quotes a backslash escapes only ", \, $ and `.
		// Unescaping \" matters: "hello\"world" is hello"world, not
		// the literal hello\"world. Other backslashes stay literal,
		// so a Windows path in double quotes keeps its separators.
		var buf strings.Builder
		for i := 1; i < len(s); i++ {
			c := s[i]
			if c == '"' {
				return buf.String()
			}
			if c == '\\' && i+1 < len(s) {
				switch s[i+1] {
				case '"', '\\', '$', '`':
					buf.WriteByte(s[i+1])
					i++
					continue
				}
			}
			buf.WriteByte(c)
		}
		return ""
	}
	// Unquoted token: scan character by character so an escaped space
	// stays inside the token while an unescaped delimiter ends it.
	// Replacing "\ " with " " up front would move the boundary and
	// truncate "/work/my\ repo" to "/work/my". A backslash escapes
	// only blanks, quotes, shell separators and itself; before any
	// other byte it is literal, preserving Windows separators in
	// paths like C:\Users\name. A leading "\\" is a UNC prefix, not
	// an escaped backslash, and is kept intact.
	var buf strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '\\' && i+1 < len(s) {
			if i == 0 && s[i+1] == '\\' {
				buf.WriteString(`\\`)
				i++
				continue
			}
			switch s[i+1] {
			case ' ', '\t', '\\', '\'', '"', ';', '&', '|', '$':
				buf.WriteByte(s[i+1])
				i++
				continue
			}
			buf.WriteByte(c)
			continue
		}
		switch c {
		case ' ', '\t', '\r', '\n', ';', '&', '|':
			return buf.String()
		}
		buf.WriteByte(c)
	}
	return buf.String()
}

var agentScratchSegments = []string{
	"/.claude/", "/.gemini/", "/.agents/", "/.codex/",
	"/.qoder/", "/.cursor/", "/.windsurf/", "/.kiro/",
	"/.roo/", "/.cline/", "/.zcode/", "/.codebuddy/", "/.trae/",
	"/scratchpad/", "/tasks/", "/.cache/",
	"/.opencode/", "/.openclaw/", "/.hermes/", "/.goose/",
	"/.kimi/", "/.grok/", "/.devin/", "/.crush/",
}

func hasAgentScratchSegment(s string) bool {
	s = strings.ToLower(s)
	// Match /claude-<digits>/ scratch directories case-insensitively.
	// (e.g. /tmp/claude-1000/, /home/username/.claude/claude-501/).
	// Check for /claude- followed by one or more digits and then / or
	// end-of-string. Scan every occurrence: in
	// /Users/claude-dev/tmp/claude-1000/a.jsonl the first "/claude-" is
	// followed by non-digits, but a later one is a real scratch dir.
	for offset := 0; offset < len(s); {
		idx := strings.Index(s[offset:], "/claude-")
		if idx < 0 {
			break
		}
		idx += offset
		rest := s[idx+8:] // after "/claude-"
		i := 0
		for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
			i++
		}
		if i > 0 && (i == len(rest) || rest[i] == '/') {
			return true
		}
		offset = idx + 1
	}
	for _, seg := range agentScratchSegments {
		if strings.Contains(s, seg) {
			return true
		}
	}
	return false
}

// IsAgentScratchPath reports whether p points into agent scratch, memory,
// cache, or harness metadata directories rather than a user repository file.
// Paths inside `.<dir>/worktrees/<name>` checkouts (excluding `.git`) or live
// linked git worktrees whose main repository sits outside agent scratch
// directories are preserved as repository files.
func IsAgentScratchPath(p string) bool {
	s := stripWorktreeSegmentsForScratch(slashed(p))
	if !hasAgentScratchSegment(s) {
		return false
	}
	if isFileInsideLinkedGitWorktree(p) {
		return false
	}
	return true
}

// isFileInsideLinkedGitWorktree reports whether an absolute path under an agent
// dot-directory sits inside a live linked git worktree whose main repository
// root lives outside agent scratch directories (and whose path within the
// worktree does not itself enter a scratch directory).
func isFileInsideLinkedGitWorktree(p string) bool {
	p = strings.TrimSpace(p)
	if p == "" {
		return false
	}
	trailingSlash := strings.HasSuffix(slashed(p), "/")
	native := filepath.FromSlash(p)
	if !filepath.IsAbs(native) {
		return false
	}
	cleanP := filepath.Clean(native)
	probe := filepath.Dir(cleanP)
	if fi, err := os.Stat(cleanP); err == nil && fi.IsDir() {
		probe = cleanP
	}
	wtRoot := repoRoot(probe)
	if wtRoot == "" || !hasAgentScratchSegment(slashed(wtRoot)+"/") {
		return false
	}
	mainRoot := mainRepoRoot(wtRoot)
	if mainRoot == "" || mainRoot == wtRoot || hasAgentScratchSegment(slashed(mainRoot)+"/") {
		return false
	}
	rel, relErr := filepath.Rel(wtRoot, cleanP)
	if relErr != nil {
		return false
	}
	if rel == "." {
		return true
	}
	relSlash := "/" + slashed(rel)
	if trailingSlash {
		relSlash += "/"
	}
	return !hasAgentScratchSegment(relSlash)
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

var (
	repoRootCache     sync.Map
	worktreeMainCache sync.Map
)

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

// mainRepoRoot returns the main repository checkout root for dir, collapsing
// linked git worktrees (regular `.git` files pointing to `.../.git/worktrees/`
// or a `commondir` ending in `.git`) back to their main checkout root while
// leaving RepoRoot returning the checkout root itself.
func mainRepoRoot(dir string) string {
	root := repoRoot(dir)
	if root == "" {
		return ""
	}
	if v, ok := worktreeMainCache.Load(root); ok {
		main, _ := v.(string)
		return main
	}
	main := root
	if fi, err := os.Stat(filepath.Join(root, ".git")); err == nil && fi.Mode().IsRegular() {
		main = resolveGitWorktreeMainRoot(root)
	}
	worktreeMainCache.Store(root, main)
	return main
}

// resolveGitWorktreeMainRoot resolves a linked git worktree checkout directory
// (whose `.git` is a regular file containing `gitdir: ...`) back to the main
// repository checkout root via `commondir` or `/.git/worktrees/<name>`.
// Submodules (`/.git/modules/...`), bare repos, separate git dirs without
// `commondir`, and unreadable pointers fall back to dir unchanged.
func resolveGitWorktreeMainRoot(dir string) string {
	gitDir := readGitPointerDir(dir)
	if gitDir == "" {
		return dir
	}
	if common := readGitCommonDirFile(gitDir); common != "" {
		if strings.EqualFold(filepath.Base(common), ".git") {
			mainRoot := filepath.Dir(common)
			if isValidWorktreeMainRoot(mainRoot) {
				return mainRoot
			}
		}
	}
	for d := filepath.Dir(filepath.Clean(gitDir)); d != "." && d != ""; {
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
		if strings.EqualFold(filepath.Base(d), "worktrees") && strings.EqualFold(filepath.Base(parent), ".git") {
			mainRoot := filepath.Dir(parent)
			if isValidWorktreeMainRoot(mainRoot) {
				return mainRoot
			}
		}
		d = parent
	}
	return dir
}

func isValidWorktreeMainRoot(mainRoot string) bool {
	return mainRoot != "" && mainRoot != "." && mainRoot != filepath.Dir(mainRoot)
}

// repoRoot walks up until it finds a .git, which is what makes a directory a
// project rather than a folder. Cached because one session touches the same
// few directories hundreds of times.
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

func allowImplicitRepoCwd(cwd string) bool {
	if inTempDir(Home()) || inTempDir(NotesFile()) || inTempDir(os.Getenv("DEJA_INDEX_DIR")) {
		return inTempDir(cwd)
	}
	return true
}

var evalTempDirCache sync.Map

func evalTempDir(tmp string) string {
	if v, ok := evalTempDirCache.Load(tmp); ok {
		if resolved, okStr := v.(string); okStr {
			return resolved
		}
	}
	resolved := ""
	if evalTmp, err := filepath.EvalSymlinks(tmp); err == nil {
		resolved = evalTmp
	}
	evalTempDirCache.Store(tmp, resolved)
	return resolved
}

func inTempDir(p string) bool {
	if p == "" {
		return false
	}
	tmp := os.TempDir()
	if tmp == "" {
		return false
	}
	if hasPathPrefix(p, tmp) {
		return true
	}
	evalTmp := evalTempDir(tmp)
	if evalTmp != "" && hasPathPrefix(p, evalTmp) {
		return true
	}
	if evalP, err := filepath.EvalSymlinks(p); err == nil {
		if hasPathPrefix(evalP, tmp) {
			return true
		}
		if evalTmp != "" && hasPathPrefix(evalP, evalTmp) {
			return true
		}
	}
	return false
}

func hasPathPrefix(p, root string) bool {
	p = filepath.Clean(p)
	root = filepath.Clean(root)
	if p == root {
		return true
	}
	return strings.HasPrefix(p, root+string(filepath.Separator))
}
