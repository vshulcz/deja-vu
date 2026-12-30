package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// policyAllowsProject reports whether activation and the active client both allow project.
func policyAllowsProject(pol policy.Policy, activation, project string) bool {
	return pol.Allows(activation, project) && pol.AllowsClientProject(activeClientForPolicy(), project)
}

// metaVisible reports whether a manifest entry passes all visibility gates for
// activation: harness exclusion (DEJA_EXCLUDE_HARNESSES), project exclusion
// (DEJA_EXCLUDE_PROJECTS), .dejaignore path/project rules, client project
// scope, and the trust policy for activation.
//
// Manifest-scanning surfaces (index.AllMeta) bypass index.Recent / index.Load,
// so any caller that hand-rolls only one or two of these gates leaks excluded
// or ignored sessions onto status bars, blame hints, orient counts, or recap notes.
func metaVisible(pol policy.Policy, activation string, m index.SessionMeta) bool {
	return newMetaFilter(pol, activation).allow(m)
}

type metaFilter struct {
	pol        policy.Policy
	activation string
	excluded   map[string]bool
	excluder   sources.Excluder
	client     string
}

func newMetaFilter(pol policy.Policy, activation string) metaFilter {
	return metaFilter{
		pol:        pol,
		activation: activation,
		excluded:   sources.ExcludedHarnesses(),
		excluder:   sources.NewExcluder(),
		client:     activeClientForPolicy(),
	}
}

func (f metaFilter) allow(m index.SessionMeta) bool {
	if sources.HarnessExcludedIn(f.excluded, m.Harness) || f.excluder.Match(m.Project) || f.pol.Ignored(m.Path, m.Project) {
		return false
	}
	if !f.pol.AllowsClientProject(f.client, m.Project) {
		return false
	}
	return f.activation == "" || f.pol.Allows(f.activation, m.Project)
}

// metaVisibleAllow is metaVisible when the caller supplies a custom project
// trust predicate (such as findReusedMemory's allow callback).
func metaVisibleAllow(pol policy.Policy, allow func(string) bool, m index.SessionMeta) bool {
	if sources.HarnessExcluded(m.Harness) || sources.ExcludedProject(m.Project) || pol.Ignored(m.Path, m.Project) {
		return false
	}
	if !pol.AllowsClientProject(activeClientForPolicy(), m.Project) {
		return false
	}
	return allow == nil || allow(m.Project)
}

// policyFilterHitsCounted also reports how many hits the policy took away.
//
// Without the count, "nothing matched" and "a rule hides it on this path" are
// the same empty answer — and only the second one is something the reader can
// act on (#680).
func policyFilterHitsCounted(activation string, hits []search.Hit) ([]search.Hit, int) {
	before := len(hits)
	pol := policy.Load()
	kept := make([]search.Hit, 0, len(hits))
	for _, h := range hits {
		if policyAllowsProject(pol, activation, h.Session.Project) {
			kept = append(kept, h)
		}
	}
	return kept, before - len(kept)
}

// policyHiddenNote is the one line that names the policy when it is the reason
// an answer is empty.
func policyHiddenNote(activation string, hidden int) string {
	if hidden <= 0 {
		return ""
	}
	return fmt.Sprintf("deja: the trust policy hides %d matching session%s on this path (%s: %s) — see %s\n",
		hidden, pluralS(hidden), activation, policy.Load().Describe(activation), policy.Path())
}

// ignoredHiddenNote is the same line for the ignore rule, which withholds by
// path rather than by activation. It had no line at all: the rule is
// user-editable, and a broad pattern took rows off every screen with nothing
// anywhere connecting the two (#2554).
func ignoredHiddenNote(hidden int) string {
	return ignoredHiddenNoteFor("listing", hidden)
}

// ignoredHiddenNoteWhere names the surface, because the same rule takes rows
// out of an answer as well as out of a listing and the reader is looking at one
// of them, not at both (#2562).
func ignoredHiddenNoteFor(where string, hidden int) string {
	if hidden <= 0 {
		return ""
	}
	pats := policy.Load().IgnorePatterns()
	return fmt.Sprintf("deja: the ignore rule keeps %d session%s out of this %s (%s)%s\n",
		hidden, pluralS(hidden), where, strings.Join(pats, ", "), seePolicyFile())
}

// policyFilterBlame is policyFilterHits for blame results, which carry whole
// sessions rather than budgeted snippets — the path that most needs the rule.
func policyFilterBlame(activation string, hits []search.BlameHit) []search.BlameHit {
	pol := policy.Load()
	out := make([]search.BlameHit, 0, len(hits))
	for _, h := range hits {
		if policyAllowsProject(pol, activation, h.Session.Project) {
			out = append(out, h)
		}
	}
	return out
}

// policyFilterSessionsCounted is the same gate for paths that carry sessions
// rather than hits — the listing, whose whole output is titles (#937).
func policyFilterSessionsCounted(activation string, ss []model.Session) ([]model.Session, int) {
	kept, _ := policyFilterSessionsSplit(activation, ss)
	return kept, len(ss) - len(kept)
}

// policyFilterSessionsSplit is policyFilterSessionsCounted with the withheld
// sessions kept rather than counted, for a caller whose note is about the ones
// its own filters would have shown (#2816).
func policyFilterSessionsSplit(activation string, ss []model.Session) (keep, withheld []model.Session) {
	p := policy.Load()
	for _, s := range ss {
		if policyAllowsProject(p, activation, s.Project) {
			keep = append(keep, s)
			continue
		}
		withheld = append(withheld, s)
	}
	return keep, withheld
}

// policyHiddenProjects names the projects a rule is withholding right now. The
// view page needs them by name rather than by session: a stored digest carries
// no project field, so the only way to keep withheld content off a shareable
// page is to recognise the names inside it (#2315).
func policyHiddenProjects(activation string, ss []model.Session) map[string]bool {
	p := policy.Load()
	hidden := map[string]bool{}
	for _, s := range ss {
		if s.Project != "" && !policyAllowsProject(p, activation, s.Project) {
			hidden[s.Project] = true
		}
	}
	return hidden
}

// denyPolicyHidden stops a direct-access command (show, share, handoff) from
// revealing a session a trust rule withholds. Naming an exact id is still
// browsing under the search activation — ctx already refuses here (#1026), and
// last and search never surface the session at all — so a peer's content a rule
// hides must not leak through a command that happens to take an id. Returns a
// non-nil error to return, or nil when the session is allowed.
func denyPolicyHidden(id string, s model.Session, w io.Writer) error {
	if kept, hidden := policyFilterSessionsCounted(policy.ActivationSearch, []model.Session{s}); len(kept) == 0 {
		fmt.Fprint(w, policyHiddenNote(policy.ActivationSearch, hidden))
		return fmt.Errorf("no session matches %q", id)
	}
	return nil
}

// seePolicyFile points at the file the rule is written in, when there is one.
// The ignore rule has defaults and holds with no file at all, and with no home
// directory there is no path to name — the sentence used to end in "see " and
// nothing (#2785).
func seePolicyFile() string {
	if p := policy.Path(); p != "" {
		return " — see " + p
	}
	return ""
}
