package main

import (
	"sort"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
)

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

// wipJSON is the shape a caller reads. Every field is omitted rather than
// zero-valued where absent, the way the fix and friction envelopes are: a
// missing decision is a real state and "" is not one.
type wipJSON struct {
	SchemaVersion int                       `json:"schema_version"`
	Session       string                    `json:"session,omitempty"`
	Harness       string                    `json:"harness,omitempty"`
	Project       string                    `json:"project,omitempty"`
	Asked         string                    `json:"asked,omitempty"`
	Decision      string                    `json:"decision,omitempty"`
	Files         []string                  `json:"files,omitempty"`
	Command       string                    `json:"command,omitempty"`
	Failed        bool                      `json:"command_failed,omitempty"`
	Lines         []string                  `json:"lines,omitempty"`
	Checkpoint    []model.ContextCheckpoint `json:"checkpoint,omitempty"`
	TeamCards     []index.TeamHit           `json:"team_cards,omitempty"`
}

type wipResult struct {
	Session      model.Session
	Resume       digest.Resume
	Checkpoint   []model.ContextCheckpoint
	Found        bool
	Hidden       int
	HiddenNewest time.Time
	Ignored      int
}

func wipSessionFor(dir, project, harness string) (wipResult, error) {
	const activation = policy.ActivationSearch
	pol := policy.Load()
	excluded := sources.ExcludedHarnesses()
	ex := sources.NewExcluder()
	var res wipResult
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
		allMetas, merr := index.AllMetaShared(dir)
		if merr != nil {
			return wipResult{}, merr
		}
		var matched []index.SessionMeta
		for _, m := range allMetas {
			if !isHandoverMeta(m) {
				continue
			}
			if harness != "" && !strings.EqualFold(m.Harness, harness) {
				continue
			}
			if ex.Match(m.Project) || sources.HarnessExcludedIn(excluded, m.Harness) {
				continue
			}
			if !query.ProjectAnyMatches(m.Project, m.From, resolved.Projects) {
				continue
			}
			if !policyAllowsProject(pol, activation, m.Project) {
				res.Hidden++
				if m.Updated.After(res.HiddenNewest) {
					res.HiddenNewest = m.Updated
				}
				continue
			}
			matched = append(matched, m)
		}
		sort.Slice(matched, func(i, j int) bool {
			if !matched[i].Updated.Equal(matched[j].Updated) {
				return matched[i].Updated.After(matched[j].Updated)
			}
			return matched[i].ID > matched[j].ID
		})
		if len(matched) > wipScan {
			matched = matched[:wipScan]
		}
		metas = matched
	} else {
		_, cands := handoffProjectCandidates(dir, cwd, activation)
		metas, err = index.RecentProjectMetasUnder(dir, cands, cwd, time.Time{}, wipScan)
	}
	if err != nil {
		return wipResult{}, err
	}
	var fallback model.Session
	var fallbackResume digest.Resume
	for _, meta := range metas {
		if !isHandoverMeta(meta) {
			continue
		}
		if harness != "" && !strings.EqualFold(meta.Harness, harness) {
			continue
		}
		if ex.Match(meta.Project) || sources.HarnessExcludedIn(excluded, meta.Harness) {
			continue
		}
		if pol.Ignored(meta.Path, meta.Project) {
			res.Ignored++
			continue
		}
		if !policyAllowsProject(pol, activation, meta.Project) {
			res.Hidden++
			if meta.Updated.After(res.HiddenNewest) {
				res.HiddenNewest = meta.Updated
			}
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
			res.Checkpoint = wipCheckpointFor(s)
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
		res.Checkpoint = wipCheckpointFor(fallback)
		res.Found = true
		return res, nil
	}
	return res, nil
}

func wipCheckpointFor(s model.Session) []model.ContextCheckpoint {
	ctx := digest.ExtractCompactionContext(s, digest.ExtractOptions{})
	if len(ctx.Carry) == 0 {
		ctx.Carry = digest.ExtractCarry(s.Messages, nil)
	}
	digest.SyncCheckpointCarry(&ctx)
	if len(ctx.Checkpoint) == 0 {
		return nil
	}
	out := make([]model.ContextCheckpoint, len(ctx.Checkpoint))
	for i, cp := range ctx.Checkpoint {
		cp.Text = search.SafeText(cp.Text)
		cp.Evidence = search.SafeText(cp.Evidence)
		out[i] = cp
	}
	return out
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
