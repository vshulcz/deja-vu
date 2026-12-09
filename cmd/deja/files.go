package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/jsonout"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/termwidth"
)

// `deja files <topic>` answers which files a piece of work actually touched.
//
// The obvious implementation — aggregate every file a matching session touched
// — does not work, and the failure is instructive: one long session touches two
// hundred files across a dozen subjects, so every topic returned the same five
// files. Measured that way, five queries produced one correct answer.
//
// What works is proximity in time. A file counts when it was opened or edited
// near the place the topic was discussed. On five hand-checked topics that
// gives two exactly right ("envoy-proxy" returns the envoy service and renderer,
// "widgetbot" the bot's own files), one plausible, one weak, and one honest
// refusal — a topic said in a single session with no file beside it prints that
// rather than guessing.
const (
	// filesWindow is how long either side of a topic mention still counts as
	// the same piece of work. Time, not message count: two thirds of a
	// session's records are tool output, so twenty messages can be a few
	// seconds of one command.
	filesWindow      = 20 * time.Minute
	filesMaxSessions = 250
)

var filesFlags = []string{"--project", "--all-projects", "--limit", "--json"}

// filesOptions is what `deja files` was asked.
type filesOptions struct {
	terms       []string
	limit       int
	project     string
	allProjects bool
	asJSON      bool
}

// parseFilesArgs reads the `deja files` arguments.
func parseFilesArgs(args []string) (filesOptions, error) {
	var terms []string
	limit := 10
	project := ""
	allProjects := false
	asJSON := false
	args = splitKnownValueFlags(args, "--project", "--limit")
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			asJSON = true
		case "--limit":
			// A flag typed with nothing after it used to be dropped in silence,
			// and so did an unknown one and an empty --project: the answer came
			// back looking like an answer to what was asked (#1628).
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return filesOptions{}, errors.New("files: --limit needs value")
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n <= 0 {
				return filesOptions{}, fmt.Errorf("files: --limit wants a positive number, got %q", args[i])
			}
			limit = n
		case "--project":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return filesOptions{}, errors.New("files: --project needs value")
			}
			i++
			project = args[i]
		case "--all-projects":
			// The answer is scoped to this project by default (#3713); this
			// asks the machine instead.
			allProjects = true
		case "--":
			// The escape `parseSearch` already offers: everything after it is
			// the topic, dashes and all. Without it, refusing unknown flags
			// left `--feature-flag` with no way to be asked about.
			for _, w := range args[i+1:] {
				if strings.TrimSpace(w) != "" {
					terms = append(terms, w)
				}
			}
			i = len(args)
		default:
			if strings.HasPrefix(args[i], "-") {
				return filesOptions{}, unknownFlag("files", args[i], filesFlags)
			}
			if strings.TrimSpace(args[i]) != "" {
				terms = append(terms, args[i])
			}
		}
	}
	// howScope turns --all-projects into a global scope, which silently
	// swallowed a --project beside it while the miss output still claimed the
	// project (#6421). Refuse the two scopes together.
	if allProjects && strings.TrimSpace(project) != "" {
		return filesOptions{}, errors.New("files: --project cannot be combined with --all-projects")
	}
	return filesOptions{terms: terms, limit: limit, project: project, allProjects: allProjects, asJSON: asJSON}, nil
}

func runFiles(dir string, args []string, stdout io.Writer) error {
	opts, perr := parseFilesArgs(args)
	if perr != nil {
		return perr
	}
	limit, project, allProjects, asJSON := opts.limit, opts.project, opts.allProjects, opts.asJSON
	if len(opts.terms) == 0 {
		return usageError("files")
	}
	q := strings.Join(opts.terms, " ")
	// The answer is about the repository the question was asked in. Read over
	// the machine, a generic topic answered with the busiest project's files:
	// asked in this repository, `deja files "timeout"` named eight paths and
	// none of them was here (#3713, the shape #3705 fixed for `deja how`).
	scope := howScope(howCwd(), project, allProjects)
	o := search.Options{Query: q, All: true, Projects: scope}
	if err := index.EnsureForSearch(dir, o, false, os.Stderr); err != nil {
		return ensureError(dir, err)
	}
	// The recovering door, like every other surface: a reader that lands
	// between another pass's append and its manifest write reads a store that
	// does not add up, and this printed "search: corrupt index: records.bin
	// size does not match the manifest (crash-truncated or uncommitted tail)"
	// — a command that lists files telling a person their store is truncated
	// while an ordinary `deja index` ran in another terminal (#2176).
	hits, err := index.SearchWithRecovery(dir, o, os.Stderr)
	if err != nil {
		return fmt.Errorf("search: %w", err)
	}
	// index.Search does not gate; the cmd layer does. Without this, `files`
	// listed a peer's file paths under a rule that withholds imported content —
	// browsing is the search activation, as it is for search, last and blame
	// (#1026).
	hits, hidden := policyFilterSessionsCounted(policy.ActivationSearch, hits)
	// Nothing in this project does not mean nothing anywhere, and an agent
	// told the topic is absent when the store has it goes and guesses — the
	// same widening `deja how` does, for the same reason (#3705).
	widened := false
	if len(hits) == 0 && hidden == 0 && len(scope) > 0 && project == "" {
		wide := o
		wide.Projects = nil
		if again, werr := index.SearchWithRecovery(dir, wide, os.Stderr); werr == nil {
			kept, h2 := policyFilterSessionsCounted(policy.ActivationSearch, again)
			if len(kept) > 0 || h2 > 0 {
				hits, hidden, widened = kept, h2, true
				scope = nil
			}
		}
	}
	if len(hits) == 0 {
		// The prose branches below each name *why* the list is empty, and a
		// consumer needs the same distinction: `files: []` on its own reads as
		// "looked, nothing there" when it can mean a rule withheld every
		// session (#1930, the same argument `how --json` makes for carrying
		// withheld and ignored).
		if asJSON {
			return writeFilesJSON(stdout, filesJSON{
				SchemaVersion: jsonout.Version,
				Query:         q,
				Project:       howScopeName(scope),
				Withheld:      hidden,
				Ignored:       index.IgnoredWithAllTerms(dir, query.Tokens(q)),
				Files:         []filesRowJSON{},
			})
		}
		// The topic did match — a rule withheld it. Saying "no sessions
		// mention it" reads as looked-and-absent, the same misread search and
		// last already avoid by naming the rule (#686, #680).
		if note := policyHiddenNote(policy.ActivationSearch, hidden); note != "" {
			fmt.Fprint(stdout, note)
			return nil
		}
		// The same for the rule that keeps a tree out of recall: it took the
		// answer and left the sentence reading as looked-and-absent (#2632).
		if note := ignoredHiddenNoteFor("answer", index.IgnoredWithAllTerms(dir, query.Tokens(q))); note != "" {
			fmt.Fprint(stdout, note)
			return nil
		}
		// A filter the caller set is not the topic's fault: three sessions can
		// mention it and still be absent because they are in another project
		// (#727, the same shape as #715 in search).
		if project != "" {
			fmt.Fprintf(stdout, "no sessions mention %q in project %q\n", q, project)
			return nil
		}
		// An empty store is not a miss on the topic: deja has nothing to look
		// in, and saying "no sessions mention it" reads as "looked, not there"
		// (#834).
		if n, countErr := index.SessionCount(dir); countErr == nil && n == 0 {
			fmt.Fprintln(stdout, emptyIndexHint(fmt.Sprintf("no sessions mention %q", q)))
			return nil
		}
		fmt.Fprintf(stdout, "no sessions mention %q\n", q)
		// This screen matches on where a topic was discussed, which is what its
		// comment above defends and what the measurement behind it says. A
		// topic that lives only in a filename or a command is therefore a miss
		// here and an answer next door — and this is the surface most likely to
		// be handed a filename (#2646). The same two lines search ends on.
		fmt.Fprint(stdout, roleServedHint(dir, q))
		return nil
	}
	// Retrieval hands candidates back in map order, so taking the first 250 of
	// 2119 matches counted a different quarter of them on every run and the top
	// file changed each time (#1072). Newest first, the rule blame already
	// uses, with identity to break ties.
	sort.Slice(hits, func(i, j int) bool {
		if !hits[i].Updated.Equal(hits[j].Updated) {
			return hits[i].Updated.After(hits[j].Updated)
		}
		if hits[i].Harness != hits[j].Harness {
			return hits[i].Harness < hits[j].Harness
		}
		return hits[i].ID < hits[j].ID
	})
	// The cap is a read budget, not a fact about the store. Every count this
	// command prints is taken over the sessions it got to, so on a store where
	// 301 sessions said the word the answer read "250 sessions mention
	// "beacon"" — a number the reader has no way to tell from the real one.
	matched := len(hits)
	if len(hits) > filesMaxSessions {
		hits = hits[:filesMaxSessions]
	}

	// The words the person typed, not the expanded variant list: that one runs
	// to eighteen stemmed forms for a two-word query, and requiring most of them
	// in one message matches nothing.
	//
	// The words, not the arguments: quoting a topic put the whole sentence in
	// as one needle, which no single message carries, so `deja files "a b c"`
	// answered nothing where `deja files a b c` answered (#3409).
	needles := lowerAll(strings.Fields(q))

	// One pass for all 250, not one pass each: the per-identity lookup streams
	// the whole record log every time it is called (#1069).
	ids := make([]index.Identity, 0, len(hits))
	for _, h := range hits {
		ids = append(ids, index.Identity{Harness: h.Harness, ID: h.ID})
	}
	full250, err := index.FindManyByIdentity(dir, ids)
	if err != nil {
		return fmt.Errorf("read sessions: %w", err)
	}

	t := tallyFilesNear(full250, needles)
	filtered, near, nearSessions, total, sessions, scanned := t.filtered, t.near, t.nearSessions, t.total, t.sessions, t.scanned
	if len(near) == 0 {
		// Sessions matched and no file sat near the topic. Still an envelope:
		// the counts beside the empty list are what distinguish this from a
		// topic nobody discussed, and `filtered` distinguishes it again from
		// files that were recorded and are not on this disk today.
		if asJSON {
			return writeFilesJSON(stdout, filesJSON{
				SchemaVersion:   jsonout.Version,
				Query:           q,
				Project:         howScopeName(scope),
				SessionsScanned: scanned,
				Matched:         matched,
				ReadCapped:      matched > filesMaxSessions,
				Filtered:        filtered,
				Files:           []filesRowJSON{},
			})
		}
		// "Recorded nothing" and "recorded files this build will not show" are
		// different answers, and only the first is a fact about the past.
		if filtered > 0 {
			fmt.Fprintf(stdout, "%d session%s mention%s %q%s; %d recorded file%s %s not under a repository on this disk — moved, archived, or an unmounted volume\n",
				scanned, plural(scanned), verbS(scanned), q, filesReadNote(matched), filtered, plural(filtered), verbIs(filtered))
			return nil
		}
		fmt.Fprintf(stdout, "%d session%s mention%s %q%s, none of them recorded a file near it\n", scanned, plural(scanned), verbS(scanned), q, filesReadNote(matched))
		return nil
	}

	type row struct {
		path  string
		score float64
		n     int
	}
	var rows []row
	for p, n := range near {
		// A file touched near the topic and nowhere else is specific to it. One
		// touched in every session — main.go, a test helper — is not, however
		// often it appears next to the words.
		// Sessions, not occurrences. A file opened forty times inside one long
		// session is one piece of evidence; a file opened once in four separate
		// sessions about the subject is four. Counting occurrences let the
		// noisiest session decide the answer — on this corpus, whichever session
		// happened to be *measuring* the topic.
		specificity := float64(n) / float64(total[p])
		// Touches as well as sessions: a file opened once beside the subject has
		// perfect specificity and no evidence behind it, which is how an unrelated
		// repo's dependabot.yml reached the top of the first run.
		rows = append(rows, row{p, float64(nearSessions[p]) * specificity * math.Log(1+float64(n)) * math.Log(1+float64(scanned)/float64(sessions[p])), n})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].score == rows[j].score {
			return rows[i].path < rows[j].path
		}
		return rows[i].score > rows[j].score
	})
	cut := 0
	if len(rows) > limit {
		cut = len(rows)
		rows = rows[:limit]
	}
	if asJSON {
		out := make([]filesRowJSON, 0, len(rows))
		for _, r := range rows {
			out = append(out, filesRowJSON{
				Path:     r.path,
				Near:     r.n,
				Sessions: nearSessions[r.path],
				Total:    total[r.path],
			})
		}
		return writeFilesJSON(stdout, filesJSON{
			SchemaVersion:   jsonout.Version,
			Query:           q,
			Project:         howScopeName(scope),
			SessionsScanned: scanned,
			Matched:         matched,
			// Two different truncations, and a consumer that conflated them
			// would report the wrong thing. `truncated` is the caller's
			// --limit biting on the file list; `read_capped` is the read
			// budget biting on the sessions behind it, which is what
			// filesReadNote says in the prose.
			Truncated:  cut > 0,
			ReadCapped: matched > filesMaxSessions,
			Filtered:   filtered,
			Files:      out,
		})
	}
	fmt.Fprintf(stdout, "files touched while working on %q — %d session%s%s\n", q, scanned, plural(scanned), filesReadNote(matched))
	// The path column was a fixed 56, which on a 60-column pane leaves nothing
	// for the count and wraps every row (#604). Budgeted against the window
	// instead, with the same 56 when the window is wide enough or unknown.
	col := 56
	label := 0
	for _, r := range rows {
		label = max(label, len(pluralSessions(nearSessions[r.path])))
	}
	if w := printableWidth(stdout); w > 0 && w-3-label < col {
		col = max(w-3-label, 16)
	}
	for _, r := range rows {
		// Padded here rather than with %-*s, whose width is runes: a path under
		// a Chinese directory is one rune and two columns per character, so the
		// counts stopped lining up in a column of their own.
		path := filesRowPath(r.path, col)
		fmt.Fprintf(stdout, "  %s%s %s\n", path, strings.Repeat(" ", max(0, col-termwidth.Columns(path))), pluralSessions(nearSessions[r.path]))
	}
	// Which project answered. An agent that reads the paths and not this line
	// still gets the right files; one that reads both knows whether they are in
	// the repository it is standing in (#3713).
	if line := projectScopeHint(scope, widened); line != "" {
		fmt.Fprintln(stdout, dimFor(stdout, line))
	}
	// Same as `how`: a list cut at the limit without a word reads as the whole
	// list, and the line goes where search puts it (#1632).
	if cut > 0 {
		fmt.Fprintf(os.Stderr, "deja: showing %d of %d — raise --limit for the rest\n", len(rows), cut)
	}
	return nil
}

// filesTally is what one pass over the matched sessions counted.
type filesTally struct {
	filtered     int            // recorded paths dropped by the repository filter
	near         map[string]int // path -> times touched near the topic
	nearSessions map[string]int // path -> how many sessions touched it near the topic
	total        map[string]int // path -> times touched anywhere in these sessions
	sessions     map[string]int // path -> how many sessions touched it
	scanned      int
}

// tallyFilesNear counts the files each session touched, and which of those
// touches sat near the topic.
func tallyFilesNear(full250 []model.Session, needles []string) filesTally {
	filtered := 0
	near := map[string]int{}
	nearSessions := map[string]int{}
	total := map[string]int{}
	sessions := map[string]int{}
	scanned := 0
	for _, full := range full250 {
		// The window is counted over speech and file events only. Tool output is
		// two thirds of the records in a session, so a raw message count would be
		// a few seconds of one command — far too narrow to connect a subject to
		// the files it was about.
		msgs := meaningful(full.Messages)
		hit := topicTimes(msgs, needles)
		if len(hit) == 0 {
			// The search tier that produced this hit can be semantic, so a session
			// can arrive without the words ever being said in it. Counting its
			// files would put a one-off touch from an unrelated project at the top
			// on perfect specificity.
			continue
		}
		scanned++
		seenHere := map[string]bool{}
		nearHere := map[string]bool{}
		for _, m := range msgs {
			if m.Role != "files" {
				continue
			}
			for p := range strings.SplitSeq(m.Text, "\n") {
				p = sources.CollapseWorktreePath(strings.TrimSpace(p))
				if p == "" || isScratch(p) {
					continue
				}
				if !inRepository(p) {
					// Recorded, but not under a repository on this disk today.
					// Usually a probe script; sometimes a repo that was
					// archived, renamed, or lives on a volume that is not
					// mounted. Counted rather than forgotten, so the empty
					// answer can say which of the two happened (#664).
					filtered++
					continue
				}
				total[p]++
				if !seenHere[p] {
					seenHere[p] = true
					sessions[p]++
				}
				if withinTime(m.Time, hit) {
					near[p]++
					if !nearHere[p] {
						nearHere[p] = true
						nearSessions[p]++
					}
				}
			}
		}
	}
	return filesTally{filtered: filtered, near: near, nearSessions: nearSessions, total: total, sessions: sessions, scanned: scanned}
}

// projectScopeHint is the line under a `files` or `how` answer that says which
// project answered it, worded the same on both.
func projectScopeHint(scope []string, widened bool) string {
	if name := howScopeName(scope); name != "" {
		return "— in " + name + " only; `--all-projects` looks at every project"
	}
	if widened {
		return "— nothing in this project; these are from other projects"
	}
	return ""
}

// dimFor dims a secondary line when w is a terminal that takes colour.
func dimFor(w io.Writer, line string) string {
	if search.ColorOK(w) {
		return statDim + line + statReset
	}
	return line
}

// filesJSON is the `deja files --json` envelope. See docs/json-output.md.
//
// The counts beside the list are the ones a caller cannot recover from it. An
// empty `files` can mean the topic was not discussed, that a rule withheld
// every session, or that a tree is kept out of recall, and the prose path
// distinguishes all three; the envelope has to as well (#1930).
type filesJSON struct {
	SchemaVersion int    `json:"schema_version"`
	Query         string `json:"query"`
	// SessionsScanned is the sessions actually read, ReadCapped whether the
	// read budget cut that short, and Matched how many mentioned the topic in
	// the first place. Reporting only the first would let a store where 301
	// sessions matched report 250 as though that were the number.
	SessionsScanned int  `json:"sessions_scanned"`
	Matched         int  `json:"matched"`
	ReadCapped      bool `json:"read_capped"`
	// Truncated is the caller's --limit biting on the file list, which is a
	// different cut from ReadCapped and would be wrong to fold into it.
	Truncated bool `json:"truncated"`
	// Filtered is recorded paths dropped because they are not under a
	// repository on this disk -- moved, archived, or an unmounted volume.
	Filtered int `json:"filtered"`
	Withheld int `json:"withheld"`
	Ignored  int `json:"ignored"`
	// Project is the scope that answered: the project of the working directory
	// unless --project or --all-projects said otherwise, and empty for the
	// machine. A caller cannot tell one from the other by reading the paths
	// (#3713).
	Project string `json:"project,omitempty"`

	Files []filesRowJSON `json:"files"`
}

// filesRowJSON is one file. The three counts are what the ranking is built
// from, so a consumer can re-rank or threshold without re-deriving them: Near
// is touches close to the topic, Sessions how many separate sessions those
// came from, and Total touches anywhere in the sessions read -- the
// denominator that makes a file specific to the topic rather than merely busy.
type filesRowJSON struct {
	Path     string `json:"path"`
	Near     int    `json:"near"`
	Sessions int    `json:"sessions"`
	Total    int    `json:"total"`
}

func writeFilesJSON(stdout io.Writer, v filesJSON) error {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// filesReadNote names the read budget when it bit, so the session counts above
// it read as "what deja got to" rather than as the size of the match.
func filesReadNote(matched int) string {
	if matched <= filesMaxSessions {
		return ""
	}
	return fmt.Sprintf(" (of %d matching sessions, the %d most recent were read)", matched, filesMaxSessions)
}

// meaningful drops tool output, which carries no subject of its own and would
// otherwise dominate the positions the window is measured in.
func meaningful(ms []model.Message) []model.Message {
	out := make([]model.Message, 0, len(ms))
	for _, m := range ms {
		if m.Role == "tool-output" || m.Role == "command" {
			continue
		}
		out = append(out, m)
	}
	return out
}

// topicTimes returns when the topic was discussed.
func topicTimes(ms []model.Message, needles []string) []time.Time {
	if len(needles) == 0 {
		return nil
	}
	// Half the words, at least one. Requiring every word in a single message is
	// the exact-tier rule, and it is wrong here: a turn that says "the block
	// layout" while the query says "block compression" is still that work.
	want := (len(needles) + 1) / 2
	var out []time.Time
	for _, m := range ms {
		if m.Role == "files" || m.Role == "command" || m.Time.IsZero() {
			continue
		}
		low := strings.ToLower(m.Text)
		n := 0
		for _, t := range needles {
			if strings.Contains(low, t) {
				n++
			}
		}
		if n >= want {
			out = append(out, m.Time)
		}
	}
	return out
}

func withinTime(t time.Time, at []time.Time) bool {
	if t.IsZero() {
		return false
	}
	for _, p := range at {
		if d := t.Sub(p); d < filesWindow && d > -filesWindow {
			return true
		}
	}
	return false
}

func lowerAll(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if len(s) > 2 {
			out = append(out, strings.ToLower(s))
		}
	}
	return out
}

// isScratch drops the agent's own working files — a scratchpad note, a task
// output, a probe script written to measure something. They are touched
// constantly while a subject is being worked on, so they outrank the code on
// proximity alone, and they are not what anyone means by "which files matter".
// Same class as the harness plumbing filtered in #551. The markers are
// agent-specific on purpose: excluding all of /tmp also excludes a repository
// someone happens to have checked out there.
func isScratch(p string) bool {
	p = sources.CollapseWorktreePath(p)
	if sources.IsAgentScratchPath(p) {
		return true
	}
	for _, seg := range []string{
		"/node_modules/", "/.git/", "/testdata/fixtures/",
	} {
		if strings.Contains(p, seg) {
			return true
		}
	}
	return strings.HasSuffix(p, ".output") || strings.HasSuffix(p, ".log")
}

// inRepository keeps files that belong to a project. A probe script in a
// working directory, a note beside the repo, a downloaded sample — all get
// touched while a subject is being worked on and none of them is what anyone
// means by "which files matter".
func inRepository(p string) bool {
	dir := filepath.Dir(p)
	if v, ok := repoCheck.Load(dir); ok {
		if known, isBool := v.(bool); isBool {
			return known
		}
	}
	found := inRepositoryUncached(p)
	repoCheck.Store(dir, found)
	return found
}

func inRepositoryUncached(p string) bool {
	// Stop when the parent stops changing rather than on "/": on Windows the
	// walk ends at `D:\`, whose parent is itself, and comparing against the
	// unix root spins there forever.
	for d := filepath.Dir(p); ; {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return true
		}
		up := filepath.Dir(d)
		if up == d || up == "." {
			return false
		}
		d = up
	}
}

var repoCheck sync.Map

// filesRowPath is what one row shows: the head removed, what the terminal acts
// on removed, and the rest bounded to the column.
//
// SafePath comes before the bound, not after. A file name can hold an escape
// or a carriage return — recorded from the tool call verbatim, and #1090
// stripped them from the other reading surfaces while this row was missed —
// and those bytes print as nothing, so measuring the path with them still in
// it spends the budget the file name needs.
func filesRowPath(p string, col int) string {
	return trimPathTo(search.SafePath(trimPath(p)), col)
}

// trimPathTo bounds a path to a column width, cutting from the left so the
// file name survives: the tail is what identifies it, and a head-first cut
// leaves rows that all read "…/src/".
func trimPathTo(p string, width int) string {
	if width <= 0 || termwidth.Columns(p) <= width {
		return p
	}
	if width < 4 {
		return tailToColumns(p, width)
	}
	return "…" + tailToColumns(p, width-1)
}

// tailToColumns is the last width columns of s, cut on a character boundary.
// A wide character that would only half fit is dropped rather than split.
func tailToColumns(s string, width int) string {
	r := []rune(s)
	n := 0
	for i, v := range slices.Backward(r) {
		w := termwidth.RuneColumns(v)
		if n+w > width {
			return string(r[i+1:])
		}
		n += w
	}
	return s
}

// trimPath keeps the tail that identifies a file without the home directory in
// front of it.
//
// The cut is marked: two files under /tmp/b7/repo printed as "tmp/b7/repo/x.go"
// and "b7/repo/internal/y.go", which read as relative paths starting in
// different places rather than as one tree with its head removed (#727).
func trimPath(p string) string {
	// Both separators, for the reason CrossBase gives: a store synced from
	// Windows holds paths like C:\src\app\x.go, and on a Unix host those
	// split into one segment, so the head is never removed and a long path
	// runs past the column it is printed in while its Unix twin is trimmed.
	parts := strings.FieldsFunc(filepath.Clean(p), func(r rune) bool {
		return r == '/' || r == '\\'
	})
	// FieldsFunc drops the empty leading field an absolute path produces, which
	// is what the old explicit trim did: losing the root is not a truncation and
	// must not draw an ellipsis.
	if len(parts) > 4 {
		return "…/" + strings.Join(parts[len(parts)-4:], "/")
	}
	return strings.Join(parts, "/")
}

// verbIs keeps "1 file is" from reading as "1 file are".
func verbIs(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}
