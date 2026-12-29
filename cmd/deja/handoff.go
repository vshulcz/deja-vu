package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/cliarg"
	"github.com/vshulcz/deja-vu/internal/digest"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/jsonout"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/redact"
	"github.com/vshulcz/deja-vu/internal/search"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/usage"
)

const handoffBudget = 6 * 1024

// handoffArgs holds parsed flags and target selector for `deja handoff`.
type handoffArgs struct {
	target    string
	project   string
	harness   string
	prefix    string
	readScope string
	doExec    bool
	jsonOut   bool
}

func parseHandoffArgs(dir string, args []string) (handoffArgs, error) {
	o := handoffArgs{readScope: query.ScopeAll}
	args = splitKnownValueFlags(args, "--to", "--project", "--harness", "--scope")
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--to":
			// Empty as well as absent: an empty value fell through the
			// `target != ""` gate below and printed the paste-only handoff, so
			// a scripted `--to "$AGENT"` with the variable unset read like a
			// handoff to an agent (#1647).
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				// Named targets, like the refusal below: the reader who typed
				// an empty --to needs the same list as the one who typed a
				// wrong name.
				return o, fmt.Errorf("handoff: --to needs an agent name: %s", strings.Join(handoffTargets(), ", "))
			}
			o.target = args[i+1]
			i++
		case "--project":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return o, errors.New("handoff: --project needs a project name")
			}
			o.project = args[i+1]
			i++
		case "--harness":
			if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
				return o, errors.New("handoff: --harness needs a source name")
			}
			o.harness = args[i+1]
			if err := checkHarness(&o.harness); err != nil {
				return o, err
			}
			i++
		case "--scope":
			if i+1 >= len(args) {
				return o, errors.New("handoff: --scope needs a value (all, personal, or team)")
			}
			parsed, serr := parseReadScope(args[i+1])
			if serr != nil {
				return o, fmt.Errorf("handoff: %w", serr)
			}
			o.readScope = parsed
			i++
		case "--exec":
			o.doExec = true
		case "--json":
			o.jsonOut = true
		default:
			if strings.HasPrefix(args[i], "-") {
				return o, unknownFlag("handoff", args[i], handoffFlags)
			}
			sel, serr := cliarg.ParseSelector(args[i])
			if serr != nil {
				return o, idPrefixNeeded(dir, "handoff: empty session id prefix",
					"handoff: empty session id prefix (see `deja last`, or omit the argument to hand off the latest session)")
			}
			// The last one used to win, so a stray word replaced the id and
			// the refusal named it as the session that was missing (#2251).
			if o.prefix != "" {
				return o, fmt.Errorf("handoff takes one id-prefix — got %q and %q", o.prefix, args[i])
			}
			o.prefix = sel.Clean
		}
	}
	return o, nil
}

func runHandoffJSON(dir string, o handoffArgs, stdout io.Writer) error {
	if o.prefix != "" {
		return errors.New("handoff --json derives the active project stop point and takes no session id")
	}
	if o.target != "" {
		return errors.New("handoff --json cannot be combined with --to")
	}
	if o.doExec {
		return errors.New("handoff --json cannot be combined with --exec")
	}
	var teamHits []index.TeamHit
	if o.readScope != query.ScopePersonal {
		var tErr error
		teamHits, _, tErr = queryTeamHandoffHits(dir, o.readScope, o.project, howCwd(), 5)
		if tErr != nil {
			return tErr
		}
	}
	encodeTeamOnly := func() error {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(wipJSON{
			SchemaVersion: jsonout.Version,
			TeamCards:     teamHits,
		})
	}
	if o.readScope == query.ScopeTeam {
		return encodeTeamOnly()
	}
	if err := ensureForCLIRead(dir); err != nil {
		if len(teamHits) > 0 {
			return encodeTeamOnly()
		}
		return ensureError(dir, err)
	}
	res, err := wipSessionFor(dir, o.project, o.harness)
	if err != nil {
		if len(teamHits) > 0 {
			return encodeTeamOnly()
		}
		return err
	}
	var projectOut string
	if res.Found && res.Session.ID != "" {
		projectOut = search.SafeLine(query.DisplayProject(res.Session.Project, res.Session.From))
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(wipJSON{
		SchemaVersion: jsonout.Version,
		Session:       search.SafeLine(res.Session.ID),
		Harness:       res.Session.Harness,
		Project:       projectOut,
		Asked:         search.SafeText(res.Resume.Asked),
		Decision:      search.SafeText(res.Resume.Decision),
		Files:         safePaths(res.Resume.Files),
		Command:       search.SafeCommand(index.BareCommand(res.Resume.Command)),
		Failed:        res.Resume.Failed,
		Lines:         search.SafeStrings(res.Resume.Lines()),
		Checkpoint:    res.Checkpoint,
		TeamCards:     teamHits,
	})
}

// runHandoff packages the live context of a session — the problem, what was
// concluded, where it stopped — and continues it in a different agent.
// Default output is the digest itself so it composes into any CLI:
//
//	codex "$(deja handoff --to codex)"
//
// --exec launches the target agent directly with the digest as its first
// prompt. The source is the newest session for the current project unless an
// id-prefix picks one explicitly.
func runHandoff(dir string, args []string, stdout io.Writer) error {
	o, err := parseHandoffArgs(dir, args)
	if err != nil {
		return err
	}
	target, project, harness, prefix, readScope, doExec := o.target, o.project, o.harness, o.prefix, o.readScope, o.doExec
	if o.jsonOut {
		return runHandoffJSON(dir, o, stdout)
	}
	if canon, ok := handoffAlias[target]; ok {
		target = canon
	}
	pasteOnly := target == "" || handoffPasteOnly[target]
	if !pasteOnly {
		if _, ok := handoffCommand(target, ""); !ok {
			return fmt.Errorf("don't know how to hand off to %q; targets: %s (or omit --to and paste the digest anywhere)", target, strings.Join(handoffTargets(), ", "))
		}
	}
	if pasteOnly && doExec {
		if target == "" {
			return fmt.Errorf("handoff --exec needs --to <agent>: %s", strings.Join(handoffTargets(), ", "))
		}
		return fmt.Errorf("%s has no CLI prompt entry — run `deja handoff --to %s` and paste the digest into a new chat", target, target)
	}
	if strings.HasPrefix(strings.ToLower(prefix), "team:") {
		if readScope == query.ScopePersonal {
			return errors.New("handoff: team card selector cannot be combined with --scope personal")
		}
		if doExec {
			return errors.New("handoff: team card selector cannot be combined with --exec; paste the output instead")
		}
		rec, ok, tErr := lookupTeamCardContext(dir, prefix, howCwd())
		if tErr != nil {
			return tErr
		}
		if !ok || rec == nil {
			return fmt.Errorf("handoff: no team card matches %q", prefix)
		}
		block := teamCardContextBlock(rec)
		usage.RecordServedFromInto(dir, usage.KindHandoff, block, "", 1, int64(len(block)), []string{"team:" + rec.ID}, teamProjectSlice(rec.ProjectKey), "")
		printSanitized(stdout, block)
		return nil
	}
	var teamHits []index.TeamHit
	var teamIDs []string
	if readScope != query.ScopePersonal {
		var tErr error
		teamHits, teamIDs, tErr = queryTeamHandoffHits(dir, readScope, project, howCwd(), 5)
		if tErr != nil {
			return tErr
		}
	}
	if readScope == query.ScopeTeam {
		if doExec {
			return errors.New("handoff: --scope team cannot be combined with --exec; omit --exec or use --scope all")
		}
		if len(teamHits) == 0 {
			return errors.New("handoff: no verified team handoff cards for this project")
		}
		out := formatTeamHitsSection("Team handoffs:", teamHits)
		usage.RecordServedFromInto(dir, usage.KindHandoff, out, "", len(teamHits), int64(len(out)), teamIDs, teamHitProjects(teamHits), "")
		printSanitized(stdout, out)
		return nil
	}
	s, err := handoffSourceFiltered(dir, prefix, project, harness)
	if err != nil {
		if prefix == "" && !doExec && len(teamHits) > 0 {
			out := formatTeamHitsSection("Team handoffs:", teamHits)
			usage.RecordServedFromInto(dir, usage.KindHandoff, out, "", len(teamHits), int64(len(out)), teamIDs, teamHitProjects(teamHits), "")
			printSanitized(stdout, out)
			return nil
		}
		return err
	}
	if err := denyPolicyHidden(prefix, s, os.Stderr); err != nil {
		return err
	}
	// The exclude list is a privacy control that only runs at ingest, so an
	// index built before the pattern still holds the session. share refuses it
	// for that reason (#1307) and promote followed (#2278); handing the same
	// session to another agent is the same move with a longer extract (#2280).
	if sources.ExcludedProject(s.Project) {
		return fmt.Errorf("%s is in a project your exclude list covers — `deja index --rebuild` drops it from the index, or remove the pattern to hand it off", prefix)
	}
	// Source receipt: the user must always see WHAT is being handed off —
	// wrong-project or stale handoffs should be obvious before they land.
	age := "unknown age"
	if !s.Updated.IsZero() {
		age = humanAge(time.Since(s.Updated))
	}
	fmt.Fprintf(os.Stderr, "deja: handing off %s · %s · %s · %s\n", s.Harness, s.Project, digest.Short(s.ID), age)
	if target == "openclaw" {
		if _, note := openclawTUI(); note != "" {
			fmt.Fprintf(os.Stderr, "deja: %s\n", note)
		}
	}
	if !s.Updated.IsZero() && time.Since(s.Updated) > 7*24*time.Hour && pickedOnScreen == nil {
		// The line above already says how old; saying it again here read as
		// two warnings. One picked on the screen was picked knowing its age.
		fmt.Fprintln(os.Stderr, "deja: older than a week — `deja last` lists newer sessions to hand off")
	}
	// The quoted half carries the same frame recall does: this text becomes
	// the next agent's first prompt, and nothing else said which half of it
	// was the session's (#2866).
	digest := digest.Handoff(s, handoffBudget)
	usage.RecordDigestPolicyFrom(dir, usage.KindHandoff, digest, "", 1, rawSize([]model.Session{s}), projectsOf(s), "")
	if len(teamHits) > 0 {
		teamSection := formatTeamHitsSection("Team handoffs:", teamHits)
		usage.RecordServedFromInto(dir, usage.KindHandoff, teamSection, "", len(teamHits), int64(len(teamSection)), teamIDs, teamHitProjects(teamHits), "")
		digest += "\n\n" + teamSection
	}
	if !doExec {
		printSanitized(stdout, digest)
		if pasteOnly {
			fmt.Fprint(os.Stderr, pasteOnlyFooter(o.sourceArgs()))
		} else {
			argv, _ := handoffCommand(target, "")
			head := make([]string, 0, len(argv))
			for _, a := range argv {
				if a != "" {
					head = append(head, a)
				}
			}
			fmt.Fprintf(os.Stderr, "\nhand it off:\n  %s \"$(deja handoff --to %s%s)\"\nor run it now: deja handoff --to %s%s --exec\n",
				strings.Join(head, " "), target, o.sourceArgs(), target, o.sourceArgs())
		}
		if tip := cliStarTip(dir, 15); tip != "" {
			fmt.Fprintln(os.Stderr, strings.TrimSpace(tip))
		}
		return nil
	}
	argv, _ := handoffArgv(target, digest)
	if _, err := exec.LookPath(argv[0]); err != nil {
		return fmt.Errorf("handoff: %s is not installed (looked for %q in PATH)", target, argv[0])
	}
	return execInteractive("", argv)
}

// handoffArgv is the command that opens the target with this digest as its
// first prompt. One seam, so the sanitising below cannot be wired past: the
// exec path used to build the argv from the raw digest a few lines from the
// printed path that sanitised it.
func handoffArgv(target, digest string) ([]string, bool) {
	return handoffCommand(target, handoffPrompt(digest))
}

// handoffPrompt is the digest as it leaves for another agent's command line.
//
// The printed handoff has always gone through printSanitized — secrets
// redacted, bidi and zero-width characters stripped — and --exec passed the
// digest raw, so one session left this machine clean when pasted and unclean
// when handed over directly. The two differ in how the text leaves, not in
// what it is.
//
// The leading-dash guard rides here too: a prompt can never start with "-"
// today, but a future digest change must not be able to turn the prompt into
// a flag for the target.
func handoffPrompt(digest string) string {
	redacted, _ := redact.Text(digest)
	out := stripBidiAndInvisible(redacted)
	if strings.HasPrefix(out, "-") {
		out = " " + out
	}
	return out
}

func humanAge(d time.Duration) string {
	switch {
	case d < 0:
		// A timestamp ahead of the clock. Transcripts carry whatever time the
		// machine that wrote them had, and a store synced from a machine whose
		// clock runs fast brings that here — measured as "-576000m old" on a
		// session dated a year ahead, since every negative duration fell into
		// the minutes branch. The receipt exists for the reader to sanity-check
		// what is being handed off, so it says what it knows rather than a
		// number that cannot be true.
		return "unknown age"
	case d < time.Hour:
		return fmt.Sprintf("%dm old", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh old", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd old", int(d.Hours()/24))
	}
}

// sourceArgs is the part of the command line that chose what is handed off, for
// the commands printed under the digest. Without the filters those commands
// picked the newest session of the current project, not the one just shown.
func (o handoffArgs) sourceArgs() string {
	var b strings.Builder
	if o.project != "" {
		b.WriteString(" --project " + pasteSafe(o.project))
	}
	if o.harness != "" {
		b.WriteString(" --harness " + pasteSafe(o.harness))
	}
	if o.readScope == query.ScopePersonal {
		b.WriteString(" --scope personal")
	}
	if o.prefix != "" {
		b.WriteString(" " + pasteSafe(o.prefix))
	}
	return b.String()
}

// handoffSourceFiltered resolves the handed-off session, narrowing prefix or
// latest-session lookup by optional --project and --harness filters.
func handoffSourceFiltered(dir, prefix, project, harness string) (model.Session, error) {
	if project == "" && harness == "" {
		return handoffSource(dir, prefix)
	}
	picked := pickedOnScreen != nil && prefix == pickedOnScreen.ID
	if !picked {
		if err := index.Ensure(dir, "", false, os.Stderr); err != nil {
			return model.Session{}, err
		}
	}
	explicitProject := project != ""
	var scope []string
	if explicitProject {
		resolved, rerr := resolveQueryScope(QueryScopeInput{
			CWD:        howCwd(),
			Project:    project,
			Harness:    harness,
			Activation: policy.ActivationSearch,
		})
		if rerr != nil {
			return model.Session{}, rerr
		}
		scope = resolved.Projects
	} else {
		scope = howScope(howCwd(), "", false)
	}
	if prefix != "" {
		s, ok, err := index.FindByPrefixIn(dir, prefix, harness)
		if !picked && harness == "" {
			noteAmbiguousPrefix(dir, prefix, "handing off")
		}
		if err != nil {
			return model.Session{}, err
		}
		if !ok {
			return model.Session{}, noSessionMatches(dir, prefix)
		}
		if explicitProject && !query.ProjectAnyMatches(s.Project, s.From, scope) {
			return model.Session{}, fmt.Errorf("handoff: session %s is in project %q, not %q", s.ID, s.Project, project)
		}
		return s, nil
	}
	pol := policy.Load()
	excluded := sources.ExcludedHarnesses()
	allowNotes := strings.EqualFold(harness, model.NotesHarness)
	var hiddenNewest time.Time
	if !allowNotes {
		res, werr := wipSessionFor(dir, project, harness)
		if werr != nil {
			return model.Session{}, werr
		}
		hiddenNewest = res.HiddenNewest
		if res.Found {
			if res.HiddenNewest.After(res.Session.Updated) {
				fmt.Fprintf(os.Stderr, "deja: newer work in this project is withheld by the trust policy (%s: %s) — this is the newest session it allows\n",
					policy.ActivationSearch, pol.Describe(policy.ActivationSearch))
			}
			return res.Session, nil
		}
	}
	metas, err := index.AllMetaShared(dir)
	if err != nil {
		return model.Session{}, err
	}
	var newest index.SessionMeta
	hidden := 0
	for _, m := range metas {
		if !allowNotes && !isHandoverMeta(m) {
			continue
		}
		if harness != "" && !strings.EqualFold(m.Harness, harness) {
			continue
		}
		inScope := handoffMatchesScope(m.Project, scope, false)
		if explicitProject {
			inScope = query.ProjectAnyMatches(m.Project, m.From, scope)
		}
		if !inScope {
			continue
		}
		if sources.ExcludedProject(m.Project) || sources.HarnessExcludedIn(excluded, m.Harness) || pol.Ignored(m.Path, m.Project) {
			continue
		}
		if !policyAllowsProject(pol, policy.ActivationSearch, m.Project) {
			hidden++
			if m.Updated.After(hiddenNewest) {
				hiddenNewest = m.Updated
			}
			continue
		}
		if newest.ID == "" || m.Updated.After(newest.Updated) || (m.Updated.Equal(newest.Updated) && m.ID > newest.ID) {
			newest = m
		}
	}
	if newest.ID != "" {
		if s, ok, ferr := index.FindByIdentity(dir, newest.Harness, newest.ID); ferr == nil && ok {
			if hiddenNewest.After(newest.Updated) {
				fmt.Fprintf(os.Stderr, "deja: newer work in this project is withheld by the trust policy (%s: %s) — this is the newest session it allows\n",
					policy.ActivationSearch, pol.Describe(policy.ActivationSearch))
			}
			return s, nil
		}
	}
	if hidden > 0 {
		return model.Session{}, errors.New(strings.TrimPrefix(policyHiddenNote(policy.ActivationSearch, hidden), "deja: "))
	}
	if explicitProject && harness != "" {
		return model.Session{}, fmt.Errorf("no %s session indexed for project %q — run `deja last --harness %s` to pick by id", harness, project, harness)
	}
	if explicitProject {
		return model.Session{}, fmt.Errorf("no session indexed for project %q — run `deja last` to pick by id", project)
	}
	return model.Session{}, fmt.Errorf("no %s session indexed for this project — run `deja last --harness %s` to pick by id", harness, harness)
}

func handoffMatchesScope(sessProject string, scope []string, explicitProject bool) bool {
	if len(scope) == 0 {
		return true
	}
	for _, name := range scope {
		if index.ProjectInScopeStrict(sessProject, name) || (explicitProject && howProjectMatches(sessProject, []string{name})) {
			return true
		}
	}
	return false
}

// handoffSource resolves the session being handed off: an explicit id-prefix,
// or the newest indexed session for the project in the current directory.
func handoffSource(dir, prefix string) (model.Session, error) {
	picked := pickedOnScreen != nil && prefix == pickedOnScreen.ID
	if !picked {
		if err := index.Ensure(dir, "", false, os.Stderr); err != nil {
			return model.Session{}, err
		}
	}
	if prefix != "" {
		s, ok, err := findByPrefix(dir, prefix)
		if !picked {
			noteAmbiguousPrefix(dir, prefix, "handing off")
		}
		if err != nil {
			return model.Session{}, err
		}
		if !ok {
			return model.Session{}, noSessionMatches(dir, prefix)
		}
		return s, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return model.Session{}, err
	}
	var newest model.Session
	distinct := map[string]bool{}
	// By session, not by pass: a directory yields several project-name
	// candidates and the same session answers to more than one of them, so
	// counting per pass told the reader the rule hides more than the project
	// holds (#981).
	hidden := map[string]bool{}
	// Newest of the withheld ones, so the pick can say it is not the latest
	// work in this project rather than handing over older work in silence.
	var hiddenNewest time.Time
	primary, candidates := handoffProjectCandidates(dir, cwd, policy.ActivationSearch)
	for _, name := range candidates {
		// More than the three handed on: notes are skipped below, and a few
		// `deja remember` calls in a row outnumbered them.
		ss, err := index.RecentInProject(dir, name, 10)
		if err != nil || len(ss) == 0 {
			continue
		}
		// Nobody named this session — deja is choosing it, which is what a
		// listing does and what a listing filters (#937). Without this the
		// pick landed on a session the rule keeps out of recall and packaged
		// its content for another agent (#953).
		// Synced work is offered by recall under the looser rule, but handing
		// it to another agent on a directory-name match is a different act:
		// from a directory named api, the newest match was a teammate's
		// clients/acme/api (#2347).
		// A note from `deja remember` or `promote` is filed under the project
		// too, and is newer than the work it records: picked here, it was
		// handed off as the session, with the note as its objective.
		var own []model.Session
		for _, s := range ss {
			if !isHandoverSession(s) {
				continue
			}
			if index.ProjectInScopeStrict(s.Project, name) {
				own = append(own, s)
			}
		}
		ss = own
		kept, _ := policyFilterSessionsCounted(policy.ActivationSearch, ss)
		keptKeys := map[string]bool{}
		for _, k := range kept {
			keptKeys[k.Key()] = true
		}
		for _, s := range ss {
			if !keptKeys[s.Key()] {
				hidden[s.Key()] = true
				if s.Updated.After(hiddenNewest) {
					hiddenNewest = s.Updated
				}
			}
		}
		if len(kept) == 0 {
			continue
		}
		distinct[kept[0].Key()] = true
		if newest.ID == "" || kept[0].Updated.After(newest.Updated) ||
			(kept[0].Updated.Equal(newest.Updated) && projectMatchesAnyStrict(kept[0].Project, primary) && !projectMatchesAnyStrict(newest.Project, primary)) {
			newest = kept[0]
		}
	}
	if newest.ID == "" {
		if len(hidden) > 0 {
			return model.Session{}, errors.New(strings.TrimPrefix(policyHiddenNote(policy.ActivationSearch, len(hidden)), "deja: "))
		}
		return model.Session{}, idPrefixNeeded(dir, "handoff needs a session to package", "no indexed sessions for this project — pass a session id-prefix (see `deja last`)")
	}
	// The pick is deja's, and a rule that removed newer work from the choice
	// changes what the pick means: handing over a month-old session while
	// today's is withheld looked exactly like a project nobody has touched
	// since (#1013).
	if hiddenNewest.After(newest.Updated) {
		fmt.Fprintf(os.Stderr, "deja: newer work in this project is withheld by the trust policy (%s: %s) — this is the newest session it allows\n",
			policy.ActivationSearch, policy.Load().Describe(policy.ActivationSearch))
	}
	if len(distinct) > 1 {
		fmt.Fprintf(os.Stderr, "deja: %d different sessions match this directory's project names — picked the newest; pass an id-prefix to choose (see `deja last`)\n", len(distinct))
	}
	return newest, nil
}

func handoffProjectCandidates(dir, cwd, activation string) (primary, all []string) {
	primary = digest.ProjectNameCandidates(cwd)
	if len(primary) == 0 || dir == "" || !index.HasManifest(dir) || !index.IsCurrentVersion(dir) {
		return primary, primary
	}
	ex := sources.NewExcluder()
	pol := policy.Load()
	if pol.Ignored(cwd, "") {
		return primary, primary
	}
	for _, p := range primary {
		if ex.Match(p) || pol.Ignored(cwd, p) || !pol.Allows(activation, p) {
			return primary, primary
		}
	}
	rem := sources.RepoRemoteForDir(cwd)
	if rem == "" {
		return primary, primary
	}
	extra := index.ProjectsForRemote(dir, rem)
	if len(extra) == 0 {
		return primary, primary
	}
	all = slices.Clone(primary)
	for _, p := range extra {
		if p == "" || slices.Contains(all, p) || ex.Match(p) || !pol.Allows(activation, p) {
			continue
		}
		all = append(all, p)
	}
	return primary, all
}

func projectMatchesAnyStrict(project string, candidates []string) bool {
	for _, c := range candidates {
		if index.ProjectInScopeStrict(project, c) {
			return true
		}
	}
	return false
}

func handoffMetaTieBreaks(cand, cur index.SessionMeta, primary []string) bool {
	candPrimary := projectMatchesAnyStrict(cand.Project, primary)
	curPrimary := projectMatchesAnyStrict(cur.Project, primary)
	if candPrimary != curPrimary {
		return candPrimary
	}
	return cand.ID > cur.ID
}

// handoffCommand maps a target agent to the argv that opens it with an
// initial prompt. Prompt is passed as a single argv element — no shell.
func handoffCommand(target, prompt string) ([]string, bool) {
	switch target {
	case "claude":
		return []string{"claude", prompt}, true
	case "codex":
		return []string{"codex", prompt}, true
	case "opencode":
		return []string{"opencode", "--prompt", prompt}, true
	case "gemini":
		return []string{"gemini", "-i", prompt}, true
	case "qwen":
		return []string{"qwen", "-i", prompt}, true
	case "gigacode":
		return []string{"gigacode", "-i", prompt}, true
	case "aider":
		return []string{"aider", "--message", prompt}, true
	case "pi":
		return []string{"pi", prompt}, true
	case "senpi":
		// Same shape as pi's — a bare prompt argument, from its own usage line
		// (`senpi [options] [--] [@files...] [messages...]`), measured on a
		// live install (#3670).
		return []string{"senpi", prompt}, true
	case "omp":
		return []string{"omp", prompt}, true
	case "amp":
		// Amp's execute mode: it takes the prompt as the flag's value and
		// prints the last assistant message.
		return []string{"amp", "-x", prompt}, true
	case "prime":
		// prime-agent takes the message as its trailing argument, and --print
		// answers once and exits.
		return []string{"prime-agent", "--print", prompt}, true
	case "grok":
		return []string{"grok", prompt}, true
	case "crush":
		// `crush run` answers once and exits; the bare command opens the TUI.
		return []string{"crush", "run", prompt}, true
	case "cursor":
		return []string{"cursor-agent", prompt}, true
	case "copilot":
		// -i starts the interactive session and runs the prompt in it; -p
		// answered once and exited (1.0.79 --help).
		return []string{"copilot", "-i", prompt}, true
	case "copilot-chat":
		// Opens VS Code's chat in agent mode with the prompt (1.140.0
		// `code chat --help`: `code chat [options] [prompt]`).
		return []string{"code", "chat", "-m", "agent", prompt}, true
	case "kilocode":
		// The TUI's own option, "prompt to use" (kilo 7.8.8 --help).
		return []string{"kilo", "--prompt", prompt}, true
	case "mimo":
		return []string{"mimo", "--prompt", prompt}, true
	case "omnigent":
		return []string{"omnigent", "run", "--prompt", prompt}, true
	case "orca":
		return []string{"orca", prompt}, true
	case "continue":
		// `cn [options] [command] [prompt]` starts an interactive session with
		// the prompt (1.5.47).
		return []string{"cn", prompt}, true
	case "commandcode":
		// `cmd "message"` starts with an initial message (1.77.0); on Windows
		// the bin is cmdc, as for resume.
		bin := "cmd"
		if runtime.GOOS == "windows" {
			bin = "cmdc"
		}
		return []string{bin, prompt}, true
	case "codebuddy":
		// Interactive by default, prompt as the trailing argument (2.161.4).
		return []string{"codebuddy", prompt}, true
	case "trae":
		// `traecli [OPTIONS] [PROMPT]` (0.207.1); traex is the name resume
		// prints too.
		return []string{"traex", prompt}, true
	case "muse":
		// `muse exec "<prompt>"` runs one task and exits (1.4.2, #4709).
		return []string{"muse", "exec", prompt}, true
	case "mcode":
		// The MiniMax Code CLI takes the prompt as its argument and starts the
		// TUI with it (mcode [options] [prompt]).
		return []string{"mcode", prompt}, true
	case "kiro":
		// `kiro-cli chat [INPUT]`, "the first question to ask" (2.22.0).
		return []string{"kiro-cli", "chat", prompt}, true
	case "gjc":
		// Interactive mode with an initial prompt (0.18.7 cli-main.ts).
		return []string{"gjc", prompt}, true
	case "kimchi":
		// `kimchi [options] [@files…] [messages…]` launches the harness with
		// the messages (0.1.99).
		return []string{"kimchi", prompt}, true
	case "codewhale":
		// "[PROMPT] Initial prompt to submit in the interactive TUI" (0.10.0).
		return []string{"codewhale", prompt}, true
	case "junie":
		// `junie <task>` runs the task and exits (3110.7).
		return []string{"junie", prompt}, true
	case "hermes":
		// `hermes chat -q` is a single query, the only prompt entry (0.17.0).
		return []string{"hermes", "chat", "-q", prompt}, true
	case "openclaw":
		// The TUI; --message is sent after it connects (2026.7.1-2). The
		// gateway's when one answers, so the plugin and hooks run (#5337).
		sub, _ := openclawTUI()
		return []string{"openclaw", sub, "--message", prompt}, true
	case "deepseek":
		// The headless profile answers one task and exits (dsh 0.1.1-rc.2).
		return []string{"dsh", "--profile", "headless", prompt}, true
	case "reasonix":
		// `reasonix run <task>` (2.30.0); the TUI takes no prompt.
		return []string{"reasonix", "run", prompt}, true
	case "zcode":
		// `zcode -p <text>` runs one prompt without the TUI, the only prompt
		// entry (zcode-app-cli 3.14.4).
		return []string{"zcode", "-p", prompt}, true
	case "cline":
		// The CLI runs the extension headlessly and takes the prompt as its
		// argument; verified by running one.
		return []string{"cline", prompt}, true
	case "goose":
		return []string{"goose", "run", "-t", prompt}, true
	case "kimi":
		return []string{"kimi", "-p", prompt}, true
	case "antigravity":
		// Antigravity's CLI is `agy`; -i seeds a prompt into an interactive session.
		return []string{"agy", "-i", prompt}, true
	case "devin":
		// Devin CLI's one-shot mode: -p prints an answer and exits.
		return []string{"devin", "-p", prompt}, true
	case "clawcode":
		return []string{"claw", "-p", prompt}, true
	case "ante":
		return []string{"ante", "-p", prompt}, true
	default:
		return nil, false
	}
}

// handoffAlias lets a target be spelled the way its own CLI is invoked.
var handoffAlias = map[string]string{
	"agy": "antigravity", "kilo": "kilocode", "mimocode": "mimo", "cn": "continue", "cmd": "commandcode",
	"cmdc": "commandcode", "traex": "trae", "traecli": "trae", "kiro-cli": "kiro",
	"dsh": "deepseek", "code": "copilot-chat", "vscode": "copilot-chat", "claw": "clawcode",
	"claw-code": "clawcode",
}

// handoffPasteOnly mirrors the registry's `handoff: paste` entries; the
// capability drift test keeps the two in sync.
// Roo, Zed, Cherry Studio, JetBrains AI Assistant and Windsurf run the agent
// inside the app, so there is no command line to hand a prompt to.
var handoffPasteOnly = map[string]bool{"codearts": true, "doubao": true, "roo": true, "cherrystudio": true, "zed": true, "jetbrains": true, "windsurf": true, "qoder": true, "teleagent": true, "freehand": true, "zenflow": true, "pi-desktop": true, "pi-roam": true}

// pasteOnlyFooter ends a handoff printed for pasting. It named all of
// handoffTargets inline, a four-line wall at 80 columns; the agents a reader
// can actually open here are the ones whose command is on PATH.
func pasteOnlyFooter(sourceArgs string) string {
	var found []string
	for _, t := range handoffTargets() {
		if handoffPasteOnly[t] {
			continue
		}
		argv, ok := handoffCommand(t, "")
		if !ok || len(argv) == 0 {
			continue
		}
		if _, err := exec.LookPath(argv[0]); err == nil {
			found = append(found, t)
		}
	}
	if len(found) == 0 {
		return "\npaste this into a new chat — `deja handoff --help` names the agents it can open directly\n"
	}
	const shown = 3
	var b strings.Builder
	b.WriteString("\npaste this into a new chat, or open it in an agent found here:\n")
	for i, t := range found {
		if i == shown {
			width := printableWidth(os.Stderr)
			if width <= 0 {
				width = 76
			}
			more := fmt.Sprintf("(%d more: %s)", len(found)-shown, strings.Join(found[shown:], ", "))
			for line := range strings.SplitSeq(wrapProse(more, width-2), "\n") {
				b.WriteString("  " + line + "\n")
			}
			break
		}
		fmt.Fprintf(&b, "  deja handoff --to %s%s --exec\n", t, sourceArgs)
	}
	return b.String()
}

func handoffTargets() []string {
	return []string{"claude", "codex", "opencode", "cursor", "copilot", "copilot-chat", "gemini", "qwen", "gigacode", "antigravity", "aider", "pi", "senpi", "omp", "amp", "prime", "grok", "cline", "goose", "kimi", "crush",
		"kilocode", "mimo", "omnigent", "orca", "continue", "commandcode", "codebuddy", "trae", "muse", "kiro", "gjc", "kimchi", "codewhale", "junie", "hermes", "openclaw", "deepseek", "reasonix", "zcode", "devin",
		"mcode", "clawcode", "ante"}
}

func printSanitized(w io.Writer, text string) {
	// Redact the whole document at once: multiline secrets (PEM private key
	// blocks) never match when scanned line-by-line.
	redacted, _ := redact.Text(text)
	masked := strings.Count(redacted, redact.Marker)
	// The second pass recap runs, for text leaving the machine: the account
	// name in a home path, emails, private addresses and hosts.
	redacted, _ = redact.Outbound(redacted)
	redacted = stripBidiAndInvisible(redacted)
	fmt.Fprint(w, redacted)
	if !strings.HasSuffix(redacted, "\n") {
		fmt.Fprintln(w)
	}
	// The boundary line goes to stderr so piped output stays clean. Precise
	// non-claims: pattern redaction is a floor, not a guarantee.
	// One count, of the markers in what is being shared: adding the pass's own
	// tally on top counted a secret this pass caught twice (#2061).
	fmt.Fprintf(os.Stderr, "\ndeja: %d secret%s masked in this share. pattern redaction is a floor — review before sending; rotate anything that leaked.\n", masked, pluralS(masked))
}

// stripBidiAndInvisible removes the characters that make shared text render as
// something other than what it says.
//
// Joiners (U+200C, U+200D) are deliberately left alone: they are load-bearing
// in Persian, Hindi and emoji sequences.
func stripBidiAndInvisible(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 0x202A && r <= 0x202E, // bidi embeddings and overrides
			r >= 0x2066 && r <= 0x2069,            // bidi isolates
			r == 0x200E, r == 0x200F, r == 0x061C, // left/right/arabic marks
			r == 0x200B, r == 0x2060, r == 0xFEFF, r == 0x00AD, // zero-width
			r >= 0xE0000 && r <= 0xE007F: // tag characters, an invisible alphabet
			return -1
		}
		return r
	}, s)
}
