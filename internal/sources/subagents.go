package sources

import (
	"os"
	"strings"

	"github.com/vshulcz/deja-vu/internal/model"
)

// DEJA_INCLUDE_SUBAGENTS means one thing in every reader (#5301): unset, a
// sub-agent run comes in as the task it was handed, the edits it made and its
// last turns; =1 takes the whole run; =0 leaves it out. Readers used to test
// the variable themselves, and twelve of them never did, so =0 kept their
// children and the default read some of them whole.

// SubagentsOff reports DEJA_INCLUDE_SUBAGENTS=0.
func SubagentsOff() bool { return os.Getenv("DEJA_INCLUDE_SUBAGENTS") == "0" }

// SubagentsWhole reports DEJA_INCLUDE_SUBAGENTS=1.
func SubagentsWhole() bool { return os.Getenv("DEJA_INCLUDE_SUBAGENTS") == "1" }

// HeadlessOff reports DEJA_INCLUDE_HEADLESS=0, which skips non-interactive
// sessions (codex exec, claude -p/SDK, opencode run, antigravity --print).
func HeadlessOff() bool { return os.Getenv("DEJA_INCLUDE_HEADLESS") == "0" }

// ChildOutputFailed reads a line of command output as a failure. The index sets
// it to the reading `fix` mines with, which lives there and sources cannot
// import. Unset, only a runner's own verdict lines are kept from a child.
var ChildOutputFailed func(line string) bool

// childOutputMax bounds what is kept of one output of a child run.
const childOutputMax = 2048

// childOutputLines is what a cut child run keeps of a command's output: the
// lines that read as a failure and the lines a test or build runner prints its
// verdict on, which is all `fix` and the test history read. "" when there are
// none. Whole outputs cost search time: kept whole on one machine's history
// they made search 15% slower, for the same pairs.
func childOutputLines(text string) string {
	var b strings.Builder
	for line := range strings.SplitSeq(text, "\n") {
		if RunOutputVerdict(line) == "" && (ChildOutputFailed == nil || !ChildOutputFailed(line)) {
			continue
		}
		if b.Len() > 0 {
			if b.Len()+1+len(line) > childOutputMax {
				break
			}
			b.WriteByte('\n')
		}
		b.WriteString(line)
	}
	return b.String()
}

// ApplySubagentSwitch is the switch applied to what a reader returned. The
// registry runs every parse through it, so a reader only has to mark its
// children with a spawned Kind. Cutting twice is the same as cutting once, so
// a reader that already cut keeps its own cut.
func ApplySubagentSwitch(ss []model.Session) []model.Session {
	if SubagentsWhole() {
		return ss
	}
	off := SubagentsOff()
	out := ss[:0:0]
	for _, s := range ss {
		if s.IsSpawned() {
			if off {
				continue
			}
			s.Messages = KeepSubagentTail(s.Messages)
		}
		out = append(out, s)
	}
	return out
}

// ApplyHeadlessSwitch drops sessions marked as headless when
// DEJA_INCLUDE_HEADLESS=0. Unset or any other value keeps them unchanged.
func ApplyHeadlessSwitch(ss []model.Session) []model.Session {
	if !HeadlessOff() {
		return ss
	}
	for i, s := range ss {
		if !s.IsHeadless() {
			continue
		}
		out := make([]model.Session, i, len(ss)-1)
		copy(out, ss[:i])
		for _, rest := range ss[i+1:] {
			if !rest.IsHeadless() {
				out = append(out, rest)
			}
		}
		return out
	}
	return ss
}

func switchedParse(f func(string, int64) ([]model.Session, error)) func(string, int64) ([]model.Session, error) {
	if f == nil {
		return nil
	}
	return func(p string, nano int64) ([]model.Session, error) {
		ss, err := f(p, nano)
		return applyReadSwitches(ss), err
	}
}

func switchedParseFrom(f func(string, int64, int64) ([]model.Session, error)) func(string, int64, int64) ([]model.Session, error) {
	if f == nil {
		return nil
	}
	return func(p string, off, nano int64) ([]model.Session, error) {
		ss, err := f(p, off, nano)
		return applyReadSwitches(ss), err
	}
}

func switchedParseDBDelta(f func(string, int64, string) ([]model.Session, string, error)) func(string, int64, string) ([]model.Session, string, error) {
	if f == nil {
		return nil
	}
	return func(p string, nano int64, cursor string) ([]model.Session, string, error) {
		ss, next, err := f(p, nano, cursor)
		return applyReadSwitches(ss), next, err
	}
}

func switchedLoad(f func() []model.Session) func() []model.Session {
	if f == nil {
		return nil
	}
	return func() []model.Session { return applyReadSwitches(f()) }
}

// applyReadSwitches is every switch on what a reader returned: drop headless
// runs before project/remote I/O, resolve any missing/home project attribution
// before ApplyParseSwitches can drop RoleFiles, then run the parse switches
// and sub-agent filter.
func applyReadSwitches(ss []model.Session) []model.Session {
	ss = ApplyHeadlessSwitch(ss)
	for i := range ss {
		// PI-Desktop has an authoritative project catalog. A missing or
		// unassigned row must stay unscoped, not inherit a touched repository.
		if ss[i].Harness == "pi-desktop" && isHomeOrEmptyProject(ss[i].Project) {
			continue
		}
		resolveFallbackProject(&ss[i])
		resolveSessionRemote(&ss[i])
	}
	return ApplySubagentSwitch(ApplyParseSwitches(ss))
}

// withSubagentSwitch wraps every parse a harness makes in the sub-agent and
// parse switches.
func withSubagentSwitch(hs []Harness) []Harness {
	for i := range hs {
		hs[i].Load, hs[i].switched = switchedLoad(hs[i].Load), true
		kinds := make([]FileKind, len(hs[i].Kinds))
		for j, k := range hs[i].Kinds {
			k.Parse = switchedParse(k.Parse)
			k.ParseFrom = switchedParseFrom(k.ParseFrom)
			k.ParseDBDelta = switchedParseDBDelta(k.ParseDBDelta)
			k.switched = true
			kinds[j] = k
		}
		hs[i].Kinds = kinds
	}
	return hs
}
