package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/app"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/jsonout"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// `deja how` answers "how do I run this here" from what was actually run here.
//
// Commands, file lists and edits are 38% of the record log and none of it
// reaches ranking: those roles are served only when asked for by role, because
// a path that happens to contain the words of a question is not an answer to
// it. But the command someone ran, with the flags that worked on this machine,
// is the most reusable thing in a store — and 9.6% of user turns on a
// 1165-session store are asking for exactly that.
//
// So it gets its own channel rather than a place in ranking: exact-ish match on
// the command text, ordered by how many separate sessions ran it.

const howCommandMax = 200

// stripViewerPipe drops trailing output-slicing pipes (`| head ...`, `| tail ...`,
// `2>&1 | tail ...`) that agents append to cap stdout, so `go test ./... 2>&1 | tail -50`
// and `golangci-lint run | head -40` group with the canonical command.
func stripViewerPipe(cmd string) string {
	return index.StripViewerPipe(cmd)
}

type howEntry = app.HowEntry

var howFlags = []string{"--project", "--all-projects", "--limit", "--json", "--scope"}

func runHow(dir string, args []string, stdout io.Writer) error {
	limit := 8
	project := ""
	allProjects := false
	asJSON := false
	readScope := query.ScopeAll
	var terms []string
	args = splitKnownValueFlags(args, "--project", "--limit", "--scope")
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			asJSON = true
		case "--limit":
			// What was typed has to do something: a flag with nothing after it,
			// an unknown flag and an empty argument all used to pass through in
			// silence, the same holes files had (#1630, #1628).
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return errors.New("how: --limit needs value")
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n <= 0 {
				return fmt.Errorf("how: --limit wants a positive number, got %q", args[i])
			}
			limit = n
		case "--project":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return errors.New("how: --project needs value")
			}
			i++
			project = args[i]
		case "--scope":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return errors.New("how: --scope needs value")
			}
			i++
			parsed, err := parseReadScope(args[i])
			if err != nil {
				return err
			}
			readScope = parsed
		case "--all-projects":
			// The answer is scoped to this project by default (#3705); this
			// asks the machine instead.
			allProjects = true
		case "--":
			// A command can start with a dash — `deja how -- -run`.
			for _, w := range args[i+1:] {
				if strings.TrimSpace(w) != "" {
					terms = append(terms, w)
				}
			}
			i = len(args)
		default:
			if strings.HasPrefix(args[i], "-") {
				return fmt.Errorf("%w; a query that starts with a dash goes after `--`", unknownFlag("how", args[i], howFlags))
			}
			if strings.TrimSpace(args[i]) != "" {
				terms = append(terms, args[i])
			}
		}
	}
	if len(terms) == 0 {
		return usageError("how")
	}
	// --all-projects answers for the whole machine, which silently swallowed
	// a --project beside it (#6422). Refuse the two scopes together.
	if allProjects && strings.TrimSpace(project) != "" {
		return errors.New("how: --project cannot be combined with --all-projects")
	}
	var teamHits []index.TeamHit
	if readScope != query.ScopePersonal {
		teamProject := project
		if allProjects {
			teamProject = ""
		}
		var tErr error
		teamHits, _, tErr = queryTeamForMode(dir, strings.Join(terms, " "), "", readScope, "how", teamProject, howCwd(), nil, limit)
		if tErr != nil {
			return tErr
		}
	}
	if readScope == query.ScopeTeam {
		if asJSON {
			return writeHowJSON(stdout, nil, limit, 0, 0, project, teamHits)
		}
		if len(teamHits) == 0 {
			fmt.Fprintf(stdout, "deja: no team knowledge mentions %q\n", strings.Join(terms, " "))
			return nil
		}
		fmt.Fprintln(stdout, formatTeamHitsSection("Team knowledge:", teamHits))
		return nil
	}
	if err := ensureForCLIRead(dir); err != nil {
		return ensureError(dir, err)
	}
	resolvedScope, _ := resolveQueryScope(QueryScopeInput{
		CWD:         howCwd(),
		Project:     project,
		AllProjects: allProjects,
		Activation:  policy.ActivationSearch,
	})
	scope := resolvedScope.Projects
	// Nothing here does not mean nothing anywhere: the scope is a default, and
	// an agent told "no command on this machine mentions it" when one does
	// goes and invents one (#3705, the reasoning #2630 wrote for the ignore
	// rule). The counters too, not only the rows: the note that says a rule hid
	// the answer is what keeps an agent from inventing a command, and a scope
	// with nothing in it zeroes that note as surely as it zeroes the rows.
	entries, hidden, ignored, widened, err := howEntriesWithFallback(dir, terms, scope, resolvedScope.CanWidenToMachine(), policy.ActivationSearch)
	if err != nil {
		return err
	}
	if widened {
		scope = nil
	}
	if note := ignoredHiddenNoteFor("answer", ignored); note != "" {
		fmt.Fprint(os.Stderr, note)
	}
	if asJSON {
		return writeHowJSON(stdout, entries, limit, hidden, ignored, howScopeName(scope), teamHits)
	}
	if len(entries) == 0 {
		if len(teamHits) > 0 {
			fmt.Fprintln(stdout, formatTeamHitsSection("Team knowledge:", teamHits))
			return nil
		}
		if note := policyHiddenNote(policy.ActivationSearch, hidden); note != "" {
			fmt.Fprint(stdout, note)
			return nil
		}
		if note := howDataNote(); note != "" {
			fmt.Fprintln(stdout, "deja: "+note)
			return nil
		}
		fmt.Fprintf(stdout, "no command on this machine mentions %q\n", strings.Join(terms, " "))
		return nil
	}
	entries = app.CollapseHowScreenEntries(entries)
	writeHowEntriesFor(stdout, entries, limit, " · last ", true)
	// Which project answered. An agent that reads the rows and not this line
	// still gets the right commands; one that reads both knows whether the
	// answer is about the repository it is standing in (#3705).
	if line := projectScopeHint(scope, widened); line != "" {
		fmt.Fprintln(stdout, dimFor(stdout, line))
	}
	// The cap said nothing, so eight of thirteen ways to run the tests read as
	// thirteen — the misread the search screen already avoids (#1632). On
	// stderr, where search puts the same line: stdout stays the list.
	if note := howCapNote(len(entries), limit, "raise --limit for the rest"); note != "" {
		fmt.Fprintf(os.Stderr, "deja: %s\n", note)
	}
	if len(teamHits) > 0 {
		fmt.Fprintf(stdout, "\n%s\n", formatTeamHitsSection("Team knowledge:", teamHits))
	}
	return nil
}

// writeHowEntries is the answer both surfaces print. The MCP tool used to
// build its own copy of this loop, so what the CLI learned to say the agent
// never heard — and the cap note was the drift showing (#1634). The one
// difference that is real stays a parameter: the separator before the date.
func writeHowEntries(w io.Writer, entries []howEntry, limit int, lastSep string) {
	writeHowEntriesFor(w, entries, limit, lastSep, false)
}

// writeHowEntriesFor is writeHowEntries with the person at a terminal in mind
// when human is set: on a terminal the command without the "$ " the record
// carries — under the shell's own prompt it read as a second one — and bold,
// and the day in the form the other screens print. The MCP answer keeps its
// shape.
func writeHowEntriesFor(w io.Writer, entries []howEntry, limit int, lastSep string, human bool) {
	color := human && search.ColorOK(w)
	app.WriteHowEntries(w, entries, limit, lastSep, app.HowRenderOptions{
		Human:             human,
		StripDollarPrompt: human && printableWidth(w) > 0,
		Color:             color,
		BoldPrefix:        statBold,
		DimPrefix:         statDim,
		ResetSuffix:       statReset,
	})
}

// howCapNote is the sentence that says the list was cut, or empty when it was
// not. One sentence, so the agent and the reader are told the same thing —
// except for how to see the rest, which is a flag at a terminal and another
// call over MCP, where there is no flag to raise.
func howCapNote(found, limit int, raise string) string {
	return app.HowCapNote(found, limit, raise)
}

// howEntriesWithFallback groups the commands that mention every term, so the same
// invocation run on twenty days counts as one answer with a weight.
//
// The activation is the caller's, not a constant: the same command table is
// served to the person at their own terminal and to an agent over MCP, and the
// trust policy keys on which of those it is. Hardcoding the search activation
// here meant a machine that allows imported memory in its owner's searches and
// denies it over MCP handed the imported command to the agent anyway — while
// recall, asked the same thing, correctly said it was withholding something.
//
// The count of what was withheld travels with it, because filtering alone turns
// a leak into a confident "no command mentions that" over records the policy
// hid, and an agent told nothing exists invents something.
//
// projects scopes the answer: any of those names matching a record's project is
// enough, and an empty list is the whole machine. The default is the project of
// the working directory, because this is the surface whose answer gets run —
// asked in one repository it used to answer with another's wrapper, forty runs
// of `rtk go test ./...` above this repository's own command (#3705).
func howEntriesWithFallback(dir string, terms []string, projects []string, widen bool, activation string) ([]howEntry, int, int, bool, error) {
	return scanHowEntries(dir, terms, projects, widen, activation, nil)
}

// Collect failures only after all the same visibility checks as the command list.
// A later successful run of the same command isn't evidence of a failure.
func scanHowEntries(dir string, terms, projects []string, widen bool, activation string, history *orientHistory) ([]howEntry, int, int, bool, error) {
	pol := policy.Load()
	excluded := sources.ExcludedHarnesses()
	lowTerms := make([]string, len(terms))
	for i, t := range terms {
		lowTerms[i] = strings.ToLower(t)
	}
	type bucket struct {
		hidden  map[string]bool
		ignored map[string]bool
		byCmd   map[string]*howEntry
	}
	// Sessions, not records: the sentence this feeds says "matching sessions",
	// and one withheld session that ran a command five times was reported as
	// five (#1641, the shape #1639 fixed for friction).
	// The other rule that takes sessions out of an answer. It is applied inside
	// retrieval, and this screen reads the record log instead of ranking, so it
	// was not applied here at all: a tree the reader asked deja to stay out of
	// answered "how do I run this here" — and the default rule is the temp tree
	// a background agent makes for itself (#2630).
	scoped := bucket{hidden: map[string]bool{}, ignored: map[string]bool{}, byCmd: map[string]*howEntry{}}
	const (
		metaUnseen  uint8 = 0
		metaAllowed uint8 = 1
		metaHidden  uint8 = 2
		metaIgnored uint8 = 3
	)
	metaStatus := map[string]uint8{}
	sessionStatus := func(meta index.SessionMeta) (string, uint8) {
		k := meta.Key()
		if st := metaStatus[k]; st != metaUnseen {
			return k, st
		}
		if !policyAllowsProject(pol, activation, meta.Project) {
			metaStatus[k] = metaHidden
			return k, metaHidden
		}
		if pol.Ignored(meta.Path, meta.Project) {
			metaStatus[k] = metaIgnored
			return k, metaIgnored
		}
		metaStatus[k] = metaAllowed
		return k, metaAllowed
	}
	recordInto := func(b *bucket, meta index.SessionMeta, r index.Record, cmd, low string, code int, hasExit bool) {
		// The rules after the question, not before it: the sentence says the
		// policy "hides N matching sessions", and counting every withheld
		// session that ran any command at all made that number about the
		// store rather than about what was asked — `deja how terraform` said
		// three were hidden on a machine whose hidden sessions only ever ran
		// `go test` (#2766). `files` is the shape this follows: it counts
		// from what was already searched.
		switch k, st := sessionStatus(meta); st {
		case metaHidden:
			b.hidden[k] = true
			return
		case metaIgnored:
			b.ignored[k] = true
			return
		}
		e := b.byCmd[low]
		if e == nil {
			e = &howEntry{Command: cmd, Sessions: map[string]bool{}}
			b.byCmd[low] = e
		}
		e.Runs++
		if hasExit {
			e.Outcomes++
			if code != 0 {
				if e.Failures > 0 && code != e.ExitCode {
					e.MixedExit = true
				}
				e.ExitCode = code
				e.Failures++
				if history != nil {
					history.failed(meta, r, cmd)
				}
			}
		}
		e.Sessions[r.Key] = true
		if r.Time.After(e.Last) {
			e.Last = r.Time
		}
	}
	scanCommand := func(b *bucket) func(index.SessionMeta, index.Record) {
		return func(meta index.SessionMeta, r index.Record) {
			if history != nil {
				r.Time = orientEventTime(r.Time, meta.Updated)
				if r.Time.Before(history.cutoff) {
					return
				}
			}
			// Without the outcome codex and opencode append: "$ make test  → exit
			// 2" is the same command as "$ make test", and counting them apart put
			// one command on two rows of this screen (#2590).
			rawBody, code, hasExit := index.CommandExitOutcome(strings.TrimRight(r.Text, " \t\r\n"))
			line := strings.TrimSpace(app.FirstCommandLine(rawBody))
			cmd := index.CanonicalRecurringCommand(line)
			// Measured on the form the screen prints, as it always was: the whole
			// command is what the row groups and the JSON hands over, and a long
			// one-liner is still a row.
			if cmd == "" || (len(cmd) > howCommandMax && len(app.HowScreenCommand(cmd)) > howCommandMax) {
				return
			}
			low := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(cmd, "$ ")))
			for _, t := range lowTerms {
				if !app.CommandMentions(low, t) {
					return
				}
			}
			recordInto(b, meta, r, cmd, low, code, hasExit)
		}
	}
	scopedKeep := func(meta index.SessionMeta) bool {
		if history != nil && meta.Updated.Before(history.cutoff) {
			return false
		}
		if len(excluded) > 0 && excluded[strings.ToLower(strings.TrimSpace(meta.Harness))] {
			return false
		}
		return howProjectMatches(meta.Project, projects)
	}
	err := index.EachRecordOfRoleWhere(dir, "command", scopedKeep, scanCommand(&scoped))
	chosen := &scoped
	widened := false
	if err == nil && widen && len(projects) > 0 && len(scoped.byCmd) == 0 && len(scoped.hidden) == 0 && len(scoped.ignored) == 0 {
		wider := bucket{hidden: map[string]bool{}, ignored: map[string]bool{}, byCmd: map[string]*howEntry{}}
		widerKeep := func(meta index.SessionMeta) bool {
			if len(excluded) > 0 && excluded[strings.ToLower(strings.TrimSpace(meta.Harness))] {
				return false
			}
			return !howProjectMatches(meta.Project, projects)
		}
		err = index.EachRecordOfRoleWhere(dir, "command", widerKeep, scanCommand(&wider))
		if err == nil && (len(wider.byCmd) > 0 || len(wider.hidden) > 0 || len(wider.ignored) > 0) {
			chosen = &wider
			widened = true
		}
	}
	if err != nil {
		return nil, len(scoped.hidden), len(scoped.ignored), false, fmt.Errorf("read: %w", err)
	}
	out := make([]howEntry, 0, len(chosen.byCmd))
	for _, e := range chosen.byCmd {
		out = append(out, *e)
	}
	// Commands whose every recorded run failed or that only mention the tool
	// inside a multi-step script yield to direct invocations that worked; within
	// each tier, sessions come before runs.
	app.SortHowEntries(out, terms)
	return out, len(chosen.hidden), len(chosen.ignored), widened, nil
}

// howDirectMatch reports whether the leading command segment (after any `cd`
// prefix) mentions every query term rather than burying the tool inside a
// multi-step `&&` / `;` pipeline.
func howDirectMatch(cmd string, terms []string) bool {
	return app.HowDirectMatch(cmd, terms)
}

// howScope is the project the answer is about: what was asked for, the project
// of the working directory otherwise, and the whole machine when either
// `--all-projects` or a directory belonging to no project says so.
func howScope(cwd, project string, allProjects bool) []string {
	scope, _ := resolveQueryScope(QueryScopeInput{
		CWD:         cwd,
		Project:     project,
		AllProjects: allProjects,
	})
	return scope.Projects
}

// howCwd is the directory the answer is about. A caller with none — a daemon, a
// process whose directory has been removed — asks the machine.
func howCwd() string {
	cwd, err := mcpWorkingDir()
	if err != nil {
		return ""
	}
	return cwd
}

// howScopeName is what to call the scope on screen and in --json: the first
// name form, which is the one a person recognises, and "" for the machine.
func howScopeName(scope []string) string {
	return app.ScopeName(scope)
}

// howProjectMatches reports whether a record's project is one the answer was
// scoped to. Substring, the way `--project` has always matched, so `--project
// deja` still finds `goprojects/deja-vu`; an empty scope takes everything.
func howProjectMatches(recordProject string, projects []string) bool {
	return app.ProjectMatches(recordProject, projects)
}

func pluralSessions(n int) string {
	return app.PluralSessions(n)
}

// howJSON is the `deja how --json` envelope. See docs/json-output.md.
//
// `how` answers "how do I run this here", and its answer is the single output most
// worth piping somewhere else — yet it was the one command in this family without
// `--json` (#1931).
//
// Carries `found` and `truncated` for the reason the version 2 search envelope does:
// the cap note lives on stderr, so a caller reading stdout alone cannot otherwise tell
// eight ways to run the tests from thirteen.
type howJSON struct {
	SchemaVersion int  `json:"schema_version"`
	Found         int  `json:"found"`
	Truncated     bool `json:"truncated"`
	// Withheld and Ignored are what the two rules took out before any of this
	// was counted. howEntries carries them for a stated reason — filtering on
	// its own turns a leak into a confident "no command mentions that" over
	// records a rule hid — and the prose path says so in a sentence. Without
	// them here the envelope reintroduces exactly what the counts exist to
	// prevent: `commands: []` reads as "nothing matched" when it can mean
	// "everything that matched was withheld".
	Withheld int `json:"withheld"`
	Ignored  int `json:"ignored"`
	// Project is the scope the answer was read from: the project of the
	// working directory by default, what `--project` asked for, and "" for the
	// whole machine. A caller could not tell one from the other, and the
	// answer differs completely between them (#3705).
	Project   string          `json:"project,omitempty"`
	Commands  []howRowJSON    `json:"commands"`
	TeamCards []index.TeamHit `json:"team_cards,omitempty"`
}

type howRowJSON struct {
	Command  string `json:"command"`
	Runs     int    `json:"runs"`
	Sessions int    `json:"sessions"`
	// Last is omitted rather than zero-valued: a command with no recorded time is a
	// real state, and "0001-01-01" is not a date.
	Last string `json:"last,omitempty"`
	// FailedEveryTime is the prose's failure note as a field. `how` offering a command
	// that never once worked, in the shape of one that always has, is the sharpest miss
	// this surface can make — so a machine reader must be able to see it too.
	FailedEveryTime bool `json:"failed_every_time"`
	// Outcomes is how many runs recorded an exit status at all (about one in a hundred
	// on a real store), so a consumer can weigh `failed_every_time` rather than trust it
	// blind. ExitCode is omitted when the failures disagreed about it.
	Outcomes int  `json:"outcomes"`
	Failures int  `json:"failures"`
	ExitCode *int `json:"exit_code,omitempty"`
}

func writeHowJSON(stdout io.Writer, entries []howEntry, limit, withheld, ignored int, project string, teamHits []index.TeamHit) error {
	found := len(entries)
	if len(entries) > limit {
		entries = entries[:limit]
	}
	rows := make([]howRowJSON, 0, len(entries))
	for _, e := range entries {
		row := howRowJSON{
			// The same sanitiser the prose path uses: a recorded command is untrusted
			// text, and a JSON consumer pasting it into a shell is no safer than a human.
			Command:         search.SafeCommand(index.BareCommand(e.Command)),
			Runs:            e.Runs,
			Sessions:        len(e.Sessions),
			FailedEveryTime: e.FailedEveryTime(),
			Outcomes:        e.Outcomes,
			Failures:        e.Failures,
		}
		if !e.Last.IsZero() {
			row.Last = e.Last.UTC().Format(time.RFC3339)
		}
		if e.FailedEveryTime() && !e.MixedExit {
			code := e.ExitCode
			row.ExitCode = &code
		}
		rows = append(rows, row)
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(howJSON{
		SchemaVersion: jsonout.Version,
		Found:         found,
		Truncated:     found > len(rows),
		Withheld:      withheld,
		Ignored:       ignored,
		Project:       project,
		Commands:      rows,
		TeamCards:     teamHits,
	})
}
