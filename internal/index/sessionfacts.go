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
)

// A recall hit says what a session talked about, and then the reader runs
// something to find out whether it is true — correctly, because prose is a
// claim. What the session ran is recorded, with the exit status the harness
// appended, and "exit 0 here" is not a claim.
//
// Per session rather than aggregated, so commands.gob cannot answer it: that
// table is about what recurs across the store, and this is about the one
// session in front of the reader. The files are already in the manifest
// (SessionMeta.Touched), so they are not repeated here.
//
// The record log holds all of it already, but only a full scan can find one
// session's records in it, which costs seconds — too slow for a surface that
// answers in milliseconds. So the durable part is computed once at build, the
// way the command tables are.
const (
	sessionFactsFile = "sessionfacts.gob"
	// What one session's entry may carry. A session that ran eighty commands
	// is a marathon, and the last few are the ones that worked; the rest is
	// bytes in every index and lines in an answer nobody reads.
	sessionFactsCommands = 4
	sessionFactsTextMax  = 200
	// sessionFactsMax bounds the table on a store with a very long tail.
	sessionFactsMax = 40000
)

// SessionFact is what one session ran.
type SessionFact struct {
	// Commands are the commands it ran, most recently first, with the outcome
	// the transcript recorded.
	Commands []SessionCommand `json:",omitempty"`
}

// SessionCommand is one command a session ran and what the transcript said
// happened to it.
type SessionCommand struct {
	Text string
	// Exit is the status the harness appended, and Known says whether it did:
	// most harnesses record one, and a command with no status is evidence of
	// nothing either way. The pair is what lets an answer say "passed here"
	// rather than "was run here".
	Exit  int  `json:",omitempty"`
	Known bool `json:",omitempty"`
}

// Passed reports a command the transcript saw finish cleanly.
func (c SessionCommand) Passed() bool { return c.Known && c.Exit == 0 }

func sessionFactsPath(dir string) string { return filepath.Join(dir, sessionFactsFile) }

// buildSessionFacts writes the per-session table from the sessions a full build
// holds. Failures are swallowed: it is an extra, never a reason to fail a build.
func buildSessionFacts(tmp string, ss []model.Session) {
	out := make(map[string]SessionFact, len(ss))
	for _, s := range ss {
		if f, ok := sessionFactOf(commandsInTimeOrder(s.Messages)); ok {
			out[s.Key()] = f
		}
		if len(out) >= sessionFactsMax {
			break
		}
	}
	if len(out) == 0 {
		return
	}
	_ = writeGob(sessionFactsPath(tmp), out)
}

// commandsInTimeOrder is msgs as a pass reads them back for the facts: in
// time order, as written where times tie. Copies of one session are written
// one after the other, so their commands interleave in time, and "most
// recently first" was the last copy's first.
func commandsInTimeOrder(msgs []model.Message) []model.Message {
	var last time.Time
	sorted := true
	for _, m := range msgs {
		if m.Role == roleCommand {
			sorted = sorted && !m.Time.Before(last)
			last = m.Time
		}
	}
	if sorted {
		return msgs
	}
	var cmds []model.Message
	for _, m := range msgs {
		if m.Role == roleCommand {
			cmds = append(cmds, m)
		}
	}
	sort.SliceStable(cmds, func(i, j int) bool { return cmds[i].Time.Before(cmds[j].Time) })
	return cmds
}

// SessionFactFromMessages reduces ms to the commands run within that slice.
func SessionFactFromMessages(ms []model.Message) (SessionFact, bool) {
	return sessionFactOf(commandsInTimeOrder(ms))
}

// sessionFactOf reduces one session's messages to what a reader can act on.
func sessionFactOf(msgs []model.Message) (SessionFact, bool) {
	var f SessionFact
	seenCmd := map[string]bool{}
	// One command past the cap, kept for the one that checked the work.
	// Read off a real store: a session ends on `gh pr checks`, a commit and
	// some cleanup, and the `make test` that proved the change sits further
	// up — so a table of the last four commands holds the answer to "how is
	// this checked here" almost never.
	keptVerify := false
	// Backwards: the file a session ended in and the command that finally ran
	// are the ones worth handing back, and a long session's opening moves are
	// usually the ones it abandoned.
	for _, m := range slices.Backward(msgs) {

		if m.Role == roleCommand {
			if len(f.Commands) >= sessionFactsCommands && keptVerify {
				continue
			}
			// The marker a source appends sits at the end of the record, which
			// for a one-line command record is the end of the line — but a
			// record carrying the command and its output is the same shape with
			// the marker further down, and reading only the first line called
			// every such command's outcome unknown.
			body, code, recorded := CommandExitOutcome(strings.TrimRight(m.Text, " \t\r\n"))
			line := strings.TrimSpace(firstTextLine(body))
			cmd := withoutExitStatus(line)
			if cmd == "" || len(cmd) > sessionFactsTextMax {
				continue
			}
			key := normalizeCommand(cmd)
			if key == "" || seenCmd[key] {
				continue
			}
			verifies := VerifyCommand(cmd)
			if len(f.Commands) >= sessionFactsCommands && !verifies {
				continue
			}
			keptVerify = keptVerify || verifies
			seenCmd[key] = true
			sc := SessionCommand{Text: cmd}
			if recorded {
				sc.Exit, sc.Known = code, true
			} else if c, ok := CommandExitStatus(line); ok {
				sc.Exit, sc.Known = c, true
			}
			f.Commands = append(f.Commands, sc)
		}
	}
	if len(f.Commands) == 0 {
		return SessionFact{}, false
	}
	return f, true
}

// ReadSessionFacts reads the table, or nil when this index was built before it
// existed — every caller treats a missing entry as "nothing to add". Callers
// receive an isolated copy safe to mutate.
func ReadSessionFacts(dir string) map[string]SessionFact {
	return cloneSessionFacts(readSessionFactsShared(dir))
}

// ReadSessionFactsShared returns the cached table without copying. Callers must
// not mutate the returned map or its nested Command slices.
func ReadSessionFactsShared(dir string) map[string]SessionFact {
	return readSessionFactsShared(dir)
}

func readSessionFactsShared(dir string) map[string]SessionFact {
	if dir == "" {
		dir = DefaultDir()
	}
	if err := ensureVaultUnlocked(dir); err != nil {
		return nil
	}
	p := sessionFactsPath(dir)
	fi, err := os.Stat(p)
	if err != nil {
		return nil
	}
	norm := normSnapshotDir(dir)
	warmFileIdentity(fi)
	snapshots.mu.Lock()
	snap := snapshots.getOrCreateLocked(norm)
	if snap.sessionFactsOK && sameGeneration(snap.sessionFactsFI, fi) {
		snapshots.touchLocked(norm)
		cached := snap.sessionFacts
		snapshots.mu.Unlock()
		return cached
	}
	wantEpoch := snap.epoch
	snapshots.mu.Unlock()
	var out map[string]SessionFact
	if err := readGob(p, &out); err != nil {
		return nil
	}
	storeSessionFactsAtEpoch(dir, wantEpoch, fi, out)
	return out
}

func cloneSessionFacts(in map[string]SessionFact) map[string]SessionFact {
	if in == nil {
		return nil
	}
	out := maps.Clone(in)
	for k, f := range out {
		if f.Commands != nil {
			f.Commands = slices.Clone(f.Commands)
			out[k] = f
		}
	}
	return out
}

// SessionFactOf is the entry for one session, if the table has one.
func SessionFactOf(dir, harness, id string) (SessionFact, bool) {
	facts := readSessionFactsShared(dir)
	if facts == nil {
		return SessionFact{}, false
	}
	f, ok := facts[harness+":"+id]
	return f, ok
}

// BuildSessionFactsForTest writes the table from sessions in memory, for tests
// in other packages that need one entry rather than a whole index.
func BuildSessionFactsForTest(dir string, ss []model.Session) { buildSessionFacts(dir, ss) }
