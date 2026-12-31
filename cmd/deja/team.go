package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/jsonout"
	"github.com/vshulcz/deja-vu/internal/policy"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/redact"
	"github.com/vshulcz/deja-vu/internal/team"
	"github.com/vshulcz/deja-vu/internal/usage"
	"github.com/vshulcz/deja-vu/internal/vault"
)

const teamUsageSummary = "deja team needs a subcommand: init, join, sync, status, search, show, verify, retract, queue, leave, import-repo"

func runTeam(dir string, args []string) error {
	return runTeamIn(dir, args, os.Stdout, os.Stderr)
}

func runTeamIn(dir string, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errors.New(teamUsageSummary)
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "init":
		return runTeamInit(dir, rest, stdout, stderr)
	case "join":
		return runTeamJoin(dir, rest, stdout)
	case "sync":
		return runTeamSync(dir, rest, stdout)
	case "status":
		return runTeamStatus(dir, rest, stdout)
	case "search":
		return runTeamSearch(dir, rest, stdout)
	case "show":
		return runTeamShow(dir, rest, stdout)
	case "verify":
		return runTeamVerify(dir, rest, stdout)
	case "retract":
		return runTeamRetract(dir, rest, stdout)
	case "queue":
		return runTeamQueue(dir, rest, stdout)
	case "leave":
		return runTeamLeave(dir, rest, stdout)
	case "import-repo":
		return runTeamImportRepo(dir, rest, stdout)
	case "help", "-h", "--help":
		_, err := fmt.Fprint(stdout, helpForCommand("team"))
		return err
	default:
		if strings.HasPrefix(sub, "-") {
			return fmt.Errorf("team: unknown flag %q (subcommands: init, join, sync, status, search, show, verify, retract, queue, leave, import-repo)", sub)
		}
		return fmt.Errorf("team: unknown subcommand %q (expected init, join, sync, status, search, show, verify, retract, queue, leave, import-repo)", sub)
	}
}

func teamFlagValue(sub string, args []string, i int) (string, int, error) {
	if i+1 >= len(args) || strings.TrimSpace(args[i+1]) == "" {
		return "", i, fmt.Errorf("team %s: %s needs value", sub, args[i])
	}
	return args[i+1], i + 1, nil
}

func encodeTeamJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func writeTeamText(w io.Writer, text string, framed bool) error {
	out := strings.TrimRight(text, "\n")
	if framed && out != "" {
		out = frameRecall(out)
	}
	_, err := fmt.Fprintln(w, out)
	return err
}

func resolveConfiguredTeam(ctx context.Context, cwd, teamID string) (*team.Entry, error) {
	cfg, err := team.LoadTeamsConfig()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(teamID) != "" {
		if entry, ok := team.FindTeam(cfg, teamID); ok {
			return entry, nil
		}
		return nil, fmt.Errorf("team %q is not configured (run `deja team status` to list teams)", teamID)
	}
	if entry, ok := team.ResolveTeamForRepo(ctx, cfg, cwd, ""); ok {
		return entry, nil
	}
	if strings.TrimSpace(cfg.ActiveTeam) != "" {
		if entry, ok := team.FindTeam(cfg, cfg.ActiveTeam); ok {
			return entry, nil
		}
	}
	if len(cfg.Teams) == 1 {
		e := cfg.Teams[0]
		return &e, nil
	}
	if len(cfg.Teams) == 0 {
		return nil, errors.New("no team configured — run `deja team init` or `deja team join <remote-url>`")
	}
	ids := make([]string, 0, len(cfg.Teams))
	for _, t := range cfg.Teams {
		ids = append(ids, t.ID)
	}
	return nil, fmt.Errorf("multiple teams configured (%s) and none matched this repository — pass --team <id>", strings.Join(ids, ", "))
}

func teamRepoContext() string {
	cwd := howCwd()
	if cwd == "" {
		return ""
	}
	if out, err := gitRun(cwd, "rev-parse", "--show-toplevel"); err == nil {
		if repoRoot := strings.TrimSpace(out); repoRoot != "" {
			return repoRoot
		}
	}
	return cwd
}

func bindableCurrentRepo(excludeDirs ...string) string {
	root := teamGitRootForCWD(howCwd())
	if root == "" {
		return ""
	}
	cleanRoot := filepath.Clean(root)
	if resolved, err := filepath.EvalSymlinks(cleanRoot); err == nil {
		cleanRoot = filepath.Clean(resolved)
	}
	for _, ex := range excludeDirs {
		ex = strings.TrimSpace(ex)
		if ex == "" {
			continue
		}
		cleanEx := filepath.Clean(ex)
		if resolved, err := filepath.EvalSymlinks(cleanEx); err == nil {
			cleanEx = filepath.Clean(resolved)
		}
		if strings.EqualFold(cleanRoot, cleanEx) {
			return ""
		}
	}
	return root
}

// normalizeTeamCardPrefix strips a leading "team:" prefix when callers pass a rendered ID.
func normalizeTeamCardPrefix(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) >= len("team:") && strings.EqualFold(s[:len("team:")], "team:") {
		s = s[len("team:"):]
	}
	return strings.TrimSpace(s)
}

func safeTeamSlice(items []string) []string {
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = redact.SafeForDisplay(s)
	}
	return out
}

func safeTeamFilePaths(files []team.FileRef) []string {
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = redact.SafeForDisplay(f.Path)
	}
	return out
}

func formatTeamCardSummary(c team.Card) string {
	badge := index.FormatCardStatusBadge(c)
	line := fmt.Sprintf("[team:%s|%s] %s (team:%s)", redact.SafeForDisplay(c.Kind), badge, redact.SafeForDisplay(c.Summary), redact.SafeForDisplay(c.ID))
	if c.TopicKey != "" {
		line += fmt.Sprintf(" [topic:%s]", redact.SafeForDisplay(c.TopicKey))
	}
	if c.Stale {
		if len(c.StaleFiles) > 0 {
			line += " — stale relative to HEAD (" + strings.Join(safeTeamSlice(c.StaleFiles), ", ") + ")"
		} else {
			line += " — stale relative to HEAD"
		}
	}
	return line
}

func formatTeamLocalTS(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.In(time.Local).Format("2006-01-02 15:04 -0700")
		}
	}
	return redact.SafeForDisplay(s)
}

func formatTeamCardFull(c team.Card) string {
	var b strings.Builder
	badge := index.FormatCardStatusBadge(c)
	fmt.Fprintf(&b, "[team:%s|%s] %s (team:%s)\n", redact.SafeForDisplay(c.Kind), badge, redact.SafeForDisplay(c.Summary), redact.SafeForDisplay(c.ID))
	fmt.Fprintf(&b, "team: %s | project: %s | author: %s | updated: %s\n", redact.SafeForDisplay(c.TeamID), redact.SafeForDisplay(c.ProjectKey), redact.SafeForDisplay(c.Author), formatTeamLocalTS(c.UpdatedTS))
	if c.TopicKey != "" {
		fmt.Fprintf(&b, "topic: %s\n", redact.SafeForDisplay(c.TopicKey))
	}
	if len(c.Confirmations) > 0 {
		fmt.Fprintf(&b, "confirmations: %s\n", strings.Join(safeTeamSlice(c.Confirmations), ", "))
	}
	if c.TTLDays > 0 {
		fmt.Fprintf(&b, "ttl_days: %d\n", c.TTLDays)
	}
	if len(c.Files) > 0 {
		fmt.Fprintf(&b, "files: %s\n", strings.Join(safeTeamFilePaths(c.Files), ", "))
	}
	if len(c.Commands) > 0 {
		fmt.Fprintf(&b, "commands: %s\n", strings.Join(safeTeamSlice(c.Commands), " ; "))
	}
	if c.Stale {
		if len(c.StaleFiles) > 0 {
			fmt.Fprintf(&b, "warning: file changed in HEAD since card was written (%s)\n", strings.Join(safeTeamSlice(c.StaleFiles), ", "))
		} else {
			b.WriteString("warning: referenced file changed in HEAD since card was written\n")
		}
	}
	if body := strings.TrimSpace(redact.SafeForDisplay(c.Body)); body != "" {
		b.WriteByte('\n')
		b.WriteString(body)
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

func resolveCardAndTeam(ctx context.Context, dir, cardRef, teamOverride string) (*index.TeamEntryRecord, *team.Entry, error) {
	prefix := normalizeTeamCardPrefix(cardRef)
	if prefix == "" {
		return nil, nil, errors.New("card id prefix required")
	}
	_ = index.EnsureTeamIndex(dir, false)
	cwd := howCwd()
	rec, err := index.LookupTeamCard(ctx, dir, prefix, cwd, teamOverride)
	if err != nil {
		return nil, nil, err
	}
	if rec == nil {
		return nil, nil, fmt.Errorf("no team card matches %q", cardRef)
	}
	cfg, err := team.LoadTeamsConfig()
	if err != nil {
		return nil, nil, err
	}
	targetTeam := strings.TrimSpace(rec.TeamID)
	if targetTeam == "" {
		targetTeam = strings.TrimSpace(teamOverride)
	}
	entry, ok := team.FindTeam(cfg, targetTeam)
	if !ok {
		return nil, nil, fmt.Errorf("owning team %q is not configured locally", targetTeam)
	}
	return rec, entry, nil
}

func runTeamInit(dir string, args []string, stdout, stderr io.Writer) error {
	var opts team.InitOptions
	var asJSON bool
	args = splitKnownValueFlags(args, "--remote", "--bare", "--team", "--name", "--mode", "--member")
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--remote":
			v, ni, err := teamFlagValue("init", args, i)
			if err != nil {
				return err
			}
			opts.Remote, i = v, ni
		case "--bare":
			opts.Bare = true
			if i+1 < len(args) && args[i+1] != "--" && !strings.HasPrefix(args[i+1], "-") {
				if v := strings.TrimSpace(args[i+1]); v != "" {
					opts.BarePath = v
				}
				i++
			}
		case "--team":
			v, ni, err := teamFlagValue("init", args, i)
			if err != nil {
				return err
			}
			opts.TeamID, i = v, ni
		case "--name":
			v, ni, err := teamFlagValue("init", args, i)
			if err != nil {
				return err
			}
			opts.Name, i = v, ni
		case "--mode":
			v, ni, err := teamFlagValue("init", args, i)
			if err != nil {
				return err
			}
			opts.Mode, i = v, ni
		case "--member":
			v, ni, err := teamFlagValue("init", args, i)
			if err != nil {
				return err
			}
			opts.MemberID, i = v, ni
		case "--offline":
			opts.Offline = true
		case "--no-push":
			opts.NoPush = true
		case "--dry-run":
			opts.DryRun = true
		case "--json":
			asJSON = true
		default:
			if strings.HasPrefix(a, "-") {
				return fmt.Errorf("team init: unknown flag %q", a)
			}
			return fmt.Errorf("team init: unexpected argument %q (use --remote, --bare, or --team)", a)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if opts.BindRepo == "" {
		opts.BindRepo = bindableCurrentRepo(opts.BarePath, opts.LocalDir)
	}

	entry, err := team.InitTeam(ctx, opts)
	if err != nil {
		return err
	}
	if !opts.DryRun {
		if err := index.EnsureTeamIndex(dir, true); err != nil {
			return err
		}
	}
	if asJSON {
		return encodeTeamJSON(stdout, struct {
			SchemaVersion int        `json:"schema_version"`
			DryRun        bool       `json:"dry_run,omitempty"`
			Team          team.Entry `json:"team"`
		}{
			SchemaVersion: jsonout.Version,
			DryRun:        opts.DryRun,
			Team:          entry,
		})
	}
	prefix := "deja: initialized"
	if opts.DryRun {
		prefix = "deja: [dry-run] would initialize"
	}
	fmt.Fprintf(stdout, "%s team %q (member %s, mode %s) at %s\n", prefix, entry.ID, entry.MemberID, entry.Mode, entry.LocalDir)
	if entry.Remote != "" {
		fmt.Fprintf(stdout, "deja: remote: %s\n", entry.Remote)
	} else if !opts.Bare {
		if cli := team.DetectProviderCLI(); cli != "" {
			fmt.Fprintf(stderr, "deja: no remote set yet — optional forge CLI %q detected, or run `deja team init --remote <git-url>` later\n", cli)
		} else {
			fmt.Fprintln(stderr, "deja: no remote set — attach one anytime with `git -C "+entry.LocalDir+" remote add origin <git-url>` and `deja team sync`")
		}
	}
	return nil
}

func runTeamJoin(dir string, args []string, stdout io.Writer) error {
	var opts team.JoinOptions
	var asJSON bool
	args = splitKnownValueFlags(args, "--remote", "--team", "--mode", "--member")
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--remote":
			v, ni, err := teamFlagValue("join", args, i)
			if err != nil {
				return err
			}
			opts.Remote, i = v, ni
		case "--team":
			v, ni, err := teamFlagValue("join", args, i)
			if err != nil {
				return err
			}
			opts.TeamID, i = v, ni
		case "--mode":
			v, ni, err := teamFlagValue("join", args, i)
			if err != nil {
				return err
			}
			opts.Mode, i = v, ni
		case "--member":
			v, ni, err := teamFlagValue("join", args, i)
			if err != nil {
				return err
			}
			opts.MemberID, i = v, ni
		case "--dry-run":
			opts.DryRun = true
		case "--json":
			asJSON = true
		default:
			if strings.HasPrefix(a, "-") {
				return fmt.Errorf("team join: unknown flag %q", a)
			}
			if opts.Remote != "" {
				return fmt.Errorf("team join: unexpected argument %q (remote %q already set)", a, opts.Remote)
			}
			opts.Remote = strings.TrimSpace(a)
		}
	}
	if strings.TrimSpace(opts.Remote) == "" {
		return errors.New("team join: remote git URL or local bare path required (`deja team join <remote-url>`)")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	if opts.BindRepo == "" {
		opts.BindRepo = bindableCurrentRepo(opts.LocalDir)
	}

	entry, err := team.JoinTeam(ctx, opts)
	if err != nil {
		return err
	}
	if !opts.DryRun {
		if err := index.EnsureTeamIndex(dir, true); err != nil {
			return err
		}
	}
	if asJSON {
		return encodeTeamJSON(stdout, struct {
			SchemaVersion int        `json:"schema_version"`
			DryRun        bool       `json:"dry_run,omitempty"`
			Team          team.Entry `json:"team"`
		}{
			SchemaVersion: jsonout.Version,
			DryRun:        opts.DryRun,
			Team:          entry,
		})
	}
	prefix := "deja: joined"
	if opts.DryRun {
		prefix = "deja: [dry-run] would join"
	}
	fmt.Fprintf(stdout, "%s team %q (member %s, mode %s) from %s\n", prefix, entry.ID, entry.MemberID, entry.Mode, entry.Remote)
	return nil
}

func runTeamSync(dir string, args []string, stdout io.Writer) error {
	var teamID string
	var syncAll, asJSON bool
	var opts team.SyncOptions
	args = splitKnownValueFlags(args, "--team")
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--team":
			v, ni, err := teamFlagValue("sync", args, i)
			if err != nil {
				return err
			}
			teamID, i = v, ni
		case "--all":
			syncAll = true
		case "--pull":
			opts.PullOnly = true
		case "--no-push":
			opts.NoPush = true
		case "--offline":
			opts.Offline = true
		case "--dry-run":
			opts.DryRun = true
		case "--json":
			asJSON = true
		default:
			if strings.HasPrefix(a, "-") {
				return fmt.Errorf("team sync: unknown flag %q", a)
			}
			return fmt.Errorf("team sync: unexpected argument %q (use --team <id> or --all)", a)
		}
	}
	if syncAll && strings.TrimSpace(teamID) != "" {
		return errors.New("team sync: --all cannot be combined with --team")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	var targets []team.Entry
	if syncAll {
		cfg, err := team.LoadTeamsConfig()
		if err != nil {
			return err
		}
		if len(cfg.Teams) == 0 {
			return errors.New("no teams configured — run `deja team init` or `deja team join <remote-url>`")
		}
		targets = cfg.Teams
	} else {
		entry, err := resolveConfiguredTeam(ctx, howCwd(), teamID)
		if err != nil {
			return err
		}
		targets = []team.Entry{*entry}
	}

	results := make([]team.SyncResult, 0, len(targets))
	for i := range targets {
		t := targets[i]
		res, err := team.SyncTeam(ctx, &t, opts)
		if err != nil {
			return err
		}
		results = append(results, res)
	}
	if !opts.DryRun {
		if err := index.EnsureTeamIndex(dir, true); err != nil {
			return err
		}
	}
	if asJSON {
		return encodeTeamJSON(stdout, struct {
			SchemaVersion int               `json:"schema_version"`
			Results       []team.SyncResult `json:"results"`
		}{
			SchemaVersion: jsonout.Version,
			Results:       results,
		})
	}
	for _, r := range results {
		switch {
		case r.VaultLocked:
			fmt.Fprintf(stdout, "deja: team %s sync skipped (vault locked)\n", r.TeamID)
		case r.Offline:
			fmt.Fprintf(stdout, "deja: team %s offline — kept %d local card(s)\n", r.TeamID, r.CardsCount)
		case r.DryRun:
			fmt.Fprintf(stdout, "deja: [dry-run] team %s would-commit=%v would-push=%v (%d card(s))\n", r.TeamID, r.WouldCommit, r.WouldPush, r.CardsCount)
		default:
			fmt.Fprintf(stdout, "deja: synced team %s (committed=%v pulled=%v pushed=%v, %d card(s))\n", r.TeamID, r.Committed, r.Pulled, r.Pushed, r.CardsCount)
		}
	}
	return nil
}

type teamStatusRow struct {
	TeamID        string         `json:"team_id"`
	Name          string         `json:"name,omitempty"`
	Active        bool           `json:"active"`
	MatchedRepo   bool           `json:"matched_repo"`
	ProjectKey    string         `json:"project_key,omitempty"`
	Mode          string         `json:"mode"`
	MemberID      string         `json:"member_id"`
	Remote        string         `json:"remote,omitempty"`
	LocalDir      string         `json:"local_dir"`
	CardsActive   int            `json:"cards_active"`
	CardsVerified int            `json:"cards_verified"`
	CardsDraft    int            `json:"cards_unverified"`
	CardsExpired  int            `json:"cards_expired"`
	Retracted     int            `json:"retracted"`
	IndexedCards  int            `json:"indexed_cards,omitempty"`
	VaultLocked   bool           `json:"vault_locked,omitempty"`
	QueuePending  int            `json:"queue_pending"`
	Sync          team.SyncState `json:"sync"`
}

func runTeamStatus(dir string, args []string, stdout io.Writer) error {
	var teamID string
	var asJSON, framed bool
	args = splitKnownValueFlags(args, "--team")
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--team":
			v, ni, err := teamFlagValue("status", args, i)
			if err != nil {
				return err
			}
			teamID, i = v, ni
		case "--json":
			asJSON = true
		case "--framed":
			framed = true
		default:
			if strings.HasPrefix(a, "-") {
				return fmt.Errorf("team status: unknown flag %q", a)
			}
			return fmt.Errorf("team status: unexpected argument %q", a)
		}
	}
	if asJSON && framed {
		return errors.New("team status: --json cannot be combined with --framed")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cfg, err := team.LoadTeamsConfig()
	if err != nil {
		return err
	}
	var entries []team.Entry
	if strings.TrimSpace(teamID) != "" {
		entry, ok := team.FindTeam(cfg, teamID)
		if !ok {
			return fmt.Errorf("team %q is not configured", teamID)
		}
		entries = []team.Entry{*entry}
	} else {
		entries = cfg.Teams
	}

	cwd := howCwd()
	matched, hasMatch := team.ResolveTeamForRepo(ctx, cfg, cwd, "")
	now := time.Now().UTC()

	vaultLocked := dir != "" && vault.IsLocked(dir)
	indexedByTeam := map[string]int{}
	if dir != "" && !vaultLocked {
		if recs, lerr := index.LoadTeamEntries(dir); lerr == nil {
			for _, rec := range recs {
				indexedByTeam[rec.TeamID]++
			}
		}
	}

	rows := make([]teamStatusRow, 0, len(entries))
	for _, entry := range entries {
		var manifest *team.Manifest
		if m, merr := team.LoadManifest(entry.LocalDir); merr == nil {
			manifest = m
		}
		projKey := ""
		if cwd != "" {
			if pk, _, perr := team.ResolveProjectKey(ctx, cwd, manifest); perr == nil {
				projKey = pk
			}
		}
		rep, _ := team.ReplayDir(entry.LocalDir, team.ReplayOptions{Now: now, IncludeExpired: true})
		var active, verified, draft, expired int
		for _, c := range rep.Cards {
			if c.Expired {
				expired++
				continue
			}
			active++
			if c.Status == team.StatusVerified {
				verified++
			} else {
				draft++
			}
		}
		q, _ := team.ListQueue(entry.ID)
		st, _ := team.LoadSyncState(entry.ID)
		rows = append(rows, teamStatusRow{
			TeamID:        entry.ID,
			Name:          entry.Name,
			Active:        entry.ID == cfg.ActiveTeam,
			MatchedRepo:   hasMatch && matched.ID == entry.ID,
			ProjectKey:    projKey,
			Mode:          entry.Mode,
			MemberID:      entry.MemberID,
			Remote:        entry.Remote,
			LocalDir:      entry.LocalDir,
			CardsActive:   active,
			CardsVerified: verified,
			CardsDraft:    draft,
			CardsExpired:  expired,
			Retracted:     rep.RetractedCount,
			IndexedCards:  indexedByTeam[entry.ID],
			VaultLocked:   vaultLocked,
			QueuePending:  len(q),
			Sync:          st,
		})
	}

	if asJSON {
		return encodeTeamJSON(stdout, struct {
			SchemaVersion int             `json:"schema_version"`
			ActiveTeam    string          `json:"active_team,omitempty"`
			Teams         []teamStatusRow `json:"teams"`
		}{
			SchemaVersion: jsonout.Version,
			ActiveTeam:    cfg.ActiveTeam,
			Teams:         rows,
		})
	}
	if len(rows) == 0 {
		return writeTeamText(stdout, "deja: no teams configured — run `deja team init` or `deja team join <remote-url>`", framed)
	}
	var b strings.Builder
	for i, r := range rows {
		if i > 0 {
			b.WriteByte('\n')
		}
		marker := ""
		if r.MatchedRepo {
			marker = " [current repo]"
		} else if r.Active {
			marker = " [active]"
		}
		fmt.Fprintf(&b, "team %s%s\n", r.TeamID, marker)
		fmt.Fprintf(&b, "  member: %s | mode: %s | cards: %d (%d verified, %d unverified, %d expired, %d retracted) | queue: %d\n",
			r.MemberID, r.Mode, r.CardsActive, r.CardsVerified, r.CardsDraft, r.CardsExpired, r.Retracted, r.QueuePending)
		if r.ProjectKey != "" {
			fmt.Fprintf(&b, "  project_key: %s\n", r.ProjectKey)
		}
		if r.Remote != "" {
			fmt.Fprintf(&b, "  remote: %s\n", r.Remote)
		}
		fmt.Fprintf(&b, "  local_dir: %s\n", r.LocalDir)
		if r.VaultLocked {
			b.WriteString("  index: vault locked\n")
		} else if dir != "" && r.IndexedCards > 0 && r.IndexedCards != r.CardsActive {
			fmt.Fprintf(&b, "  indexed_cards: %d\n", r.IndexedCards)
		}
		syncLine := r.Sync.LastSyncTS
		if syncLine == "" {
			syncLine = "never"
		}
		var flags []string
		if r.Sync.PendingPush {
			flags = append(flags, "pending_push")
		}
		if r.Sync.OfflineSkipped {
			flags = append(flags, "offline_skipped")
		}
		if r.Sync.LastError != "" {
			flags = append(flags, "error: "+r.Sync.LastError)
		}
		if len(flags) > 0 {
			fmt.Fprintf(&b, "  last_sync: %s (%s)\n", syncLine, strings.Join(flags, ", "))
		} else {
			fmt.Fprintf(&b, "  last_sync: %s\n", syncLine)
		}
	}
	return writeTeamText(stdout, b.String(), framed)
}

func runTeamSearch(dir string, args []string, stdout io.Writer) error {
	var teamID, project, kind string
	var useRe, asJSON, framed bool
	includeUnverified := true
	limit := 20
	var terms []string

	args = splitKnownValueFlags(args, "--team", "--project", "--kind", "--limit")
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			for _, w := range args[i+1:] {
				if strings.TrimSpace(w) != "" {
					terms = append(terms, w)
				}
			}
			break
		}
		switch a {
		case "--team":
			v, ni, err := teamFlagValue("search", args, i)
			if err != nil {
				return err
			}
			teamID, i = v, ni
		case "--project":
			v, ni, err := teamFlagValue("search", args, i)
			if err != nil {
				return err
			}
			project, i = v, ni
		case "--kind":
			v, ni, err := teamFlagValue("search", args, i)
			if err != nil {
				return err
			}
			if !team.ValidKind(v) {
				return fmt.Errorf("team search: invalid --kind %q (expected decision, gotcha, fix, topic, or handoff)", v)
			}
			kind, i = v, ni
		case "--limit":
			v, ni, err := teamFlagValue("search", args, i)
			if err != nil {
				return err
			}
			n, perr := strconv.Atoi(v)
			if perr != nil || n <= 0 {
				return fmt.Errorf("team search: --limit wants a positive number, got %q", v)
			}
			limit, i = n, ni
		case "--include-unverified":
			includeUnverified = true
		case "--verified-only":
			includeUnverified = false
		case "--re":
			useRe = true
		case "--json":
			asJSON = true
		case "--framed":
			framed = true
		default:
			if strings.HasPrefix(a, "-") && a != "-" {
				return fmt.Errorf("team search: unknown flag %q", a)
			}
			if strings.TrimSpace(a) != "" {
				terms = append(terms, a)
			}
		}
	}
	if asJSON && framed {
		return errors.New("team search: --json cannot be combined with --framed")
	}

	qStr := strings.TrimSpace(strings.Join(terms, " "))
	regex := ""
	if useRe {
		if qStr == "" {
			return errors.New("team search: query required")
		}
		if verr := validateQueryRegex(qStr); verr != nil {
			return verr
		}
		regex = qStr
		qStr = ""
	}
	_ = index.EnsureTeamIndex(dir, false)
	queryLimit := limit
	if kind != "" && queryLimit < 100 {
		queryLimit = 100
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	res, err := index.QueryTeamCards(ctx, dir, index.TeamQueryOptions{
		Query:             qStr,
		Regex:             regex,
		Scope:             query.ScopeTeam,
		Mode:              "team-search",
		RepoDir:           howCwd(),
		Project:           project,
		TeamID:            teamID,
		IncludeUnverified: includeUnverified,
		Limit:             queryLimit,
	})
	if err != nil {
		return err
	}
	hits := res.Hits
	if kind != "" {
		filtered := hits[:0]
		for _, h := range hits {
			if h.Kind == kind {
				filtered = append(filtered, h)
			}
		}
		hits = filtered
	}
	if len(hits) > limit {
		hits = hits[:limit]
	}

	servedIDs := make([]string, 0, len(hits))
	var servedProjects []string
	seenProj := map[string]bool{}
	for _, h := range hits {
		servedIDs = append(servedIDs, "team:"+h.ID)
		if p := strings.TrimSpace(h.ProjectKey); p != "" && !seenProj[p] {
			seenProj[p] = true
			servedProjects = append(servedProjects, p)
		}
	}

	if asJSON {
		usage.RecordServedQueryFromInto(dir, usage.KindSearch, strings.Join(terms, " "), "", "", len(hits), 0, servedIDs, servedProjects, policy.Load().Describe(policy.ActivationSearch))
		return encodeTeamJSON(stdout, struct {
			SchemaVersion int             `json:"schema_version"`
			TeamID        string          `json:"team_id,omitempty"`
			ProjectKey    string          `json:"project_key,omitempty"`
			Hits          []index.TeamHit `json:"hits"`
		}{
			SchemaVersion: jsonout.Version,
			TeamID:        res.TeamID,
			ProjectKey:    res.ProjectKey,
			Hits:          hits,
		})
	}
	if len(hits) == 0 {
		return writeTeamText(stdout, "deja: no team cards match that query", framed)
	}
	var b strings.Builder
	for i, h := range hits {
		fmt.Fprintf(&b, "%d. %s\n", i+1, formatTeamCardSummary(h.Card))
	}
	out := strings.TrimRight(b.String(), "\n")
	usage.RecordServedQueryFromInto(dir, usage.KindSearch, strings.Join(terms, " "), out, "", len(hits), 0, servedIDs, servedProjects, policy.Load().Describe(policy.ActivationSearch))
	return writeTeamText(stdout, out, framed)
}

func runTeamShow(dir string, args []string, stdout io.Writer) error {
	var teamID, prefix string
	var asJSON, framed bool
	args = splitKnownValueFlags(args, "--team")
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--team":
			v, ni, err := teamFlagValue("show", args, i)
			if err != nil {
				return err
			}
			teamID, i = v, ni
		case "--json":
			asJSON = true
		case "--framed":
			framed = true
		default:
			if strings.HasPrefix(a, "-") {
				return fmt.Errorf("team show: unknown flag %q", a)
			}
			if prefix != "" {
				return errors.New("team show accepts one card id prefix")
			}
			prefix = a
		}
	}
	if asJSON && framed {
		return errors.New("team show: --json cannot be combined with --framed")
	}
	if normalizeTeamCardPrefix(prefix) == "" {
		return errors.New("team show: card id prefix required (`deja team show <id-prefix>`)")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	_ = index.EnsureTeamIndex(dir, false)
	rec, err := index.LookupTeamCard(ctx, dir, normalizeTeamCardPrefix(prefix), howCwd(), teamID)
	if err != nil {
		return err
	}
	if rec == nil {
		return fmt.Errorf("no team card matches %q", prefix)
	}
	index.EvaluateCardStaleness(ctx, howCwd(), &rec.Card)

	servedIDs := []string{"team:" + rec.ID}
	var servedProjects []string
	if p := strings.TrimSpace(rec.ProjectKey); p != "" {
		servedProjects = []string{p}
	}

	if asJSON {
		usage.RecordServedQueryFromInto(dir, usage.KindSearch, rec.ID, "", "", 1, 0, servedIDs, servedProjects, policy.Load().Describe(policy.ActivationSearch))
		return encodeTeamJSON(stdout, struct {
			SchemaVersion int                    `json:"schema_version"`
			Card          *index.TeamEntryRecord `json:"card"`
		}{
			SchemaVersion: jsonout.Version,
			Card:          rec,
		})
	}
	out := formatTeamCardFull(rec.Card)
	usage.RecordServedQueryFromInto(dir, usage.KindSearch, rec.ID, out, "", 1, 0, servedIDs, servedProjects, policy.Load().Describe(policy.ActivationSearch))
	return writeTeamText(stdout, out, framed)
}

func runTeamVerify(dir string, args []string, stdout io.Writer) error {
	var teamID, prefix string
	var asJSON bool
	args = splitKnownValueFlags(args, "--team")
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--team":
			v, ni, err := teamFlagValue("verify", args, i)
			if err != nil {
				return err
			}
			teamID, i = v, ni
		case "--json":
			asJSON = true
		default:
			if strings.HasPrefix(a, "-") {
				return fmt.Errorf("team verify: unknown flag %q", a)
			}
			if prefix != "" {
				return errors.New("team verify accepts one card id prefix")
			}
			prefix = a
		}
	}
	if normalizeTeamCardPrefix(prefix) == "" {
		return errors.New("team verify: card id prefix required (`deja team verify <id-prefix>`)")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	rec, entry, err := resolveCardAndTeam(ctx, dir, prefix, teamID)
	if err != nil {
		return err
	}
	repoRoot := teamRepoContext()
	res, err := team.VerifyCard(ctx, entry, rec.ID, team.WriteOptions{
		Scrub: team.ScrubOptions{RepoRoot: repoRoot},
	})
	if err != nil {
		return err
	}
	if err := index.EnsureTeamIndex(dir, true); err != nil {
		return err
	}
	if asJSON {
		return encodeTeamJSON(stdout, struct {
			SchemaVersion int              `json:"schema_version"`
			CardID        string           `json:"card_id"`
			TeamID        string           `json:"team_id"`
			Result        team.WriteResult `json:"result"`
		}{
			SchemaVersion: jsonout.Version,
			CardID:        rec.ID,
			TeamID:        entry.ID,
			Result:        res,
		})
	}
	fmt.Fprintf(stdout, "deja: verified team:%s in team %s (%s)\n", rec.ID, entry.ID, res.ShardPath)
	return nil
}

func runTeamRetract(dir string, args []string, stdout io.Writer) error {
	var teamID, prefix, reason string
	var asJSON bool
	args = splitKnownValueFlags(args, "--team", "--reason")
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--team":
			v, ni, err := teamFlagValue("retract", args, i)
			if err != nil {
				return err
			}
			teamID, i = v, ni
		case "--reason":
			v, ni, err := teamFlagValue("retract", args, i)
			if err != nil {
				return err
			}
			reason, i = v, ni
		case "--json":
			asJSON = true
		default:
			if strings.HasPrefix(a, "-") {
				return fmt.Errorf("team retract: unknown flag %q", a)
			}
			if prefix != "" {
				return errors.New("team retract accepts one card id prefix")
			}
			prefix = a
		}
	}
	if normalizeTeamCardPrefix(prefix) == "" {
		return errors.New("team retract: card id prefix required (`deja team retract <id-prefix> [--reason ...]`)")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	rec, entry, err := resolveCardAndTeam(ctx, dir, prefix, teamID)
	if err != nil {
		return err
	}
	repoRoot := teamRepoContext()
	res, err := team.RetractCard(ctx, entry, rec.ID, reason, team.WriteOptions{
		Scrub: team.ScrubOptions{RepoRoot: repoRoot},
	})
	if err != nil {
		return err
	}
	if err := index.EnsureTeamIndex(dir, true); err != nil {
		return err
	}
	if asJSON {
		return encodeTeamJSON(stdout, struct {
			SchemaVersion int              `json:"schema_version"`
			CardID        string           `json:"card_id"`
			TeamID        string           `json:"team_id"`
			Reason        string           `json:"reason,omitempty"`
			Result        team.WriteResult `json:"result"`
		}{
			SchemaVersion: jsonout.Version,
			CardID:        rec.ID,
			TeamID:        entry.ID,
			Reason:        reason,
			Result:        res,
		})
	}
	fmt.Fprintf(stdout, "deja: retracted team:%s from team %s\n", rec.ID, entry.ID)
	return nil
}

func runTeamQueue(dir string, args []string, stdout io.Writer) error {
	return runTeamQueueIn(dir, args, os.Stdin, stdout)
}

type teamQueueOpts struct {
	action     string
	teamID     string
	all        bool
	asJSON     bool
	framed     bool
	hasSummary bool
	hasBody    bool
	hasTopic   bool
	hasKind    bool
	patch      team.QueueEditPatch
	ids        []string
}

func parseTeamQueueArgs(args []string, stdin io.Reader) (teamQueueOpts, error) {
	var o teamQueueOpts
	args = splitKnownValueFlags(args, "--team", "--summary", "--body", "--topic", "--kind")
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--team":
			v, ni, err := teamFlagValue("queue", args, i)
			if err != nil {
				return o, err
			}
			o.teamID, i = v, ni
		case "--summary":
			v, ni, err := teamFlagValue("queue", args, i)
			if err != nil {
				return o, err
			}
			o.patch.Summary, o.hasSummary, i = v, true, ni
		case "--body":
			v, ni, err := teamFlagValue("queue", args, i)
			if err != nil {
				return o, err
			}
			if v == "-" && stdin != nil {
				raw, err := io.ReadAll(stdin)
				if err != nil {
					return o, err
				}
				v = string(raw)
			}
			o.patch.Body, o.patch.SetBody, o.hasBody, i = v, true, true, ni
		case "--topic":
			v, ni, err := teamFlagValue("queue", args, i)
			if err != nil {
				return o, err
			}
			o.patch.TopicKey, o.patch.SetTopic, o.hasTopic, i = v, true, true, ni
		case "--kind":
			v, ni, err := teamFlagValue("queue", args, i)
			if err != nil {
				return o, err
			}
			o.patch.Kind, o.hasKind, i = v, true, ni
		case "--all":
			o.all = true
		case "--json":
			o.asJSON = true
		case "--framed":
			o.framed = true
		default:
			if strings.HasPrefix(a, "-") {
				return o, fmt.Errorf("team queue: unknown flag %q", a)
			}
			if o.action == "" && (a == "list" || a == "approve" || a == "drop" || a == "edit") {
				o.action = a
			} else {
				o.ids = append(o.ids, normalizeTeamCardPrefix(a))
			}
		}
	}
	if o.action == "" {
		o.action = "list"
	}
	if o.asJSON && o.framed {
		return o, errors.New("team queue: --json cannot be combined with --framed")
	}
	if o.action != "edit" && (o.hasSummary || o.hasBody || o.hasTopic || o.hasKind) {
		return o, errors.New("team queue: --summary, --body, --topic, and --kind are only valid with `queue edit`")
	}
	return o, nil
}

func runTeamQueueIn(dir string, args []string, stdin io.Reader, stdout io.Writer) error {
	o, err := parseTeamQueueArgs(args, stdin)
	if err != nil {
		return err
	}
	action, teamID := o.action, o.teamID
	all, asJSON, framed := o.all, o.asJSON, o.framed
	hasSummary, hasBody, hasTopic, hasKind := o.hasSummary, o.hasBody, o.hasTopic, o.hasKind
	patch, ids := o.patch, o.ids

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	entry, err := resolveConfiguredTeam(ctx, howCwd(), teamID)
	if err != nil {
		return err
	}

	switch action {
	case "list":
		if all || len(ids) > 0 {
			return errors.New("team queue list takes no id prefixes or --all")
		}
		events, err := team.ListQueue(entry.ID)
		if err != nil {
			return err
		}
		if asJSON {
			return encodeTeamJSON(stdout, struct {
				SchemaVersion int          `json:"schema_version"`
				TeamID        string       `json:"team_id"`
				Events        []team.Event `json:"events"`
			}{
				SchemaVersion: jsonout.Version,
				TeamID:        entry.ID,
				Events:        events,
			})
		}
		if len(events) == 0 {
			return writeTeamText(stdout, fmt.Sprintf("deja: team %s manual queue is empty", entry.ID), framed)
		}
		var b strings.Builder
		fmt.Fprintf(&b, "team %s queue (%d pending):\n", entry.ID, len(events))
		for i, ev := range events {
			fmt.Fprintf(&b, "%d. [%s] %s (team:%s)\n", i+1, redact.SafeForDisplay(ev.Kind), redact.SafeForDisplay(ev.Summary), redact.SafeForDisplay(ev.ID))
		}
		return writeTeamText(stdout, b.String(), framed)

	case "approve":
		if !all && len(ids) == 0 {
			return errors.New("team queue approve: pass one or more id prefixes or --all")
		}
		repoRoot := teamRepoContext()
		n, err := team.ApproveQueue(ctx, entry, ids, all, team.WriteOptions{
			Scrub: team.ScrubOptions{RepoRoot: repoRoot},
		})
		if err != nil {
			return err
		}
		if err := index.EnsureTeamIndex(dir, true); err != nil {
			return err
		}
		if asJSON {
			return encodeTeamJSON(stdout, struct {
				SchemaVersion int    `json:"schema_version"`
				TeamID        string `json:"team_id"`
				Approved      int    `json:"approved"`
			}{
				SchemaVersion: jsonout.Version,
				TeamID:        entry.ID,
				Approved:      n,
			})
		}
		fmt.Fprintf(stdout, "deja: approved %d queued card(s) into team %s\n", n, entry.ID)
		return nil

	case "drop":
		if !all && len(ids) == 0 {
			return errors.New("team queue drop: pass one or more id prefixes or --all")
		}
		n, err := team.DropQueue(entry.ID, ids, all)
		if err != nil {
			return err
		}
		if asJSON {
			return encodeTeamJSON(stdout, struct {
				SchemaVersion int    `json:"schema_version"`
				TeamID        string `json:"team_id"`
				Dropped       int    `json:"dropped"`
			}{
				SchemaVersion: jsonout.Version,
				TeamID:        entry.ID,
				Dropped:       n,
			})
		}
		fmt.Fprintf(stdout, "deja: dropped %d queued card(s) from team %s\n", n, entry.ID)
		return nil

	case "edit":
		if all {
			return errors.New("team queue edit does not accept --all")
		}
		if len(ids) != 1 {
			return errors.New("team queue edit requires one queued card id prefix")
		}
		if !hasSummary && !hasBody && !hasTopic && !hasKind {
			return errors.New("team queue edit requires at least one of --summary, --body, --topic, or --kind")
		}
		repoRoot := teamRepoContext()
		ev, err := team.EditQueue(ctx, entry, ids[0], patch, team.WriteOptions{
			Scrub: team.ScrubOptions{RepoRoot: repoRoot},
		})
		if err != nil {
			return err
		}
		if asJSON {
			return encodeTeamJSON(stdout, struct {
				SchemaVersion int        `json:"schema_version"`
				TeamID        string     `json:"team_id"`
				Event         team.Event `json:"event"`
			}{
				SchemaVersion: jsonout.Version,
				TeamID:        entry.ID,
				Event:         ev,
			})
		}
		return writeTeamText(stdout, fmt.Sprintf("deja: updated queued %s card team:%s (%s)", ev.Kind, ev.ID, entry.ID), framed)
	}
	return nil
}

func runTeamLeave(dir string, args []string, stdout io.Writer) error {
	var teamID, posID string
	var purge, asJSON bool
	args = splitKnownValueFlags(args, "--team")
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--team":
			v, ni, err := teamFlagValue("leave", args, i)
			if err != nil {
				return err
			}
			teamID, i = v, ni
		case "--purge":
			purge = true
		case "--json":
			asJSON = true
		default:
			if strings.HasPrefix(a, "-") {
				return fmt.Errorf("team leave: unknown flag %q", a)
			}
			if posID != "" {
				return errors.New("team leave accepts one team id")
			}
			posID = strings.TrimSpace(a)
		}
	}
	if teamID == "" {
		teamID = posID
	}
	if teamID == "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		entry, err := resolveConfiguredTeam(ctx, howCwd(), "")
		if err != nil {
			return err
		}
		teamID = entry.ID
	}

	removed, err := team.LeaveTeam(teamID, purge)
	if err != nil {
		return err
	}
	if err := index.EnsureTeamIndex(dir, true); err != nil {
		return err
	}
	if asJSON {
		return encodeTeamJSON(stdout, struct {
			SchemaVersion int        `json:"schema_version"`
			Purged        bool       `json:"purged"`
			Team          team.Entry `json:"team"`
		}{
			SchemaVersion: jsonout.Version,
			Purged:        purge,
			Team:          removed,
		})
	}
	if purge {
		fmt.Fprintf(stdout, "deja: left team %s and purged local checkout %s\n", removed.ID, removed.LocalDir)
	} else {
		fmt.Fprintf(stdout, "deja: left team %s (local checkout kept at %s)\n", removed.ID, removed.LocalDir)
	}
	return nil
}

func runTeamImportRepo(dir string, args []string, stdout io.Writer) error {
	var teamID, repoDir string
	var asJSON bool
	args = splitKnownValueFlags(args, "--team")
	for i := 0; i < len(args); i++ {
		switch a := args[i]; a {
		case "--team":
			v, ni, err := teamFlagValue("import-repo", args, i)
			if err != nil {
				return err
			}
			teamID, i = v, ni
		case "--json":
			asJSON = true
		default:
			if strings.HasPrefix(a, "-") {
				return fmt.Errorf("team import-repo: unknown flag %q", a)
			}
			if repoDir != "" {
				return errors.New("team import-repo accepts one repository path")
			}
			repoDir = strings.TrimSpace(a)
		}
	}
	if repoDir == "" {
		repoDir = howCwd()
	}
	if repoDir == "" {
		return errors.New("team import-repo: repository directory required")
	}
	absRepo, err := filepath.Abs(repoDir)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	entry, err := resolveConfiguredTeam(ctx, absRepo, teamID)
	if err != nil {
		return err
	}
	report, err := team.ImportLegacyRepo(ctx, entry, absRepo, team.WriteOptions{
		Scrub: team.ScrubOptions{RepoRoot: absRepo},
	})
	if err != nil {
		return err
	}
	_ = team.BindRepoToTeam(ctx, entry.ID, absRepo)
	if err := index.EnsureTeamIndex(dir, true); err != nil {
		return err
	}
	if asJSON {
		return encodeTeamJSON(stdout, struct {
			SchemaVersion int               `json:"schema_version"`
			Report        team.ImportReport `json:"report"`
		}{
			SchemaVersion: jsonout.Version,
			Report:        report,
		})
	}
	fmt.Fprintf(stdout, "deja: imported %d card(s) from %d legacy .deja file(s) into team %s (%d skipped; working tree files left untouched)\n",
		report.Imported, report.FilesRead, report.TeamID, report.Skipped)
	for _, w := range report.Warnings {
		fmt.Fprintf(stdout, "deja: warning: %s\n", w)
	}
	return nil
}
