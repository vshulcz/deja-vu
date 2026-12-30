package main

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/utf8cut"
	"github.com/vshulcz/deja-vu/internal/vault"
)

// The commands built on the work records — `deja friction`, `deja files` —
// answer a person at a keyboard, and an agent will never run them. This block
// puts the same knowledge where an agent cannot miss it: the session-start
// injection every harness already receives.
//
// It is deliberately the narrowest true claim deja can make. Not "you tried
// this approach and reverted it", which is an accusation and has to be right
// (#541 died on exactly that); just what this machine is missing, counted from
// the transcripts themselves. `timeout` is absent on macOS and nine separate
// sessions rediscovered it one failed command at a time.
const (
	// environmentWalls is how many to name. Three is what fits in a glance and
	// what a stable set looks like: these clusters change over weeks, not
	// turns, so the block is not a nag that fires per action.
	environmentWalls = 3
	environmentMax   = 96
	// environmentMinProjects is how many projects a wall has to appear in
	// before it is called a fact about the machine. Two is not enough: a
	// project's own name arrives in several forms — a worktree, a temporary
	// checkout, the bare directory — so a string that only ever appeared in one
	// repository still reads as two. Measured here, a name from deja's own test
	// fixtures cleared a two-project bar on `run` and `compare/fixes`, both
	// path fragments of the same tree.
	environmentMinProjects = 3
	// environmentStale is how long a wall may go without a hit, while work
	// goes on in the projects it came from, before the block stops naming it
	// (#5628). A wall that is really there comes back every few days: the
	// missing `timeout` above was hit in 34 sessions, and the zsh `==` one
	// every few days for months. A month of new sessions in the same projects
	// without it is a cause that was fixed, and a block that still names it
	// sends the agent to investigate something already closed. A week would
	// drop a real wall over one holiday from that toolchain.
	environmentStale = 30 * 24 * time.Hour
)

// spansProjects reports whether a wall was hit in more than one project.
//
// The block claims something about the machine — "the tool or module is still
// missing" — and an error that only ever appeared while working on one
// repository is that repository's business. Counted in sessions alone, a string
// this project's own tests print reads as a fact about the machine and is then
// told to an agent working somewhere else: measured here, a name from deja's
// own test fixtures was one of the three walls shown in sixteen unrelated
// projects, in a block that had nothing else in it.
func spansProjects(ss []index.SessionMeta, projects int) bool {
	// A machine with one or two projects cannot spread anything across three,
	// and everything it hits is by definition all it does. Asking for spread
	// there silences the block for exactly the people with the least history to
	// fall back on.
	if projects < environmentMinProjects {
		return true
	}
	seen := map[string]bool{}
	for _, s := range ss {
		if s.Project != "" {
			seen[s.Project] = true
		}
	}
	return len(seen) >= environmentMinProjects
}

// projectsInStore maps each project the index holds to its newest session.
// How many there are decides whether spreading is something this machine could
// show at all; the dates decide whether work went on after a wall's last hit.
func projectsInStore(dir string) map[string]time.Time {
	metas, err := index.AllMeta(dir)
	if err != nil {
		return nil
	}
	pol := policy.Load()
	ex := sources.NewExcluder()
	out := map[string]time.Time{}
	for _, m := range metas {
		if m.Project == "" || ex.Match(m.Project) || !metaVisible(pol, "", m) {
			continue
		}
		if t, ok := out[m.Project]; !ok || m.Updated.After(t) {
			out[m.Project] = m.Updated
		}
	}
	return out
}

// wallWentQuiet reports a wall that stopped recurring: its last hit is older
// than environmentStale and one of its projects has a session since. Both, so
// a machine nobody worked on for a month keeps a wall that is still there.
func wallWentQuiet(w index.Friction, newest map[string]time.Time, now time.Time) bool {
	if now.Sub(w.Last) < environmentStale {
		return false
	}
	for _, s := range w.Sessions {
		if newest[s.Project].After(w.Last) {
			return true
		}
	}
	return false
}

// environmentBlock names what the machine keeps failing on, or "" when nothing
// has failed in enough separate sessions to be worth an agent's attention.
//
// activation is the path asking. Every other recall route runs its results
// through the policy table, and this one did not: a user who denied `mcp` still
// received error text drawn from the sessions that denial had just hidden, plus
// the harnesses and dates behind it (#659). The block reads the manifest
// directly, so nothing upstream could have filtered it.
// environmentBlock is environmentBlockFrom without the projects, for callers
// that only print it.
func environmentBlock(dir, activation string) string {
	text, _ := environmentBlockFrom(dir, activation)
	return text
}

// environmentReadState is a variable so a test can put the block in front of a
// store below the redaction floor without writing a manifest by hand.
var environmentReadState = index.ReadStateOf

// environmentBlockFrom also reports the projects whose sessions the walls came
// from. The block is about the machine and names none of them in its text, so a
// record without them could not be reached when one of those projects was
// forgotten (#2349).
func environmentBlockFrom(dir, activation string) (string, []string) {
	// The kill switch belongs here rather than at the call sites: two of the
	// three asked and one did not, which is how a machine with recall off kept
	// receiving this block — on every session start (#2699) and from the MCP
	// recall tool (#2701). Ahead of the manifest scan, which the comment at
	// the hook's call site calls ten times the cost of the rest of the hook.
	if recallIsOff() {
		return "", nil
	}
	// And the other reason a store must not be quoted: text written before deja
	// knew how to mask something it now masks. Recall is gated on that already
	// — the hook says "indexing your history, recall comes online when it
	// finishes" in the same breath — but this block reads the friction sidecar
	// rather than the records, so it went around the gate and put a wall from
	// the old store straight into the model's context, secret and all. Every
	// other surface is safe because it runs index.Ensure first; the hook cannot
	// (#3598).
	switch environmentReadState(dir) {
	case index.ReadStateWithheld, index.ReadStateUnreadable:
		return "", nil
	case index.ReadStateCurrent, index.ReadStateOlderRules, index.ReadStateNewer:
	}
	// Origin is a property of the sessions the walls came from, so the gate has
	// to be per wall rather than one check up front: a machine can hold both
	// local and imported sessions hitting the same error.
	pol := policy.Load()
	ex := sources.NewExcluder()
	// With room to spare: a wall can fail the policy gate or the project bar
	// below, and asking for exactly three meant one rejection left the block
	// short of what it had to say.
	//
	// Without the walls someone settled: a person who fixed the cause and
	// said so has nothing to gain from the agent hearing about it (#5628).
	walls := index.OpenFriction(dir, environmentWalls*32, nil)
	newest := projectsInStore(dir)
	held := len(newest)
	if len(walls) == 0 {
		return "", nil
	}
	now := time.Now()
	var allowed, lowSignal []index.Friction
	for _, w := range walls {
		// Before the policy gate, on every session the wall has: whether it
		// stopped recurring is a fact about the machine, not about what this
		// reader may see of it.
		if wallWentQuiet(w, newest, now) {
			continue
		}
		var keep []index.SessionMeta
		for _, s := range w.Sessions {
			if !ex.Match(s.Project) && policyAllowsProject(pol, activation, s.Project) {
				keep = append(keep, s)
			}
		}
		// The count is what the reader acts on, so a wall whose evidence is
		// mostly hidden must not keep claiming the full number.
		if len(keep) >= index.FrictionMinSessions && spansProjects(keep, held) {
			w.Sessions = keep
			w.Text = normalizeEnvironmentWallText(w.Text)
			if isNonEnvironmentWall(w.Text) {
				continue
			}
			if isLowSignalEnvironmentWall(w.Text) {
				lowSignal = append(lowSignal, w)
			} else {
				allowed = append(allowed, w)
			}
		}
	}
	if len(allowed) == 0 {
		allowed = lowSignal
	}
	if len(allowed) == 0 {
		return "", nil
	}
	if len(allowed) > environmentWalls {
		allowed = allowed[:environmentWalls]
	}
	walls = allowed
	// The projects behind the walls, deduped in the order they appear: the
	// block's own text names the errors and not where they came from.
	var projects []string
	seen := map[string]bool{}
	for _, w := range walls {
		for _, sess := range w.Sessions {
			if sess.Project == "" || seen[sess.Project] {
				continue
			}
			seen[sess.Project] = true
			projects = append(projects, sess.Project)
		}
	}
	var b strings.Builder
	b.WriteString("This machine, from deja's index of past sessions across every agent used here:\n")
	knownRemedy := false
	for _, w := range walls {
		// Cut from the middle, not the right. What names a failure is usually
		// at both ends — the tool at the front, what it could not do at the
		// back — and a right-hand cut kept `connection to server at "…", port
		// 5432 failed:` while dropping the "Connection refused" that says what
		// happened (#2442). Bytes, not runes, for the reason the conventions
		// line gives: a wall recorded in Russian or Chinese reached the model
		// in pieces.
		text := elideMiddleBytes(w.Text, environmentMax)
		fmt.Fprintf(&b, "- %d separate sessions hit `%s`\n", len(w.Sessions), text)
		// What was run after it, when deja knows: the block exists to change
		// the next tool call, and "find your own way past this" is poor advice
		// from something holding the way past (#2440). Same source `deja fix`
		// and the tool hook answer from, under the same rule this block is
		// filtered by.
		if fix := environmentRemedy(dir, w.Text, activation); fix != "" {
			fmt.Fprintf(&b, "  what followed it: `%s`\n", fix)
			knownRemedy = true
		} else if note := environmentWrapperNote(dir, w.Text, activation); note != "" {
			fmt.Fprintf(&b, "  %s\n", note)
			knownRemedy = true
		}
	}
	// Without this line the block reads as trivia. With it the model has
	// something to do differently on its next tool call, which is the only
	// reason the block is here.
	if knownRemedy {
		b.WriteString("These are environment facts, not history. Where a command is named above, " +
			"it is what this machine ran after that error before; check the rest or use an alternative " +
			"before running into them again.")
	} else {
		// Not "the tool or module is still missing": friction is any error
		// three projects keep hitting, and the block that reached this machine
		// listed a compile error and an ssh timeout under that sentence. What
		// is true of all of them is that nothing in the history cleared them.
		b.WriteString("These are environment facts, not history: nothing here has cleared them yet. " +
			"Check or use an alternative before running into them again.")
	}
	return b.String(), projects
}

// elideMiddleBytes keeps the head and the tail of a line, with an ellipsis
// between them, inside a byte budget. A tail matters here because the phrase
// that names a failure — "Connection refused", "no such file or directory",
// "undefined: X" — is as often at the end of a line as at the front, while the
// middle is a path or a host.
func elideMiddleBytes(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		if limit <= 0 {
			return ""
		}
		return text
	}
	const ellipsis = "…"
	if limit <= len(ellipsis) {
		return ""
	}
	room := limit - len(ellipsis)
	// A little more of the front than the back: the tool's own name and the
	// first words are what a reader matches against, and the tail only has to
	// carry the failing phrase.
	head := room * 3 / 5
	tail := room - head
	return cutBytes(text, head) + ellipsis + cutBytesRight(text, tail)
}

// cutBytes and cutBytesRight take whole runes from each end.
func cutBytes(text string, n int) string {
	return utf8cut.Bytes(text, n)
}

func cutBytesRight(text string, n int) string {
	return utf8cut.TailBytes(text, n)
}

// environmentRemedy is the command this machine ran after a wall, when one is
// recorded twice or more — the same bar `deja fix` prints without hedging. The
// block is bounded, so only the first candidate is named and only when it is
// short enough to be a command rather than a script.
func environmentRemedy(dir, wall string, activation string) string {
	pol := policy.Load()
	ex := sources.NewExcluder()
	fixes := index.FixesFor(dir, wall, 1, func(project string) bool {
		return !ex.Match(project) && policyAllowsProject(pol, activation, project)
	})
	if len(fixes) == 0 || fixes[0].Candidate {
		return ""
	}
	// Stored with the prompt the transcript showed it with; the block quotes it
	// as a command to run.
	cmd := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(fixes[0].Command), "$ "))
	if cmd == "" || len(cmd) > environmentMax {
		return ""
	}
	_, missingProg := missingProgramFromWall(wall)
	if !fixes[0].Repaired && !fixes[0].Substitute && (isLowSignalEnvironmentWall(wall) || missingProg) && !sharesEnvironmentTerm(wall, cmd) {
		return ""
	}
	return safeForStatusline(cmd, environmentMax)
}

func sharesEnvironmentTerm(wall, cmd string) bool {
	if prog, ok := missingProgramFromWall(wall); ok && prog != "" {
		return strings.Contains(strings.ToLower(cmd), strings.ToLower(prog))
	}
	lowCmd := strings.ToLower(cmd)
	for tok := range strings.FieldsSeq(strings.ToLower(wall)) {
		tok = strings.Trim(tok, "\"'`(),:;!?[]{}<>=")
		if len(tok) < 4 {
			continue
		}
		switch tok {
		case "error", "failed", "fatal", "warning", "indexerror", "typeerror",
			"valueerror", "keyerror", "runtimeerror", "list", "index", "range",
			"line", "file", "most", "recent", "call", "last", "command", "found",
			"exit", "status", "code", "cannot", "could", "with", "from", "that", "this":
			continue
		}
		if strings.Contains(lowCmd, tok) {
			return true
		}
	}
	return false
}

// environmentWrapperNote is the remedy for a missing program, worded rather than
// quoted.
//
// The most frequent wall on this machine — `command not found: timeout`, 34
// sessions — had no remedy line at all, because the pairs recorded for it are
// long commands from other work (`ssh -o ConnectTimeout=10 build-box 'cd … && …'`)
// and environmentRemedy drops anything past the block's width. What those pairs
// have in common is short enough to say: the same command ran with the wrapper
// taken out. #3487 gave the pre-tool line that sentence; this is the same fact
// at session start, where the note on missing_program.go says nine of ten
// sessions told about a missing program ran it anyway.
func environmentWrapperNote(dir, wall string, activation string) string {
	prog, ok := missingProgramFromWall(wall)
	if !ok {
		return ""
	}
	pol := policy.Load()
	ex := sources.NewExcluder()
	for _, p := range index.FixesFor(dir, wall, 4, func(project string) bool {
		return !ex.Match(project) && policyAllowsProject(pol, activation, project)
	}) {
		if sameCommandWithout(p.Failed, p.Command, prog) {
			return "what worked: the same command without `" + prog + "`"
		}
	}
	return ""
}

// missingProgramFromWall reads the program out of a shell's own refusal, which
// every shell words the same way at the end: "command not found: timeout".
func missingProgramFromWall(wall string) (string, bool) {
	const marker = "command not found: "
	i := strings.LastIndex(wall, marker)
	if i < 0 {
		return "", false
	}
	prog := strings.TrimSpace(wall[i+len(marker):])
	if prog == "" || strings.ContainsAny(prog, " \t/`'\"") {
		return "", false
	}
	return prog, true
}

func normalizeEnvironmentWallText(s string) string {
	trimmed := strings.TrimSpace(s)
	if rest, ok := strings.CutSuffix(trimmed, " not found"); ok && rest != "" && strings.Trim(rest, "=") == "" {
		return "== not found"
	}
	return s
}

func isNonEnvironmentWall(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	unbracketed := strings.TrimSpace(strings.TrimPrefix(low, "["))
	if strings.Contains(low, "failed to push some refs") {
		return true
	}
	if strings.HasPrefix(unbracketed, "command timed out after ") ||
		strings.HasPrefix(unbracketed, "timed out after ") ||
		(strings.HasPrefix(low, "[") && strings.Contains(low, "timed out after ")) {
		return true
	}
	return false
}

func isLowSignalEnvironmentWall(s string) bool {
	if isNonEnvironmentWall(s) {
		return true
	}
	low := strings.ToLower(strings.TrimSpace(s))
	if low == "== not found" || strings.HasPrefix(low, "no matches found: --include=") || strings.HasPrefix(low, "no matches found: --exclude=") {
		return true
	}
	if strings.HasPrefix(low, "fatal: not a git repository") || strings.HasPrefix(low, "json.decoder.jsondecodeerror: expecting value:") {
		return true
	}
	if (strings.HasPrefix(low, "fail\t") || strings.HasPrefix(low, "fail ")) && strings.HasSuffix(low, "[build failed]") {
		return true
	}
	if strings.Contains(low, "[redacted:") {
		return true
	}
	return false
}

// environmentSpent is per process, which is what makes "once" countable on
// this side: an MCP server lives for the whole session.
var (
	environmentMu    sync.Mutex
	environmentSpent bool
)

// environmentTTL is how long a delivered block suppresses the next one.
//
// The hook and the MCP server are separate processes, so a per-process guard
// cannot see across them: measured on one session, the block arrived twice —
// once at session start and once on the first recall, five identical lines
// each time. Fifteen minutes covers "the hook injected, the agent called
// recall a moment later" without silencing a session that starts an hour on,
// which gets its own copy from the hook.
const environmentTTL = 15 * time.Minute

// environmentServedRecently reports whether a block went out within the TTL.
// Reading and stamping are separate because the block is spent on delivery: a
// caller that asks and then fails must leave the next one its turn (#1806).
func environmentServedRecently(dir string) bool {
	if b, err := vault.ReadSealedFile(dir, environmentMarker(dir), vault.DomainSidecar); err == nil {
		if ts, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil {
			if time.Since(time.Unix(ts, 0)) < environmentTTL {
				return true
			}
		}
	}
	return false
}

// stampEnvironmentServed records that a block went out, so the hook and the
// server do not both send one.
func stampEnvironmentServed(dir string) {
	p := environmentMarker(dir)
	_ = vault.WriteSealedFile(dir, p, vault.DomainSidecar, []byte(strconv.FormatInt(time.Now().Unix(), 10)), 0o600)
}

func environmentMarker(dir string) string {
	return filepath.Join(filepath.Dir(dir), filepath.Base(dir)+".envblock")
}

// environmentOnce appends the block to the first recall an MCP session serves.
// It is spent on delivery: the caller asks for it, and says so once the reply
// carrying it is built. Spending it up front lost the block for a whole session
// when the recall that asked for it then failed (#1806).
func environmentOnce(dir string) (block string, deliver func()) {
	environmentMu.Lock()
	defer environmentMu.Unlock()
	if environmentSpent {
		return "", func() {}
	}
	if environmentServedRecently(dir) {
		environmentSpent = true
		return "", func() {}
	}
	env := environmentBlock(dir, policy.ActivationMCP)
	if env == "" {
		environmentSpent = true
		return "", func() {}
	}
	return "\n\n" + env, func() {
		environmentMu.Lock()
		environmentSpent = true
		environmentMu.Unlock()
		stampEnvironmentServed(dir)
	}
}
