package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/jsonout"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/redact"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// `deja review [rev|range]` surfaces settled notes and prior sessions across
// the files changed in a working-tree diff, commit, or commit range.
type reviewOptions struct {
	Rev     string
	Harness string
	Project string
	Scope   string
	Limit   int
	JSON    bool
}

const (
	reviewDefaultLimit    = 10
	reviewMaxLimit        = 100
	reviewSessionsPerFile = 3
)

type reviewEnvelopeJSON struct {
	SchemaVersion int              `json:"schema_version"`
	Target        string           `json:"target"`
	ChangedFiles  []string         `json:"changed_files"`
	Notes         []reviewNoteJSON `json:"notes"`
	Files         []reviewFileJSON `json:"files"`
	TeamCards     []index.TeamHit  `json:"team_cards,omitempty"`
}

type reviewNoteJSON struct {
	ID      string `json:"id"`
	Project string `json:"project,omitempty"`
	Origin  string `json:"origin,omitempty"`
	Text    string `json:"text"`
}

type reviewFileJSON struct {
	Path     string              `json:"path"`
	Sessions []reviewSessionJSON `json:"sessions"`
}

type reviewSessionJSON struct {
	Harness string `json:"harness"`
	ID      string `json:"id"`
	Project string `json:"project,omitempty"`
	Date    string `json:"date"`
	State   string `json:"state,omitempty"`
	Note    string `json:"note,omitempty"`
	Summary string `json:"summary,omitempty"`
}

var reviewFlags = []string{"--json", "--harness", "--project", "--limit", "--scope"}

func parseReview(args []string) (reviewOptions, error) {
	o := reviewOptions{Limit: reviewDefaultLimit}
	afterDashDash := false
	// Only the flags that take a value split on `=`: splitting `--json=false`
	// injected `false` as a stray revision, and an unknown `--key=value` lost
	// its suffix before the error could quote it (#6417).
	args = splitKnownValueFlags(args, "--harness", "--project", "--limit", "--scope")
	for i := 0; i < len(args); i++ {
		a := args[i]
		if afterDashDash {
			if strings.TrimSpace(a) == "" {
				return o, errors.New("review: revision cannot be empty")
			}
			if o.Rev != "" {
				return o, errors.New("review accepts one revision or range")
			}
			o.Rev = a
			continue
		}
		if a == "--" {
			afterDashDash = true
			continue
		}
		switch a {
		case "--json":
			o.JSON = true
		case "--harness", "--project", "--limit", "--scope":
			if i+1 >= len(args) {
				return o, fmt.Errorf("%s needs value", a)
			}
			i++
			val := strings.TrimSpace(args[i])
			if val == "" {
				return o, fmt.Errorf("%s needs value", a)
			}
			switch a {
			case "--harness":
				o.Harness = val
			case "--project":
				o.Project = val
			case "--scope":
				parsed, perr := parseReadScope(val)
				if perr != nil {
					return o, perr
				}
				o.Scope = parsed
			case "--limit":
				n, perr := strconv.Atoi(val)
				if perr != nil || n < 1 || n > reviewMaxLimit {
					return o, fmt.Errorf("--limit must be 1..%d", reviewMaxLimit)
				}
				o.Limit = n
			}
		default:
			if strings.HasPrefix(a, "-") {
				return o, fmt.Errorf("%w; a revision that starts with a dash goes after `--`", unknownFlag("review", a, reviewFlags))
			}
			if strings.TrimSpace(a) == "" {
				return o, errors.New("review: revision cannot be empty")
			}
			if o.Rev != "" {
				return o, errors.New("review accepts one revision or range")
			}
			o.Rev = a
		}
	}
	return o, nil
}

type reviewResult struct {
	Target    string
	Changed   []string
	Notes     []reviewNoteJSON
	TeamCards []index.TeamHit
	TeamIDs   []string
	Files     []reviewFileJSON
	Hidden    int
	Ignored   int
}

func runReview(dir string, args []string, w io.Writer) error {
	o, err := parseReview(args)
	if err != nil {
		return err
	}
	res, err := collectReview(dir, o, policy.ActivationSearch, func(dir, harness string) error {
		if ierr := index.Ensure(dir, harness, false, os.Stderr); ierr != nil {
			return ensureError(dir, ierr)
		}
		return nil
	})
	if err != nil {
		return err
	}

	if o.JSON {
		changed := res.Changed
		if changed == nil {
			changed = []string{}
		}
		notes := res.Notes
		if notes == nil {
			notes = []reviewNoteJSON{}
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		enc.SetEscapeHTML(false)
		return enc.Encode(reviewEnvelopeJSON{
			SchemaVersion: jsonout.Version,
			Target:        res.Target,
			ChangedFiles:  changed,
			Notes:         notes,
			Files:         res.Files,
			TeamCards:     res.TeamCards,
		})
	}
	printReviewTextWithTeam(w, res.Target, res.Changed, res.Notes, res.TeamCards, res.Files)
	return nil
}

func collectReview(dir string, o reviewOptions, activation string, ensureFn func(dir, harness string) error) (reviewResult, error) {
	if herr := checkHarness(&o.Harness); herr != nil {
		return reviewResult{}, herr
	}
	readScope, rErr := parseReadScope(o.Scope)
	if rErr != nil {
		return reviewResult{}, rErr
	}
	if o.Limit <= 0 {
		o.Limit = reviewDefaultLimit
	}
	cwd := howCwd()
	if cwd == "" {
		return reviewResult{}, errors.New("review needs a working directory")
	}
	rootOut, err := gitRun(cwd, "rev-parse", "--show-toplevel")
	if err != nil || strings.TrimSpace(rootOut) == "" {
		return reviewResult{}, errors.New("review needs a git repository")
	}
	repoRoot := strings.TrimSpace(rootOut)

	targetLabel, changed, err := gitReviewFiles(repoRoot, o.Rev)
	if err != nil {
		return reviewResult{}, err
	}
	var teamCards []index.TeamHit
	var teamIDs []string
	if readScope != query.ScopePersonal && len(changed) > 0 {
		var tErr error
		teamCards, teamIDs, tErr = queryTeamForMode(dir, "", "", readScope, "review", o.Project, repoRoot, changed, o.Limit)
		if tErr != nil {
			return reviewResult{}, tErr
		}
	}
	if readScope == query.ScopeTeam {
		return reviewResult{
			Target:    targetLabel,
			Changed:   changed,
			TeamCards: teamCards,
			TeamIDs:   teamIDs,
		}, nil
	}
	if ensureFn != nil {
		if ierr := ensureFn(dir, o.Harness); ierr != nil {
			return reviewResult{}, ierr
		}
	}

	scope := howScope(repoRoot, o.Project, false)
	pol := policy.Load()
	notes, notesHidden, notesIgnored := collectReviewNotes(scope, changed, pol, activation)

	files := changed
	if o.Limit > 0 && len(files) > o.Limit {
		files = files[:o.Limit]
	}

	hidden := notesHidden
	ignored := notesIgnored
	fileEntries := make([]reviewFileJSON, 0, len(files))
	for _, rel := range files {
		full := filepath.Join(repoRoot, filepath.FromSlash(rel))
		bt, berr := search.ResolveBlamePath(full)
		if berr != nil {
			continue
		}
		bo := search.BlameOptions{
			Harness: o.Harness,
			Project: o.Project,
			All:     len(scope) > 0,
		}
		hits, bh, bi, herr := findBlameHits(dir, bt, bo, activation, io.Discard)
		hidden += bh
		ignored += bi
		if herr != nil {
			continue
		}
		if len(scope) > 0 {
			var filtered []search.BlameHit
			for _, h := range hits {
				if howProjectMatches(h.Session.Project, scope) {
					filtered = append(filtered, h)
				}
			}
			hits = filtered
		}
		if len(hits) > reviewSessionsPerFile {
			hits = hits[:reviewSessionsPerFile]
		}
		sessions := make([]reviewSessionJSON, 0, len(hits))
		for _, h := range hits {
			summary := h.Title
			if len(h.Snippets) > 0 && h.Snippets[0] != "" {
				summary = h.Snippets[0]
			}
			if summary == "" {
				summary = h.Session.Title
			}
			sessions = append(sessions, reviewSessionJSON{
				Harness: h.Session.Harness,
				ID:      shortID(h.Session.ID),
				Project: search.SafeLine(h.Session.Project),
				Date:    h.Session.Updated.Local().Format("2006-01-02"),
				State:   h.Lifecycle,
				Note:    search.SafeLine(h.LifecycleNote),
				Summary: search.SafeLine(squeezeTrim(summary, 140)),
			})
		}
		fileEntries = append(fileEntries, reviewFileJSON{
			Path:     rel,
			Sessions: sessions,
		})
	}

	return reviewResult{
		Target:    targetLabel,
		Changed:   changed,
		Notes:     notes,
		TeamCards: teamCards,
		TeamIDs:   teamIDs,
		Files:     fileEntries,
		Hidden:    hidden,
		Ignored:   ignored,
	}, nil
}

func gitReviewFiles(repoRoot, rev string) (string, []string, error) {
	if rev == "" {
		// Uncommitted tracked changes first; fall back to HEAD when clean.
		out, err := gitRun(repoRoot, "status", "--porcelain", "-z", "--untracked-files=no")
		if err == nil {
			files := parsePorcelainPaths(out)
			if len(files) > 0 {
				return "working-tree", files, nil
			}
		}
		rev = "HEAD"
	}
	if strings.Contains(rev, "..") {
		out, err := gitRun(repoRoot, "diff", "--name-only", "-z", "--end-of-options", rev, "--")
		if err != nil {
			if msg := gitStderrLine(err); msg != "" {
				return "", nil, fmt.Errorf("review %s: %s", rev, msg)
			}
			return "", nil, fmt.Errorf("review: unknown revision or range %q", rev)
		}
		return rev, sortedPaths(strings.Split(out, "\x00")), nil
	}
	shaOut, err := gitRun(repoRoot, "rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
	if err != nil || strings.TrimSpace(shaOut) == "" {
		if msg := gitStderrLine(err); msg != "" {
			return "", nil, fmt.Errorf("review %s: %s", rev, msg)
		}
		return "", nil, fmt.Errorf("review: unknown revision %q", rev)
	}
	sha := strings.TrimSpace(shaOut)
	out, showErr := gitRun(repoRoot, "show", "--pretty=format:", "--name-only", "-z", sha)
	if showErr != nil {
		return shortSHA(sha), nil, nil //nolint:nilerr // fall back to empty file list if git show fails
	}
	return shortSHA(sha), sortedPaths(strings.Split(out, "\x00")), nil
}

// parsePorcelainPaths reads `git status --porcelain -z`. Without -z git quotes
// and escapes a name like café.go, and no session matches the escaped path.
func parsePorcelainPaths(out string) []string {
	var files []string
	entries := strings.Split(out, "\x00")
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		if len(e) < 4 {
			continue
		}
		files = append(files, e[3:])
		if strings.ContainsAny(e[:2], "RC") {
			i++ // the old name follows in an entry of its own
		}
	}
	return sortedPaths(files)
}

// sortedPaths drops empty and repeated paths.
func sortedPaths(paths []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range paths {
		if p = filepath.ToSlash(p); p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func collectReviewNotes(scope, changed []string, pol policy.Policy, activation string) ([]reviewNoteJSON, int, int) {
	type fileToken struct {
		rel  string
		base string
		stem string
	}
	tokens := make([]fileToken, 0, len(changed))
	for _, f := range changed {
		base := strings.ToLower(filepath.Base(f))
		stem := strings.TrimSuffix(base, filepath.Ext(base))
		tokens = append(tokens, fileToken{
			rel:  strings.ToLower(f),
			base: base,
			stem: stem,
		})
	}

	var notes []reviewNoteJSON
	var hidden, ignored int
	seen := map[string]bool{}
	excluded := sources.ExcludedHarnesses()
	forgotten := map[string]bool{}
	for _, key := range index.Tombstones() {
		forgotten[key] = true
	}
	clientProj := activeClientForPolicy()
	addSessions := func(ss []model.Session, defaultOrigin string) {
		for _, s := range ss {
			if sources.HarnessExcludedIn(excluded, s.Harness) || forgotten[s.Key()] {
				continue
			}
			inScope := len(scope) == 0 || howProjectMatches(s.Project, scope) || defaultOrigin == "repo"
			if !inScope {
				continue
			}
			origin := defaultOrigin
			policyProject := s.Project
			for _, m := range s.Messages {
				text, _ := redact.Text(strings.TrimSpace(m.Text))
				if text == "" {
					continue
				}
				lower := strings.ToLower(text)
				matchedFile := len(tokens) == 0
				for _, tk := range tokens {
					if (tk.rel != "" && strings.Contains(lower, tk.rel)) ||
						(len(tk.base) >= 3 && strings.Contains(lower, tk.base)) ||
						(len(tk.stem) >= 4 && strings.Contains(lower, tk.stem)) {
						matchedFile = true
						break
					}
				}
				if !matchedFile && defaultOrigin != "repo" {
					continue
				}
				if origin != "repo" && pol.Ignored(s.Path, s.Project) {
					ignored++
					continue
				}
				if !pol.Allows(activation, policyProject) || !pol.AllowsClientProject(clientProj, policyProject) {
					hidden++
					continue
				}
				key := origin + "\x00" + text
				if seen[key] {
					continue
				}
				seen[key] = true
				notes = append(notes, reviewNoteJSON{
					ID:      s.ID,
					Project: search.SafeLine(s.Project),
					Origin:  origin,
					Text:    search.SafeLine(squeezeTrim(text, 240)),
				})
			}
		}
	}
	addFrom := func(path, defaultOrigin string) {
		if path == "" {
			return
		}
		ss, err := sources.ParseNotesFile(path)
		if err != nil {
			return
		}
		addSessions(ss, defaultOrigin)
	}

	if np := sources.NotesFile(); np != "" {
		addFrom(np, "local")
	}
	return notes, hidden, ignored
}

func printReviewTextWithTeam(w io.Writer, target string, changed []string, notes []reviewNoteJSON, teamCards []index.TeamHit, files []reviewFileJSON) {
	if len(changed) == 0 {
		fmt.Fprintf(w, "review %s: no changed files\n", target)
		return
	}
	fmt.Fprintf(w, "review %s (%d changed file%s)\n", target, len(changed), pluralS(len(changed)))
	if len(notes) > 0 {
		fmt.Fprintln(w, "\nNotes:")
		for _, n := range notes {
			tag := n.Origin
			if tag == "" {
				tag = "local"
			}
			fmt.Fprintf(w, "  [%s] %s\n", tag, n.Text)
		}
	}
	if len(teamCards) > 0 {
		fmt.Fprintf(w, "\n%s\n", formatTeamHitsSection("Team knowledge:", teamCards))
	}
	printedFiles := 0
	for _, f := range files {
		if len(f.Sessions) == 0 {
			continue
		}
		if printedFiles == 0 {
			fmt.Fprintln(w, "\nPrior sessions:")
		}
		printedFiles++
		fmt.Fprintf(w, "  %s\n", f.Path)
		for _, s := range f.Sessions {
			state := ""
			if s.State != "" {
				state = " [" + s.State + "]"
			}
			line := s.Summary
			if s.Note != "" {
				line = s.Note
			}
			if line != "" {
				fmt.Fprintf(w, "    [%s] %s · %s%s — %s\n", s.Harness, s.Date, s.ID, state, line)
			} else {
				fmt.Fprintf(w, "    [%s] %s · %s%s\n", s.Harness, s.Date, s.ID, state)
			}
		}
	}
	if len(notes) == 0 && len(teamCards) == 0 && printedFiles == 0 {
		fmt.Fprintln(w, "  no prior sessions or settled notes matched these files")
	}
}
