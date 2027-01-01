package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/orient"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
)

// orient answers the question an agent otherwise answers by reading: how is
// work done in this repository. The other modes all wait for a question —
// recall needs one, fix needs an error, how needs a name to look up — so the
// first minutes of a session go on globbing for a Makefile and opening files
// to find out where the work lives, and that reading is the expensive part.
// Every file the agent opens stays in the prompt and is re-read on every later
// turn, so the cost of exploring is the length of what it found times the turns
// that follow it.
//
// What comes back is what past sessions in this project actually did: the
// commands they ran, ranked by how many sessions ran them, and the files they
// opened or edited. It is a map, not an instruction — the closing line says so,
// because a stale command run confidently is worse than no answer.
const (
	orientCommandsShown = 6
	orientFilesShown    = 8
	// orientPathMax keeps a generated or vendored path from filling a line.
	orientPathMax = 80
	// orientCommandMax is where a line stops being a command and starts being a
	// paragraph the reader skips.
	orientCommandMax    = orient.CommandMax
	orientEnvCommandMax = orient.EnvCommandMax
	// What the session-start digest shows, which is less than the mode does:
	// it arrives in every session whether or not it is wanted.
	orientDigestCommands = 3
	orientDigestFiles    = 4
	orientDigestCoupled  = 2
	orientDigestFixes    = 2
)

type orientResult struct {
	Evidence     orientEvidence
	Where        string
	Body         string
	Count        int
	Hidden       int
	Ignored      int
	SessionCount int
	RecoveryOnly bool
}

func collectOrient(dir, cwd, project string, limit int, since time.Duration, activation, recoveryText, deferredText string) (orientResult, error) {
	if limit <= 0 {
		limit = orientCommandsShown
	}
	resolvedScope, _ := resolveQueryScope(QueryScopeInput{
		CWD:        cwd,
		Project:    project,
		Activation: activation,
	})
	scope := resolvedScope.Projects
	history := newOrientHistory(dir, scope, activation, since)
	cmds, hidden, ignored, _, err := scanHowEntries(dir, nil, scope, false, activation, history)
	if err != nil {
		return orientResult{}, err
	}
	cmds = filterAndSortOrientCmds(cmds)
	if resolvedScope.ExplicitProject != "" {
		implicitScope, _ := resolveQueryScope(QueryScopeInput{CWD: cwd, Activation: activation})
		if !implicitScope.MatchesProject(project) {
			cwd = ""
		}
	}
	files := orientFilesForMetas(dir, scope, cwd, false, history.Metas)
	fixes := orientFixes(dir, scope, cwd, activation, history)
	evidence := history.Evidence(dir, limit)
	where := resolvedScope.Name()
	if where == "" {
		where = "this machine"
	}
	if len(cmds) == 0 && len(files) == 0 && len(evidence.OpenFriction) == 0 && len(fixes) == 0 {
		if recoveryText != "" || deferredText != "" {
			var b strings.Builder
			if recoveryText != "" {
				b.WriteString(recoveryText + "\n\n")
			}
			if deferredText != "" {
				b.WriteString(deferredText + "\n\n")
			}
			return orientResult{
				Where:        where,
				Body:         strings.TrimSpace(b.String()),
				Count:        1,
				Hidden:       hidden,
				Ignored:      ignored,
				RecoveryOnly: true,
				Evidence:     evidence,
			}, nil
		}
		return orientResult{
			Where:        where,
			Hidden:       hidden,
			Ignored:      ignored,
			SessionCount: len(history.Metas),
			Evidence:     evidence,
		}, nil
	}
	coupled := orientPairsForMetas(dir, scope, cwd, files, activation, history.Metas)
	corrections := orientCorrectionsForMetas(dir, scope, activation, history.Metas, history.Cutoff)
	body, count := renderOrientBody(where, recoveryText, deferredText, cmds, files, limit, coupled, fixes, corrections, evidence.OpenFriction)
	return orientResult{
		Where:    where,
		Evidence: evidence,
		Body:     body,
		Count:    count,
	}, nil
}

func mcpOrient(dir, name string, raw json.RawMessage) (string, int, error) {
	text, count, _, _, err := mcpOrientScoped(dir, name, raw)
	return text, count, err
}

func mcpOrientScoped(dir, name string, raw json.RawMessage) (string, int, []string, []string, error) {
	setActiveDejaDir(dir)
	var a mcpOrientArgs
	if err := decodeToolArgs(name, raw, &a); err != nil {
		return "", 0, nil, nil, err
	}
	readScope, err := parseReadScope(a.Scope)
	if err != nil {
		return "", 0, nil, nil, asArgError(err)
	}
	var since time.Duration
	if a.Since != "" {
		since, err = parseDur(a.Since)
		if err != nil {
			return "", 0, nil, nil, asArgError(err)
		}
	}
	limit := int(a.Limit)
	if limit <= 0 {
		limit = orientCommandsShown
	}
	pol := policy.Load()
	cwd := strings.TrimSpace(a.CWD)
	if cwd == "" {
		cwd = howCwd()
	}
	if cwd != "" && !orientClientAllowsCWD(pol, cwd) {
		cwd = ""
	}
	var teamHits []index.TeamHit
	var teamIDs []string
	if readScope != query.ScopePersonal {
		var tErr error
		teamHits, teamIDs, tErr = queryTeamForMode(dir, "", "", readScope, "orient", a.Project, cwd, nil, limit)
		if tErr != nil {
			return "", 0, nil, nil, tErr
		}
	}
	if readScope == query.ScopeTeam {
		if len(teamHits) == 0 {
			where := strings.TrimSpace(a.Project)
			if where == "" && cwd != "" {
				where = filepath.Base(cwd)
			}
			if where == "" {
				where = "this project"
			}
			return fmt.Sprintf("No verified team knowledge recorded for %s.", where), 0, nil, nil, nil
		}
		return frameRecall(formatTeamHitsSection("Team knowledge:", teamHits)), len(teamHits), teamIDs, teamHitProjects(teamHits), nil
	}
	if line := buildingNowForAgent(dir); line != "" {
		return line, 0, nil, nil, nil
	}
	if _, err = index.EnsureForSearchStale(dir, search.Options{}, mcpProgress()); err != nil {
		return "", 0, nil, nil, err
	}
	sid := strings.TrimSpace(a.SessionID)
	if sid != "" {
		if !orientClientAllowsSession(dir, pol, sid) {
			sid = ""
		}
	} else if pol.AllowsClientProject(activeClientForPolicy(), "*") {
		sid = os.Getenv("DEJA_SESSION_ID")
		if sid == "" {
			sid = os.Getenv("SESSION_ID")
		}
	}
	var deferredText string
	if sid != "" || cwd != "" {
		deferredText = takeDeferred(dir, deferredKey(sid, cwd))
		if deferredText == "" && sid != "" && cwd != "" {
			deferredText = takeDeferred(dir, deferredKey("", cwd))
		}
	}
	var compBuf bytes.Buffer
	if sid != "" || cwd != "" {
		_, _ = emitCompactionRecovery(dir, sid, cwd, "SessionStart", hookToolPlain, &compBuf)
	}
	recoveryText := strings.TrimSpace(compBuf.String())

	res, err := collectOrient(dir, cwd, a.Project, limit, since, policy.ActivationMCP, recoveryText, deferredText)
	if err != nil {
		return "", 0, nil, nil, err
	}
	teamProjects := teamHitProjects(teamHits)
	if res.Body == "" {
		if len(teamHits) > 0 {
			return frameRecall(formatTeamHitsSection("Team knowledge:", teamHits)), len(teamHits), teamIDs, teamProjects, nil
		}
		if note := ignoredHiddenNoteFor("answer", res.Ignored); note != "" {
			return strings.TrimSpace(note), 0, nil, nil, nil
		}
		if note := policyHiddenNote(policy.ActivationMCP, res.Hidden); note != "" {
			return strings.TrimSpace(note), 0, nil, nil, nil
		}
		// Sessions with nothing to orient by are still sessions: saying none
		// worked here sent an agent away from history recall had.
		if res.SessionCount > 0 {
			return fmt.Sprintf("%s worked in %s, but no command or file repeats across them. Recall with project %q reads what they said.", pluralSessions(res.SessionCount), res.Where, res.Where), 0, nil, nil, nil
		}
		if since > 0 {
			return orientEmptyWindow(res.Where), 0, nil, nil, nil
		}
		return fmt.Sprintf("No past session on this machine worked in %s.", res.Where) + emptyStoreNote(dir), 0, nil, nil, nil
	}
	if len(teamHits) > 0 {
		body := res.Body + "\n\n" + formatTeamHitsSection("Team knowledge:", teamHits)
		return frameRecall(body), res.Count + len(teamHits), teamIDs, teamProjects, nil
	}
	return frameRecall(res.Body), res.Count, nil, nil, nil
}

func renderOrientBody(where, recoveryText, deferredText string, cmds []howEntry, files []orientFile, limit int, coupled, fixes, corrections []string, friction []orientItem) (string, int) {
	var b strings.Builder
	if recoveryText != "" {
		b.WriteString(recoveryText + "\n\n")
	}
	if deferredText != "" {
		b.WriteString(deferredText + "\n\n")
	}
	fmt.Fprintf(&b, "how work has been done in %s, from past sessions here\n", where)
	if len(cmds) > 0 {
		fmt.Fprintln(&b, "commands, by how many sessions ran them:")
		for i, e := range cmds {
			if i >= limit {
				break
			}
			fmt.Fprintf(&b, "- %s · %s", orientCommand(e.Command), pluralSessions(len(e.Sessions)))
			if e.Failures > 0 {
				fmt.Fprintf(&b, " · failed in %d", e.Failures)
			}
			if !e.Last.IsZero() {
				fmt.Fprintf(&b, " · last %s", e.Last.In(time.Local).Format("Jan 2"))
			}
			fmt.Fprintln(&b)
		}
	}
	if len(files) > 0 {
		fmt.Fprintln(&b, "files those sessions opened or edited:")
		for i, f := range files {
			if i >= orientFilesShown {
				break
			}
			fmt.Fprintf(&b, "- %s · %s\n", f.Path, pluralSessions(f.Sessions))
		}
	}
	if len(coupled) > 0 {
		fmt.Fprintln(&b, "coupled files (usually edited together):")
		for _, pair := range coupled {
			fmt.Fprintf(&b, "- %s\n", pair)
		}
	}
	if len(friction) > 0 {
		fmt.Fprintln(&b, "recurring errors here:")
		for _, wall := range friction {
			fmt.Fprintf(&b, "- %s · %s · session %s\n", wall.Text, pluralSessions(wall.Sessions), search.SafeLine(wall.SessionID))
		}
	}
	if len(fixes) > 0 {
		fmt.Fprintln(&b, "known traps and verified fixes here:")
		for i, fx := range fixes {
			if i >= orientCommandsShown {
				break
			}
			fmt.Fprintf(&b, "- %s\n", fx)
		}
	}
	if len(corrections) > 0 {
		fmt.Fprintln(&b, "recent user corrections here (do not repeat):")
		for i, c := range corrections {
			if i >= 3 {
				break
			}
			fmt.Fprintf(&b, "- %s\n", c)
		}
	}
	if len(friction) > 0 || len(fixes) >= 2 || len(corrections) >= 2 {
		fmt.Fprintln(&b, "Rule candidates: recurring traps or corrections here — run `deja rules candidates` to promote to AGENTS.md / CODING_STANDARDS.md or a regression test.")
	}
	if len(cmds) > 0 || len(files) > 0 {
		fmt.Fprint(&b, "This is what was done here before, not a rule — check a command still fits before running it.")
	}
	return strings.TrimSpace(b.String()), len(cmds) + len(files) + len(coupled) + len(fixes) + len(corrections) + len(friction)
}

func orientClientAllowsCWD(pol policy.Policy, cwd string) bool {
	client := activeClientForPolicy()
	for _, cand := range digest.ProjectNameCandidates(cwd) {
		if pol.AllowsClientProject(client, cand) || pol.AllowsClientProject(client, model.RepoOriginPrefix+cand) {
			return true
		}
	}
	return false
}

func orientClientAllowsSession(dir string, pol policy.Policy, sid string) bool {
	if pol.AllowsClientProject(activeClientForPolicy(), "*") {
		return true
	}
	s, ok, _ := index.FindByID(dir, sid)
	if !ok {
		s, ok, _ = index.FindByPrefix(dir, sid)
	}
	if !ok || sources.HarnessExcluded(s.Harness) || pol.Ignored(s.Path, s.Project) {
		return false
	}
	return policyAllowsProject(pol, policy.ActivationMCP, s.Project)
}

const orientRecentCommandWindow = 30 * 24 * time.Hour

func orientRecentCommand(last, newest time.Time) bool {
	if newest.IsZero() || last.IsZero() {
		return true
	}
	return newest.Sub(last) <= orientRecentCommandWindow
}

func filterAndSortOrientCmds(cmds []howEntry) []howEntry {
	mergedByBody := make(map[string]*howEntry, len(cmds))
	order := make([]string, 0, len(cmds))
	for _, e := range cmds {
		body := orientCommandBody(e.Command)
		if body == "" || orientEphemeralCommand(body) {
			continue
		}
		cur := mergedByBody[body]
		if cur == nil {
			sessions := make(map[string]bool, len(e.Sessions))
			for s := range e.Sessions {
				sessions[s] = true
			}
			cp := e
			cp.Command = body
			cp.Sessions = sessions
			mergedByBody[body] = &cp
			order = append(order, body)
			continue
		}
		cur.Runs += e.Runs
		cur.Outcomes += e.Outcomes
		cur.Failures += e.Failures
		if e.Failures > 0 {
			if e.MixedExit || (cur.ExitCode != 0 && cur.ExitCode != e.ExitCode) {
				cur.MixedExit = true
			}
			if cur.ExitCode == 0 {
				cur.ExitCode = e.ExitCode
			}
		}
		for s := range e.Sessions {
			cur.Sessions[s] = true
		}
		if e.Last.After(cur.Last) {
			cur.Last = e.Last
		}
	}
	filteredCmds := cmds[:0]
	var newestLast time.Time
	for _, body := range order {
		e := *mergedByBody[body]
		if e.HighFailRate() {
			continue
		}
		filteredCmds = append(filteredCmds, e)
		if e.Last.After(newestLast) {
			newestLast = e.Last
		}
	}
	cmds = filteredCmds
	sort.SliceStable(cmds, func(i, j int) bool {
		ci, cj := orientCommandBody(cmds[i].Command), orientCommandBody(cmds[j].Command)
		si, sj := orientSuiteVerifyCommand(ci), orientSuiteVerifyCommand(cj)
		if si != sj {
			return si
		}
		vi, vj := index.VerifyCommand(ci), index.VerifyCommand(cj)
		if vi != vj {
			return vi
		}
		ii, ij := index.InspectionCommand(ci), index.InspectionCommand(cj)
		if ii != ij {
			return !ii
		}
		ri, rj := orientRecentCommand(cmds[i].Last, newestLast), orientRecentCommand(cmds[j].Last, newestLast)
		if ri != rj {
			return ri
		}
		if len(cmds[i].Sessions) != len(cmds[j].Sessions) {
			return len(cmds[i].Sessions) > len(cmds[j].Sessions)
		}
		return cmds[i].Last.After(cmds[j].Last)
	})
	seenCmd := map[string]bool{}
	dedupCmds := cmds[:0]
	for _, e := range cmds {
		clean := orientCommand(e.Command)
		if seenCmd[clean] {
			continue
		}
		seenCmd[clean] = true
		dedupCmds = append(dedupCmds, e)
	}
	return slices.Clone(dedupCmds)
}

// orientCommandBody strips prompt markers, leading directory changes, and
// trailing viewer pipes without truncating the command line.
func orientCommandBody(cmd string) string {
	return orient.CommandBody(cmd)
}

// orientCommand is the command without the way one machine reached it. Half
// these lines start "cd /Users/<name>/…; " because that is how an agent runs a
// command from somewhere else, and the prefix is both the longest part of the
// line and the part that means nothing to the reader.
func orientCommand(cmd string) string {
	return orient.Command(cmd)
}

// orientPath is the path as the reader's editor would name it: relative to the
// directory the question was asked from, when it is under it. Outside it the
// path is not this project's map at all — the top two entries on the machine
// this was written on were the user's own memory files, edited from every
// project — so the caller drops what comes back unchanged.
func orientPath(p, cwd string) string {
	return orientPathWith(p, cwd, orientMainRepoRoot, func() repoFileTree { return orientRepoTree(cwd) })
}

func orientPathWith(p, cwd string, mainRootFn func(string) string, loadTree func() repoFileTree) string {
	p = stripWorktreeSegment(p)
	if cwd == "" {
		return p
	}
	if rel, err := filepath.Rel(cwd, p); err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	if mainRoot := mainRootFn(cwd); mainRoot != "" {
		if rel, err := filepath.Rel(mainRoot, p); err == nil && !strings.HasPrefix(rel, "..") {
			return rel
		}
	}
	if rel := resolveForeignWorktreeSuffixWithTree(p, cwd, loadTree); rel != "" {
		return rel
	}
	return p
}

// pathOrienter normalizes session file paths relative to cwd within one call,
// lazily resolving the main repo root and repository file tree at most once.
type pathOrienter struct {
	cwd         string
	hasMainRoot bool
	mainRoot    string
	hasTree     bool
	tree        repoFileTree
	loadTree    func() repoFileTree
	memo        map[string]string
}

func newPathOrienter(cwd string, tree *repoFileTree, loadTree func() repoFileTree) *pathOrienter {
	o := &pathOrienter{
		cwd:      cwd,
		loadTree: loadTree,
		memo:     make(map[string]string, 64),
	}
	if tree != nil {
		o.hasTree = true
		o.tree = *tree
	}
	return o
}

func (o *pathOrienter) repoTree() repoFileTree {
	if o == nil {
		return repoFileTree{}
	}
	if !o.hasTree {
		if o.loadTree != nil {
			o.tree = o.loadTree()
		} else if o.cwd != "" {
			o.tree = orientRepoTree(o.cwd)
		}
		o.hasTree = true
	}
	return o.tree
}

func (o *pathOrienter) orient(p string) string {
	if o == nil {
		return p
	}
	if cached, ok := o.memo[p]; ok {
		return cached
	}
	rel := orientPathWith(p, o.cwd, func(string) string {
		if !o.hasMainRoot {
			o.mainRoot = orientMainRepoRoot(o.cwd)
			o.hasMainRoot = true
		}
		return o.mainRoot
	}, o.repoTree)
	o.memo[p] = rel
	return rel
}

func resolveForeignWorktreeSuffixWithTree(p, cwd string, loadTree func() repoFileTree) string {
	if cwd == "" || !filepath.IsAbs(p) {
		return ""
	}
	slash := filepath.ToSlash(p)
	low := strings.ToLower(slash)
	if !strings.HasPrefix(low, "/tmp/") && !strings.HasPrefix(low, "/private/tmp/") && !strings.Contains(low, "/worktrees/") {
		return ""
	}
	tree := loadTree()
	parts := strings.Split(strings.TrimPrefix(slash, "/"), "/")
	for i := 1; i < len(parts)-1; i++ {
		rel := strings.Join(parts[i:], "/")
		if !strings.Contains(rel, "/") {
			continue
		}
		if tree.rel[rel] {
			return filepath.FromSlash(rel)
		}
	}
	return ""
}

func stripWorktreeSegment(p string) string {
	if collapsed := sources.CollapseWorktreePath(p); collapsed != p {
		return filepath.FromSlash(filepath.ToSlash(collapsed))
	}
	slash := filepath.ToSlash(p)
	if before, rest, ok := strings.Cut(slash, "/.git/worktrees/"); ok {
		if _, after, ok := strings.Cut(rest, "/"); ok {
			return filepath.FromSlash(before + "/" + after)
		}
	}
	return p
}

type mainRootCacheEntry struct {
	root string
	at   time.Time
}

var orientMainRepoRootCache sync.Map

func orientMainRepoRoot(cwd string) string {
	if cwd == "" {
		return ""
	}
	if v, ok := orientMainRepoRootCache.Load(cwd); ok {
		if cached, ok := v.(mainRootCacheEntry); ok && time.Since(cached.at) < 2*time.Second {
			return cached.root
		}
	}
	root := ""
	gitPath := filepath.Join(cwd, ".git")
	if fi, err := os.Stat(gitPath); err == nil && !fi.IsDir() {
		if raw, err := os.ReadFile(gitPath); err == nil {
			line := strings.TrimSpace(string(raw))
			if after, ok := strings.CutPrefix(line, "gitdir:"); ok {
				gitDir := filepath.ToSlash(strings.TrimSpace(after))
				if idx := strings.Index(gitDir, "/.git/worktrees/"); idx > 0 {
					root = filepath.FromSlash(gitDir[:idx])
				}
			}
		}
	}
	orientMainRepoRootCache.Store(cwd, mainRootCacheEntry{root: root, at: time.Now()})
	return root
}

// orientFile is one path and how many sessions in the scope touched it.
type orientFile struct {
	Path     string
	Sessions int
	Last     time.Time
}

// orientSessionCount is how many sessions the trust policy shows in scope.
func orientSessionCount(dir string, projects []string) int {
	metas, err := index.AllMeta(dir)
	if err != nil {
		return 0
	}
	pol := policy.Load()
	n := 0
	for _, m := range metas {
		if howProjectMatches(m.Project, projects) && metaVisible(pol, policy.ActivationMCP, m) {
			n++
		}
	}
	return n
}

// orientFiles ranks what this project's sessions worked on, from the manifest
// rather than the record log. The manifest already keeps the few files each
// session worked on most (SessionMeta.Touched, #3605 put it there for the
// point-of-action hook), and it is read from a cache; walking the records for
// the same answer cost a full pass over a 125 MB log on a surface that fires at
// every session start.
func orientFiles(dir string, projects []string, cwd string) []orientFile {
	return orientFilesWithTree(dir, projects, cwd, false)
}

func orientFilesWithTree(dir string, projects []string, cwd string, useHookTree bool) []orientFile {
	metas, err := index.AllMeta(dir)
	if err != nil {
		return nil
	}
	return orientFilesForMetas(dir, projects, cwd, useHookTree, metas)
}

func orientFilesForMetas(dir string, projects []string, cwd string, useHookTree bool, metas []index.SessionMeta) []orientFile {
	pol := policy.Load()
	type acc struct {
		sessions int
		last     time.Time
	}
	byPath := map[string]*acc{}
	orienter := newPathOrienter(cwd, nil, func() repoFileTree {
		if useHookTree {
			return hookRepoTree(dir, cwd)
		}
		return orientRepoTreeTo(dir, cwd)
	})
	for _, m := range metas {
		if !howProjectMatches(m.Project, projects) {
			continue
		}
		if !metaVisible(pol, policy.ActivationMCP, m) {
			continue
		}
		seenInSession := map[string]bool{}
		for _, p := range m.Touched {
			p = strings.TrimSpace(p)
			if p == "" || isOrientEphemeralFile(p) {
				continue
			}
			named := orienter.orient(p)
			if len(named) > orientPathMax {
				continue
			}
			// A path the cwd could not shorten is outside this project.
			if cwd != "" && named == p && filepath.IsAbs(p) {
				continue
			}
			if seenInSession[named] {
				continue
			}
			seenInSession[named] = true
			a := byPath[named]
			if a == nil {
				a = &acc{}
				byPath[named] = a
			}
			a.sessions++
			if m.Updated.After(a.last) {
				a.last = m.Updated
			}
		}
	}
	tree := orienter.repoTree()
	checkDisk := orientMatchesAny(tree, byPath)
	out := make([]orientFile, 0, len(byPath))
	for named, a := range byPath {
		// One session opening a file says nothing about the project; the point
		// of the list is where work keeps landing.
		if a.sessions < 2 {
			continue
		}
		if checkDisk && !tree.exists(named) {
			continue
		}
		out = append(out, orientFile{Path: named, Sessions: a.sessions, Last: a.last})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Sessions != out[j].Sessions {
			return out[i].Sessions > out[j].Sessions
		}
		if !out[i].Last.Equal(out[j].Last) {
			return out[i].Last.After(out[j].Last)
		}
		return out[i].Path < out[j].Path
	})
	return out
}

// orientDigestBlock is the same map, shortened for the session-start digest.
// The mode is only reached when a model decides to call it, and measured over
// six runs on a 325-file repository it decided to five times out of six — it
// reached for recall with the task's own words instead, which answers what was
// said and not where the work is. The map is cheap enough to arrive unasked:
// three commands and four files, against the five to ten file reads that open
// a session in a repository the agent has not seen.
//
// Empty when the project has nothing recurring, because a map of one session's
// keystrokes is noise sitting in every prompt of every session after it.
func orientDigestBlock(dir, cwd string, projects []string, activation string, excludeIDs ...string) string { //nolint:unparam // forwarded to orientRecurringCommands
	pol := policy.Load()
	if cwd == "" || (!filepath.IsAbs(cwd) && howProjectMatches(cwd, howScope(howCwd(), "", false))) {
		// The hook is handed the project by the harness and not always the
		// directory; without one every path stays absolute and the list fills
		// with files from outside the project.
		cwd = howCwd()
	}
	if cwd != "" && !orientClientAllowsCWD(pol, cwd) {
		cwd = ""
	}
	recurring := orientRecurringCommands(dir, projects, activation)
	files := orientFiles(dir, projects, cwd)
	if len(recurring) == 0 && len(files) == 0 {
		return ""
	}
	coupled := orientCoChangePairs(dir, projects, cwd, files, activation)
	fixes := orientProjectFixes(dir, projects, cwd, activation, excludeIDs...)
	corrections := orientProjectCorrections(dir, projects, activation, excludeIDs...)
	var b strings.Builder
	b.WriteString("What work looks like in this project, from its past sessions:\n")
	for i, c := range recurring {
		if i >= orientDigestCommands {
			break
		}
		fmt.Fprintf(&b, "- %s · %s\n", orientCommand(c.Text), pluralSessions(c.Sessions))
	}
	if len(files) > 0 {
		var shown []string
		for i, f := range files {
			if i >= orientDigestFiles {
				break
			}
			shown = append(shown, f.Path)
		}
		fmt.Fprintf(&b, "- the files its sessions keep opening: %s\n", strings.Join(shown, ", "))
	}
	if len(coupled) > 0 {
		var shown []string
		for i, pair := range coupled {
			if i >= orientDigestCoupled {
				break
			}
			shown = append(shown, pair)
		}
		fmt.Fprintf(&b, "- coupled files (usually edited together): %s\n", strings.Join(shown, "; "))
	}
	for i, fx := range fixes {
		if i >= orientDigestFixes {
			break
		}
		fmt.Fprintf(&b, "- known trap here: %s\n", fx)
	}
	for _, fr := range orientProjectOpenFriction(dir, projects, fixes, activation, excludeIDs...) {
		fmt.Fprintf(&b, "- recurring open friction here: %s\n", fr)
	}
	for i, corr := range corrections {
		if i >= 2 {
			break
		}
		fmt.Fprintf(&b, "- user correction here: %s\n", corr)
	}
	if nudge := orientRulePromotionNudge(dir, cwd, projects); nudge != "" {
		fmt.Fprintf(&b, "- %s\n", nudge)
	}
	b.WriteString("Check a command still fits before running it.\n")
	return b.String()
}

// orientCommandUse is one recurring command and how many of this project's
// sessions ran it.
type orientCommandUse struct {
	Text        string
	Sessions    int
	Last        time.Time
	SuiteVerify bool
	Verify      bool
	Inspect     bool
}

// orientRecurringCommands reads the table the build already writes, not the
// record log. `deja how` scans the log because it answers a question someone
// typed and can spend the seconds; this block goes out at session start, where
// the rule is that the hook stays in milliseconds.
//
// Two sessions is what makes a command this project's practice rather than one
// session's typing — the same bar the table itself applies before keeping a
// command at all.
func orientRecurringCommands(dir string, projects []string, activation string) []orientCommandUse {
	pol := policy.Load()
	type orientCmdAcc struct {
		text     string
		sessions int
		outcomes int
		failures int
		last     time.Time
	}
	merged := map[string]*orientCmdAcc{}
	for _, cu := range index.ReadCommandsShared(dir) {
		n := 0
		outcomes := 0
		failures := 0
		var last time.Time
		for proj, use := range cu.ByProject {
			if !howProjectMatches(proj, projects) || !policyAllowsProject(pol, activation, proj) {
				continue
			}
			n += use.Sessions
			outcomes += use.Outcomes
			failures += use.Failures
			if use.Last.After(last) {
				last = use.Last
			}
		}
		if n == 0 {
			continue
		}
		body := orientCommandBody(cu.Command)
		if body == "" || orientEphemeralCommand(body) {
			continue
		}
		acc := merged[body]
		if acc == nil {
			acc = &orientCmdAcc{text: body}
			merged[body] = acc
		}
		acc.sessions += n
		acc.outcomes += outcomes
		acc.failures += failures
		if last.After(acc.last) {
			acc.last = last
		}
	}
	out := make([]orientCommandUse, 0, len(merged))
	for body, acc := range merged {
		if acc.sessions < 2 || index.HighFailRate(acc.outcomes, acc.failures) {
			continue
		}
		out = append(out, orientCommandUse{
			Text:        acc.text,
			Sessions:    acc.sessions,
			Last:        acc.last,
			SuiteVerify: orientSuiteVerifyCommand(body),
			Verify:      index.VerifyCommand(body),
			Inspect:     index.InspectionCommand(body),
		})
	}
	var newestLast time.Time
	for _, c := range out {
		if c.Last.After(newestLast) {
			newestLast = c.Last
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SuiteVerify != out[j].SuiteVerify {
			return out[i].SuiteVerify
		}
		if out[i].Verify != out[j].Verify {
			return out[i].Verify
		}
		if out[i].Inspect != out[j].Inspect {
			return !out[i].Inspect
		}
		ri, rj := orientRecentCommand(out[i].Last, newestLast), orientRecentCommand(out[j].Last, newestLast)
		if ri != rj {
			return ri
		}
		if out[i].Sessions != out[j].Sessions {
			return out[i].Sessions > out[j].Sessions
		}
		if !out[i].Last.Equal(out[j].Last) {
			return out[i].Last.After(out[j].Last)
		}
		return out[i].Text < out[j].Text
	})
	seenClean := map[string]bool{}
	dedup := out[:0]
	for _, c := range out {
		clean := orientCommand(c.Text)
		if seenClean[clean] {
			continue
		}
		seenClean[clean] = true
		dedup = append(dedup, c)
	}
	return dedup
}

// orientCoChangePairs finds high-confidence file pairs in this project that
// sessions almost always edited together (>= 3 focused sessions and >= 2/3
// co-change ratio), seeding from top hot files in the manifest cache.
func orientCoChangePairs(dir string, projects []string, cwd string, files []orientFile, activation string) []string {
	metas, err := index.AllMeta(dir)
	if err != nil {
		return nil
	}
	return orientPairsForMetas(dir, projects, cwd, files, activation, metas)
}

func orientPairsForMetas(dir string, projects []string, cwd string, files []orientFile, activation string, metas []index.SessionMeta) []string {
	pol := policy.Load()
	if cwd == "" {
		cwd = howCwd()
	}
	if cwd != "" && !orientClientAllowsCWD(pol, cwd) {
		cwd = ""
	}
	if len(projects) > 0 && !howProjectMatches(projects[0], howScope(cwd, "", false)) && orientMainRepoRoot(cwd) == "" {
		cwd = ""
	}
	var tree repoFileTree
	if activation == policy.ActivationAuto {
		tree = hookRepoTree(dir, cwd)
	} else {
		tree = orientRepoTree(cwd)
	}
	orienter := newPathOrienter(cwd, &tree, nil)
	var inScope []index.SessionMeta
	hasOnDisk := false
	for _, m := range metas {
		if howProjectMatches(m.Project, projects) && metaVisible(pol, activation, m) {
			inScope = append(inScope, m)
			if !hasOnDisk && len(tree.base) > 0 {
				for _, t := range m.Touched {
					if tree.exists(orienter.orient(t)) {
						hasOnDisk = true
						break
					}
				}
			}
		}
	}
	if len(inScope) < toolHookMinCoChangeSessions {
		return nil
	}
	if hasOnDisk {
		filteredScope := make([]index.SessionMeta, 0, len(inScope))
		for _, m := range inScope {
			var kept []string
			for _, t := range m.Touched {
				named := orienter.orient(t)
				if !isOrientEphemeralFile(t) && tree.exists(named) {
					kept = append(kept, t)
				}
			}
			m.Touched = kept
			filteredScope = append(filteredScope, m)
		}
		inScope = filteredScope
	}
	var candidates []string
	seenTarget := map[string]bool{}
	addCandidate := func(p string) {
		if isOrientEphemeralFile(p) {
			return
		}
		b := strings.ToLower(baseName(p))
		if b == "" || seenTarget[b] {
			return
		}
		seenTarget[b] = true
		candidates = append(candidates, p)
	}
	for i, f := range files {
		if i >= 32 {
			break
		}
		addCandidate(f.Path)
	}
	if len(candidates) == 0 {
		for _, m := range inScope {
			for _, t := range m.Touched {
				if !isScratch(t) && !isOrientEphemeralFile(t) {
					addCandidate(t)
				}
			}
		}
	}
	seenPair := map[string]bool{}
	var out []string
	for _, target := range candidates {
		targetBase := strings.ToLower(baseName(target))
		var touching []index.SessionMeta
		for _, m := range inScope {
			for _, t := range m.Touched {
				if strings.EqualFold(baseName(t), targetBase) {
					touching = append(touching, m)
					break
				}
			}
		}
		companion, both, focused := coChangeCompanionWithOrienter(cwd, target, touching, orienter)
		if companion == "" {
			continue
		}
		a, b := targetBase, strings.ToLower(companion)
		if a > b {
			a, b = b, a
		}
		pairKey := a + "\x00" + b
		if seenPair[pairKey] {
			continue
		}
		seenPair[pairKey] = true
		out = append(out, fmt.Sprintf("%s ↔ %s (%d of %d sessions)",
			search.SafePath(baseName(target)), companion, both, focused))
		if len(out) >= orientCommandsShown {
			break
		}
	}
	return out
}

// orientProjectFixes returns confirmed (non-candidate) error->fix pairs mined
// from past sessions in this project, newest first.
func orientProjectFixes(dir string, projects []string, cwd, activation string, excludeIDs ...string) []string {
	return orientFixes(dir, projects, cwd, activation, nil, excludeIDs...)
}

func orientFixes(dir string, projects []string, cwd, activation string, history *orientHistory, excludeIDs ...string) []string {
	pol := policy.Load()
	var pairs []index.FixPair
	for _, p := range index.ReadFixes(dir) {
		if sessionKeyExcluded(p.Key, excludeIDs) {
			continue
		}
		if history != nil {
			session := history.Sessions[p.Key]
			p.When = orientEventTime(p.When, session.Updated)
			if session.ID == "" || p.When.Before(history.Cutoff) {
				continue
			}
		}
		if p.Candidate {
			continue
		}
		proj := strings.TrimSpace(p.Project)
		if proj == "" || !howProjectMatches(proj, projects) || !policyAllowsProject(pol, activation, proj) {
			continue
		}
		pairs = append(pairs, p)
	}
	if len(pairs) == 0 {
		return nil
	}
	sort.Slice(pairs, func(i, j int) bool {
		if !pairs[i].When.Equal(pairs[j].When) {
			return pairs[i].When.After(pairs[j].When)
		}
		return pairs[i].Error < pairs[j].Error
	})
	seen := map[string]bool{}
	orienter := newPathOrienter(cwd, nil, func() repoFileTree {
		if activation == policy.ActivationAuto {
			return hookRepoTree(dir, cwd)
		}
		return orientRepoTree(cwd)
	})
	var out []string
	for _, p := range pairs {
		if index.IsViewerFixPair(p) {
			continue
		}
		rawErr := strings.TrimSpace(search.SafeLine(p.Error))
		if orientSkipFixError(rawErr) || orientStatefulVCSCommand(p.Failed) {
			continue
		}
		errText := truncateToolLine(rawErr, 60)
		if errText == "" {
			continue
		}
		cmd, ok := withoutFailedExit(strings.TrimPrefix(strings.TrimSpace(search.SafeText(p.Command)), "$ "))
		edit := strings.TrimSpace(search.SafeLine(p.Edit))
		var remedy string
		switch {
		case ok && cmd != "":
			cleanCmd := orientCommand(cmd)
			if index.InspectionCommand(cleanCmd) || orientEphemeralCommand(cleanCmd) || orientDestructiveRemedy(cleanCmd) || !orientTestRemedyMatchesFail(rawErr, cleanCmd) {
				continue
			}
			remedy = "`" + cleanCmd + "`"
		case edit != "":
			if isScratch(edit) || isOrientEphemeralFile(edit) || strings.HasPrefix(strings.TrimSpace(rawErr), "--- FAIL:") {
				continue
			}
			relEdit := search.SafePath(orienter.orient(edit))
			if cwd != "" && filepath.IsAbs(relEdit) {
				continue
			}
			if orientTautologicalEdit(rawErr, relEdit) {
				continue
			}
			remedy = "edit " + relEdit
			if p.Symbol != "" {
				remedy += " (" + search.SafeLine(p.Symbol) + ")"
			}
			if p.Why != "" {
				remedy += " — " + truncateToolLine(search.SafeLine(p.Why), 100)
			}
		default:
			continue
		}
		if seen[errText] {
			continue
		}
		seen[errText] = true
		line := "`" + errText + "` → " + remedy
		out = append(out, line)
		if history != nil {
			history.Fixes = append(history.Fixes, orientItem{SessionID: history.Sessions[p.Key].ID, Text: line, When: p.When})
		}
	}
	return out
}

func orientProjectOpenFriction(dir string, projects, fixes []string, activation string, excludeIDs ...string) []string {
	if len(projects) == 0 {
		return nil
	}
	pol := policy.Load()
	walls := index.OpenFrictionWhere(dir, func(m index.SessionMeta) bool {
		return !sessionKeyExcluded(m.ID, excludeIDs) &&
			!sessionKeyExcluded(m.Key(), excludeIDs) &&
			howProjectMatches(m.Project, projects) &&
			metaVisible(pol, activation, m)
	})
	if len(walls) == 0 {
		return nil
	}
	var out []string
	for _, wall := range walls {
		raw := strings.TrimSpace(search.SafeLine(wall.Text))
		if raw == "" || orientSkipFixError(raw) {
			continue
		}
		key := strings.ToLower(truncateToolLine(raw, 60))
		covered := false
		for _, fx := range fixes {
			if strings.HasPrefix(strings.ToLower(fx), "`"+key) {
				covered = true
				break
			}
		}
		if covered {
			continue
		}
		out = append(out, "`"+truncateToolLine(raw, 80)+"` · "+pluralSessions(len(wall.Sessions)))
		if len(out) >= 2 {
			break
		}
	}
	return out
}

func orientProjectCorrections(dir string, projects []string, activation string, excludeIDs ...string) []string {
	if len(projects) == 0 {
		return nil
	}
	metas, err := index.AllMeta(dir)
	if err != nil || len(metas) == 0 {
		return nil
	}
	return orientCorrectionsForMetas(dir, projects, activation, metas, time.Time{}, excludeIDs...)
}

func orientCorrectionsForMetas(dir string, projects []string, activation string, metas []index.SessionMeta, cutoff time.Time, excludeIDs ...string) []string {
	if len(projects) == 0 {
		return nil
	}
	pol := policy.Load()
	var cands []index.SessionMeta
	for _, m := range metas {
		if sessionKeyExcluded(m.ID, excludeIDs) || sessionKeyExcluded(m.Key(), excludeIDs) {
			continue
		}
		if !howProjectMatches(m.Project, projects) || !metaVisible(pol, activation, m) {
			continue
		}
		if m.Harness == "deja" || m.IsSpawned() || sources.IsSubagentPath(m.Path) {
			continue
		}
		if throwawayPath(m.Path) || throwawayPath(m.Project) {
			continue
		}
		cands = append(cands, m)
	}
	sort.Slice(cands, func(i, j int) bool { return index.NewestFirstMeta(cands[i], cands[j]) })
	if len(cands) > 8 {
		cands = cands[:8]
	}
	ids := make([]index.Identity, len(cands))
	for i, m := range cands {
		ids[i] = index.Identity{Harness: m.Harness, ID: m.ID}
	}
	roles := map[string]bool{"user": true, index.RoleStubOthers: true}
	ss, err := index.FindManyByIdentityInRolesTail(dir, ids, roles, 1500)
	if err != nil || len(ss) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, s := range ss {
		for i := len(s.Messages) - 1; i >= 1; i-- {
			if s.Messages[i].Role != "user" || orientEventTime(s.Messages[i].Time, s.Updated).Before(cutoff) {
				continue
			}
			prevAgent := false
			for j := i - 1; j >= 0; j-- {
				if s.Messages[j].Role == "user" {
					break
				}
				if s.Messages[j].Role != "user" {
					prevAgent = true
					break
				}
			}
			if !prevAgent {
				continue
			}
			raw := strings.TrimSpace(s.Messages[i].Text)
			if !isOrientActionableCorrection(raw) {
				continue
			}
			line := search.SafeLine(squeezeTrim(raw, 140))
			key := strings.ToLower(line)
			if line == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, line)
			if len(out) >= 3 {
				return out
			}
		}
	}
	return out
}

func isOrientActionableCorrection(s string) bool {
	if s == "" || strings.HasPrefix(s, "!") || pseudoUserRe.MatchString(s) || !isStandingCorrection(s) {
		return false
	}
	if strings.Contains(s, "<SYSTEM_MESSAGE>") || strings.Contains(s, "<ADDITIONAL_METADATA>") ||
		strings.Contains(s, "<USER_REQUEST>") || strings.Contains(s, "not actually sent by the user") ||
		strings.ContainsRune(s, '?') {
		return false
	}
	return true
}

func orientSuiteVerifyCommand(cmd string) bool {
	if !index.VerifyCommand(cmd) {
		return false
	}
	low := " " + strings.ToLower(cmd) + " "
	return !strings.Contains(low, " -run ") && !strings.Contains(low, " -run=") && !strings.Contains(low, " -k ")
}

func orientEphemeralCommand(cmd string) bool {
	return orient.EphemeralCommand(cmd)
}

func isOrientEphemeralFile(p string) bool {
	slash := filepath.ToSlash(strings.TrimSpace(p))
	low := strings.ToLower(slash)
	base := strings.ToLower(baseName(slash))
	if strings.HasPrefix(base, "zz_") || strings.HasSuffix(base, "_tmp_test.go") || strings.HasSuffix(base, "_tmp.go") {
		return true
	}
	if sources.IsAgentScratchPath(slash) || containsDotProjectsOrJobs(low) {
		return true
	}
	for _, marker := range []string{
		"/private/tmp/", "/tmp/", "/var/folders/",
		"/.git/", "/.deja/", "/deja-vu-loop/",
	} {
		if strings.Contains(low, marker) {
			return true
		}
	}
	return false
}

func containsDotProjectsOrJobs(low string) bool {
	for _, sub := range []string{"/projects/", "/jobs/"} {
		start := 0
		for start < len(low) {
			rel := strings.Index(low[start:], sub)
			if rel < 0 {
				break
			}
			idx := start + rel
			start = idx + len(sub)
			prev := strings.LastIndexByte(low[:idx], '/')
			if prev >= 0 && idx-prev > 2 && low[prev+1] == '.' {
				seg := low[prev+1 : idx]
				if seg != ".." && !strings.ContainsAny(seg, " \t") {
					return true
				}
			}
		}
	}
	return false
}

// isSkippedScanDir reports whether a directory name is a dependency, build, or
// platform cache directory that should never be walked during repo scans.
func isSkippedScanDir(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch name {
	case "node_modules", "vendor", "dist", "build", "target",
		"Library", "Applications", "venv", "site-packages", "__pycache__", "Pods", "DerivedData":
		return true
	}
	return false
}

var staticRejectedScanRoots = sync.OnceValue(func() map[string]bool {
	out := make(map[string]bool, 20)
	for _, dir := range []string{"/Users", "/home", "/tmp", "/private", "/private/tmp", "/var", "/private/var", "/opt", "/Library", "/Applications", "/System"} {
		dClean := filepath.Clean(dir)
		out[dClean] = true
		if dEval, err := filepath.EvalSymlinks(dClean); err == nil {
			out[dEval] = true
		}
	}
	return out
})

// safeScanRoot returns the repository root for cwd, or a bounded non-repo
// directory when cwd is not a broad OS/user root (such as $HOME, /, or /tmp).
func safeScanRoot(cwd string) string {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" {
		return ""
	}
	clean := filepath.Clean(cwd)
	if clean == "." || clean == "" {
		return ""
	}
	if root := sources.RepoRoot(clean); root != "" {
		return root
	}
	if filepath.Dir(clean) == clean {
		return ""
	}
	staticRejected := staticRejectedScanRoots()
	if staticRejected[clean] {
		return ""
	}
	evalClean := clean
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		evalClean = resolved
	}
	if staticRejected[evalClean] {
		return ""
	}
	rejectExact := func(dir string) bool {
		if dir == "" {
			return false
		}
		dClean := filepath.Clean(dir)
		if clean == dClean || evalClean == dClean {
			return true
		}
		if dEval, err := filepath.EvalSymlinks(dClean); err == nil {
			if clean == dEval || evalClean == dEval {
				return true
			}
		}
		return false
	}
	home := sources.Home()
	if rejectExact(home) || rejectExact(os.TempDir()) {
		return ""
	}
	uh, _ := os.UserHomeDir()
	if uh != "" && uh != home && rejectExact(uh) {
		return ""
	}
	homes := []string{home}
	if uh != "" && uh != home {
		homes = append(homes, uh)
	}
	for _, h := range homes {
		if h == "" {
			continue
		}
		for _, sub := range []string{"Library", "Applications", "Movies", "Pictures", "Music"} {
			subDir := filepath.Join(h, sub)
			subClean := filepath.Clean(subDir)
			if rejectExact(subDir) ||
				strings.HasPrefix(clean, subClean+string(filepath.Separator)) ||
				strings.HasPrefix(evalClean, subClean+string(filepath.Separator)) {
				return ""
			}
		}
		for _, sub := range []string{"Downloads", "Desktop", "Documents"} {
			if rejectExact(filepath.Join(h, sub)) {
				return ""
			}
		}
	}
	return clean
}

func orientMatchesAny[V any](t repoFileTree, byPath map[string]V) bool {
	if len(t.base) == 0 {
		return false
	}
	for p := range byPath {
		if t.exists(p) {
			return true
		}
	}
	return false
}

func stripLeadingLogLineNumber(low string) string {
	i := 0
	for i < len(low) && i < 6 && low[i] >= '0' && low[i] <= '9' {
		i++
	}
	if i > 0 && i < len(low) && low[i] == ':' {
		return strings.TrimSpace(low[i+1:])
	}
	return low
}

func isTransientEnvFailureLine(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	if low == "" {
		return false
	}
	for _, pat := range []string{
		"fatal: unable to access",
		"unable to access",
		"could not resolve host",
		"failed to connect to",
		"operation timed out",
		"connection timed out",
		"connection reset by peer",
		"network is unreachable",
		"tls handshake timeout",
		"i/o timeout",
		"temporary failure in name resolution",
		"unable to lock",
		"cannot lock ref",
		".git/index.lock",
		"resource temporarily unavailable",
		"operation not permitted",
	} {
		if strings.Contains(low, pat) {
			return true
		}
	}
	if strings.Contains(low, "connection refused") &&
		!strings.Contains(low, "127.0.0.1") &&
		!strings.Contains(low, "localhost") &&
		!strings.Contains(low, "[::1]") &&
		!strings.Contains(low, "0.0.0.0") &&
		!strings.Contains(low, ".sock") {
		return true
	}
	return false
}

func orientSkipFixError(errLine string) bool {
	low := stripLeadingLogLineNumber(strings.ToLower(strings.TrimSpace(errLine)))
	if low == "" || strings.HasPrefix(low, "--- skip:") || strings.Contains(low, "[command timed out") ||
		strings.HasPrefix(low, "encountered error in step execution:") || strings.HasPrefix(low, "fatal: bad revision ") ||
		isTransientEnvFailureLine(low) {
		return true
	}
	if strings.HasPrefix(low, "grep ") || strings.HasPrefix(low, "rg ") || strings.HasPrefix(low, "git diff") ||
		strings.HasPrefix(low, "git status") || strings.HasPrefix(low, "ls ") || strings.HasPrefix(low, "which ") {
		return true
	}
	if strings.HasPrefix(low, "fail\t") && strings.HasSuffix(low, "[build failed]") {
		return true
	}
	if strings.HasPrefix(low, "fail ") && strings.HasSuffix(low, "[build failed]") {
		return true
	}
	for _, compileNoise := range []string{
		": undefined: ", "imported and not used", "declared and not used",
		"syntax error:", "too many errors",
		"failed to push some refs", "protected branch", "gh006:",
		"merge_head exists", "you have not concluded your merge",
		"cannot lock ref", ".git/index.lock", "another git process seems to be running",
		"merge conflict in ", "automatic merge failed",
		"would be overwritten by merge", "would be overwritten by checkout",
		"rebase in progress", "cherry-pick is now empty",
		"nothing to commit", "not a git repository",
		"unrelated histories", "non-fast-forward",
	} {
		if strings.Contains(low, compileNoise) {
			return true
		}
	}
	return false
}

func orientStatefulVCSCommand(cmd string) bool {
	trimmed := strings.TrimSpace(search.SafeText(cmd))
	if trimmed == "" {
		return false
	}
	trimmed = strings.TrimPrefix(trimmed, "$ ")
	low := " " + strings.ToLower(trimmed) + " "
	for _, vcs := range []string{
		" git commit ", " git merge ", " git rebase ", " git cherry-pick ",
		" git am ", " git tag ", " git branch ", " git worktree ",
		" git pull ", " git push ", " git reset ", " git checkout ",
		" git clean ", " git stash ", " git switch ", " git restore ",
		"index.lock",
	} {
		if strings.Contains(low, vcs) {
			return true
		}
	}
	return false
}

func orientDestructiveRemedy(cmd string) bool {
	low := " " + strings.ToLower(cmd) + " "
	for _, bad := range []string{
		" git reset ", " git checkout ", " git clean ", " git stash ",
		" git push ", " git commit ", " git merge ", " git rebase ",
		" git cherry-pick ", " git am ", " git tag ", " git branch ",
		" git worktree ", " git pull ", "index.lock",
		" rm -rf ", " rm -f ",
		" npm view ", " gh pr ", " gh issue ",
		" --abort ",
	} {
		if strings.Contains(low, bad) {
			return true
		}
	}
	return false
}

func orientTestRemedyMatchesFail(errLine, cmd string) bool {
	if !strings.HasPrefix(strings.TrimSpace(errLine), "--- FAIL:") {
		return true
	}
	if index.VerifyCommand(cmd) {
		return false
	}
	lowCmd := strings.ToLower(strings.TrimSpace(cmd))
	for _, runner := range []string{"go test", "pytest", "cargo test", "npm test", "vitest"} {
		if strings.Contains(lowCmd, runner) {
			return false
		}
	}
	return true
}

func orientTautologicalEdit(errLine, relEdit string) bool {
	if relEdit == "" {
		return false
	}
	lowErr := strings.ToLower(filepath.ToSlash(errLine))
	lowEdit := strings.ToLower(filepath.ToSlash(relEdit))
	base := filepath.Base(lowEdit)
	return strings.HasPrefix(lowErr, lowEdit+":") || (len(base) >= 5 && strings.Contains(lowErr, base+":"))
}

// projectXRayLine summarizes what deja already knows about the current
// working repository during `deja install`, or "" when the directory has no
// indexed project practice yet.
func projectXRayLine(dir, cwd string) string {
	if !index.HasManifest(dir) {
		return ""
	}
	if cwd == "" {
		cwd = howCwd()
	}
	scope := howScope(cwd, "", false)
	if len(scope) == 0 {
		return ""
	}
	sessions := orientSessionCount(dir, scope)
	if sessions < 2 {
		return ""
	}
	where := howScopeName(scope)
	if where == "" {
		return ""
	}
	recurring := orientRecurringCommands(dir, scope, policy.ActivationSearch)
	files := orientFiles(dir, scope, cwd)
	coupled := orientCoChangePairs(dir, scope, cwd, files, policy.ActivationSearch)
	fixes := orientProjectFixes(dir, scope, cwd, policy.ActivationSearch)
	if len(recurring) == 0 && len(files) == 0 && len(coupled) == 0 && len(fixes) == 0 {
		return ""
	}
	parts := []string{pluralSessions(sessions)}
	if len(recurring) > 0 {
		parts = append(parts, "check: `"+orientCommand(recurring[0].Text)+"`")
	}
	if len(files) > 0 {
		var hot []string
		for i, f := range files {
			if i >= 2 {
				break
			}
			hot = append(hot, f.Path)
		}
		parts = append(parts, "hot: "+strings.Join(hot, ", "))
	}
	if len(coupled) > 0 {
		parts = append(parts, "coupled: "+coupled[0])
	}
	if len(fixes) > 0 {
		noun := "error→fix pairs"
		if len(fixes) == 1 {
			noun = "error→fix pair"
		}
		parts = append(parts, fmt.Sprintf("%d %s ready", len(fixes), noun))
	}
	return fmt.Sprintf("this repo (%s): %s", search.SafeLine(where), strings.Join(parts, " · "))
}
