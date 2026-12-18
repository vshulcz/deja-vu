package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/vshulcz/deja-vu/internal/app"
	"github.com/vshulcz/deja-vu/internal/cliarg"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/nfcfold"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/usage"
)

func cmdShow(dir string, rest []string, sourceInstance string) error {
	o, err := parseShow(rest)
	if err != nil {
		// The missing id is the one refusal that depends on the store: on a
		// machine with nothing indexed the honest answer is that there is
		// nothing to show, not that an argument is missing. parseShow has no
		// dir to ask, so the store-aware phrasing is applied here (#1063).
		if err.Error() == showNeedsID {
			return idPrefixNeeded(dir, "show needs an id prefix", showNeedsID)
		}
		return err
	}
	// An id arrives from a chat wrapped in quotes or backticks and with the
	// harness deja itself printed in front of it (#921).
	o.id = cliarg.CleanSelector(o.id)
	if o.id == "" {
		return idPrefixNeeded(dir, "show needs an id prefix", showNeedsID)
	}
	// A harness that does not exist matches nothing, and the refusal then
	// blamed the id the reader typed correctly (#2251). search, last, blame
	// and the MCP tools have always named the value they did not recognise.
	if herr := checkHarness(&o.harness); herr != nil {
		return herr
	}
	var s model.Session
	var ok, prefixed bool
	if o.harness != "" {
		// The same pass the prefix form runs. Without it the exact-identity
		// path read whatever was on disk, and a store below the redaction
		// floor is fresh — so `show --harness` printed text this build would
		// not write while `show <prefix>` re-read the sources first (#3617).
		// A store that cannot be rebuilt — read-only, no space — falls through
		// to the loader, which refuses and says why.
		_ = ensureForCLIRead(dir)
		// Exact identity first — that is what --harness is for. But the usage line documents an id *prefix*, and
		// routing --harness straight to the exact lookup made every
		// prefix+harness call fail: "deja show 019fa282 --harness codex" said
		// no session matches while the same prefix without --harness worked.
		s, ok, err = index.FindByIdentity(dir, o.harness, o.id)
		if err == nil && !ok {
			s, ok = findByPrefixHarness(dir, o.id, o.harness)
			prefixed = true
			if ok && o.json {
				err = ambiguousJSONPrefixIn(dir, o.id, o.harness)
			}
		}
	} else {
		s, ok, err = findByPrefix(dir, o.id)
		// A machine reader cannot notice it was handed the newest of several
		// matches, so --json answers only a prefix that names one session.
		if err == nil && ok && o.json {
			err = ambiguousJSONPrefix(dir, o.id)
		}
	}
	if err != nil {
		return err
	}
	if !ok {
		if n, cerr := index.SessionCount(dir); cerr == nil && n == 0 {
			return errors.New(strings.TrimPrefix(emptyIndexHint(fmt.Sprintf("no session matches %q", o.id)), "deja: "))
		}
		return noSessionMatches(dir, o.id)
	}
	if err := denyPolicyHidden(o.id, s, os.Stderr); err != nil {
		return err
	}
	mode := app.ModeTerminal
	if o.json {
		mode = app.ModeJSON
	}
	win := app.ResolveSessionSlice(mode, len(s.Messages), o.offset, o.limit, o.sliced)
	if o.json {
		return printSessionJSON(os.Stdout, s, win.Offset, win.Limit, sourceInstance)
	}
	if win.Sliced {
		// Both flags are documented for `show` and only the JSON path honoured
		// them; the text output printed the whole session (#709).
		s.Messages = sliceMessages(s.Messages, win.Offset, win.Limit)
		// The JSON has reported the window all along; the terminal printed the
		// slice and said nothing, so five turns of two hundred read the same as
		// a session that is five turns long (#2296). search says it in this
		// shape two commands away.
		if line := showWindowNote(win.Offset, len(s.Messages), win.Total); line != "" {
			fmt.Fprintln(os.Stderr, line)
		}
	} else if win.SuggestSliceFlags {
		fmt.Fprintf(os.Stderr, "deja: %d messages — `--offset n --limit n` reads a slice\n", len(s.Messages))
	}
	if o.harness == "" {
		noteAmbiguousPrefix(dir, o.id, "showing")
	} else if prefixed {
		noteAmbiguousPrefixIn(dir, o.id, o.harness, "showing")
	}
	// A day bucket's date is the day the index was built in, not the moment a
	// line was written: read in another zone, `show` lists a record dated the
	// day before the id says, and nothing connected the two (#1006).
	if note := app.BucketDayNote(s); note != "" {
		fmt.Fprintln(os.Stderr, note)
	}
	writeSpawnEdges(os.Stderr, dir, s)
	if s.Harness == "claude" && sources.IsPromptLog(s.Path) {
		fmt.Fprintln(os.Stderr, "deja: only the prompts are left — Claude Code deleted the transcript, and history.jsonl kept what was typed")
	}
	// A pasted log is one message, and the index keeps the head of it. The
	// window note above says when messages were left out; nothing said when a
	// message was, so a reader searching a log for the line that explains a
	// failure searched one they believed was whole (#2467).
	if line := clippedMessageNote(dir, s); line != "" {
		fmt.Fprintln(os.Stderr, line)
	}
	search.PrintSessionStyled(os.Stdout, s, search.ColorOK(os.Stdout), printableWidth(os.Stdout))
	return nil
}

// clippedMessageNote says that a message in this session was stored short of
// what the transcript holds. deja records the count per file at ingest, and a
// store like Zed's threads.db keeps every session in one file, so the file's
// count put the note on every session in it (#4340). The file says a clip
// happened; the per-session split says which of its sessions holds it.
func clippedMessageNote(dir string, s model.Session) string {
	if s.Path == "" {
		return ""
	}
	files := index.IngestFilesReport(dir)
	e, ok := files[s.Path]
	if !ok {
		return ""
	}
	return app.FormatClippedMessageNote(e.Clipped, e.ClippedSessions, s.ID)
}

func pluralThem(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

// showWindowNote is what the terminal says about a slice: which messages it
// printed and how many there are. Empty when the slice is the whole session,
// because a reader who asked for everything needs no arithmetic.
func showWindowNote(offset, returned, total int) string {
	return app.FormatSliceWindowNote(offset, returned, total)
}

// writeSpawnEdges resolves child sessions and formats spawn edges onto w.
func writeSpawnEdges(w io.Writer, dir string, s model.Session) {
	children, err := ChildrenOfSession(dir, s.ID)
	if err != nil {
		children = nil
	}
	app.FormatSpawnEdges(w, s, children, pasteSafe)
}

// ChildrenOfSession is a thin seam so the surface can be tested without an
// index on disk.
var ChildrenOfSession = index.ChildrenOf

type showOptions struct {
	id, harness   string
	json          bool
	offset, limit int
	// sliced records that the reader asked for a window via --offset or
	// --limit: bare `deja show` returns the full session in both text and
	// --json modes, while --offset/--limit pages up to 50 default / 200 max.
	sliced bool
}

func parseShow(args []string) (showOptions, error) {
	o := showOptions{limit: 50}
	args = splitKnownValueFlags(args, "--harness", "--offset", "--limit")
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--json":
			o.json = true
		case "--harness", "--offset", "--limit":
			if i+1 >= len(args) {
				return o, fmt.Errorf("%s needs value", a)
			}
			i++
			if strings.TrimSpace(args[i]) == "" {
				// Empty is how "no filter" is spelled inside deja (#1612).
				return o, fmt.Errorf("%s needs value", a)
			}
			if a == "--harness" {
				o.harness = args[i]
				continue
			}
			v := args[i]
			n, e := strconv.Atoi(v)
			// 0 is where a session starts, so the two flags have different
			// floors; the words recall uses for the same flags (#5650).
			if a == "--offset" {
				if e != nil || n < 0 {
					return o, fmt.Errorf("show: --offset wants a number from 0 up, got %q", v)
				}
				o.offset = n
			} else {
				if e != nil || n <= 0 {
					return o, fmt.Errorf("show: --limit wants a positive number, got %q", v)
				}
				o.limit = n
			}
			o.sliced = true
		default:
			if strings.HasPrefix(a, "-") {
				return o, unknownFlag("show", a, showFlags)
			}
			// A whitespace-only token is no id at all: without this,
			// `deja show "   "` sailed past the missing-id refusal and a
			// leading empty argument was silently ignored (#5936).
			sel, err := cliarg.ParseSelector(a)
			if err != nil {
				return o, errors.New(showNeedsID)
			}
			if o.id != "" {
				return o, errors.New("show accepts one session id")
			}
			o.id = sel.Clean
		}
	}
	// The id first: it is what the command is for, and checking the flag ahead
	// of it cost two runs to learn two missing things (#820).
	if o.id == "" {
		return o, errors.New(showNeedsID)
	}
	if o.limit > 200 {
		return o, errors.New("show --limit must not exceed 200")
	}
	return o, nil
}

// ctxFromIDPrefix answers from the session an id-prefix names, and reports
// whether it did. Six characters is where cmdCtx starts reading an argument as
// an id at all — below that a token is far likelier to be a word — so this also
// runs after the text search comes up empty, where there is no answer left to
// shadow (#1614).
func ctxFromIDPrefix(dir, q string) (bool, error) {
	s, ok, err := findByPrefix(dir, q)
	if err != nil || !ok {
		return false, err
	}
	// Every other reading surface stops here when a rule denies the session's
	// origin; ctx handed the whole session over, and it is the command the hook
	// tells an agent to call (#1026).
	if kept, hidden := policyFilterSessionsCounted(policy.ActivationSearch, []model.Session{s}); len(kept) == 0 {
		fmt.Fprint(os.Stderr, policyHiddenNote(policy.ActivationSearch, hidden))
		return false, fmt.Errorf("no session matches %q", q)
	}
	// The one command an agent is told to call — the hook's lead line names
	// recall_context — answered from one of several sessions behind an elided
	// id without saying it was a choice, while show, share, resume, promote,
	// forget and handoff all said so (#923).
	noteAmbiguousPrefix(dir, q, "answering from")
	// A decision that was taken back must say so here too. The search screen and
	// ctx's own query path both mark it; the id path handed an agent the whole
	// transcript of a withdrawn decision, reading like current truth (#1643).
	hits := []search.Hit{{Session: s}}
	attachLifecycles(dir, hits)
	if line := lifecycleLine(hits[0]); line != "" {
		fmt.Fprintln(os.Stdout, line)
	}
	cw := &countingWriter{w: os.Stdout}
	// The digest marks its own cuts; a message the index stored short is a
	// cut made before it, and `deja show` says so the same way (#5392).
	if line := clippedMessageNote(dir, s); line != "" {
		fmt.Fprintln(os.Stderr, line)
	}
	search.PrintContextStyled(cw, s, "", search.ColorOK(os.Stdout), printableWidth(os.Stdout))
	if blk := changesBlock(s, search.ContextBudget-cw.n); blk != "" {
		fmt.Fprint(os.Stdout, "\n"+blk)
	}
	return true, nil
}

func parseCtxScopeAndQuery(rest []string) (string, string, error) {
	scope := query.ScopeAll
	if len(rest) > 0 && rest[0] == "--" {
		rest = rest[1:]
	} else {
		var kept []string
		for i := 0; i < len(rest); i++ {
			a := rest[i]
			if a == "--" {
				kept = append(kept, rest[i+1:]...)
				break
			}
			if a == "--scope" {
				i++
				if i >= len(rest) {
					return "", "", errors.New("--scope needs value")
				}
				parsed, serr := parseReadScope(rest[i])
				if serr != nil {
					return "", "", serr
				}
				scope = parsed
				continue
			}
			if val, ok := strings.CutPrefix(a, "--scope="); ok {
				parsed, serr := parseReadScope(val)
				if serr != nil {
					return "", "", serr
				}
				scope = parsed
				continue
			}
			if strings.HasPrefix(a, "--") {
				return "", "", fmt.Errorf("ctx takes no flags, only a query or id-prefix — got %q; a question that starts with a dash goes after `--`", a)
			}
			kept = append(kept, a)
		}
		rest = kept
	}
	q := strings.Join(rest, " ")
	if !strings.Contains(q, " ") {
		q = cliarg.CleanSelector(q)
	}
	return scope, q, nil
}

func handleCtxTeamScope(dir, scope, q string) (bool, error) {
	if scope == query.ScopePersonal {
		if _, explicit := isTeamCardIDQuery(q); explicit {
			return true, fmt.Errorf("team card %q excluded by --scope personal", q)
		}
		return false, nil
	}
	rec, ok, terr := lookupTeamCardContext(dir, q, "")
	if terr != nil {
		return true, terr
	}
	if ok {
		fmt.Fprint(os.Stdout, teamCardContextBlock(rec))
		return true, nil
	}
	if scope == query.ScopeTeam {
		thits, _, terr := queryTeamForMode(dir, q, "", query.ScopeTeam, "recall", "", "", nil, 1)
		if terr != nil {
			return true, terr
		}
		if len(thits) == 0 {
			return true, fmt.Errorf("no team card matches %q", q)
		}
		fmt.Fprint(os.Stdout, teamCardContextBlock(&thits[0].TeamEntryRecord))
		return true, nil
	}
	return false, nil
}

func cmdCtx(dir string, rest []string) error {
	if len(rest) < 1 {
		return idPrefixNeeded(dir, "ctx needs a query or an id-prefix",
			"ctx needs query or id-prefix (see `deja last`)")
	}
	// ctx takes no flags, and --json/--harness/--project/--since all exist on
	// neighbouring commands — so reaching for one here is the obvious mistake.
	// Folding it into the query answered "no session matches", which is a
	// false statement about the store (#721).
	// Except behind a leading `--`, which is how search, fix and how already
	// spell "the rest is the query". Without it no caller can ask about a
	// query that starts with a dash, and the refusal reads to a plugin exactly
	// like an empty store.
	scope, q, err := parseCtxScopeAndQuery(rest)
	if err != nil {
		return err
	}
	// Blank is not a query: it matched nothing and the search handed back the
	// first session in the store, so `deja ctx "$TOPIC"` with the variable
	// unset printed a transcript nobody asked for (#2259).
	if strings.TrimSpace(q) == "" {
		return idPrefixNeeded(dir, "ctx needs a query or an id-prefix",
			"ctx needs query or id-prefix (see `deja last`)")
	}
	if handled, terr := handleCtxTeamScope(dir, scope, q); handled {
		return terr
	}
	if !strings.Contains(q, " ") && len(q) >= 6 {
		done, pErr := ctxFromIDPrefix(dir, q)
		if pErr != nil || done {
			return pErr
		}
	}
	o := search.Options{Query: nfcfold.Compose(q), RecallWorn: usage.WornSessionsForQuery(dir, q), All: true}
	if sErr := ensureForCLISearch(dir, o, false, os.Stderr); sErr != nil {
		if !staleUnwritableIndex(dir, sErr) {
			return sErr
		}
		fmt.Fprintf(os.Stderr, "deja: answering from the index as it was — %v\n", ensureError(dir, sErr))
	}
	// Detailed, not the plain form: retrieval answers a sentence by dropping
	// the terms nothing carries and returning the session under the close or
	// relevance tier. Handing those sessions to Run without the tier and its
	// variant map made scoring hunt for the whole literal query, score zero,
	// and report "no session matches" — about a store `deja search` answered
	// on the same words. ctx is the command the hook names to an agent, and
	// agents ask in sentences (#R8).
	result, err := index.SearchWithRecoveryDetailed(dir, o, os.Stderr)
	if err != nil {
		return err
	}
	ss := result.Sessions
	o.Tier = result.Tier
	// Which rung answered, said out loud on stderr as the search screen says
	// it — stdout stays the context block an agent parses. ctx served an
	// answer to a word the caller never typed and said nothing about it.
	switch app.ApplySearchLadder(&o, searchLadderInput(result)) {
	case app.RungExact:
	case app.RungNeighbour:
		printNeighbour(os.Stderr, result.Variants)
	case app.RungStemmed:
		printStemmed(os.Stderr, result.Variants)
	case app.RungFuzzy:
		printSpellings(os.Stderr, result.Variants)
	}
	var hits []search.Hit
	if result.Tier == search.TierError {
		fmt.Fprintln(os.Stderr, "deja: matched by error signature; showing the sessions that hit it")
		// Both tiers below build their own hits and never went through the cap
		// in RunDetailed, so `--limit 3` printed the whole window — fifty
		// sessions — and so did a query with no flag (#3345).
		hits, _ = capTierHits(search.ErrorHits(ss, o.Query), o)
	} else if result.Tier == search.TierRelevance {
		o.Strict = result.Strict
		fmt.Fprintln(os.Stderr, relevanceLead(result.Strict))
		hits, _ = capTierHits(markStrictHits(search.RelevanceHitsWeighted(ss, relevanceMatchTermsFor(o.Query, result), result.TermIDF), result), o)
	} else if hits, err = search.Run(ss, o); err != nil {
		return err
	}
	hits, policyHidden := policyFilterHitsCounted(policy.ActivationSearch, hits)
	if len(hits) == 0 && policyHidden > 0 {
		fmt.Fprint(os.Stderr, policyHiddenNote(policy.ActivationSearch, policyHidden))
		return fmt.Errorf("no session matches %q", q)
	}
	// The same order the search screen shows: ctx took the top hit off its own
	// ranking, so a session the reader had rejected was handed to the agent as
	// the answer while search demoted it and said why (#1099, #974).
	attachLifecycles(dir, hits)
	demoteRejected(hits)
	if len(hits) == 0 {
		// A prefix shorter than six characters never reached the id branch
		// above, so a session `deja show` opens on the same argument was
		// reported as no session at all (#1614). The query has already failed
		// here, so there is no answer for the id to shadow.
		if !strings.Contains(q, " ") && len(q) < 6 {
			done, ferr := ctxFromIDPrefix(dir, q)
			if ferr != nil {
				return ferr
			}
			if done {
				return nil
			}
		}
		if scope != query.ScopePersonal {
			if thits, _, _ := queryTeamForMode(dir, q, "", scope, "recall", "", "", nil, 1); len(thits) > 0 {
				fmt.Fprint(os.Stdout, teamCardContextBlock(&thits[0].TeamEntryRecord))
				return nil
			}
		}
		// Same as #834 in files and restore: an empty store is not a miss on
		// the query.
		if n, cerr := index.SessionCount(dir); cerr == nil && n == 0 {
			return errors.New(strings.TrimPrefix(emptyIndexHint(fmt.Sprintf("no session matches %q", q)), "deja: "))
		}
		// The agent asking by a bucket id that moved got the dead end while
		// the human on `show` got the way forward (#1043).
		return fmt.Errorf("no session matches %q%s", q, movedBucketHint(dir, q))
	}
	// A short selector never reaches the id branch above, so a forgotten
	// session's note arrives as an ordinary hit — and the answer still has to
	// say the session is gone (#971).
	noteForgottenSource(hits[0].Session, q, false)
	// The hit carries the matching snippets, not the session: for a promoted
	// note that meant the correction — which rarely repeats the words of the
	// decision — was missing, and the command whose whole job is packaging
	// context handed an agent a decision that had been withdrawn (#1011).
	whole := hits[0].Session
	if full, ok, ferr := index.FindByIdentity(dir, whole.Harness, whole.ID); ferr == nil && ok {
		whole = full
	}
	cw := &countingWriter{w: os.Stdout}
	if line := clippedMessageNote(dir, whole); line != "" {
		fmt.Fprintln(os.Stderr, line)
	}
	search.PrintContextStyled(cw, whole, q, search.ColorOK(os.Stdout), printableWidth(os.Stdout))
	tier := result.Tier
	if tier == "" && len(hits) > 0 {
		tier = hits[0].Tier
	}
	requireBind := tier != search.TierExact && (len(hits) == 0 || !hits[0].Strict)
	if blk := changesBlockForSearch(whole, search.ContextBudget-cw.n, q, requireBind, result.TermIDF, result.SessionIDF, index.TopIDF(dir)); blk != "" {
		fmt.Fprint(os.Stdout, "\n"+blk)
	}
	if scope != query.ScopePersonal {
		if thits, _, _ := queryTeamForMode(dir, q, "", scope, "recall", "", "", nil, 3); len(thits) > 0 {
			fmt.Fprintln(os.Stdout, "\n"+formatTeamHitsSection("Team knowledge:", thits))
		}
	}
	return nil
}

// clearedNoteIDs names the notes whose borrowed title was just cleared. The
// line used to offer `--session deja-note-…`, an id that matches nothing —
// deja knows them here, and the ellipsis sent the reader to `deja last` to
// look up what this command was already holding (#1030).
func clearedNoteIDs(keys []string) string {
	// Only keys a note was actually promoted from: the dropped set also holds
	// the notes' own rows, and turning one of those into an id produced
	// `deja-note-deja-deja-note-claude-s1`, which matches nothing.
	known := promotedNoteSources()
	ids := make([]string, 0, len(keys))
	for _, k := range keys {
		id := model.PromotedNoteID(k)
		if _, ok := known[id]; !ok {
			continue
		}
		// Quoted one by one: the join renders them as separate code spans, so
		// quoting the finished list made every id one shell word (#2768).
		ids = append(ids, pasteSafe(id))
	}
	sort.Strings(ids)
	const shown = 3
	if len(ids) > shown {
		return strings.Join(ids[:shown], "`, `") + fmt.Sprintf("` and %d more", len(ids)-shown)
	}
	return strings.Join(ids, "`, `")
}
