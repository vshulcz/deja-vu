package sources

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/team"
)

const (
	maxGitConfigBytes   = 256 * 1024
	maxGitPointerBytes  = 4096
	maxRemoteCacheItems = 2048
)

type fileStamp struct {
	modNano int64
	size    int64
}

type remoteCacheKey struct {
	commonDir string
	cfgMod    int64
	cfgSize   int64
	sshPath   string
	sshMod    int64
	sshSize   int64
}

var (
	repoRemoteMu    sync.Mutex
	repoRemoteCache = make(map[remoteCacheKey]string)

	sshHostsMu    sync.Mutex
	sshHostsPath  string
	sshHostsStamp fileStamp
	sshHostsMap   map[string]team.SSHHostEntry

	observedRepoMu       sync.Mutex
	observedProjectRoots = make(map[string]map[string]bool)
)

// RepoRemoteForDir returns the canonical normalized Git remote for the
// repository containing dir, or "" when dir is not in a repository, sits at
// the user's home directory, or has no remote configured.
//
// It reads <gitCommonDir>/config and ~/.ssh/config directly in pure Go so
// callers never spawn a git subprocess.
func RepoRemoteForDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	if p, ok := fileURIPath(dir); ok {
		dir = filepath.FromSlash(p)
	}
	dir = filepath.Clean(CollapseWorktreePath(dir))
	if !allowImplicitRepoCwd(dir) {
		return ""
	}
	root := repoRoot(dir)
	if root == "" || isHomeRoot(root) {
		return ""
	}
	commonDir := gitCommonDir(root)
	if commonDir == "" {
		return ""
	}
	return repoRemoteForCommonDir(commonDir)
}

func repoRemoteForCommonDir(commonDir string) string {
	cfgPath := filepath.Join(commonDir, "config")
	cfgStamp, ok := statFileStamp(cfgPath)
	if !ok {
		return ""
	}
	sshPath := defaultSSHConfigPath()
	sshStamp, sshOK := statFileStamp(sshPath)
	if !sshOK {
		sshPath = ""
		sshStamp = fileStamp{}
	}

	key := remoteCacheKey{
		commonDir: commonDir,
		cfgMod:    cfgStamp.modNano,
		cfgSize:   cfgStamp.size,
		sshPath:   sshPath,
		sshMod:    sshStamp.modNano,
		sshSize:   sshStamp.size,
	}
	repoRemoteMu.Lock()
	if cached, hit := repoRemoteCache[key]; hit {
		repoRemoteMu.Unlock()
		return cached
	}
	repoRemoteMu.Unlock()

	sshHosts := loadCachedSSHHosts(sshPath, sshStamp, sshOK)
	rawURL := parseGitConfigRemoteURL(cfgPath)
	remote := normalizeRepoRemote(commonDir, rawURL, sshHosts, true)

	repoRemoteMu.Lock()
	if len(repoRemoteCache) >= maxRemoteCacheItems {
		clear(repoRemoteCache)
	}
	repoRemoteCache[key] = remote
	repoRemoteMu.Unlock()
	return remote
}

func normalizeRepoRemote(commonDir, rawURL string, sshHosts map[string]team.SSHHostEntry, allowLocalHop bool) string {
	raw := strings.TrimSpace(rawURL)
	if raw == "" {
		return ""
	}
	target, local := localRemotePath(raw)
	if !local {
		return team.NormalizeRemoteURL(raw, sshHosts)
	}
	target = cleanLocalRemoteTarget(commonDir, target)
	if allowLocalHop {
		if norm := resolveLocalRemoteHop(target, sshHosts); norm != "" {
			return norm
		}
	}
	return "local:" + filepath.ToSlash(target)
}

func cleanLocalRemoteTarget(commonDir, target string) string {
	target = filepath.FromSlash(target)
	if !filepath.IsAbs(target) {
		target = filepath.Join(commonDir, target)
	}
	target = filepath.Clean(target)
	if ev, err := filepath.EvalSymlinks(target); err == nil {
		target = filepath.Clean(ev)
	}
	return target
}

func resolveLocalRemoteHop(target string, sshHosts map[string]team.SSHHostEntry) string {
	targetCommon := gitCommonDir(target)
	if targetCommon == "" && isBareGitDir(target) {
		targetCommon = target
	}
	if targetCommon == "" {
		return ""
	}
	targetRaw := parseGitConfigRemoteURL(filepath.Join(targetCommon, "config"))
	if targetRaw == "" {
		return ""
	}
	if _, targetLocal := localRemotePath(targetRaw); targetLocal {
		return ""
	}
	return team.NormalizeRemoteURL(targetRaw, sshHosts)
}

func localRemotePath(raw string) (string, bool) {
	if p, ok := fileURIPath(raw); ok {
		return p, true
	}
	if strings.Contains(raw, "://") {
		return "", false
	}
	if isSCPRemote(raw) {
		return "", false
	}
	return raw, true
}

func isSCPRemote(raw string) bool {
	colon := strings.IndexByte(raw, ':')
	if colon <= 0 {
		return false
	}
	if isWindowsDrivePath(raw) {
		return false
	}
	if strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, `\`) ||
		strings.HasPrefix(raw, "./") || strings.HasPrefix(raw, "../") ||
		strings.HasPrefix(raw, `.\`) || strings.HasPrefix(raw, `..\`) {
		return false
	}
	return true
}

func isWindowsDrivePath(s string) bool {
	return len(s) >= 3 &&
		((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) &&
		s[1] == ':' && (s[2] == '/' || s[2] == '\\')
}

func readGitPointerDir(root string) string {
	data, ok := readSmallFile(filepath.Join(root, ".git"), maxGitPointerBytes)
	if !ok {
		return ""
	}
	gitDir := ""
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if after, found := strings.CutPrefix(line, "gitdir:"); found {
			gitDir = strings.TrimSpace(after)
			break
		}
	}
	if gitDir == "" {
		return ""
	}
	gitDir = filepath.FromSlash(gitDir)
	if !filepath.IsAbs(gitDir) {
		return filepath.Clean(filepath.Join(root, gitDir))
	}
	return filepath.Clean(gitDir)
}

func readGitCommonDirFile(gitDir string) string {
	commonData, ok := readSmallFile(filepath.Join(gitDir, "commondir"), maxGitPointerBytes)
	if !ok {
		return ""
	}
	common := strings.TrimSpace(string(commonData))
	if common == "" {
		return ""
	}
	common = filepath.FromSlash(common)
	if !filepath.IsAbs(common) {
		return filepath.Clean(filepath.Join(gitDir, common))
	}
	return filepath.Clean(common)
}

func gitCommonDir(root string) string {
	dotGit := filepath.Join(root, ".git")
	fi, err := os.Stat(dotGit)
	if err != nil {
		return ""
	}
	if fi.IsDir() {
		return dotGit
	}
	if !fi.Mode().IsRegular() {
		return ""
	}
	gitDir := readGitPointerDir(root)
	if gitDir == "" {
		return ""
	}
	if common := readGitCommonDirFile(gitDir); common != "" {
		return common
	}
	return gitDir
}

func isBareGitDir(dir string) bool {
	cfg, err := os.Stat(filepath.Join(dir, "config"))
	if err != nil || !cfg.Mode().IsRegular() {
		return false
	}
	head, err := os.Stat(filepath.Join(dir, "HEAD"))
	return err == nil && head.Mode().IsRegular()
}

func parseGitConfigRemoteURL(cfgPath string) string {
	data, ok := readSmallFile(cfgPath, maxGitConfigBytes)
	if !ok {
		return ""
	}
	var (
		inRemote    bool
		remoteName  string
		originURL   string
		firstRemote string
		seenRemote  = make(map[string]bool)
	)
	for rawLine := range strings.SplitSeq(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			sec, sub, ok := parseGitConfigSection(line)
			if !ok {
				inRemote = false
				remoteName = ""
				continue
			}
			inRemote = sec == "remote" && sub != ""
			remoteName = sub
			continue
		}
		if !inRemote {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:eq]))
		if key != "url" {
			continue
		}
		val := parseGitConfigValue(line[eq+1:])
		if val == "" || seenRemote[remoteName] {
			continue
		}
		seenRemote[remoteName] = true
		if remoteName == "origin" {
			originURL = val
			break
		}
		if firstRemote == "" {
			firstRemote = val
		}
	}
	if originURL != "" {
		return originURL
	}
	return firstRemote
}

func parseGitConfigSection(line string) (section, subsection string, ok bool) {
	end := findUnquotedByte(line, ']')
	if end <= 1 {
		return "", "", false
	}
	header := strings.TrimSpace(line[1:end])
	if header == "" {
		return "", "", false
	}
	if idx := strings.IndexAny(header, " \t"); idx >= 0 {
		sec := strings.ToLower(header[:idx])
		rest := strings.TrimSpace(header[idx:])
		if len(rest) >= 2 && rest[0] == '"' {
			sub, valid := unquoteGitConfigString(rest)
			if !valid {
				return "", "", false
			}
			return sec, sub, true
		}
		return sec, rest, true
	}
	if sec, sub, hasDot := strings.Cut(header, "."); hasDot {
		return strings.ToLower(strings.TrimSpace(sec)), strings.TrimSpace(sub), true
	}
	return strings.ToLower(header), "", true
}

func findUnquotedByte(s string, target byte) int {
	inQuote := false
	escaped := false
	for i := range len(s) {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && inQuote {
			escaped = true
			continue
		}
		if c == '"' {
			inQuote = !inQuote
			continue
		}
		if c == target && !inQuote {
			return i
		}
	}
	return -1
}

func unquoteGitConfigString(s string) (string, bool) {
	if len(s) < 2 || s[0] != '"' {
		return "", false
	}
	var b strings.Builder
	escaped := false
	for i := 1; i < len(s); i++ {
		c := s[i]
		if escaped {
			switch c {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'b':
				b.WriteByte('\b')
			default:
				b.WriteByte(c)
			}
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if c == '"' {
			return b.String(), strings.TrimSpace(s[i+1:]) == ""
		}
		b.WriteByte(c)
	}
	return "", false
}

func parseGitConfigValue(raw string) string {
	var b strings.Builder
	inQuote := false
	escaped := false
	for i := range len(raw) {
		c := raw[i]
		if escaped {
			switch c {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'b':
				b.WriteByte('\b')
			default:
				b.WriteByte(c)
			}
			escaped = false
			continue
		}
		if inQuote {
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' {
				inQuote = false
				continue
			}
			b.WriteByte(c)
			continue
		}
		if c == '#' || c == ';' {
			break
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if c == '"' {
			inQuote = true
			continue
		}
		b.WriteByte(c)
	}
	return strings.TrimSpace(b.String())
}

func defaultSSHConfigPath() string {
	home := Home()
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".ssh", "config")
}

func loadCachedSSHHosts(path string, stamp fileStamp, ok bool) map[string]team.SSHHostEntry {
	if !ok || path == "" {
		return nil
	}
	sshHostsMu.Lock()
	if sshHostsPath == path && sshHostsStamp == stamp {
		cached := sshHostsMap
		sshHostsMu.Unlock()
		return cached
	}
	sshHostsMu.Unlock()

	data, readOK := readSmallFile(path, maxGitConfigBytes)
	if !readOK {
		return nil
	}
	parsed := team.ParseSSHConfig(string(data))

	sshHostsMu.Lock()
	sshHostsPath = path
	sshHostsStamp = stamp
	sshHostsMap = parsed
	sshHostsMu.Unlock()
	return parsed
}

func statFileStamp(path string) (fileStamp, bool) {
	if path == "" {
		return fileStamp{}, false
	}
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return fileStamp{}, false
	}
	return fileStamp{modNano: fi.ModTime().UnixNano(), size: fi.Size()}, true
}

func readSmallFile(path string, limit int64) ([]byte, bool) {
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > limit {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	return data, true
}

func isHomeRoot(root string) bool {
	home := Home()
	if home == "" {
		return false
	}
	if sameCleanPath(root, home) {
		return true
	}
	if er, err := filepath.EvalSymlinks(root); err == nil {
		if eh, err := filepath.EvalSymlinks(home); err == nil {
			return sameCleanPath(er, eh)
		}
	}
	return false
}

func sameCleanPath(a, b string) bool {
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

// noteObservedProjectRepo remembers a live repository root observed for name
// while decoding CWDs so talk-only sessions can inherit its remote when every
// observed live checkout for that name agrees on a single remote (#6819).
func noteObservedProjectRepo(name, cwd string) {
	if name == "" || isHomeOrEmptyProject(name) || strings.TrimSpace(cwd) == "" {
		return
	}
	dir := strings.TrimSpace(cwd)
	if p, ok := fileURIPath(dir); ok {
		dir = filepath.FromSlash(p)
	}
	dir = filepath.Clean(CollapseWorktreePath(dir))
	if !allowImplicitRepoCwd(dir) {
		return
	}
	root := mainRepoRoot(dir)
	if root == "" || isHomeRoot(root) {
		return
	}
	observedRepoMu.Lock()
	if len(observedProjectRoots) >= maxRemoteCacheItems {
		clear(observedProjectRoots)
	}
	roots := observedProjectRoots[name]
	if roots == nil {
		roots = make(map[string]bool)
		observedProjectRoots[name] = roots
	}
	roots[root] = true
	observedRepoMu.Unlock()
}

func observedRemoteForProject(name string) string {
	if name == "" || isHomeOrEmptyProject(name) {
		return ""
	}
	observedRepoMu.Lock()
	src := observedProjectRoots[name]
	if len(src) == 0 {
		observedRepoMu.Unlock()
		return ""
	}
	roots := make([]string, 0, len(src))
	for r := range src {
		roots = append(roots, r)
	}
	observedRepoMu.Unlock()

	found := ""
	for _, r := range roots {
		if _, err := os.Stat(filepath.Join(r, ".git")); err != nil {
			continue
		}
		rem := RepoRemoteForDir(r)
		if rem == "" {
			return ""
		}
		if found == "" {
			found = rem
		} else if found != rem {
			return ""
		}
	}
	return found
}

// resolveSessionRemote assigns the canonical Git remote for s when it can be
// determined unambiguously from touched paths, Claude's folder CWD, an in-repo
// transcript path, or a unanimous observed checkout for s.Project (#6819).
func resolveSessionRemote(s *model.Session) {
	if s == nil || s.Remote != "" || s.Harness == model.NotesHarness {
		return
	}
	if rem := remoteFromPaths(s.Messages); rem != "" {
		s.Remote = rem
		return
	}
	if !hasRole(s.Messages, RoleFiles) {
		if rem := remoteFromWorkRecords(s.Messages); rem != "" {
			s.Remote = rem
			return
		}
	}
	if s.Harness == "claude" && s.Path != "" {
		dir := claudeProjectDir(s.Path)
		cwd := claudeFolderCWD(dir)
		if cwd == "" {
			base := filepath.Base(dir)
			if i := findEncodedWorktreeMarker(base); i > 0 {
				base = base[:i]
			}
			cwd = resolveEncodedPath(base)
		}
		if rem := RepoRemoteForDir(cwd); rem != "" {
			s.Remote = rem
			return
		}
	}
	if s.Path != "" && filepath.IsAbs(s.Path) && !agentScratch(s.Path) {
		if root := mainRepoRoot(filepath.Dir(s.Path)); root != "" && !isHomeRoot(root) && cwdProjectName(root) == s.Project {
			if rem := RepoRemoteForDir(root); rem != "" {
				s.Remote = rem
				return
			}
		}
	}
	unanimous := ""
	if !isHomeOrEmptyProject(s.Project) && !isUmbrellaProjectName(s.Project) {
		unanimous = observedRemoteForProject(s.Project)
	}
	if unanimous != "" {
		s.Remote = unanimous
		return
	}
	if hasRole(s.Messages, RoleFiles) && !isUmbrellaProjectName(s.Project) {
		if rem := remoteFromCommandCD(s.Messages); rem != "" {
			s.Remote = rem
			return
		}
	}
}

func isUmbrellaProjectName(proj string) bool {
	switch strings.ToLower(strings.Trim(strings.TrimSpace(proj), "/\\")) {
	case "antigravity", "claude", "claude-code", "codex", "cursor",
		"gemini", "hermes", "opencode", "qwen", "trae", "windsurf", "zed",
		"chats", "sessions", "default", "workspace", "home", "users", "tmp":
		return true
	default:
		return false
	}
}

func remoteFromPaths(ms []model.Message) string {
	counts := map[string]int{}
	total := 0
	for _, m := range ms {
		if m.Role != RoleFiles {
			continue
		}
		for p := range strings.SplitSeq(m.Text, "\n") {
			if rem, ok := repoRemoteForFile(p); ok {
				counts[rem]++
				total++
			}
		}
	}
	if total < 3 {
		return ""
	}
	return majorityProject(counts, total)
}

func remoteFromWorkRecords(ms []model.Message) string {
	counts := map[string]int{}
	total := 0
	for _, m := range ms {
		if m.Role != RoleWrote && m.Role != RoleEdit {
			continue
		}
		pathLine, _, _ := strings.Cut(m.Text, "\n")
		if rem, ok := repoRemoteForFile(pathLine); ok {
			counts[rem]++
			total++
		}
	}
	if total > 0 {
		if rem := majorityProject(counts, total); rem != "" {
			return rem
		}
	}
	return remoteFromCommandCD(ms)
}

func remoteFromCommandCD(ms []model.Message) string {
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
		root := repoRoot(dir)
		if root == "" || isHomeRoot(root) {
			continue
		}
		if rem := RepoRemoteForDir(root); rem != "" {
			counts[rem]++
			total++
		}
	}
	return majorityProject(counts, total)
}

func repoRemoteForFile(p string) (string, bool) {
	p = CollapseWorktreePath(strings.TrimSpace(p))
	if p == "" || !filepath.IsAbs(p) || agentScratch(p) {
		return "", false
	}
	root := repoRoot(filepath.Dir(p))
	if root == "" || isHomeRoot(root) {
		return "", false
	}
	rem := RepoRemoteForDir(root)
	if rem == "" {
		return "", false
	}
	return rem, true
}
