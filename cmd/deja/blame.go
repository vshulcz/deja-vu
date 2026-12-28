package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/vshulcz/deja-vu/internal/app"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/jsonout"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// blameMode is what the caller asked for beyond the hits: the line answer on
// its own (`--attribution`), as JSON, or machine-wide (`--all-projects`).
type blameMode struct {
	JSON        bool
	Attribution bool
	// AllProjects answers from the whole machine. A path names a file in this
	// checkout, so by default sessions in other projects are left out.
	AllProjects bool
	Scope       string
}

var blameFlags = []string{
	"--json", "--attribution", "--all", "--all-projects",
	"--harness", "--project", "--since", "--scope",
}

func parseBlame(args []string) (string, search.BlameOptions, blameMode, error) {
	o := search.BlameOptions{}
	mode := blameMode{}
	var path string
	afterDashDash := false
	args = splitKnownValueFlags(args, "--harness", "--project", "--since", "--scope")
	for i := 0; i < len(args); i++ {
		a := args[i]
		if afterDashDash {
			if strings.TrimSpace(a) == "" {
				return "", o, mode, errBlameNeedsPath
			}
			if path != "" {
				return "", o, mode, errors.New("blame accepts one path")
			}
			path = a
			continue
		}
		if !afterDashDash {
			if err := retiredFlagError("blame", a); err != nil {
				return "", o, mode, err
			}
		}
		switch a {
		case "--":
			// The rest is the path, dash or not — the spelling search, fix and
			// how already take. A file really named `-report.md` was otherwise
			// unreachable, and the refusal reads to a caller like a file
			// nobody has ever touched.
			afterDashDash = true
		case "--json":
			mode.JSON = true
		case "--attribution":
			// The line answer on its own, without the file's listing under it:
			// a caller asking about a line wants one answer, and --json turns
			// it into the object that answer needs (#3723).
			mode.Attribution = true
		case "--all":
			o.All = true
		case "--all-projects":
			mode.AllProjects = true
		case "--harness", "--project", "--since", "--scope":
			if i+1 >= len(args) {
				return "", o, mode, fmt.Errorf("%s needs value", a)
			}
			i++
			if strings.TrimSpace(args[i]) == "" {
				// Empty is how "no filter" is spelled inside deja (#1612).
				return "", o, mode, fmt.Errorf("%s needs value", a)
			}
			switch a {
			case "--harness":
				o.Harness = args[i]
			case "--project":
				o.Project = args[i]
			case "--since":
				d, err := parseDur(args[i])
				if err != nil {
					return "", o, mode, err
				}
				o.Since = d
			case "--scope":
				parsed, perr := parseReadScope(args[i])
				if perr != nil {
					return "", o, mode, perr
				}
				mode.Scope = parsed
			}
		default:
			if strings.HasPrefix(a, "-") {
				if flagName(a) == "--limit" {
					// blame widens with --all rather than a count (#3405).
					return "", o, mode, fmt.Errorf("blame: unknown flag %q — it takes --all to show every session", a)
				}
				if nearestKnownFlag(a, blameFlags) != "" {
					return "", o, mode, unknownFlag("blame", a, blameFlags)
				}
				return "", o, mode, fmt.Errorf("blame: unknown flag %q; a path or question that starts with a dash goes after `--`", a)
			}
			if strings.TrimSpace(a) == "" {
				// A blank path names no file, and checking only after the loop
				// let `deja blame "" main.go` swap in the next argument (#5938).
				return "", o, mode, errBlameNeedsPath
			}
			if path != "" {
				return "", o, mode, errors.New("blame accepts one path")
			}
			path = a
		}
	}
	if path == "" {
		return "", o, mode, errBlameNeedsPath
	}
	return path, o, mode, nil
}

var errBlameNeedsPath = errors.New("blame needs a path — `deja blame <file>` or `deja blame <file>:<line>`")

func runBlameOrigin(dir, projDir, path string, o search.BlameOptions, mode blameMode, jsonOutput bool) error {
	if mode.Attribution {
		return errors.New("blame --attribution answers about one file line (`deja blame <file>:<line> --attribution`), not a commit or range")
	}
	readScope, err := parseReadScope(mode.Scope)
	if err != nil {
		return err
	}
	limit := originDefaultLimit
	if o.All {
		limit = originMaxLimit
	}
	var teamHits []index.TeamHit
	if readScope != query.ScopePersonal {
		teamHits, _, err = queryOriginTeamHits(dir, o.Project, projDir, path, readScope, limit)
		if err != nil {
			return err
		}
	}
	var results []originCommitJSON
	if readScope != query.ScopeTeam {
		results, _, _, err = collectOriginIn(dir, projDir, originOptions{
			Rev:     path,
			Harness: o.Harness,
			Project: o.Project,
			Since:   o.Since,
			Limit:   limit,
			JSON:    jsonOutput,
		}, policy.ActivationSearch, func(d, h string) error {
			if ierr := index.Ensure(d, h, false, os.Stderr); ierr != nil {
				return ensureError(d, ierr)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	if jsonOutput {
		if results == nil {
			results = []originCommitJSON{}
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(originEnvelopeJSON{
			SchemaVersion: jsonout.Version,
			Commits:       results,
			TeamCards:     teamHits,
		})
	}
	if readScope == query.ScopeTeam {
		if len(teamHits) == 0 {
			fmt.Fprintf(os.Stderr, "deja: no team knowledge mentions %s\n", path)
			return nil
		}
		fmt.Fprintln(os.Stdout, formatTeamHitsSection("Team knowledge:", teamHits))
		return nil
	}
	if len(results) == 0 && len(teamHits) > 0 {
		fmt.Fprintln(os.Stdout, formatTeamHitsSection("Team knowledge:", teamHits))
		return nil
	}
	printOriginText(os.Stdout, results)
	if len(teamHits) > 0 {
		fmt.Fprintf(os.Stdout, "\n%s\n", formatTeamHitsSection("Team knowledge:", teamHits))
	}
	return nil
}

func runBlame(dir string, args []string) error {
	path, o, mode, err := parseBlame(args)
	if err != nil {
		return err
	}
	jsonOutput := mode.JSON
	// A typo'd harness must name the mistake, not read as "nobody touched this
	// file under harness X" — the same reason search and the MCP blame validate
	// it (#1113). blame has no --role to check.
	if herr := checkHarness(&o.Harness); herr != nil {
		return herr
	}
	projDir := howCwd()
	if strings.TrimSpace(o.Project) != "" {
		if ps, psErr := resolveQueryScope(QueryScopeInput{CWD: projDir, Project: o.Project, Activation: policy.ActivationSearch}); psErr == nil {
			o.Projects = ps.Projects
			if ps.ProjectDir != "" {
				projDir = ps.ProjectDir
			}
		}
	}
	if isBlameCommitOrRange(projDir, path) {
		return runBlameOrigin(dir, projDir, path, o, mode, jsonOutput)
	}
	readScope, rErr := parseReadScope(mode.Scope)
	if rErr != nil {
		return rErr
	}
	target, err := search.ResolveBlamePathIn(projDir, path)
	if err != nil {
		return err
	}
	if mode.Attribution && readScope == query.ScopeTeam {
		return errors.New("blame --attribution has no team line attribution — omit --attribution or use --scope all")
	}
	// Line-level attribution answers about a single line and has nothing to say
	// about a whole file. Refusing here, by name, beats answering about the whole
	// file and leaving the caller to notice their `:42` went nowhere (#3726).
	if mode.Attribution && target.Line <= 0 {
		if target.LineNote != "" {
			return fmt.Errorf("blame --attribution: %s", target.LineNote)
		}
		return fmt.Errorf("blame --attribution answers about one line — `deja blame %s --attribution`", pasteSafe(path+":42"))
	}
	var teamHits []index.TeamHit
	if readScope != query.ScopePersonal {
		var tErr error
		teamHits, _, tErr = queryTeamForMode(dir, "", "", readScope, "blame", o.Project, projDir, teamBlameFiles(projDir, target), 10)
		if tErr != nil {
			return tErr
		}
	}
	if readScope == query.ScopeTeam {
		if jsonOutput {
			if teamHits == nil {
				teamHits = []index.TeamHit{}
			}
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			enc.SetEscapeHTML(false)
			return enc.Encode(teamHits)
		}
		if len(teamHits) == 0 {
			fmt.Fprintf(os.Stderr, "deja: no team knowledge mentions %s\n", target.Base)
			return nil
		}
		fmt.Fprintln(os.Stdout, formatTeamHitsSection("Team knowledge:", teamHits))
		return nil
	}
	// Before the answer, because the answer is about the file and the reader
	// asked about a line: said afterwards it reads as a footnote to a result
	// they think is line-level (#3738).
	if target.LineNote != "" && !jsonOutput {
		fmt.Fprintf(os.Stderr, "deja: %s — answering for the whole file\n", target.LineNote)
	}
	// A path names a file in this checkout. Other repos have their own
	// internal/pool/pool.go, and their sessions are about that file, not this
	// one; they were listed in among this project's.
	scope := blameScope(projDir, target, o.Project, mode.AllProjects)
	wantAll := o.All
	if len(scope) > 0 {
		o.All = true
	}
	hits, hidden, total, err := findBlameHits(dir, target, o, policy.ActivationSearch, os.Stderr)
	if err != nil {
		return fmt.Errorf("blame search: %w", err)
	}
	elsewhere, onlyElsewhere := 0, false
	if len(scope) > 0 {
		scoped := app.FilterBlameByScope(hits, scope)
		hits = scoped.Filtered
		elsewhere = scoped.Elsewhere
		onlyElsewhere = scoped.OnlyElsewhere
		total = len(hits)
		o.All = wantAll
		hits = search.CapBlame(hits, o)
	}
	if onlyElsewhere && !jsonOutput && !mode.Attribution {
		fmt.Fprintf(os.Stderr, "deja: no session in %s mentions %s — these are from other projects\n", howScopeName(scope), target.Base)
	}
	// The line answer alone, without the file listing under it.
	if mode.Attribution {
		return blameLineOnly(os.Stdout, dir, target, hits, mode)
	}
	// A line was asked about, so answer about the line first: git says which
	// commit wrote it, and the store says which session wrote the text that
	// commit replaced (#1181). Before the branches below, because a file no
	// session mentions still has a commit behind the line — and "no session
	// wrote this" is the answer, not silence.
	if target.Line > 0 && !jsonOutput {
		lineBlame(os.Stdout, dir, target, hits)
	}
	if jsonOutput {
		// The session object search returns, source and all: a consumer
		// telling local sessions from imported ones reads it on both.
		for i := range hits {
			hits[i].Session.SetSource(os.Getenv("DEJA_SOURCE_INSTANCE"))
		}
		search.PrintBlame(os.Stdout, hits, true)
		return nil
	}
	if len(hits) == 0 {
		if len(teamHits) > 0 {
			fmt.Fprintln(os.Stdout, formatTeamHitsSection("Team knowledge:", teamHits))
			return nil
		}
		// The file was edited — a rule withheld the session that touched it.
		// "no sessions mention it" reads as looked-and-absent, the misread
		// search and last already avoid by naming the rule (#686, #680).
		if note := policyHiddenNote(policy.ActivationSearch, hidden); note != "" {
			fmt.Fprint(os.Stderr, note)
			return nil
		}
		// And the other rule that empties this answer, which said nothing here
		// while the listing and search both named it (#2632). Before the count
		// below, for the same reason it goes before "try fewer words": a
		// denominator that includes the ignored sessions reads as a store that
		// was searched and came back empty.
		if note := ignoredHiddenNoteFor("answer", ignoredTouching(dir, target)); note != "" {
			fmt.Fprint(os.Stderr, note)
			return nil
		}
		// "run deja index" is advice for an empty store. With sessions in the
		// index it is advice for a state the tool is not in — indexing changes
		// nothing and doctor reports the stores as found — and it sends the
		// reader to fix an index that is fine (#637, same shape).
		if n, err := index.SessionCount(dir); err == nil && n > 0 {
			fmt.Fprintf(os.Stderr, "deja: no sessions mention %s — searched %d indexed session%s\n", target.Base, n, pluralS(n))
		} else {
			fmt.Fprintln(os.Stderr, emptyIndexHint("no sessions mention "+target.Base))
		}
		return nil
	}
	search.PrintBlameWidth(os.Stdout, hits, printableWidth(os.Stdout))
	if len(teamHits) > 0 {
		fmt.Fprintf(os.Stdout, "\n%s\n", formatTeamHitsSection("Team knowledge:", teamHits))
	}
	// The name the reader has is the one in their editor, and a rename drops
	// everything said under the old one out of this answer (#1627).
	if note := earlierNameNote(dir, path, target); note != "" {
		fmt.Fprint(os.Stderr, note)
	}
	// blame answers "who touched this file". Ten blocks and nothing else reads
	// as all of them, the misread search already avoids with the same sentence
	// (#2299). --json keeps its bare array: a machine consumer reading a total
	// would need a different shape, and that is a break, not a note.
	if total > len(hits) {
		fmt.Fprintf(os.Stderr, "deja: showing %d of %d — add --all to see the rest\n", len(hits), total)
	}
	if elsewhere > 0 && !onlyElsewhere {
		fmt.Fprintln(os.Stderr, fitLine(os.Stderr, fmt.Sprintf("deja: %d session%s in other projects mention their own %s — --all-projects lists them", elsewhere, pluralS(elsewhere), target.Base)))
	}
	return nil
}

// blameScope is the project a blame answers from: the working directory's,
// when the file lies inside it and nothing else was asked for. A file outside
// the working directory, --project and --all-projects all leave it to the
// rest of the options.
func blameScope(cwd string, target search.BlameTarget, project string, allProjects bool) []string {
	if allProjects || strings.TrimSpace(project) != "" || !app.TargetInsideCheckout(cwd, target.FullPath) {
		return nil
	}
	return howScope(cwd, "", false)
}

func findBlameHits(dir string, target search.BlameTarget, o search.BlameOptions, activation string, progress io.Writer) ([]search.BlameHit, int, int, error) {
	hits, hidden, total, _, err := blameHits(dir, target, o, activation, progress, false)
	return hits, hidden, total, err
}

// findBlameHitsStale is findBlameHits for a caller that must not wait: it
// serves the snapshot on disk while a rebuild runs, the way recall does, and
// hands the rebuild to the detached warmup. blame is the tool an agent calls
// before editing a file, so declining for the length of a refresh means the
// edit happens without the history (#1784). The CLI keeps the blocking path —
// someone typed it and is watching the progress (#1306).
func findBlameHitsStale(dir string, target search.BlameTarget, o search.BlameOptions, activation string, progress io.Writer) ([]search.BlameHit, int, int, bool, error) {
	return blameHits(dir, target, o, activation, progress, true)
}

func blameHits(dir string, target search.BlameTarget, o search.BlameOptions, activation string, progress io.Writer, stale bool) ([]search.BlameHit, int, int, bool, error) {
	query := search.Options{
		Query:           target.Stem,
		Harness:         o.Harness,
		Project:         o.Project,
		Projects:        o.Projects,
		Since:           o.Since,
		All:             true,
		ExcludeSessions: o.ExcludeSessions,
		ExcludeUpTo:     o.ExcludeUpTo,
		ExcludeFrom:     o.ExcludeFrom,
	}
	refreshing := false
	if stale {
		var err error
		if refreshing, err = index.EnsureForSearchStale(dir, query, progress); err != nil {
			return nil, 0, 0, false, err
		} else if refreshing && !warmupRunning(dir) {
			requestWarmup(dir)
		}
	} else if err := index.EnsureForSearch(dir, query, false, progress); err != nil {
		return nil, 0, 0, false, err
	}
	result, err := index.SearchWithRecoveryDetailed(dir, query, progress)
	if err != nil {
		return nil, 0, 0, false, err
	}
	all := search.Blame(withFileTouchersForOptions(dir, result.Sessions, target, o), target, o)
	policyVisible := policyFilterBlame(activation, all)
	policyHidden := len(all) - len(policyVisible)
	visible := collapseRedundantBlameHits(dir, policyVisible, target)
	// Cap after the trust filter, not before: cutting first meant a withheld
	// session ate one of the ten slots, so a reader could get eight hits with
	// forty sessions still waiting behind --all.
	hits := search.CapBlame(visible, o)
	attachBlameLifecycles(dir, hits, target)
	return hits, policyHidden, len(visible), refreshing, nil
}

// blameToucherCap bounds how many extra sessions a blame reads from the
// manifest. Measured on 500 sessions all touching one file: 0.08s uncapped
// against 0.02s capped, with the same ten at the top.
const blameToucherCap = 50

// ignoredTouching counts the sessions that touched this file and are covered by
// the ignore rule. Not IgnoredWithAllTerms, which the other surfaces use: that
// reads the text postings, and a file path reaches the index as a `files`
// record, which is served by role and never ranked — so the count for a blame
// has to come from the same Touched lists blame itself reads (#2632).
func ignoredTouching(dir string, target search.BlameTarget) int {
	metas, err := index.AllMeta(dir)
	if err != nil {
		return 0
	}
	pol := policy.Load()
	base := strings.ToLower(filepath.Base(target.FullPath))
	n := 0
	for _, meta := range metas {
		if sources.HarnessExcluded(meta.Harness) || !pol.Ignored(meta.Path, meta.Project) {
			continue
		}
		for _, p := range meta.Touched {
			if strings.ToLower(filepath.Base(filepath.FromSlash(p))) == base {
				n++
				break
			}
		}
	}
	return n
}

// withFileTouchers adds the sessions that edited or opened the file but never
// said its name.
//
// blame picks its candidates with an ordinary search for the file's stem, and
// the paths a tool call recorded do not answer one: the newer session that
// actually changed pool.go was invisible while an older one that only
// mentioned it in passing was the answer (#688). The manifest already knows
// which files each session touched, so this costs one metadata read.
func withFileTouchers(dir string, ss []model.Session, target search.BlameTarget) []model.Session {
	return withFileTouchersForOptions(dir, ss, target, search.BlameOptions{})
}

func withFileTouchersForOptions(dir string, ss []model.Session, target search.BlameTarget, o search.BlameOptions) []model.Session {
	cutOpts := search.Options{ExcludeUpTo: o.ExcludeUpTo, ExcludeFrom: o.ExcludeFrom}
	if len(o.ExcludeSessions) > 0 || len(o.ExcludeUpTo) > 0 || len(o.ExcludeFrom) > 0 {
		filtered := make([]model.Session, 0, len(ss))
		for _, s := range ss {
			if o.ExcludeSessions[s.ID] {
				continue
			}
			_, hasUpTo := o.ExcludeUpTo[s.ID]
			_, hasFrom := o.ExcludeFrom[s.ID]
			if hasUpTo || hasFrom {
				hadTouched := len(s.Touched) > 0
				s = cutSession(s, cutOpts)
				if len(s.Messages) == 0 {
					continue
				}
				if hadTouched {
					s.Touched = index.TouchedFromMessages(s.Messages)
				}
			}
			filtered = append(filtered, s)
		}
		ss = filtered
	}
	metas, err := index.AllMeta(dir)
	if err != nil {
		return ss
	}
	pol := policy.Load()
	// Where each session sits, not merely whether it is here: search returns
	// sessions with only their matching messages attached, so one that matched
	// on speech arrives with its `files` record stripped. Skipping it as
	// "already present" is how mentioning the subject removed a session from
	// its own file's blame (#723) — it has to be replaced by the full record.
	at := make(map[string]int, len(ss))
	for i, s := range ss {
		at[s.Key()] = i
	}
	base := strings.ToLower(filepath.Base(target.FullPath))
	// Newest first, so the cap below keeps the sessions a "who last worked on
	// this" question is actually about.
	// Identity breaks ties, or which sessions survive the cap depends on Go's
	// map order and two runs disagree — the same failure as #668.
	sort.Slice(metas, func(i, j int) bool { return newestFirst(metas[i], metas[j]) })
	// Pick the identities first and read them in one pass: per-identity reads
	// stream the whole record log each time, so the cap alone did not bound
	// the cost — 50 sessions meant 50 scans (#1069).
	var want []index.Identity
	for _, meta := range metas {
		// A file like main.go is touched by everything, and each addition is a
		// record read. Ten hits are printed; this is far more than enough to
		// rank them.
		if len(want) >= blameToucherCap {
			break
		}
		if o.ExcludeSessions[meta.ID] || !metaVisible(pol, "", meta) {
			continue
		}
		for _, p := range meta.Touched {
			if strings.ToLower(filepath.Base(filepath.FromSlash(p))) != base {
				continue
			}
			want = append(want, index.Identity{Harness: meta.Harness, ID: meta.ID})
			break
		}
	}
	full, err := index.FindManyByIdentityInRoles(dir, want, map[string]bool{
		"*":                    true,
		sources.RoleToolOutput: false,
	})
	if err != nil {
		return ss
	}
	var drop map[int]bool
	markDrop := func(i int) {
		if drop == nil {
			drop = map[int]bool{}
		}
		drop[i] = true
	}
	for _, s := range full {
		i, present := at[s.Key()]
		if o.ExcludeSessions[s.ID] {
			if present {
				markDrop(i)
			}
			continue
		}
		// The manifest is keyed by identity, so each session reaches this once
		// — there is no second visit to record a position for.
		if present {
			for _, m := range ss[i].Messages {
				if m.Role == sources.RoleToolOutput {
					s.Messages = append(s.Messages, m)
				}
			}
		}
		_, hasUpTo := o.ExcludeUpTo[s.ID]
		_, hasFrom := o.ExcludeFrom[s.ID]
		if hasUpTo || hasFrom {
			s = cutSession(s, cutOpts)
			if len(s.Messages) == 0 {
				if present {
					markDrop(i)
				}
				continue
			}
			s.Touched = index.TouchedFromMessages(s.Messages)
		}
		if present {
			ss[i] = s
		} else {
			ss = append(ss, s)
		}
	}
	if len(drop) > 0 {
		kept := make([]model.Session, 0, len(ss)-len(drop))
		for i, s := range ss {
			if !drop[i] {
				kept = append(kept, s)
			}
		}
		return kept
	}
	return ss
}
