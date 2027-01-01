package sources

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/sources/ingestio"
)

// ClaudeConfigDir is the directory Claude Code keeps its state in
// (settings.json, projects/, ...). Claude Code lets users relocate it with the
// CLAUDE_CONFIG_DIR environment variable — common when juggling separate
// personal/work profiles — so we honor the same variable to read from and
// install into whichever profile is active. Falls back to the default
// ~/.claude.
func ClaudeConfigDir() string {
	return EnvPath("CLAUDE_CONFIG_DIR", filepath.Join(Home(), ".claude"))
}

// ClaudeJSONPath is Claude Code's top-level state file (holds mcpServers). By
// default it lives at ~/.claude.json, a sibling of ~/.claude, but when
// CLAUDE_CONFIG_DIR is set Claude Code moves it inside that directory.
func ClaudeJSONPath() string {
	return filepath.Join(EnvPath("CLAUDE_CONFIG_DIR", Home()), ".claude.json")
}

// ClaudeRoot is the Claude Code projects dir that holds the transcripts.
func ClaudeRoot() string {
	return EnvPath("DEJA_CLAUDE_ROOT", filepath.Join(ClaudeConfigDir(), claudeProjectsDirName()))
}

// XcodeClaudeRoot is the transcript store used by Xcode-hosted Claude
// sessions. Xcode gives its bundled Claude agent a separate config directory,
// but the files under projects use the ordinary Claude Code JSONL format.
func XcodeClaudeRoot() string {
	return EnvPath("DEJA_XCODE_CLAUDE_ROOT", filepath.Join(Home(), "Library", "Developer", "Xcode", "CodingAssistant", "ClaudeAgentConfig", claudeProjectsDirName()))
}

// claudeProjectsDirName is what Claude Code calls the directory it keeps
// transcripts in. CLAUDE_CODE_PROJECT_DIR_NAME is documented and renames it;
// deja hard-coded "projects" and read nothing on a machine that set it (#2996).
func claudeProjectsDirName() string {
	if name := strings.TrimSpace(os.Getenv("CLAUDE_CODE_PROJECT_DIR_NAME")); name != "" {
		return name
	}
	return "projects"
}

// ClaudeRoots is every directory Claude Code transcripts are written to on this
// machine, not only the main one:
//
//   - <config>/<projects>, the ordinary store;
//   - <config>/transcripts, a sibling where headless and SDK-driven clients
//     write bare transcripts;
//   - ~/Library/Developer/Xcode/CodingAssistant/ClaudeAgentConfig/<projects>,
//     the store written by Xcode-hosted Claude sessions;
//   - ~/.cc-mirror/<variant>/.claude/<projects>, the isolated variants
//     cc-mirror runs — a session run through one reached nothing before.
//
// DEJA_CLAUDE_ROOT stays the whole answer when it is set: it is how a stand
// pins the store, and adding the machine's own directories to it would let the
// real history into an isolated run.
func ClaudeRoots() []string {
	if p := os.Getenv("DEJA_CLAUDE_ROOT"); p != "" {
		return []string{p}
	}
	cfg := ClaudeConfigDir()
	// Resolve project roots before walking so profiles sharing a symlink use
	// one manifest identity. Bare transcripts keep their configured spelling
	// because it distinguishes headless runs from interactive projects.
	roots := []string{
		resolvedRoot(filepath.Join(cfg, claudeProjectsDirName())),
		filepath.Join(cfg, "transcripts"),
		resolvedRoot(XcodeClaudeRoot()),
	}
	for _, r := range ccMirrorRoots() {
		roots = append(roots, resolvedRoot(r))
	}
	for _, h := range extraHomeRoots() {
		extraCfg := filepath.Join(h, ".claude")
		for _, r := range []string{resolvedRoot(filepath.Join(extraCfg, claudeProjectsDirName())), filepath.Join(extraCfg, "transcripts")} {
			if _, err := os.ReadDir(r); err == nil {
				roots = append(roots, r)
			}
		}
	}
	var out []string
	for _, r := range roots {
		r = filepath.Clean(r)
		duplicate := slices.Contains(out, r)
		if duplicate {
			continue
		}
		if fi, err := os.Stat(r); err == nil && fi.IsDir() {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		// Nothing exists yet: the main root is still the answer, so a fresh
		// machine reports the path it will use rather than none at all.
		return roots[:1]
	}
	return out
}

// ccMirrorRoots lists the transcript directories of cc-mirror's isolated
// variants. Each variant is its own Claude home under ~/.cc-mirror/<variant>,
// so a session run through one is invisible to a reader of ~/.claude.
func ccMirrorRoots() []string {
	base := EnvPath("DEJA_CC_MIRROR_ROOT", filepath.Join(Home(), ".cc-mirror"))
	entries, err := os.ReadDir(base)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		out = append(out, filepath.Join(base, e.Name(), ".claude", claudeProjectsDirName()))
	}
	return out
}

// LoadClaude reads every Claude Code session on this machine.
func LoadClaude() []model.Session {
	ss := parseFiles(claudeTranscriptFiles(), ParseClaudeFile)
	if hist := ClaudeHistoryFile(); hist != "" && fileExists(hist) {
		seen := make(map[string]bool, len(ss))
		for _, s := range ss {
			seen[s.ID] = true
		}
		h, err := ParseClaudeHistory(hist)
		for _, s := range storeRead(hist, h, err) {
			if !seen[s.ID] {
				ss = append(ss, s)
			}
		}
	}
	if cm := ClaudeMemDBPath(); cm != "" {
		if fi, err := os.Stat(cm); err == nil && fi.Mode().IsRegular() {
			cmSS, err := ParseClaudeMemDB(cm)
			ss = append(ss, storeRead(cm, cmSS, err)...)
		}
	}
	ss = append(ss, parseFiles(ClaudeAutoMemoryFiles(), ParseClaudeAutoMemoryFile)...)
	return ss
}

// ClaudeFiles lists the transcript files under the Claude root, auto-memory
// markdown notes beside them, and the prompt log when there is one, without
// parsing them — a cheap count for diagnostics.
func ClaudeFiles() []string {
	out := claudeTranscriptFiles()
	out = append(out, ClaudeAutoMemoryFiles()...)
	if hist := ClaudeHistoryFile(); hist != "" && fileExists(hist) {
		out = append(out, hist)
	}
	if cm := ClaudeMemDBPath(); cm != "" {
		if fi, err := os.Stat(cm); err == nil && fi.Mode().IsRegular() {
			out = append(out, cm)
		}
	}
	return out
}

func claudeTranscriptFiles() []string {
	var out []string //nolint:prealloc // each root adds an unknown number of files
	for _, root := range ClaudeRoots() {
		out = append(out, walkFiles(root, ClaudeFileWanted)...)
	}
	return out
}

// ClaudeSidecarFiles lists the agent-<id>.meta.json Claude Code writes next to
// each sub-agent transcript: the agent type and the task, not a transcript.
// doctor counted each as a skipped sub-agent, and one was enough to tell the
// user to set a variable for transcripts deja already reads (#4478).
func ClaudeSidecarFiles() []string {
	var out []string //nolint:prealloc // each root adds an unknown number of files
	for _, root := range ClaudeRoots() {
		out = append(out, walkFiles(root, func(p string) bool {
			return IsSubagentPath(p) && strings.HasSuffix(p, ".meta.json")
		})...)
	}
	return out
}

// UnderClaudeRoot reports whether a path is inside any of the roots above. The
// registry matches a transcript to its harness by prefix, and with more than
// one root that question is no longer "does it start with ClaudeRoot()".
//
// A registry reuses the resolved-root matcher while walking or classifying transcripts.
func UnderClaudeRoot(p string) bool {
	return claudeRootMatcher()(p)
}

// Registry walks build one matcher, so resolving the discovered roots does not
// add filesystem work for every transcript. Keep the configured spelling too
// for callers holding a path from an older index.
func claudeRootMatcher() func(string) bool {
	roots := sync.OnceValue(ClaudeRoots)
	return func(p string) bool {
		if underConfiguredClaudeRoot(p) {
			return true
		}
		for _, r := range roots() {
			if ingestio.UnderRoot(p, r) {
				return true
			}
		}
		return false
	}
}

func underConfiguredClaudeRoot(p string) bool {
	if cm := ClaudeMemDBPath(); cm != "" && filepath.Clean(p) == filepath.Clean(cm) {
		return true
	}
	if r := os.Getenv("DEJA_CLAUDE_ROOT"); r != "" {
		return ingestio.UnderRoot(p, r)
	}
	cfg := ClaudeConfigDir()
	for _, r := range []string{filepath.Join(cfg, claudeProjectsDirName()), filepath.Join(cfg, "transcripts"), XcodeClaudeRoot()} {
		if ingestio.UnderRoot(p, r) {
			return true
		}
	}
	for _, h := range rawExtraHomeRoots() {
		extraCfg := filepath.Join(h, ".claude")
		for _, r := range []string{filepath.Join(extraCfg, claudeProjectsDirName()), filepath.Join(extraCfg, "transcripts")} {
			if ingestio.UnderRoot(p, r) {
				return true
			}
		}
	}
	// ~/.cc-mirror/<variant>/.claude/<projects>
	base := filepath.Clean(EnvPath("DEJA_CC_MIRROR_ROOT", filepath.Join(Home(), ".cc-mirror"))) + string(filepath.Separator)
	rest, ok := strings.CutPrefix(p, base)
	if !ok {
		return false
	}
	i := strings.IndexRune(rest, filepath.Separator)
	return i > 0 && strings.HasPrefix(rest[i+1:], filepath.Join(".claude", claudeProjectsDirName()))
}

// ClaudeFileWanted reports whether a path under the Claude root belongs in
// the index. A subagent's transcript is not a copy of its parent: the parent
// keeps the launch, the agent id and a summary of what came back, while the
// turns and the tool stream live only in the child file (#1384).
//
// They used to be skipped whole, for index size. In real-world stores, that
// was 863 files, 96,168 messages and 299 MB against a 1.4 GB index — a quarter
// of the machine's Claude messages, holding 387 assistant turns that read like
// a settled answer, outside recall by default (#3009). They come in now as the
// task they were given and the answer they came back with; the reasoning and
// the tool stream in between stay out, which is where the volume is.
//
// DEJA_INCLUDE_SUBAGENTS=1 takes the whole child transcript, as before.
// DEJA_INCLUDE_SUBAGENTS=0 goes back to skipping them entirely.
func ClaudeFileWanted(p string) bool {
	if !strings.HasSuffix(p, ".jsonl") {
		return false
	}
	if SubagentsOff() {
		return !IsSubagentPath(p)
	}
	return true
}

// IsSubagentPath reports whether a transcript is a child run, by where it sits.
// The file's own isSidechain flag says the same thing for the files that carry
// it. A sidechain transcript outside such a directory is listed whatever the
// switch says, and the registry's switch cuts or drops it by its kind (#5301).
func IsSubagentPath(p string) bool {
	return strings.Contains(p, "/subagents/") || strings.Contains(p, `\subagents\`)
}

// SubagentTailKept is how many of a child's own turns are indexed: the task it
// was handed and the last few things it said. Four is what covers a closing
// answer split across a couple of turns without taking the tool stream with it.
const SubagentTailKept = 4

// KeepSubagentTail cuts a child run down to what a reader needs from it: the
// first turn, which is the task the parent handed over, and the last few, which
// are what it concluded. The middle is the reading and the searching — verbose,
// often duplicated in the parent's summary, and the reason these files were
// skipped whole.
//
// What the child changed stays: its edit, wrote and files records are what
// blame, attribution and restore read, they are small, and nothing else holds
// them. Cut with the prose, blame never named the subagent that changed a file
// (#4163).
//
// So do its commands, with the exit status stamped on them, and of their output
// the lines that read as a failure or carry a runner's verdict. `fix`, `how` and
// the test history read those, and most edit work now happens in child runs:
// on one machine 1482 subagent sessions held no command record at all, and
// October's failure-and-fix episodes were nearly all in them. The rest of the
// output stays out; that is the bulk of the tool stream.
func KeepSubagentTail(ms []model.Message) []model.Message {
	if len(ms) <= SubagentTailKept+1 {
		return ms
	}
	tail := len(ms) - SubagentTailKept
	// A files record names everything a turn opened, reads included, so only
	// the paths the child changed are kept from it — the ones an edit or a
	// write in the middle names on its first line. The read-only exploring a
	// subagent does stays out with the prose.
	changed := map[string]bool{}
	for _, m := range ms[1:tail] {
		if m.Role == RoleEdit || m.Role == RoleWrote {
			path, _, _ := strings.Cut(m.Text, "\n")
			changed[path] = true
		}
	}
	kept := make([]model.Message, 0, SubagentTailKept+1)
	kept = append(kept, ms[0])
	// Whether a command ran since the last turn of prose or file read, so an
	// output is weighed as a command's and not as a file the child read. A
	// call's files record comes before its command, so a turn that ran a
	// command beside a read still counts as one that ran.
	ran := false
	for _, m := range ms[1:tail] {
		switch m.Role {
		case "user", "assistant":
			ran = false
		case RoleCommand:
			ran = true
			kept = append(kept, m)
		case RoleToolOutput:
			if !ran {
				continue
			}
			if m.Text = childOutputLines(m.Text); m.Text != "" {
				kept = append(kept, m)
			}
		case RoleEdit, RoleWrote:
			kept = append(kept, m)
		case RoleFiles:
			ran = false
			var paths []string
			for p := range strings.SplitSeq(m.Text, "\n") {
				if changed[p] {
					paths = append(paths, p)
				}
			}
			if len(paths) > 0 {
				m.Text = strings.Join(paths, "\n")
				kept = append(kept, m)
			}
		}
	}
	return append(kept, ms[tail:]...)
}

// ParseClaudeFile reads one Claude Code transcript.
func ParseClaudeFile(path string) ([]model.Session, error) {
	return parseClaudeFileFromOffset(path, 0)
}

// ParseClaudeFileFromOffset reads a Claude Code transcript from offset on.
func ParseClaudeFileFromOffset(path string, offset int64) ([]model.Session, error) {
	return parseClaudeFileFromOffset(path, offset)
}

func parseClaudeFileFromOffset(path string, offset int64) ([]model.Session, error) {
	if IsClaudeMemDB(path) || filepath.Base(path) == "claude-mem.db" {
		return ParseClaudeMemDB(path)
	}
	return parseClaudeTypedFromOffset(path, offset)
}

func claudeProjectDir(path string) string {
	root := ClaudeRoot()
	if !ingestio.UnderRoot(path, root) {
		root = resolvedRoot(root)
	}
	return projectDir(root, path)
}

func projectDir(root, path string) string {
	if rel, err := filepath.Rel(root, path); err == nil && rel != "." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != ".." {
		parts := strings.Split(rel, string(filepath.Separator))
		if len(parts) > 1 && parts[0] != "" {
			return filepath.Join(root, parts[0])
		}
	}
	dir := filepath.Dir(path)
	if filepath.Base(dir) == "subagents" {
		project := filepath.Dir(filepath.Dir(dir))
		if project != "." && project != string(filepath.Separator) {
			return project
		}
	}
	return dir
}

var projectNameCache sync.Map // encoded base -> display name

func claudeProjectName(dir string) string {
	base := filepath.Base(dir)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return "-"
	}
	// Stats the alias file first: an edit drops the names cached under it.
	loadProjectAliases()
	if v, ok := projectNameCache.Load(base); ok {
		name, _ := v.(string)
		return name
	}
	name := decodeProjectBase(base)
	projectNameCache.Store(base, name)
	return name
}

// decodeProjectBase turns a Claude Code project dir name back into a display
// name. Claude encodes both "/" and "-" as "-", so "-Users-x-deja-vu" is
// ambiguous; resolving against the filesystem recovers hyphenated project
// names ("deja-vu", not "deja/vu"). Falls back to the dash heuristic when the
// path no longer exists (deleted projects, dirs imported from other machines).
func decodeProjectBase(base string) string {
	if i := findEncodedWorktreeMarker(base); i > 0 {
		base = base[:i]
	}
	if resolved := resolveEncodedPath(base); resolved != "" {
		if name := cwdProjectName(resolved); name != "" {
			return name
		}
	}
	// A drive is not a parent, as cwdProjectName has it: C--proj is "proj".
	if _, rest, ok := splitEncodedWindowsDrive(base); ok {
		base = rest
	}
	parts := strings.Split(base, "-")
	var clean []string
	for _, p := range parts {
		if p != "" {
			clean = append(clean, p)
		}
	}
	if len(clean) == 0 {
		return base
	}
	if len(clean) == 1 {
		return clean[0]
	}
	return projectSegments(clean[len(clean)-2], clean[len(clean)-1])
}

func findEncodedWorktreeMarker(base string) int {
	const needle = "-worktrees-"
	start := 0
	for start < len(base) {
		rel := strings.Index(base[start:], needle)
		if rel < 0 {
			return -1
		}
		j := start + rel
		start = j + len(needle)
		k := strings.LastIndex(base[:j], "--")
		if k <= 0 {
			continue
		}
		dot := base[k+2 : j]
		if !isWorktreeDotDir("." + dot) {
			continue
		}
		if isEncodedHomePrefix(base[:k]) {
			continue
		}
		return k
	}
	return -1
}

func isEncodedHomePrefix(prefix string) bool {
	if drive, rest, ok := splitEncodedWindowsDrive(prefix); ok {
		return isHomeRootPath(drive + "/" + strings.ReplaceAll(strings.TrimPrefix(rest, "-"), "-", "/"))
	}
	if prefix == "" || prefix[0] != '-' {
		return false
	}
	trimmed := strings.TrimPrefix(strings.TrimPrefix(prefix, "-"), "-")
	return isHomeRootPath("/" + strings.ReplaceAll(trimmed, "-", "/"))
}

// resolveEncodedPath finds the real directory an encoded project name points
// at. Segments are re-joined with "/" or "-" and pruned by checking each
// completed directory prefix on disk.
func resolveEncodedPath(base string) string {
	// Windows encodes the drive root too: C:\Users\x\app becomes
	// "C--Users-x-app". Peel the drive off and let the shared segment walk
	// resolve the rest from "C:" instead of from an empty root.
	root := ""
	if drive, rest, ok := splitEncodedWindowsDrive(base); ok {
		root, base = drive, rest
	} else if !strings.HasPrefix(base, "-") {
		return ""
	}
	// pi uses "--" prefix/suffix (e.g. --Users-x-app--), Claude uses
	// single "-" prefix. Strip both forms to get the segment list.
	trimmed := strings.TrimPrefix(base, "-")
	trimmed = strings.TrimPrefix(trimmed, "-")
	trimmed = strings.TrimSuffix(trimmed, "-")
	trimmed = strings.TrimSuffix(trimmed, "-")
	parts := strings.Split(trimmed, "-")
	if len(parts) == 0 || len(parts) > 24 {
		return ""
	}
	listed := map[string][]os.DirEntry{}
	var try func(done, seg string, i int) string
	try = func(done, seg string, i int) string {
		// An empty segment is a character the encoding blanked, not a
		// directory: closing it as one handed back the parent with slashes
		// on, "007///////" (#4175).
		if seg == "" {
			if i == len(parts) {
				return ""
			}
			return try(done, seg+"-"+parts[i], i+1)
		}
		if i == len(parts) {
			return encodedChild(done, seg, listed)
		}
		// close the current segment with "/" first (most path characters are
		// separators), pruning when the prefix does not exist
		if p := encodedChild(done, seg, listed); p != "" {
			if r := try(p, parts[i], i+1); r != "" {
				return r
			}
		}
		// or keep extending it with a literal hyphen
		return try(done, seg+"-"+parts[i], i+1)
	}
	if parts[0] == "" {
		return ""
	}
	return try(root, parts[0], 1)
}

// encodedChild is the directory under dir that the encoded segment seg names,
// or "". The encoding blanks every character that is not a letter or digit to
// "-", so a segment with a "-" in it may stand for "_", "." or a space as well
// as a hyphen: on a miss the directory is listed and its entries are compared
// encoded (#4402). listed keeps each listing for the rest of one resolve.
func encodedChild(dir, seg string, listed map[string][]os.DirEntry) string {
	p := dir + string(filepath.Separator) + seg
	if fi, err := os.Stat(p); err == nil && fi.IsDir() {
		return p
	}
	if !strings.Contains(seg, "-") {
		return ""
	}
	list := dir
	if list == "" {
		list = string(filepath.Separator)
	}
	entries, ok := listed[list]
	if !ok {
		entries, _ = os.ReadDir(list)
		listed[list] = entries
	}
	for _, e := range entries {
		if claudeEncodePath(e.Name()) != seg {
			continue
		}
		p := dir + string(filepath.Separator) + e.Name()
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			return p
		}
	}
	return ""
}

// splitEncodedWindowsDrive recognises the "C--Users-x-app" form Claude Code
// writes on Windows and returns the drive root ("C:") plus the remainder in
// the unix-style encoding the resolver already understands ("-Users-x-app").
func splitEncodedWindowsDrive(base string) (root, rest string, ok bool) {
	if len(base) < 4 || base[1] != '-' || base[2] != '-' {
		return "", "", false
	}
	c := base[0]
	if (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') {
		return "", "", false
	}
	return string(c) + ":", base[2:], true
}

// ClaudeProjectName derives the display project name using the same rules as
// the Claude source parser. A directory the alias file covers is the project it
// names there, so a note filed from it lands where the hooks look.
func ClaudeProjectName(dir string) string {
	if name, ok := ProjectAliasFor(dir); ok {
		return name
	}
	return claudeProjectName(dir)
}

// PlainProjectName is ClaudeProjectName without the alias step, for a real
// directory: the name a session there carried before the file named its tree.
func PlainProjectName(dir string) string { return claudeProjectName(dir) }

// CWDProjectName is the project name a session recorded in the real directory
// cwd carries: the alias, or its parent/base form.
func CWDProjectName(cwd string) string { return cwdProjectName(cwd) }

// ClaudeProjectDirBase returns the encoded project dir name for a transcript
// path, e.g. "-Users-x-projects-app" for .../projects/-Users-x-projects-app/s.jsonl.
func ClaudeProjectDirBase(path string) string {
	dir := claudeProjectDir(path)
	base := filepath.Base(dir)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return ""
	}
	return base
}

// ResolveEncodedPath maps an encoded project dir name back to the real
// directory when it still exists on disk; empty string otherwise.
func ResolveEncodedPath(base string) string { return resolveEncodedPath(base) }
