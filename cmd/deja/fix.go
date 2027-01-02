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
)

// `deja fix` answers the question people actually type at an agent: this
// broke, what did I do last time. Measured over 10462 user turns on a
// 1165-session store, 22.4% of them are that question in some wording, and the
// answer is nearly always a command that already ran once.
//
// It matches on the error rather than on words: the text can be a whole pasted
// stack trace, and every line of it is checked against the mined pairs.

var fixFlags = []string{"--limit", "--json", "--scope"}

// appendNonBlank keeps arguments that contain something other than whitespace.
// A blank word is not part of the error. `deja fix ""` and `deja fix -- "   "`
// must not carry one (#5911).
func appendNonBlank(parts []string, args ...string) []string {
	for _, arg := range args {
		if strings.TrimSpace(arg) != "" {
			parts = append(parts, arg)
		}
	}
	return parts
}

func runFix(dir string, args []string, stdout io.Writer) error {
	limit := 3
	asJSON := false
	readScope := query.ScopeAll
	var parts []string
	args = splitKnownValueFlags(args, "--limit", "--scope")
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			// Rejected outright until now. The comment below records an earlier bug where
			// `--json` was swallowed into the search text, so the flag has been on this
			// command's mind since without ever being answered (#1932).
			asJSON = true
		case "--limit":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return errors.New("fix: --limit wants a number")
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n <= 0 {
				return fmt.Errorf("fix: --limit wants a positive number, got %q", args[i])
			}
			limit = n
		case "--scope":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return errors.New("fix: --scope needs value")
			}
			i++
			parsed, err := parseReadScope(args[i])
			if err != nil {
				return err
			}
			readScope = parsed
		case "--":
			// An error line can start with a dash, and Go's own test output is
			// the commonest one a reader pastes: `deja fix -- '--- FAIL: …'`
			// (#2799).
			parts = appendNonBlank(parts, args[i+1:]...)
			i = len(args)
		default:
			// A flag deja does not know must not be swallowed into the error
			// text — `deja fix "..." --json` used to search for a string that
			// contained "--json" and answer "no session ran a command".
			//
			// A pasted failure line is the exception: it starts with the three
			// dashes go test writes, no flag has that shape, and refusing it
			// left the reader with a command deja itself had printed and
			// nothing that would run it (#2799).
			if strings.HasPrefix(args[i], "-") && args[i] != "-" && !app.LooksLikePastedErrorLine(args[i]) {
				return unknownFlag("fix", args[i], fixFlags)
			}
			parts = appendNonBlank(parts, args[i])
		}
	}
	text := strings.TrimSpace(strings.Join(parts, " "))
	if text == "" {
		// A pasted trace is many lines, and shells mangle those as arguments,
		// so it can be piped in — but only read stdin when it is actually a
		// pipe. Reading a terminal blocks the command until Ctrl-D with no
		// prompt, which reads as a hang.
		if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice == 0 {
			if b, rerr := io.ReadAll(os.Stdin); rerr == nil {
				text = strings.TrimSpace(string(b))
			}
		}
	}
	if text == "" {
		return errors.New("fix: give the error text as an argument, or pipe the failing output in")
	}
	if index.IsInlineOrBareSyntaxFailure("", text) {
		if asJSON {
			return writeFixJSONWithTeam(stdout, nil, nil)
		}
		if readScope == query.ScopeTeam {
			fmt.Fprintln(stdout, "deja: no team fix recorded for that error")
			return nil
		}
		fmt.Fprintln(stdout, "deja: no session on this machine ran a command after that error")
		return nil
	}
	var teamHits []index.TeamHit
	if readScope != query.ScopePersonal {
		var tErr error
		teamHits, _, tErr = queryTeamForMode(dir, text, "", readScope, "fix", "", howCwd(), nil, limit)
		if tErr != nil {
			return tErr
		}
	}
	if readScope == query.ScopeTeam {
		if asJSON {
			return writeFixJSONWithTeam(stdout, nil, teamHits)
		}
		if len(teamHits) == 0 {
			fmt.Fprintln(stdout, "deja: no team fix recorded for that error")
			return nil
		}
		fmt.Fprintln(stdout, formatTeamHitsSection("Team knowledge:", teamHits))
		return nil
	}
	if err := ensureForCLIRead(dir); err != nil {
		return ensureError(dir, err)
	}
	// The trust policy gates browsing everywhere else (search, friction,
	// files); a peer's command must not surface here when imported content is
	// withheld. FixesFor returns candidates; the cmd layer filters, as it does
	// for every other surface.
	pol := policy.Load()
	allow := func(project string) bool {
		return policyAllowsProject(pol, policy.ActivationSearch, project)
	}
	pairs := index.FixesFor(dir, text, limit, allow)
	if asJSON {
		return writeFixJSONWithTeam(stdout, pairs, teamHits)
	}
	if len(pairs) == 0 {
		if len(teamHits) > 0 {
			fmt.Fprintln(stdout, formatTeamHitsSection("Team knowledge:", teamHits))
			return nil
		}
		if note := fixDataNote(dir); note != "" {
			fmt.Fprintln(stdout, "deja: "+note)
			return nil
		}
		// One honest line. The old code tried to tell "not an error" apart from
		// "never seen it", but the test it used rejects `Error: …`, `npm ERR!`
		// and any line with a quote — the exact output people paste — so it
		// accused users of not pasting an error when they had.
		// Held-but-unconfirmed is not the same as never seen, and saying the
		// second about the first tells someone who fixed this an hour ago that
		// deja lost it (#2282).
		fallback := lookupFixFallback(dir, text, limit, allow)
		if fallback.candidate {
			fmt.Fprintln(stdout, "deja: something was run after that error before, and nothing has confirmed it worked — deja names no remedy until something does")
			return nil
		}
		if fallback.withheld {
			fmt.Fprintln(stdout, fixWithheldLine)
			return nil
		}
		// The lookup hashes whole error lines, so the head of one — what a
		// person types — is a different signature and matches nothing. Saying
		// the machine never saw it is then a claim about the store rather than
		// about the wording, and the store may hold exactly what was asked for
		// (#2365).
		if len(fallback.pairs) > 0 {
			// The echo is read and the argument is pasted, so they are treated
			// differently: `%q` is Go's quoting, and a shell still expands
			// `$(…)` and backticks inside double quotes — which an error line
			// out of a transcript can carry (#2768).
			fmt.Fprintf(stdout, "deja: nothing recorded for that line — deja matches a whole error line, and the closest it holds is:\n  %s\ntry: %s\n",
				search.SafeLine(fallback.near), fixHintCommand(fallback.near))
			return printFixPairsFrom(dir, stdout, fallback.pairs)
		}
		fmt.Fprintln(stdout, "deja: no session on this machine ran a command after that error")
		return nil
	}
	if err := printFixPairsFrom(dir, stdout, pairs); err != nil {
		return err
	}
	if len(teamHits) > 0 {
		fmt.Fprintf(stdout, "\n%s\n", formatTeamHitsSection("Team knowledge:", teamHits))
	}
	return nil
}

// fixWithheldLine is the empty answer when a remedy exists and was held back
// because it cannot be taken back (remedyIsIrreversible). "No session ran a
// command after that error" was false there.
const fixWithheldLine = "deja: what ran after that error on this machine was a merge, a force push, a deletion or something else that cannot be undone — deja does not hand those over as a fix"

func buildFixEntries(dir, cwd string, pairs []index.FixPair) []app.FixEntry {
	entries := make([]app.FixEntry, 0, len(pairs))
	for _, p := range pairs {
		edit := p.Edit
		if edit != "" && cwd != "" {
			edit = orientPath(edit, cwd)
		}
		var diffLines []string
		if p.Edit != "" {
			diffLines = fixEditDiffLines(dir, p)
		}
		entries = append(entries, app.FixEntry{
			Error:     p.Error,
			When:      p.When,
			Edit:      edit,
			Symbol:    p.Symbol,
			Why:       p.Why,
			DiffLines: diffLines,
			Command:   p.Command,
			Failed:    p.Failed,
			Candidate: p.Candidate,
		})
	}
	return entries
}

func printFixPairsFrom(dir string, stdout io.Writer, pairs []index.FixPair) error {
	app.WriteFixEntries(stdout, buildFixEntries(dir, howCwd(), pairs), false)
	return nil
}

type fixFallback struct {
	candidate, withheld bool
	near                string
	pairs               []index.FixPair
}

func lookupFixFallback(dir, text string, limit int, allow func(string) bool) fixFallback {
	if index.FixCandidateSeen(dir, text, allow) {
		return fixFallback{candidate: true}
	}
	if index.FixWithheldAsIrreversible(dir, text, allow) {
		return fixFallback{withheld: true}
	}
	near := nearestRecordedErrorExcluding(dir, text, allow, nil)
	if near == "" {
		return fixFallback{}
	}
	return fixFallback{near: near, pairs: index.FixesFor(dir, near, limit, allow)}
}

// nearestRecordedErrorExcluding names a recorded error line that contains what the
// reader typed, newest first. Containment rather than similarity: the miss this
// answers is a whole line typed short, and a reader who typed something else
// entirely deserves the plain "nothing recorded" rather than a guess.
func nearestRecordedErrorExcluding(dir, text string, allow func(string) bool, excludeIDs []string) string {
	want := strings.ToLower(strings.TrimSpace(text))
	if len(want) < 8 {
		return ""
	}
	best := ""
	var bestWhen time.Time
	for _, p := range index.ReadFixes(dir) {
		if !strings.Contains(strings.ToLower(p.Error), want) || sessionKeyExcluded(p.Key, excludeIDs) {
			continue
		}
		if allow != nil && !allow(p.Project) {
			continue
		}
		if !p.CanSuggestError() {
			continue
		}
		if best == "" || p.When.After(bestWhen) {
			best, bestWhen = p.Error, p.When
		}
	}
	return search.SafeLine(best)
}

// fixJSON is the `deja fix --json` envelope. See docs/json-output.md.
//
// Object-shaped and versioned, because a consumer parses it on a schedule. The
// empty case is the same shape with an empty array rather than a different one:
// the prose path answers "nothing recorded" three different ways depending on
// what the store holds, and a script cannot branch on prose.
type fixJSON struct {
	SchemaVersion int             `json:"schema_version"`
	Fixes         []fixRowJSON    `json:"fixes"`
	TeamCards     []index.TeamHit `json:"team_cards,omitempty"`
}

type fixRowJSON struct {
	Error   string `json:"error"`
	Command string `json:"command"`
	// Edit is the file the sessions changed after the error, when the remedy
	// was a change rather than a command (#2163); set instead of Command, and
	// omitted when the remedy was a command. It reached the prose only, and a
	// script read an empty command (#3261).
	Edit string `json:"edit,omitempty"`
	// Symbol and Why carry the edited function/type and the causal explanation
	// mined beside an edit remedy when present.
	Symbol string `json:"symbol,omitempty"`
	Why    string `json:"why,omitempty"`
	// Failed is the command that produced the error, present when the remedy
	// is that command corrected. The prose shows it as "after this failed",
	// and a script wanting to apply the correction needs the same two halves.
	Failed string `json:"failed,omitempty"`
	// Candidate is the half-evidence flag the prose renders as "ran next,
	// unconfirmed": this was run after the error and nothing has
	// confirmed it worked. A caller acting on a fix needs to know which it has.
	Candidate bool `json:"candidate"`
	// When is omitted rather than zero-valued: an absent timestamp is a real
	// state here, and "0001-01-01" is not a date anybody should read.
	When string `json:"when,omitempty"`
}

func writeFixJSON(stdout io.Writer, pairs []index.FixPair) error {
	return writeFixJSONWithTeam(stdout, pairs, nil)
}

func writeFixJSONWithTeam(stdout io.Writer, pairs []index.FixPair, teamHits []index.TeamHit) error {
	rows := make([]fixRowJSON, 0, len(pairs))
	for _, p := range pairs {
		row := fixRowJSON{
			Error:     search.SafeLine(p.Error),
			Command:   search.SafeCommand(index.BareCommand(p.Command)),
			Edit:      search.SafePath(p.Edit),
			Symbol:    search.SafeLine(p.Symbol),
			Why:       search.SafeLine(p.Why),
			Failed:    search.SafeCommand(index.BareCommand(p.Failed)),
			Candidate: p.Candidate,
		}
		if !p.When.IsZero() {
			row.When = p.When.UTC().Format(time.RFC3339)
		}
		rows = append(rows, row)
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(fixJSON{SchemaVersion: jsonout.Version, Fixes: rows, TeamCards: teamHits})
}

// fixHintCommand is the command deja prints for the reader to paste, escaped so
// that it runs: a line starting with a dash needs the `--` in front of it, or
// the command deja just offered answers with "unknown flag" (#2799).
func fixHintCommand(line string) string {
	if strings.HasPrefix(line, "-") {
		return "deja fix -- " + pasteSafe(line)
	}
	return "deja fix " + pasteSafe(line)
}
