package query

import (
	"strings"

	"github.com/vshulcz/deja-vu/internal/model"
)

// ProjectMatches reports whether a --project filter selects this session.
//
// The stored project of an imported session carries an "imported:" prefix, and
// `deja last` renders it with the sending machine's name in place of that
// prefix — which is the answer to "where did this come from" once three
// machines are exchanging history. That rendering was the one label no filter
// accepted: `--project Host:alpha` matched nothing while `--project
// imported:alpha` matched, so the string a reader can copy off the screen
// worked nowhere (#2644).
//
// Both forms match here on path and prefix segment boundaries (start/end, '/',
// '\', or ':'), so `--project atlas` matches `team-a/atlas` and `team-b/atlas`
// without matching `team-a/atlas-demo`, and `--project imported` still works.
// The rendered form is matched the same way once the machine name is put back.
func ProjectMatches(project, from, want string) bool {
	if strings.TrimSpace(want) == "" {
		return true
	}
	if ProjectSegmentMatches(project, want) {
		return true
	}
	// Only for a want that carries the separator. Without that guard,
	// `--project mini` would select every session from a machine called mini
	// rather than a project of that name — a wider answer than the flag has
	// ever given, and `--from` is the flag for a machine.
	if !strings.Contains(want, ":") {
		return false
	}
	shown := DisplayProject(project, from)
	return shown != project && ProjectSegmentMatches(shown, want)
}

// ProjectSegmentMatches reports whether want matches project on segment
// boundaries (start or end of string, '/', or ':'), case-insensitively with
// '\' normalized to '/'.
func ProjectSegmentMatches(project, want string) bool {
	want = strings.TrimSpace(want)
	if want == "" {
		return true
	}
	p := strings.ReplaceAll(strings.ToLower(project), `\`, "/")
	w := strings.Trim(strings.ReplaceAll(strings.ToLower(want), `\`, "/"), "/")
	if w == "" {
		return false
	}
	start := 0
	for {
		idx := strings.Index(p[start:], w)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(w)
		leftOK := pos == 0 || p[pos-1] == '/' || p[pos-1] == ':'
		rightOK := end == len(p) || p[end] == '/' || p[end] == ':'
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
}

// ProjectAnyMatches is ProjectMatches over a set of names. A project has more
// than one name form — a worktree of a repository records its own — so a
// surface scoped to "the project I was asked in" has to ask about all of them
// or it misses its own worktrees (#3713). No names means no filter, the way an
// empty --project has always meant the machine.
//
// When wants includes a parent-qualified name (e.g. "team-a/atlas") alongside
// its bare basename ("atlas"), the bare fallback only matches single-segment
// local stored names (and synced imported: sessions, which keep the peer's
// path; #2333) so it cannot leak into another local owner ("team-b/atlas").
func ProjectAnyMatches(project, from string, wants []string) bool {
	if len(wants) == 0 {
		return true
	}
	var qualifiedBases map[string]bool
	for _, want := range wants {
		w := strings.Trim(strings.ReplaceAll(model.BareProject(strings.ToLower(strings.TrimSpace(want))), `\`, "/"), "/")
		if i := strings.LastIndexByte(w, '/'); i >= 0 && i+1 < len(w) {
			if qualifiedBases == nil {
				qualifiedBases = map[string]bool{}
			}
			qualifiedBases[w[i+1:]] = true
		}
	}
	lowProj := strings.ToLower(project)
	isImported := strings.HasPrefix(lowProj, model.ImportedPrefix)
	bareProj := strings.Trim(strings.ReplaceAll(model.BareProject(lowProj), `\`, "/"), "/")
	projHasParent := !isImported && strings.Contains(bareProj, "/")
	for _, want := range wants {
		want = strings.TrimSpace(want)
		if want == "" {
			continue
		}
		wClean := strings.Trim(strings.ReplaceAll(strings.ToLower(want), `\`, "/"), "/")
		if projHasParent && !strings.ContainsAny(wClean, "/:") && qualifiedBases[wClean] {
			continue
		}
		if ProjectMatches(project, from, want) {
			return true
		}
	}
	return false
}

// DisplayProject is the label a reader is shown for a session's project: the
// machine it came from in place of the "imported:" prefix, and the stored
// project otherwise. It lives here so the filter and the screen cannot drift
// apart.
func DisplayProject(project, from string) string {
	if from == "" {
		return project
	}
	rest, ok := strings.CutPrefix(project, model.ImportedPrefix)
	if !ok {
		return project
	}
	return from + ":" + rest
}

// ProjectInScope reports whether a session's project is the one a caller is
// standing in. Exported so the automatic surfaces share one rule: the same
// question answered different ways is how a client's project reached a
// session start (#2333), a handoff (#2336) and a tool-time line (#2339).
func ProjectInScope(project, want string) bool {
	if want == "" {
		return false
	}
	return LowerProjectInScope(strings.ToLower(project), strings.ToLower(want))
}

// LowerProjectInScope is the rule of ProjectInScope on names already lowered.
func LowerProjectInScope(p, w string) bool {
	if w == "" {
		return false
	}
	imported := false
	if rest, ok := strings.CutPrefix(p, model.ImportedPrefix); ok {
		// A synced session carries the peer's prefix and is otherwise the same
		// project under the same name.
		p, imported = rest, true
	} else {
		// Repo memory is named from this machine's checkout, so it takes the
		// local rule once the mark is off.
		p = strings.TrimPrefix(p, model.RepoOriginPrefix)
	}
	w = model.BareProject(w)
	if p == w {
		return true
	}
	// A candidate with no separator is a bare directory name, and as a suffix
	// against a LOCAL project it cannot tell two directories apart: working in
	// /work/api, the candidate "api" matched a client's acme/api and the
	// session-start hook injected it "from this project" (#2333).
	//
	// A peer's project keeps the peer's path, which is not this machine's, so
	// the loose rule stays for imported work: matching it by the name this
	// machine knows it by is the point of scoping a synced index.
	if !imported && !strings.ContainsAny(w, `/\`) {
		return false
	}
	return endsWithSegment(p, w)
}

// ProjectInScopeStrict is ProjectInScope without the allowance synced work
// gets. The loose rule is right for recall and wrong for a command that
// packages one session's content for another agent (#2347).
func ProjectInScopeStrict(project, want string) bool {
	if want == "" {
		return false
	}
	p := model.BareProject(strings.ToLower(project))
	w := model.BareProject(strings.ToLower(want))
	if p == w {
		return true
	}
	if !strings.ContainsAny(w, `/\`) {
		return false
	}
	return endsWithSegment(p, w)
}

// EndsWithSegment is strings.HasSuffix(p, "/"+w) || strings.HasSuffix(p, `\`+w)
// without building either string.
func EndsWithSegment(p, w string) bool {
	return endsWithSegment(p, w)
}

func endsWithSegment(p, w string) bool {
	n := len(p) - len(w) - 1
	return n >= 0 && (p[n] == '/' || p[n] == '\\') && p[n+1:] == w
}
