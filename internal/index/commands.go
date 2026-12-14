package index

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// What a machine runs is the most reusable thing it knows, and the record log
// holds it: 23825 command records over 1165 sessions on the store this was
// built against. Streaming that log to answer one question costs seconds,
// which is fine for a command someone typed and far too slow for a hook that
// fires on every action an agent takes. So the durable part — which commands
// recur, and how widely — is computed once at build.
//
// Only commands that ran in more than one session are kept. A command run once
// is a keystroke, not a practice: on that store 14346 of 14681 distinct
// commands are exactly that, and dropping them takes the file from megabytes
// to kilobytes.

const (
	commandsFile = "commands.gob"
	// commandMinSessions is what makes a command worth remembering.
	commandMinSessions = 2
	commandTextMax     = 200
	commandsMax        = 4000
)

// CommandUse is one command line and how widely this machine has run it.
type CommandUse struct {
	Command  string
	Runs     int
	Outcomes int
	Failures int
	Sessions int
	Last     time.Time
	// ByProject holds the per-project split, so a caller can apply the trust
	// policy: exclude withheld projects from both the count AND the last-run
	// date. Storing only a count leaked the date — a command surfaced from an
	// allowed project still printed a withheld project's more-recent run. Empty
	// on a table built before this field existed; the version bump forces the
	// rebuild that fills it.
	ByProject map[string]ProjectUse `json:",omitempty"`
}

// ProjectUse is one project's share of a command: how many distinct sessions
// ran it there and when it last did.
type ProjectUse struct {
	Sessions int
	Outcomes int
	Failures int
	Last     time.Time
	// LastSession is the key of the newest session in this project that ran the
	// command, so a caller can reach what that session settled — SessionMeta
	// carries it — without ranking candidates and loading whole sessions. That
	// search cost 133 ms an action against 21 ms on a surface that fires on
	// every action (#3001, #3605). Whether a session ran the command is a fact
	// this table already knows; the ranking only ever existed to guess it.
	// Empty on a table built before this field; the caller then does the search
	// it used to do.
	LastSession string `json:",omitempty"`
}

// commandProjectCap bounds the per-command project map. A command run in more
// projects than this is ubiquitous; the extra keys say nothing new and cost
// bytes across the whole table.
const commandProjectCap = 24

// projAcc accumulates one project's distinct sessions and last run for a
// command during a build.
type projAcc struct {
	sessions map[string]bool
	outcomes int
	failures int
	last     time.Time
	// lastKey is the session behind last, kept so ProjectUse can name it.
	lastKey string
}

// newerRun reports whether a run at t in session key replaces the project's
// newest. Two sessions running it in the same second are told apart by key,
// so the answer does not depend on the order the records were read in.
func newerRun(t time.Time, key string, pa *projAcc) bool {
	if !t.Equal(pa.last) {
		return t.After(pa.last)
	}
	return key > pa.lastKey
}

func commandsPath(dir string) string { return filepath.Join(dir, commandsFile) }

// buildCommands writes the recurring-command table into the build directory.
// Failures are swallowed: it is an extra, never a reason to fail a build.
func buildCommands(tmp string, ss []model.Session) {
	type acc struct {
		use      CommandUse
		sessions map[string]bool
		// byProject holds the distinct session keys and last-run per project.
		byProject map[string]*projAcc
	}
	by := map[string]*acc{}
	for _, s := range ss {
		key := s.Key()
		for _, m := range s.Messages {
			if m.Role != roleCommand {
				continue
			}
			cmd, code, hasExit := canonicalCommandOutcome(m.Text)
			if cmd == "" || len(cmd) > commandTextMax {
				continue
			}
			low := normalizeCommand(cmd)
			if low == "" {
				continue
			}
			a := by[low]
			if a == nil {
				a = &acc{use: CommandUse{Command: cmd}, sessions: map[string]bool{}, byProject: map[string]*projAcc{}}
				by[low] = a
			}
			a.use.Runs++
			if hasExit {
				a.use.Outcomes++
				if code != 0 {
					a.use.Failures++
				}
			}
			a.sessions[key] = true
			pa := a.byProject[s.Project]
			if pa == nil {
				pa = &projAcc{sessions: map[string]bool{}}
				a.byProject[s.Project] = pa
			}
			pa.sessions[key] = true
			if hasExit {
				pa.outcomes++
				if code != 0 {
					pa.failures++
				}
			}
			if newerRun(m.Time, key, pa) {
				pa.last, pa.lastKey = m.Time, key
			}
			if m.Time.After(a.use.Last) {
				a.use.Last = m.Time
			}
		}
	}
	out := make([]CommandUse, 0, len(by))
	for _, a := range by {
		if len(a.sessions) < commandMinSessions {
			continue
		}
		a.use.Sessions = len(a.sessions)
		a.use.ByProject = cappedProjects(a.byProject)
		out = append(out, a.use)
	}
	if len(out) == 0 {
		return
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Sessions != out[j].Sessions {
			return out[i].Sessions > out[j].Sessions
		}
		return out[i].Command < out[j].Command
	})
	if len(out) > commandsMax {
		out = out[:commandsMax]
	}
	_ = writeGob(commandsPath(tmp), out)
}

// cappedProjects keeps at most commandProjectCap projects for a command,
// choosing the ones with the most sessions (ties broken by name) so the choice
// is deterministic across rebuilds — a map-order cap could silence a different
// project on each build. All projects are counted; only storage is trimmed, and
// only for a command run in more projects than the cap.
func cappedProjects(byProject map[string]*projAcc) map[string]ProjectUse {
	names := make([]string, 0, len(byProject))
	for proj := range byProject {
		names = append(names, proj)
	}
	sort.Slice(names, func(i, j int) bool {
		ni, nj := len(byProject[names[i]].sessions), len(byProject[names[j]].sessions)
		if ni != nj {
			return ni > nj
		}
		return names[i] < names[j]
	})
	if len(names) > commandProjectCap {
		names = names[:commandProjectCap]
	}
	out := make(map[string]ProjectUse, len(names))
	for _, proj := range names {
		pa := byProject[proj]
		out[proj] = ProjectUse{
			Sessions:    len(pa.sessions),
			Outcomes:    pa.outcomes,
			Failures:    pa.failures,
			Last:        pa.last,
			LastSession: pa.lastKey,
		}
	}
	return out
}

// ReadCommands loads the recurring-command table. An index built before it
// existed simply has none.
func ReadCommands(dir string) []CommandUse {
	return cloneCommands(readCommandsShared(dir))
}

// ReadCommandsShared returns the cached command table without copying. Callers
// must not mutate the returned slice or its ByProject maps.
func ReadCommandsShared(dir string) []CommandUse {
	return readCommandsShared(dir)
}

func readCommandsShared(dir string) []CommandUse {
	if dir == "" {
		dir = DefaultDir()
	}
	if err := ensureVaultUnlocked(dir); err != nil {
		return nil
	}
	p := commandsPath(dir)
	fi, err := os.Stat(p)
	if err != nil {
		return nil
	}
	norm := normSnapshotDir(dir)
	warmFileIdentity(fi)
	snapshots.mu.Lock()
	snap := snapshots.getOrCreateLocked(norm)
	if snap.commandsOK && sameGeneration(snap.commandsFI, fi) {
		snapshots.touchLocked(norm)
		cached := snap.commands
		snapshots.mu.Unlock()
		return cached
	}
	wantEpoch := snap.epoch
	snapshots.mu.Unlock()
	var out []CommandUse
	if err := readGob(p, &out); err != nil {
		return nil
	}
	// In local time whichever path wrote the table: a pass takes the times
	// from the record log in local time and a build from the transcripts in
	// UTC, so "last Jan 2" moved a day around midnight with the path.
	for i := range out {
		out[i].Last = out[i].Last.Local()
		for p, pu := range out[i].ByProject {
			pu.Last = pu.Last.Local()
			out[i].ByProject[p] = pu
		}
	}
	storeCommandsAtEpoch(dir, wantEpoch, fi, out)
	return out
}

func cloneCommands(in []CommandUse) []CommandUse {
	if in == nil {
		return nil
	}
	out := slices.Clone(in)
	for i := range out {
		if out[i].ByProject != nil {
			out[i].ByProject = maps.Clone(out[i].ByProject)
		}
	}
	return out
}

// CommandSettledUsableOutside is CommandSettledOutside with an optional
// session-usability predicate (e.g. local lifecycle rejection in notes.md).
func CommandSettledUsableOutside(dir, cmd string, projects []string, allow func(string) bool, usable func(SessionMeta) bool, self string) string {
	use, ok := CommandHistory(dir, cmd)
	if !ok || len(use.ByProject) == 0 {
		return ""
	}
	m, err := readVisibleManifest(dir)
	if err != nil {
		return ""
	}
	pol := policy.Load()
	excluded := sources.ExcludedHarnesses()
	for _, proj := range projects {
		var bestKey string
		var bestLast time.Time
		var bestExact bool
		for recordedProj, pu := range use.ByProject {
			if pu.LastSession == "" {
				continue
			}
			exact := recordedProj == proj
			if !exact && !ProjectInScope(recordedProj, proj) {
				continue
			}
			if allow != nil && !allow(recordedProj) {
				continue
			}
			meta, ok := m.Sessions[pu.LastSession]
			if !ok || meta.Settled == "" || meta.Lifecycle == model.LifecycleRejected || (self != "" && meta.ID == self) {
				continue
			}
			if metaIgnoredOrExcluded(pol, excluded, meta) {
				continue
			}
			if usable != nil && !usable(meta) {
				continue
			}
			if bestKey == "" || (exact && !bestExact) || (exact == bestExact && pu.Last.After(bestLast)) {
				bestKey = pu.LastSession
				bestLast = pu.Last
				bestExact = exact
			}
		}
		if bestKey != "" {
			return m.Sessions[bestKey].Settled
		}
	}
	return ""
}

// CommandHistory reports how widely this machine has run a command. The match
// is on the command as written, ignoring case, surrounding space and the "$ "
// the parsers prefix a stored invocation with — but not on flags: an
// invocation that differs by a flag is a different invocation.
func CommandHistory(dir, cmd string) (CommandUse, bool) {
	// A multi-line command is never the stored single-line one, and matching it
	// on its first line only is dangerous: "git status\nrm -rf /" would be
	// endorsed as "this machine has run that command" on the strength of the
	// harmless first line. Recognise only what was seen in full.
	if hasSecondLine(cmd) {
		return CommandUse{}, false
	}
	want := normalizeCommand(cmd)
	if want == "" {
		return CommandUse{}, false
	}
	for _, u := range readCommandsShared(dir) {
		if normalizeCommand(u.Command) == want {
			return u, true
		}
	}
	return CommandUse{}, false
}

// CommandHistoryOutside is CommandHistory without session self, for the hook
// answering inside it: a project whose newest run is self counts one session
// fewer and loses its date, which was self's (#4380).
func CommandHistoryOutside(dir, cmd, self string) (CommandUse, bool) {
	use, ok := CommandHistory(dir, cmd)
	if !ok || self == "" || len(use.ByProject) == 0 {
		return use, ok
	}
	m, err := readVisibleManifest(dir)
	if err != nil {
		return use, ok
	}
	by := make(map[string]ProjectUse, len(use.ByProject))
	for proj, pu := range use.ByProject {
		if meta, found := m.Sessions[pu.LastSession]; found && meta.ID == self {
			pu.Sessions--
			pu.Last, pu.LastSession = time.Time{}, ""
			if pu.Sessions <= 0 {
				continue
			}
		}
		by[proj] = pu
	}
	use.ByProject = by
	return use, ok
}

// SessionRanCommand reports whether this session ran the command, comparing the
// way CommandHistory does. It is how a caller with a session in hand — the tool
// hook, holding the promoted decisions of a project — can ask whether the
// decision is about the command about to run (#2516).
func SessionRanCommand(s model.Session, cmd string) bool {
	want := normalizeCommand(cmd)
	if want == "" || hasSecondLine(cmd) {
		return false
	}
	for _, m := range s.Messages {
		if m.Role != roleCommand {
			continue
		}
		if normalizeCommand(m.Text) == want {
			return true
		}
	}
	return false
}

// CrossBase is filepath.Base that splits on both separators regardless of the
// host OS. A store synced from Windows holds paths like C:\src\main.go; on a
// Unix host filepath.Base leaves them whole, so a same-file lookup missed and
// the two "basename" notions disagreed with the hook's own splitter.
func CrossBase(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 && i+1 < len(p) {
		return p[i+1:]
	}
	return p
}

// CrossDirBase is the file name with the directory above it — `handlers/service.go`
// — which is what tells two files of the same name apart. Empty directory when
// the path has none.
func CrossDirBase(p string) string {
	base := CrossBase(p)
	rest := strings.TrimSuffix(p, base)
	rest = strings.TrimRight(rest, `/\`)
	dir := CrossBase(rest)
	if dir == "" || dir == rest && !strings.ContainsAny(p, `/\`) {
		return base
	}
	return dir + "/" + base
}

// SameFile reports whether a stored path and the one being asked about are the
// same file.
//
// Paths are stored as the session saw them — absolute in one harness, relative
// in another — so the comparison cannot be on the path as written. It used to
// be on the file name alone, and one name in five on a real store then pooled
// several real files: 439 of 2169, worst `00-scroll-00.png` in 289 places,
// `service.go` in 7 packages and `kustomization.yaml` in 9 environments. The
// line before an edit reported that mixed history as the file's own.
//
// The directory above the file separates 238 of those 439 and survives both
// spellings, since every spelling of one file shares its last two segments. A
// path stored without a directory — some harnesses record only the name — still
// matches on the name, because that is all it has.
func SameFile(stored, want string) bool {
	if stored == want {
		return true
	}
	sb, wb := CrossBase(stored), CrossBase(want)
	if sb != wb {
		return false
	}
	sd, wd := CrossDirBase(stored), CrossDirBase(want)
	if sd == sb || wd == wb {
		// One of them is a bare name: the name is the whole of what it knows.
		return true
	}
	return sd == wd
}

// hasSecondLine reports whether the command carries a non-empty line after the
// first — a compound the stored single-line invocations cannot vouch for.
func hasSecondLine(cmd string) bool {
	i := strings.IndexByte(cmd, '\n')
	return i >= 0 && strings.TrimSpace(cmd[i+1:]) != ""
}

// FileSessions returns the sessions that worked on a path, from what the
// manifest already stores. The caller filters by its own trust policy: this
// package sits below policy and must not decide what is showable.
func FileSessions(dir, path string) []SessionMeta {
	base := CrossBase(path)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return nil
	}
	m, err := readVisibleManifest(dir)
	if err != nil {
		return nil
	}
	cands := viewsFor(m).metasByFileBase()[base]
	if len(cands) == 0 {
		return nil
	}
	var out []SessionMeta
	for _, meta := range cands {
		for _, t := range meta.Touched {
			if SameFile(t, path) {
				out = append(out, *meta)
				break
			}
		}
	}
	return out
}

// normalizeCommand puts a command in the form two records can be compared on:
// the first line, without the "$ " every parser prefixes a stored invocation
// with, lowercased.
func normalizeCommand(s string) string {
	line, _, _ := canonicalCommandOutcome(s)
	line = strings.TrimPrefix(line, "$ ")
	return strings.ToLower(strings.TrimSpace(line))
}

func canonicalCommandOutcome(raw string) (cmd string, code int, hasExit bool) {
	body, code, hasExit := CommandExitOutcome(strings.TrimRight(raw, " \t\r\n"))
	line := CanonicalRecurringCommand(strings.TrimSpace(firstTextLine(body)))
	if line == "" || sources.IsNonShellTaskDescription(line) {
		return "", 0, false
	}
	return line, code, hasExit
}

// HighFailRate reports whether at least half of recorded outcomes failed.
func HighFailRate(outcomes, failures int) bool {
	return outcomes > 0 && failures*2 >= outcomes
}

// StripViewerPipe drops trailing head or tail slicing pipes and an immediately
// preceding stderr-to-stdout merge so command grouping merges sliced views.
func StripViewerPipe(cmd string) string {
	cur := strings.TrimSpace(cmd)
	for {
		idx := lastUnquotedPipe(cur)
		if idx <= 0 {
			return cur
		}
		after := strings.TrimSpace(cur[idx+1:])
		if !isViewerPipeStage(after) {
			return cur
		}
		lhs := strings.TrimRight(cur[:idx], " \t")
		if cut, ok := strings.CutSuffix(lhs, "2>&1"); ok {
			lhs = strings.TrimRight(cut, " \t")
		}
		if lhs == "" || strings.TrimSpace(lhs) == "$" {
			return cur
		}
		cur = lhs
	}
}

func lastUnquotedPipe(s string) int {
	var quote byte
	escaped := false
	last := -1
	for i := range len(s) {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != '\'' && c == '\\' {
			escaped = true
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == '|' {
			if (i > 0 && s[i-1] == '|') || (i+1 < len(s) && s[i+1] == '|') {
				continue
			}
			last = i
		}
	}
	return last
}

func isViewerPipeStage(after string) bool {
	if strings.ContainsAny(after, ";&<>|`$") {
		return false
	}
	fields := strings.Fields(after)
	if len(fields) == 0 {
		return false
	}
	prog := strings.ToLower(fields[0])
	if prog != "tail" && prog != "head" {
		return false
	}
	for _, arg := range fields[1:] {
		if strings.HasPrefix(arg, "-") || isViewerLineCount(arg) {
			continue
		}
		return false
	}
	return true
}

func isViewerLineCount(arg string) bool {
	arg = strings.TrimPrefix(arg, "+")
	if arg == "" {
		return false
	}
	for i := range len(arg) {
		if arg[i] < '0' || arg[i] > '9' {
			return false
		}
	}
	return true
}

// CanonicalRecurringCommand drops viewer pipes, dot-worktree directory changes,
// and absolute checkout prefixes on verify commands while keeping relative
// subdirectories and leading prompt markers intact.
func CanonicalRecurringCommand(line string) string {
	line = strings.TrimSpace(line)
	if line == "" {
		return ""
	}
	hasPrompt := strings.HasPrefix(line, "$ ")
	s := strings.TrimSpace(strings.TrimPrefix(line, "$ "))
	s = StripViewerPipe(s)
	s = stripCanonicalCDPrefix(s)
	s = StripViewerPipe(s)
	if s == "" {
		return ""
	}
	if hasPrompt {
		return "$ " + s
	}
	return s
}

func stripCanonicalCDPrefix(s string) string {
	for {
		head, rest, ok := cutShellChain(s)
		if !ok || rest == "" {
			break
		}
		target, ok := cdTargetArg(head)
		if !ok {
			break
		}
		strip := isDotWorktreePath(target) || (isAbsOrHomeCDTarget(target) && VerifyCommand(rest))
		if !strip {
			break
		}
		s = rest
	}
	return s
}

func cutShellChain(s string) (head, rest string, ok bool) {
	var quote byte
	escaped := false
	for i := range len(s) {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != '\'' && c == '\\' {
			escaped = true
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == ';' {
			return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+1:]), true
		}
		if c == '&' && i+1 < len(s) && s[i+1] == '&' {
			return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+2:]), true
		}
	}
	return "", "", false
}

func cdTargetArg(head string) (string, bool) {
	if len(head) < 3 || !strings.EqualFold(head[:2], "cd") || (head[2] != ' ' && head[2] != '\t') {
		return "", false
	}
	arg := strings.TrimSpace(head[3:])
	for _, flag := range []string{"-P ", "-L ", "/d ", "/D "} {
		if strings.HasPrefix(arg, flag) {
			arg = strings.TrimSpace(arg[len(flag):])
		}
	}
	arg = strings.Trim(arg, "\"'")
	return arg, arg != ""
}

func isDotWorktreePath(target string) bool {
	p := strings.ToLower(strings.ReplaceAll(target, "\\", "/"))
	segs := strings.Split(p, "/")
	for i, seg := range segs {
		if seg == ".worktrees" {
			return true
		}
		if i > 0 && seg == "worktrees" {
			prev := segs[i-1]
			if len(prev) > 1 && prev[0] == '.' && prev != ".." {
				return true
			}
		}
	}
	return false
}

func isAbsOrHomeCDTarget(target string) bool {
	if target == "" {
		return false
	}
	if strings.HasPrefix(target, "/") || strings.HasPrefix(target, `\\`) ||
		target == "~" || strings.HasPrefix(target, "~/") || strings.HasPrefix(target, `~\`) ||
		target == "$HOME" || strings.HasPrefix(target, "$HOME/") || strings.HasPrefix(target, `${HOME}`) {
		return true
	}
	return len(target) >= 3 &&
		((target[0] >= 'a' && target[0] <= 'z') || (target[0] >= 'A' && target[0] <= 'Z')) &&
		target[1] == ':' && (target[2] == '/' || target[2] == '\\')
}

// withoutExitStatus drops the outcome codex and opencode append to the command
// line — "$ make test  → exit 2". It is what the command did, not what it was,
// and keying the table on it split one command into two rows: the runs that
// worked and the runs that did not, counted apart, with the failing ones
// invisible to a lookup made with the command as a harness hands it over. On a
// real store four commands were split this way, `git status --short` into 445
// runs and 7 (#2590). The status stays in the records, where the fix-pair miner
// reads it (commandFailed).
func withoutExitStatus(s string) string {
	cmd, _, _ := CommandExitOutcome(s)
	return cmd
}

// commandExitMarker is the shape a source appends when it knows what a command
// returned: two spaces, the marker, the digits, end of string
// (internal/sources/codex.go, internal/sources/opencode.go).
const commandExitMarker = "  → exit "

// BareCommand is a recorded command as a person would type it: without the
// "$ " the record carries and the exit status a source appended. The JSON
// surfaces hand it to callers that run it.
func BareCommand(s string) string {
	return strings.TrimSpace(withoutExitStatus(strings.TrimPrefix(strings.TrimSpace(s), "$ ")))
}

// CommandExitStatus reads the outcome withoutExitStatus strips, for the
// surfaces that group commands themselves and then have to say what those runs
// did. The same strict shape: two spaces, the marker, digits to the end.
func CommandExitStatus(s string) (int, bool) {
	_, code, recorded := CommandExitOutcome(s)
	return code, recorded
}

// CommandExitOutcome splits a command from the exit status a source appended to
// it, for every reader of that suffix.
//
// recorded is whether the marker is there as the shape it is written in — two
// spaces, the marker, digits, end of record. Read anywhere in the record it
// took `echo "  → exit 1" >> notes.txt` for a command that failed (#2820); read
// without the digits it cut prose that merely ends like the marker (#2048).
func CommandExitOutcome(s string) (cmd string, code int, recorded bool) {
	trimmed := strings.TrimRight(s, " \t\r\n")
	i := strings.LastIndex(trimmed, commandExitMarker)
	if i < 0 {
		return s, 0, false
	}
	token := trimmed[i+len(commandExitMarker):]
	if token == "" {
		return s, 0, false
	}
	n := 0
	for _, r := range token {
		if r < '0' || r > '9' {
			// Not the marker but prose that ends like it — "→ exit later" —
			// and cutting the line there loses what the command was (#2048).
			return s, 0, false
		}
		n = n*10 + int(r-'0')
	}
	return strings.TrimSpace(trimmed[:i]), n, true
}

// firstTextLine is the first line of a record, which for a command record is
// the invocation itself.
func firstTextLine(s string) string {
	if before, _, ok := strings.Cut(s, "\n"); ok {
		return before
	}
	return s
}
