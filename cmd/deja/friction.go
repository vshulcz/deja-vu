package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/harnesscolor"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/jsonout"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/termwidth"
	"github.com/vshulcz/deja-vu/internal/utf8cut"
)

// frictionRowBytes is what one row of the list holds.
const frictionRowBytes = 79

// `deja friction` names what this machine keeps tripping over.
//
// The idea started as "remember the dead ends" (#527) — abandoned engineering
// approaches an agent should be warned away from. Measured twice, that is not
// what a corpus contains. What recurs across sessions is a tool missing from
// the machine, a Python module never installed, a command that does not exist
// on this platform. Every one of the eight most-recurring error lines on a
// 1150-session store is that, and five appear in more than one harness.
//
// So this reports friction, not knowledge, and it is deliberately a small
// claim: the same specific error, in N separate sessions.

// hasFrictionLine reports whether a record holds anything friction would put in
// its answer. The note about what a rule withheld is a sentence about that
// answer, so a hidden session is only worth counting when it holds one.
// The threshold friction applies to what it prints — a failure has to recur
// across sessions — is deliberately not applied here: it cannot be, without
// building the signature map a second time over records the reader may not see.
// So the note counts sessions holding a failure, not sessions holding a
// recurring one, which is the bar `how` uses for the same sentence.
func hasFrictionLine(text string) bool {
	for line := range strings.SplitSeq(text, "\n") {
		if _, ok := index.FrictionLine(line); ok {
			return true
		}
	}
	return false
}

var frictionFlags = []string{"--limit", "--json", "--settle", "--unsettle"}

func runFriction(dir string, args []string, stdout io.Writer) error {
	limit := 10
	asJSON := false
	settle, unsettle := "", ""
	args = splitKnownValueFlags(args, "--limit", "--settle", "--unsettle")
	for i := 0; i < len(args); i++ {
		if args[i] == "--json" {
			asJSON = true
			continue
		}
		if args[i] == "--settle" || args[i] == "--unsettle" {
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return fmt.Errorf("friction: %s needs the id `deja friction` prints for the wall", args[i])
			}
			raw := args[i+1]
			id := strings.ToLower(strings.TrimSpace(raw))
			if !validWallID(id) {
				return fmt.Errorf("friction: %q is not a wall id — `deja friction` prints one under each wall, eight characters like 3f9a01c2", raw)
			}
			if args[i] == "--settle" {
				settle = id
			} else {
				unsettle = id
			}
			i++
			continue
		}
		// Anything else used to be dropped on the floor, so `deja friction
		// --json` and `--limt 3` answered in prose and exited 0 as though they
		// had been understood (#2253). --json is answered now rather than
		// refused (#1932); anything else still refuses.
		if args[i] != "--limit" {
			if !strings.HasPrefix(args[i], "-") {
				// A wall id passed bare is the mistake, and the flag that takes it
				// is the fix; "unknown flag" sent the reader hunting for a flag.
				return fmt.Errorf("friction: unexpected argument %q — pass the id with --settle %s or --unsettle %s", args[i], args[i], args[i])
			}
			return unknownFlag("friction", args[i], frictionFlags)
		}
		if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
			return errors.New("friction: --limit needs value")
		}
		i++
		n, err := strconv.Atoi(args[i])
		if err != nil || n <= 0 {
			return fmt.Errorf("friction: --limit wants a positive number, got %q", args[i])
		}
		limit = n
	}
	if settle != "" && unsettle != "" {
		return errors.New("friction: --settle and --unsettle are one wall at a time")
	}
	if unsettle != "" {
		// No scan: a wall settled on a store since rebuilt or forgotten is
		// still in the file, and taking it out must not depend on finding it.
		had, err := policy.UnsettleWall(unsettle)
		if err != nil {
			return fmt.Errorf("friction: %w", err)
		}
		if !had {
			return fmt.Errorf("friction: wall %s is not settled", unsettle)
		}
		fmt.Fprintf(stdout, "wall %s is open again — the session-start block names it while it keeps recurring\n", unsettle)
		return nil
	}
	if err := index.Ensure(dir, "", false, os.Stderr); err != nil {
		return ensureError(dir, err)
	}
	pol := policy.Load()
	scan, err := scanFriction(dir, pol)
	if err != nil {
		return err
	}
	if settle != "" {
		return settleWall(stdout, scan.rows, settle)
	}
	rows, sessions := scan.rows, scan.sessions
	withheldOutput, ignoredOutput := scan.withheldOutput, scan.ignoredOutput
	if note := policyHiddenNote(policy.ActivationSearch, scan.withheldSessions); note != "" {
		fmt.Fprintln(os.Stderr, note)
	}
	if note := ignoredHiddenNoteFor("answer", scan.ignoredSessions); note != "" {
		fmt.Fprint(os.Stderr, note)
	}
	if asJSON {
		return writeFrictionJSON(stdout, rows, sessions, limit)
	}
	if len(rows) == 0 {
		// The count is sessions-with-tool-output, and it reads as
		// sessions-indexed: a store with six conversations reported zero,
		// which is the sentence #637 was about — a reader told the index holds
		// nothing concludes the tool is broken (#705).
		// Two counts, because they answer two questions. What is on disk
		// decides whether this machine has any history at all, and what the
		// rules leave decides how much friction had to read: naming the store
		// for the second put "none of the 4 indexed sessions" over a note
		// saying two of them are withheld (#2709, the shape #2707 fixed on the
		// empty search). Reading the store count for the first is what keeps a
		// machine whose history is entirely behind a rule from being told it
		// has none.
		stored, err := index.SessionCount(dir)
		total := stored
		if reach, _, _, ok := reachableSessionCount(dir); ok {
			total = reach
		}
		switch {
		case err != nil || stored == 0:
			// "no sessions are indexed yet" is a claim about the machine, and
			// a store deja is not allowed to open produces the same zero —
			// the failure #1020 closed on last and search. friction is where
			// someone lands when recall feels thin, so it is the worst place
			// to say the history is not there (#1044).
			fmt.Fprintln(stdout, strings.TrimPrefix(emptyIndexHint("nothing recurring"), "deja: "))
		case sessions == 0 && withheldOutput > 0:
			// The sessions that recorded tool output are exactly the ones a
			// rule took away, and saying the machine never had them is a claim
			// about the store rather than about the rule — the misread #637
			// and #1044 closed elsewhere. The stderr note above says the same
			// thing, and stdout is what a redirect keeps (#2319).
			fmt.Fprintf(stdout, "nothing recurring — the trust policy withheld the %d session%s that recorded tool output, which is what friction reads errors from\n",
				withheldOutput, pluralS(withheldOutput))
		case sessions == 0 && ignoredOutput > 0:
			// The same claim about the store rather than about the rule, for
			// the other rule: the sessions with the tool output are there and
			// the ignore rule is what keeps them out (#2630).
			fmt.Fprintf(stdout, "nothing recurring — the ignore rule keeps the %d session%s that recorded tool output out of recall, which is what friction reads errors from\n",
				ignoredOutput, pluralS(ignoredOutput))
		case sessions == 0 && total == 0:
			// Every session on this machine is behind a rule, and none of them
			// recorded tool output — so neither arm above fired and the count
			// is zero. "none of the 0 indexed sessions" is arithmetic; what
			// the reader needs is which rule leaves friction nothing to read.
			fmt.Fprintf(stdout, "nothing recurring — %s keeps every one of the %d indexed session%s out of recall, and friction reads errors from what it may open\n",
				emptiedBy(pol), stored, pluralS(stored))
		case sessions == 0:
			fmt.Fprintf(stdout, "nothing recurring — none of the %d indexed session%s recorded tool output, which is what friction reads errors from\n",
				total, pluralS(total))
		case sessions == total:
			// The parenthetical is there to say how much was not read. When
			// the rules leave exactly the sessions that recorded tool output,
			// it repeats the number beside it.
			fmt.Fprintf(stdout, "nothing recurring in the %d session%s that recorded tool output — no error hit %d separate sessions\n",
				sessions, pluralS(sessions), index.FrictionMinSessions)
		default:
			fmt.Fprintf(stdout, "nothing recurring in the %d session%s that recorded tool output (of %d indexed) — no error hit %d separate sessions\n",
				sessions, pluralS(sessions), total, index.FrictionMinSessions)
		}
		return nil
	}
	total := len(rows)
	if len(rows) > limit {
		rows = rows[:limit]
	}
	fmt.Fprintf(stdout, "what this machine keeps tripping over — %d session%s read\n", sessions, pluralS(sessions))
	settled := policy.LoadSettled()
	lines := frictionRowLines(rows)
	// On a terminal the error is bold, the harnesses carry their colours and
	// the line under it is dimmed, so the list scans by error.
	color, width := search.ColorOK(stdout), printableWidth(stdout)
	for i, r := range rows {
		line := termwidth.Indent(lines[i], width, fmt.Sprintf("  %2d sessions  ", r.n), "               ")
		if color {
			head := fmt.Sprintf("  %2d sessions  ", r.n)
			line = head + statBold + strings.TrimPrefix(line, head) + statReset
		}
		fmt.Fprintln(stdout, line)
		where := strings.Join(r.harnesses, ", ")
		if color {
			names := make([]string, len(r.harnesses))
			for j, h := range r.harnesses {
				names[j] = harnesscolor.Paint(h, h, true)
			}
			where = strings.Join(names, statDim+", "+statReset)
		}
		last := ""
		if !r.when.IsZero() {
			last = " · last " + search.DisplayDate(r.when)
		}
		// The id is what --settle takes, and it is printed on every row: a
		// wall that is not settled yet is the one a reader wants to name.
		last += " · id " + r.id
		if at, ok := settled[r.id]; ok {
			if settled.Hides(r.id, r.started) {
				last += " · settled " + search.DisplayDate(at)
			} else {
				last += " · hit again after it was settled " + search.DisplayDate(at)
			}
		}
		if color {
			last = statDim + last + statReset
		}
		fmt.Fprintf(stdout, "               %s%s\n", where, last)
	}
	// The header claims to say what this machine keeps tripping over, so a cut
	// list with nothing after it reads as all of it — the sentence `how` and
	// `files` print for the same flag (#2311).
	if total > len(rows) {
		fmt.Fprintf(os.Stderr, "deja: showing %d of %d — raise --limit for the rest\n", len(rows), total)
	}
	return nil
}

// frictionScan is one pass over the record log: the recurring errors, ranked,
// and the counts the sentences around them need. The install proof reads it
// too, so the loop lives here rather than inside runFriction (#2966).
type frictionScan struct {
	rows     []frictionRow
	sessions int // sessions that recorded tool output and were read
	// Sessions a rule kept out — those with a friction line in them, and those
	// that recorded tool output at all; two sentences, two counts (#2794).
	withheldSessions, ignoredSessions int
	withheldOutput, ignoredOutput     int
}

func scanFriction(dir string, pol policy.Policy) (*frictionScan, error) {
	type seen struct {
		sessions map[string]bool
		harness  map[string]bool
		last     time.Time
		// text is the occurrence to show. One failure prints differently on
		// every run — a port, a pid, an ip — and the signature is what folds
		// them together, so the row needs one of the texts to name: the newest,
		// because the port it printed last is the port the reader will see next
		// (#2375).
		text string
		// started is when the newest session holding it began, which is what
		// a settle is held against.
		started time.Time
	}
	found := map[uint64]*seen{}
	sessions := map[string]bool{}
	// friction reads across the whole store, so a peer's recurring errors — its
	// hosts, its infra IPs — surfaced here even when the trust policy withheld
	// imported content from every other browsing surface. Browsing is the search
	// activation, as in `last` and `stats` (#937, and its friction gap #1120).
	// Sessions, not records: the note says "hides N matching sessions", and
	// counting the callback's firings reported one hidden session with ten
	// error lines as ten (#1639).
	withheldSessions := map[string]bool{}
	// And the rule that keeps a tree out of recall altogether. friction reads
	// the record log rather than ranking, so it never passed through the place
	// the rule is applied and read the ignored tree's errors as this machine's
	// own (#2630).
	ignoredSessions := map[string]bool{}
	// And the sessions a rule took away that recorded tool output at all, green
	// or not: that is what the lines on stdout are about, and it is a different
	// number from the one the note above them uses.
	withheldOutput := map[string]bool{}
	ignoredOutput := map[string]bool{}
	// One pass over the record log rather than a load per session: loading by
	// identity walks the whole log each time, which put this command at 2m46s
	// on a 1150-session store.
	if err := index.EachToolOutput(dir, func(meta index.SessionMeta, r index.Record) {
		if sources.HarnessExcluded(meta.Harness) {
			return
		}
		// Whether the record is withheld is decided here; whether friction
		// would have said anything about it is decided below, and that is where
		// the counts are taken. Counted here, they were about tool output
		// rather than about failures: a machine whose hidden sessions only ever
		// printed `ok 12 tests passed` was told a rule was keeping matching
		// sessions back, and "matching" is the word the sentence uses (#2794,
		// the sibling of #2766).
		denied := !pol.Allows(policy.ActivationSearch, meta.Project)
		ignored := !denied && pol.Ignored(meta.Path, meta.Project)
		if denied || ignored {
			// Two counts, because two sentences: the note on stderr says a rule
			// hides *matching* sessions, and the line on stdout says the
			// sessions that *recorded tool output* are the ones a rule took
			// away. A session whose output is all green belongs to the second
			// and not the first.
			hit := hasFrictionLine(r.Text)
			key := meta.Key()
			if denied {
				withheldOutput[key] = true
				if hit {
					withheldSessions[key] = true
				}
			} else {
				ignoredOutput[key] = true
				if hit {
					ignoredSessions[key] = true
				}
			}
			return
		}
		key := meta.Key()
		sessions[key] = true
		for raw := range strings.SplitSeq(r.Text, "\n") {
			line, sig, ok := index.FrictionSignature(raw)
			if !ok {
				continue
			}
			s := found[sig]
			if s == nil {
				s = &seen{sessions: map[string]bool{}, harness: map[string]bool{}, text: line}
				found[sig] = s
			}
			s.sessions[key] = true
			s.harness[meta.Harness] = true
			if t := index.NewestStart([]index.SessionMeta{meta}); t.After(s.started) {
				s.started = t
			}
			if r.Time.After(s.last) || s.text == "" {
				s.last = r.Time
				s.text = line
			}
		}
	}); err != nil {
		return nil, fmt.Errorf("friction: %w", err)
	}
	var rows []frictionRow
	for sig, s := range found {
		line := normalizeEnvironmentWallText(s.text)
		if len(s.sessions) < index.FrictionMinSessions {
			continue
		}
		hs := make([]string, 0, len(s.harness))
		for h := range s.harness {
			hs = append(hs, h)
		}
		sort.Strings(hs)
		rows = append(rows, frictionRow{line: line, when: s.last, n: len(s.sessions), harnesses: hs,
			id: index.WallHandle(sig), started: s.started})
	}
	sort.Slice(rows, func(i, j int) bool {
		li, lj := isLowSignalEnvironmentWall(rows[i].line), isLowSignalEnvironmentWall(rows[j].line)
		if li != lj {
			return !li
		}
		if rows[i].n != rows[j].n {
			return rows[i].n > rows[j].n
		}
		return rows[i].line < rows[j].line
	})
	return &frictionScan{
		rows: rows, sessions: len(sessions),
		withheldSessions: len(withheldSessions), ignoredSessions: len(ignoredSessions),
		withheldOutput: len(withheldOutput), ignoredOutput: len(ignoredOutput),
	}, nil
}

// frictionRowLines renders the lines about to be printed. Two failures of one
// service can share every byte before the cut — a connection refused and a
// connection reset carry the same URL first — and the list then printed one
// line twice with a count beside each, which reads as a single error counted
// wrong (#3401). Where the cut collides, it moves into the middle of the line
// so the end that tells them apart survives.
func frictionRowLines(rows []frictionRow) []string {
	out := make([]string, len(rows))
	same := map[string]int{}
	for i, r := range rows {
		out[i] = trimFriction(r.line)
		same[out[i]]++
	}
	for i, r := range rows {
		if same[out[i]] > 1 {
			out[i] = elideFrictionMiddle(r.line)
		}
	}
	return out
}

// elideFrictionMiddle keeps both ends of a line within the row's width. Same
// bound and same sanitising as trimFriction, rune-safe at both cuts.
func elideFrictionMiddle(l string) string {
	const ellipsis = "…"
	s := search.SafeLine(l)
	if len(s) <= frictionRowBytes {
		return s
	}
	tail := (frictionRowBytes - len(ellipsis)) / 2
	head := frictionRowBytes - len(ellipsis) - tail
	headPart := utf8cut.Bytes(s, head)
	tailPart := utf8cut.TailBytes(s, tail)
	if headPart == "" || tailPart == "" {
		return truncatePlanBytes(s, frictionRowBytes)
	}
	return strings.TrimSpace(headPart) + ellipsis + strings.TrimSpace(tailPart)
}

func trimFriction(l string) string {
	// Sanitised first. A wall is text out of a transcript deja did not write,
	// and this was the one surface printing it as recorded: an ANSI escape
	// recoloured the rest of the screen and U+202E reversed the reading order
	// of everything after it. Every other place a recorded line is shown runs
	// it through SafeLine; this now does too.
	//
	// Rune-safe: a wall recorded in Russian or Chinese was cut mid-character
	// and printed as a broken byte (#1319). The bound includes the mark, so a
	// line loses one character rather than gaining one.
	return truncatePlanBytes(search.SafeLine(l), frictionRowBytes)
}

// emptiedBy names the rule that leaves a path nothing to read. Both can be in
// force; the ignore rule is named first because it is the one written by hand
// in a file the reader edits.
func emptiedBy(pol policy.Policy) string {
	if len(pol.IgnorePatterns()) > 0 {
		return "the ignore rule (" + strings.Join(pol.IgnorePatterns(), ", ") + ")"
	}
	return "the trust policy (" + policy.ActivationSearch + ": " + pol.Describe(policy.ActivationSearch) + ")"
}

// frictionRow is one recurring error, shared by the prose and JSON renderers so
// they cannot disagree about what a row is.
type frictionRow struct {
	line      string
	when      time.Time
	n         int
	harnesses []string
	id        string
	started   time.Time
}

// validWallID accepts what index.WallHandle prints.
func validWallID(id string) bool {
	if len(id) != 8 {
		return false
	}
	for _, c := range id {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

// settleWall records that a wall's cause is fixed. Only a wall the list holds
// can be settled, so a mistyped id says so rather than settling nothing.
func settleWall(stdout io.Writer, rows []frictionRow, id string) error {
	for _, r := range rows {
		if r.id != id {
			continue
		}
		if err := policy.SettleWall(id, time.Now()); err != nil {
			return fmt.Errorf("friction: %w", err)
		}
		fmt.Fprintf(stdout, "settled `%s` — the session-start block leaves it out until a new session hits it again; --unsettle %s takes this back\n",
			trimFriction(r.line), id)
		return nil
	}
	return fmt.Errorf("friction: no recurring wall has the id %s — `deja friction` lists them", id)
}

// frictionJSON is the `deja friction --json` envelope. See docs/json-output.md.
//
// Carries the two counts a caller cannot recover from the rows, on the same
// reasoning as the v2 search envelope: how many recurring errors there were
// before the cap, and whether the cap hid any. Reading len(rows) answers
// neither once --limit is in play.
//
// sessions_read is the denominator the prose header states, and min_sessions is
// the threshold a row had to clear — without it a consumer cannot tell an empty
// result meaning "nothing recurs" from one meaning "nothing recurred twice".
type frictionJSON struct {
	SchemaVersion int               `json:"schema_version"`
	SessionsRead  int               `json:"sessions_read"`
	MinSessions   int               `json:"min_sessions"`
	Total         int               `json:"total"`
	Truncated     bool              `json:"truncated"`
	Rows          []frictionRowJSON `json:"rows"`
}

type frictionRowJSON struct {
	Error     string   `json:"error"`
	Sessions  int      `json:"sessions"`
	Harnesses []string `json:"harnesses"`
	// Omitted rather than zero-valued, like the fix envelope: a row with no
	// recorded time is a real state and "0001-01-01" is not a date.
	Last string `json:"last,omitempty"`
	// ID is what `deja friction --settle` takes.
	ID string `json:"id"`
	// Settled is when the wall was settled, while the settle holds; a wall
	// hit again in a newer session is open and carries none.
	Settled string `json:"settled,omitempty"`
}

func writeFrictionJSON(stdout io.Writer, rows []frictionRow, sessionsRead, limit int) error {
	total := len(rows)
	if len(rows) > limit {
		rows = rows[:limit]
	}
	out := make([]frictionRowJSON, 0, len(rows))
	settled := policy.LoadSettled()
	for _, r := range rows {
		row := frictionRowJSON{
			// Sanitised, but not truncated. trimFriction bounds the line to 79
			// bytes because that is what fits a terminal row; a JSON consumer
			// has no such row, and a clipped error can no longer be matched
			// against the error it came from or passed back to `deja fix`.
			Error:     search.SafeLine(r.line),
			Sessions:  r.n,
			Harnesses: r.harnesses,
		}
		if !r.when.IsZero() {
			row.Last = r.when.UTC().Format(time.RFC3339)
		}
		row.ID = r.id
		if settled.Hides(r.id, r.started) {
			row.Settled = settled[r.id].UTC().Format(time.RFC3339)
		}
		out = append(out, row)
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(frictionJSON{
		SchemaVersion: jsonout.Version,
		SessionsRead:  sessionsRead,
		MinSessions:   index.FrictionMinSessions,
		Total:         total,
		Truncated:     total > len(rows),
		Rows:          out,
	})
}
