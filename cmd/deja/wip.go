package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/jsonout"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/termwidth"
)

var wipFlags = []string{"--json"}

// `deja wip` answers the question a session asks after it loses its context:
// what was I doing.
//
// Not `resume`: that name is taken by the command that reopens a session in its
// own harness, which is a different job.
//
// In practice, a cold session takes a median of 10
// actions before its first edit and a session after a compaction takes 28, p75
// 61, across 86 compactions — the largest single cost measurable in the tool.
// Nothing is missing from the store when that happens. What is missing is the
// shape, and the shape is derived: what was asked, what the session settled,
// which files are in flight, what was last run. Counted over those 96
// compactions, the material is there 94% of the time.
//
// Derived on purpose. deja already has two places an agent can write and both
// are nearly empty — 9 writes against 3793 injections over sixteen days — so
// this asks nothing of the agent.
func runWIP(dir string, args []string, stdout io.Writer) error {
	asJSON := false
	for _, a := range args {
		switch a {
		case "--json":
			asJSON = true
		default:
			if strings.HasPrefix(a, "-") {
				return unknownFlag("wip", a, wipFlags)
			}
			return fmt.Errorf("wip takes no positional arguments — got %q", a)
		}
	}
	// Built first, like every other reader: on a fresh machine the lookup
	// below opened a manifest that was never written and printed the raw
	// open error.
	if err := ensureForCLIRead(dir); err != nil {
		return ensureError(dir, err)
	}
	s, r, ok, err := wipSession(dir)
	if err != nil {
		return err
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(wipJSON{
			SchemaVersion: jsonout.Version,
			// Filtered the way search and show filter what a transcript
			// supplied: the encoder escapes control bytes but passes the bidi
			// overrides and the invisible tag block (#3616).
			Session:  search.SafeLine(s.ID),
			Harness:  s.Harness,
			Asked:    search.SafeText(r.Asked),
			Decision: search.SafeText(r.Decision),
			Files:    safePaths(r.Files),
			Command:  search.SafeCommand(index.BareCommand(r.Command)),
			Failed:   r.Failed,
			Lines:    search.SafeStrings(r.Lines()),
		})
	}
	if !ok {
		if n, err := index.SessionCount(dir); err != nil || n == 0 {
			fmt.Fprintln(stdout, emptyIndexHint("no session to pick up"))
			return nil //nolint:nilerr // an unreadable index reads as empty, the hint says so
		}
		fmt.Fprintln(stdout, "deja: no session in this project to pick up")
		return nil
	}
	lines := r.Lines()
	if len(lines) == 0 {
		fmt.Fprintln(stdout, "deja: the last session in this project left nothing to pick up")
		return nil
	}
	color, width := search.ColorOK(stdout), printableWidth(stdout)
	for _, l := range lines {
		fmt.Fprintln(stdout, wipLineForScreen(safeWIPLine(l), color, width))
	}
	// On a terminal, where it came from: the session to open when the summary
	// is not enough. A pipe keeps the lines it always had.
	if color || width > 0 {
		rest := " · "
		if !s.Updated.IsZero() {
			rest += search.DisplayDate(s.Updated) + " · "
		}
		rest += search.SafeLine(search.ShortID(s.ID)) + " (deja show for all of it)"
		if color {
			fmt.Fprintln(stdout, statDim+"from "+statReset+search.HarnessTag(s.Harness, true)+statDim+rest+statReset)
		} else {
			fmt.Fprintln(stdout, "from "+search.HarnessTag(s.Harness, false)+rest)
		}
	}
	return nil
}

// wipLineForScreen bolds a line's label and wraps its text under itself, so a
// long decision reads as one fact instead of folding mid-word at the edge.
func wipLineForScreen(l string, color bool, width int) string {
	label, text, ok := strings.Cut(l, ": ")
	if !ok {
		return termwidth.Indent(l, width, "", "  ")
	}
	hang := strings.Repeat(" ", termwidth.Columns(label)+2)
	out := termwidth.Indent(text, width, label+": ", hang)
	if color {
		out = statBold + label + statReset + strings.TrimPrefix(out, label)
	}
	return out
}

// wipJSON is the shape a caller reads. Every field is omitted rather than
// zero-valued where absent, the way the fix and friction envelopes are: a
// missing decision is a real state and "" is not one.
type wipJSON struct {
	SchemaVersion int      `json:"schema_version"`
	Session       string   `json:"session,omitempty"`
	Harness       string   `json:"harness,omitempty"`
	Asked         string   `json:"asked,omitempty"`
	Decision      string   `json:"decision,omitempty"`
	Files         []string `json:"files,omitempty"`
	Command       string   `json:"command,omitempty"`
	Failed        bool     `json:"command_failed,omitempty"`
	Lines         []string `json:"lines,omitempty"`
}

type wipResult struct {
	Session model.Session
	Resume  digest.Resume
	Found   bool
	Hidden  int
	Ignored int
}

// wipSession is the session to pick up: the newest one in this project that
// the trust policy allows, read in full because the handover is about its last
// few turns. The project rather than the machine — somebody else's work is not
// a handover.
func wipSession(dir string) (model.Session, digest.Resume, bool, error) {
	res, err := wipSessionFor(dir, "", "", policy.ActivationSearch)
	return res.Session, res.Resume, res.Found, err
}

func wipSessionFor(dir, project, harness, activation string) (wipResult, error) {
	// The same lookup the session-start hook uses: the project by every name it
	// answers to, plus the working directory itself, because a session started
	// in a subdirectory keeps that directory's name and no list of names reaches
	// down to it (#2040). Asking by name alone missed this very session, whose
	// stored project is the tail of a worktree path.
	cwd := hookCWD("")
	var (
		metas []index.SessionMeta
		err   error
	)
	if strings.TrimSpace(project) != "" {
		resolved, rerr := resolveQueryScope(QueryScopeInput{
			CWD:        cwd,
			Project:    project,
			Harness:    harness,
			Activation: activation,
		})
		if rerr != nil {
			return wipResult{}, rerr
		}
		metas, err = index.RecentProjectMetasUnder(dir, resolved.Projects, "", time.Time{}, wipScan)
	} else {
		metas, err = index.RecentProjectMetasUnder(dir, digest.ProjectNameCandidates(cwd), cwd, time.Time{}, wipScan)
	}
	if err != nil {
		return wipResult{}, err
	}
	pol := policy.Load()
	var res wipResult
	var fallback model.Session
	var fallbackResume digest.Resume
	for _, meta := range metas {
		if !isHandoverMeta(meta) {
			continue
		}
		if harness != "" && !strings.EqualFold(meta.Harness, harness) {
			continue
		}
		if pol.Ignored(meta.Path, meta.Project) {
			res.Ignored++
			continue
		}
		if !pol.Allows(activation, meta.Project) || !pol.AllowsClientProject(activeClientForPolicy(), meta.Project) {
			res.Hidden++
			continue
		}
		s, r, ok, lerr := wipResumeForMeta(dir, meta)
		if lerr != nil {
			return wipResult{}, lerr
		}
		if !ok {
			continue
		}
		// The newest session is not always the one worth picking up: a probe, a
		// one-line question or an aborted run is newer than the work. Two facts
		// out of the four is the bar for calling something a handover; anything
		// non-empty is kept as the answer of last resort, because "what were we
		// doing" deserves something over nothing.
		if wipFacts(r) >= 2 {
			res.Session = s
			res.Resume = r
			res.Found = true
			return res, nil
		}
		if fallback.ID == "" && !r.Empty() {
			fallback, fallbackResume = s, r
		}
	}
	if fallback.ID != "" {
		res.Session = fallback
		res.Resume = fallbackResume
		res.Found = true
		return res, nil
	}
	return res, nil
}

const (
	wipTailInitial  = 500
	wipTailExpanded = 2500
)

func wipResumeForMeta(dir string, meta index.SessionMeta) (model.Session, digest.Resume, bool, error) {
	target := []index.SessionMeta{meta}
	loaded, err := index.LoadSessionsByMetasTail(dir, target, wipTailInitial)
	if err != nil {
		return model.Session{}, digest.Resume{}, false, err
	}
	if len(loaded) == 0 {
		return model.Session{}, digest.Resume{}, false, nil
	}
	s := loaded[0]
	if !isHandoverSession(s) || len(s.Messages) == 0 {
		return model.Session{}, digest.Resume{}, false, nil
	}
	r := digest.ResumeFrom(s, index.LooksLikeError)
	if len(s.Messages) < wipTailInitial || (r.Asked != "" && r.Decision != "" && r.Command != "" && len(r.Files) >= 5) {
		return s, r, true, nil
	}
	if r.Asked == "" && r.Decision != "" && r.Command != "" && len(r.Files) >= 5 {
		wipBackfillAsked(dir, meta, &r)
		return s, r, true, nil
	}

	expanded, err := index.LoadSessionsByMetasTail(dir, target, wipTailExpanded)
	if err != nil {
		return model.Session{}, digest.Resume{}, false, err
	}
	if len(expanded) > 0 && len(expanded[0].Messages) > 0 {
		s = expanded[0]
		r = digest.ResumeFrom(s, index.LooksLikeError)
	}
	wipBackfillAsked(dir, meta, &r)
	if len(s.Messages) < wipTailExpanded || wipFacts(r) >= 2 {
		return s, r, true, nil
	}

	full, err := index.LoadSessionsByMetas(dir, target)
	if err != nil {
		return model.Session{}, digest.Resume{}, false, err
	}
	if len(full) == 0 || len(full[0].Messages) == 0 {
		return s, r, true, nil
	}
	s = full[0]
	r = digest.ResumeFrom(s, index.LooksLikeError)
	return s, r, true, nil
}

func wipBackfillAsked(dir string, meta index.SessionMeta, r *digest.Resume) {
	if r.Asked != "" {
		return
	}
	userOnly, err := index.LoadSessionsByMetasRoles(dir, []index.SessionMeta{meta}, []string{"user"})
	if err == nil && len(userOnly) > 0 {
		r.Asked = digest.ResumeFrom(userOnly[0], nil).Asked
	}
}

// isHandoverSession reports whether s is a root human/agent session eligible to
// be picked up as live work in `deja wip` or `deja handoff` (excluding synthetic
// `deja` notes and spawned subagent runs).
func isHandoverSession(s model.Session) bool {
	return s.Harness != model.NotesHarness && !s.IsSpawned()
}

// isHandoverMeta is the manifest-level counterpart to isHandoverSession,
// ruling out synthetic `deja` notes and spawned subagent runs before reading
// the full session record.
func isHandoverMeta(m index.SessionMeta) bool {
	return m.Harness != model.NotesHarness && !m.IsSpawned() && !sources.IsSubagentPath(m.Path)
}

// resumeFacts counts how much of the handover a session actually yielded.
func wipFacts(r digest.Resume) int {
	n := 0
	for _, has := range []bool{r.Asked != "", r.Decision != "", r.Command != "", len(r.Files) > 0} {
		if has {
			n++
		}
	}
	return n
}

// wipScan is how many recent sessions to look through for one in this
// project. A handful: the answer is the newest, and reading further only costs
// the reader time.
const wipScan = 25

func safePaths(in []string) []string {
	if len(in) == 0 {
		return in
	}
	out := make([]string, len(in))
	for i, p := range in {
		out[i] = search.SafePath(p)
	}
	return out
}

// safeWIPLine is what reaches a terminal: the text came out of a transcript,
// so an escape byte in it would reach the screen.
func safeWIPLine(l string) string { return search.SafeLine(l) }
