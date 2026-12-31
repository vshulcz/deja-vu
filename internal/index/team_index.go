package index

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/vshulcz/deja-vu/internal/gitread"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/team"
	"github.com/vshulcz/deja-vu/internal/vault"
)

const (
	teamEntriesFile = "team_entries.json"
	teamSourcesFile = "team_sources.json"
	teamSidecarVer  = 1

	// TeamRankVerified boosts non-stale verified team cards.
	TeamRankVerified = 1.35
	// TeamRankUnverified gently discounts unverified team drafts relative to verified cards.
	TeamRankUnverified = 0.85
	// TeamRankStale demotes cards whose referenced HEAD blobs changed or disappeared.
	TeamRankStale = 0.45
)

// TeamEntryRecord stores a materialized team card alongside its owning team display metadata.
type TeamEntryRecord struct {
	team.Card
	TeamName string `json:"team_name,omitempty"`
}

// TeamSourceStamp captures mtime/size identity of one shard or manifest file.
type TeamSourceStamp struct {
	TeamID  string `json:"team_id"`
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	ModNano int64  `json:"mod_nano"`
}

type teamEntriesSidecar struct {
	V       int               `json:"v"`
	BuiltAt string            `json:"built_at"`
	Entries []TeamEntryRecord `json:"entries"`
}

type teamSourcesSidecar struct {
	V          int               `json:"v"`
	ConfigPath string            `json:"config_path,omitempty"`
	ConfigSize int64             `json:"config_size,omitempty"`
	ConfigMod  int64             `json:"config_mod_nano,omitempty"`
	Manifests  []TeamSourceStamp `json:"manifests,omitempty"`
	Shards     []TeamSourceStamp `json:"shards,omitempty"`
}

// TeamQueryOptions controls team-card filtering, gating, staleness checks, and ranking.
type TeamQueryOptions struct {
	Query             string
	Regex             string
	Scope             string
	Mode              string
	RepoDir           string
	Project           string
	TeamID            string
	Files             []string
	Kinds             []string
	VerifiedOnly      bool
	IncludeUnverified bool
	Limit             int
	Now               time.Time
}

// TeamHit represents one scored and staleness-checked team card matching a query.
type TeamHit struct {
	TeamEntryRecord
	BaseScore float64 `json:"base_score"`
	Score     float64 `json:"score"`
	FileMatch bool    `json:"file_match,omitempty"`
}

// TeamQueryResult holds matched team cards sorted by descending Score.
type TeamQueryResult struct {
	Hits       []TeamHit
	Total      int
	TeamID     string
	ProjectKey string
}

func ensureTeamVaultUnlocked(dir string) error {
	if strings.TrimSpace(dir) == "" {
		if vault.IsLocked("") {
			return vault.ErrLocked
		}
		dir = DefaultDir()
	}
	canon := canonicalVaultDir(dir)
	if vault.IsLocked(canon) {
		return vault.ErrLocked
	}
	return ensureVaultUnlocked(dir)
}

// EnsureTeamIndex incrementally updates or rebuilds <index-dir>/team_entries.json
// and team_sources.json from configured team shards when sources change.
func EnsureTeamIndex(dir string, force bool) error {
	return EnsureTeamIndexAt(dir, force, time.Now().UTC())
}

var teamIndexProcLocks sync.Map

func teamIndexLockTarget(dir string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(dir)))
	return filepath.Join(team.StateDir("team-index"), hex.EncodeToString(sum[:8]))
}

func lockTeamIndex(dir string) (func(), error) {
	cleanDir := filepath.Clean(dir)
	val, _ := teamIndexProcLocks.LoadOrStore(cleanDir, &sync.Mutex{})
	mu, ok := val.(*sync.Mutex)
	if !ok {
		return nil, fmt.Errorf("team index lock entry for %s has unexpected type %T", cleanDir, val)
	}
	mu.Lock()
	unlockFile, lockErr := lockDir(teamIndexLockTarget(cleanDir))
	if lockErr != nil {
		mu.Unlock()
		return nil, lockErr
	}
	return func() {
		if unlockFile != nil {
			unlockFile()
		}
		mu.Unlock()
	}, nil
}

func tryLockTeamIndex(dir string) (func(), bool, error) {
	cleanDir := filepath.Clean(dir)
	val, _ := teamIndexProcLocks.LoadOrStore(cleanDir, &sync.Mutex{})
	mu, ok := val.(*sync.Mutex)
	if !ok {
		return nil, false, fmt.Errorf("team index lock entry for %s has unexpected type %T", cleanDir, val)
	}
	if !mu.TryLock() {
		return nil, false, nil
	}
	unlockFile, locked, lockErr := tryLockDir(teamIndexLockTarget(cleanDir))
	if lockErr != nil || !locked {
		mu.Unlock()
		return nil, false, lockErr
	}
	return func() {
		if unlockFile != nil {
			unlockFile()
		}
		mu.Unlock()
	}, true, nil
}

func validateTeamManifest(localDir, teamID string) error {
	_, err := team.LoadManifest(localDir)
	if err == nil || errors.Is(err, team.ErrManifestNotFound) || errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if strings.TrimSpace(teamID) != "" {
		return fmt.Errorf("load manifest for team %s: %w", teamID, err)
	}
	return fmt.Errorf("load team manifest: %w", err)
}

func resolveTeamRepoKey(ctx context.Context, repoDir, localDir, teamID string) (string, error) {
	manifest, err := team.LoadManifest(localDir)
	if err != nil {
		if vErr := validateTeamManifest(localDir, teamID); vErr != nil {
			return "", vErr
		}
		manifest = nil
	}
	pk, _, _ := team.ResolveProjectKey(ctx, repoDir, manifest)
	return pk, nil
}

// EnsureTeamIndexAt behaves like EnsureTeamIndex with an explicit evaluation clock.
func EnsureTeamIndexAt(dir string, force bool, now time.Time) error {
	return ensureTeamIndexAt(dir, force, now, false, false)
}

// EnsureTeamIndexNoWait updates team sidecars only when both index and team
// locks are immediately available, returning nil when another process holds them.
func EnsureTeamIndexNoWait(dir string, force bool) error {
	return ensureTeamIndexNoWaitAt(dir, force, time.Now().UTC())
}

func ensureTeamIndexNoWaitAt(dir string, force bool, now time.Time) error {
	return ensureTeamIndexAt(dir, force, now, false, true)
}

func ensureTeamIndexLocked(dir string, force bool) error {
	return ensureTeamIndexAt(dir, force, time.Now().UTC(), true, false)
}

func ensureTeamIndexAt(dir string, force bool, now time.Time, holdsIndexLock, noWait bool) error {
	if dir == "" {
		dir = DefaultDir()
	}
	dir = filepath.Clean(dir)
	if err := ensureTeamVaultUnlocked(dir); err != nil {
		return err
	}
	cfg, err := team.LoadTeamsConfig()
	if err != nil {
		return err
	}
	entriesPath := filepath.Join(dir, teamEntriesFile)
	sourcesPath := filepath.Join(dir, teamSourcesFile)
	if len(cfg.Teams) == 0 && !indexFileExists(entriesPath) && !indexFileExists(sourcesPath) {
		return nil
	}
	curSources, err := collectTeamSources(cfg)
	if err != nil {
		return err
	}

	if !force {
		if prev, sErr := readTeamSources(sourcesPath); sErr == nil && teamSourcesEqual(prev, curSources) {
			if _, eErr := readTeamEntries(entriesPath); eErr == nil {
				return nil
			}
		}
	}

	if !holdsIndexLock {
		if noWait {
			unlockIdx, ok, idxErr := tryLockDir(dir)
			if idxErr != nil {
				return idxErr
			}
			if !ok {
				return nil
			}
			defer unlockIdx()
		} else {
			unlockIdx, idxErr := lockDir(dir)
			if idxErr != nil {
				return idxErr
			}
			defer unlockIdx()
		}
	}
	if noWait {
		unlock, ok, lockErr := tryLockTeamIndex(dir)
		if lockErr != nil {
			return lockErr
		}
		if !ok {
			return nil
		}
		defer unlock()
	} else {
		unlock, lockErr := lockTeamIndex(dir)
		if lockErr != nil {
			return lockErr
		}
		defer unlock()
	}

	lockedCfg, cfgErr := team.LoadTeamsConfig()
	if cfgErr != nil {
		return cfgErr
	}
	lockedSources, curErr := collectTeamSources(lockedCfg)
	if curErr != nil {
		return curErr
	}
	if !force {
		if prev, sErr := readTeamSources(sourcesPath); sErr == nil && teamSourcesEqual(prev, lockedSources) {
			if _, eErr := readTeamEntries(entriesPath); eErr == nil {
				return nil
			}
		}
	}

	entries, err := materializeTeamEntries(lockedCfg, now)
	if err != nil {
		return err
	}
	if mkErr := mkdirIndexAll(dir); mkErr != nil {
		return mkErr
	}
	entriesData, err := json.MarshalIndent(teamEntriesSidecar{
		V:       teamSidecarVer,
		BuiltAt: now.UTC().Format(time.RFC3339Nano),
		Entries: entries,
	}, "", "  ")
	if err != nil {
		return err
	}
	if wErr := writeSealedFileAtomic(entriesPath, append(entriesData, '\n')); wErr != nil {
		return wErr
	}
	sourcesData, err := json.MarshalIndent(lockedSources, "", "  ")
	if err != nil {
		return err
	}
	return writeSealedFileAtomic(sourcesPath, append(sourcesData, '\n'))
}

// LoadTeamEntries reads the materialized team entries from <index-dir>/team_entries.json.
func LoadTeamEntries(dir string) ([]TeamEntryRecord, error) {
	if dir == "" {
		dir = DefaultDir()
	}
	if err := ensureTeamVaultUnlocked(dir); err != nil {
		return nil, err
	}
	sc, err := readTeamEntries(filepath.Join(dir, teamEntriesFile))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return sc.Entries, nil
}

func indexFileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// EvaluateCardStaleness checks referenced Files[].Blob values against HEAD in repoDir.
func EvaluateCardStaleness(ctx context.Context, repoDir string, card *team.Card) bool {
	if card == nil || len(card.Files) == 0 || strings.TrimSpace(repoDir) == "" {
		if card != nil {
			card.Stale = false
			card.StaleFiles = nil
		}
		return false
	}
	cards := []team.Card{*card}
	EvaluateCardsStaleness(ctx, repoDir, cards)
	card.Stale = cards[0].Stale
	card.StaleFiles = cards[0].StaleFiles
	return card.Stale
}

// EvaluateCardsStaleness batch-checks Files[].Blob against current git HEAD blobs.
func EvaluateCardsStaleness(ctx context.Context, repoDir string, cards []team.Card) {
	if strings.TrimSpace(repoDir) == "" || len(cards) == 0 {
		return
	}
	var wantPaths []string
	seen := map[string]bool{}
	for i := range cards {
		card := &cards[i]
		card.Stale = false
		card.StaleFiles = nil
		for _, f := range card.Files {
			if strings.TrimSpace(f.Blob) == "" {
				continue
			}
			p := cleanRepoPath(f.Path)
			if p != "" && !seen[p] {
				seen[p] = true
				wantPaths = append(wantPaths, p)
			}
		}
	}
	if len(wantPaths) == 0 {
		return
	}
	rootOut, err := gitread.Command(ctx, "-C", repoDir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return
	}
	root := strings.TrimSpace(string(rootOut))
	if root == "" {
		return
	}
	if headErr := gitread.Command(ctx, "-C", root, "rev-parse", "--verify", "-q", "HEAD").Run(); headErr != nil {
		return
	}
	sort.Strings(wantPaths)
	args := append([]string{"-C", root, "ls-tree", "-z", "HEAD", "--"}, wantPaths...)
	out, err := gitread.Command(ctx, args...).Output()
	if err != nil {
		return
	}
	headBlobs := parseGitLSTreeBlobs(out)
	for i := range cards {
		card := &cards[i]
		var staleSeen map[string]bool
		for _, f := range card.Files {
			if strings.TrimSpace(f.Blob) == "" {
				continue
			}
			p := cleanRepoPath(f.Path)
			if headBlobs[p] != f.Blob {
				card.Stale = true
				if staleSeen == nil {
					staleSeen = make(map[string]bool)
				}
				if p != "" && !staleSeen[p] {
					staleSeen[p] = true
					card.StaleFiles = append(card.StaleFiles, p)
				}
			}
		}
	}
}

// CardRankMultiplier returns the Stage 2 team ranking factor for a card.
func CardRankMultiplier(c team.Card) float64 {
	if c.Stale {
		return TeamRankStale
	}
	if c.Status == team.StatusUnverified {
		return TeamRankUnverified
	}
	return TeamRankVerified
}

// ApplyTeamRankBoost scales a raw text match score by CardRankMultiplier.
func ApplyTeamRankBoost(base float64, c team.Card) float64 {
	return base * CardRankMultiplier(c)
}

// FormatCardStatusBadge formats concise verification and staleness markers for CLI/MCP/TUI.
func FormatCardStatusBadge(c team.Card) string {
	status := c.Status
	if status == "" {
		status = team.StatusVerified
	}
	if c.Stale {
		return "[" + status + "] [stale]"
	}
	return "[" + status + "]"
}

// QueryTeamCards searches indexed team cards honoring scope, project/team isolation,
// unverified gating, HEAD staleness checks, and confidence/staleness rank multipliers.
func QueryTeamCards(ctx context.Context, dir string, opts TeamQueryOptions) (TeamQueryResult, error) {
	scope, err := query.ValidateScope(opts.Scope)
	if err != nil {
		return TeamQueryResult{}, err
	}
	if scope == query.ScopePersonal {
		return TeamQueryResult{}, nil
	}
	if dir == "" {
		dir = DefaultDir()
	}
	if vErr := ensureTeamVaultUnlocked(dir); vErr != nil {
		return TeamQueryResult{}, vErr
	}

	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	cfg, err := team.LoadTeamsConfig()
	if err != nil {
		return TeamQueryResult{}, err
	}
	if len(cfg.Teams) == 0 {
		return TeamQueryResult{}, nil
	}

	if idxErr := ensureTeamIndexNoWaitAt(dir, false, now); idxErr != nil && !Unwritable(idxErr) {
		return TeamQueryResult{}, idxErr
	}
	entries, err := loadOrMaterializeEntries(dir, cfg, now)
	if err != nil {
		return TeamQueryResult{}, err
	}
	if len(entries) == 0 {
		return TeamQueryResult{}, nil
	}

	allowedTeamID, targetProjectKey, teamFilterName, err := resolveTeamQueryScope(ctx, cfg, entries, opts)
	if err != nil {
		return TeamQueryResult{}, err
	}

	var re *regexp.Regexp
	if strings.TrimSpace(opts.Regex) != "" {
		re, err = regexp.Compile("(?i)" + opts.Regex)
		if err != nil {
			return TeamQueryResult{}, fmt.Errorf("invalid regex %q: %w", opts.Regex, err)
		}
	}

	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	queryText := strings.TrimSpace(opts.Query)
	terms, phrases := query.QueryParts(queryText)
	queryFileCands := extractQueryFileCandidates(queryText)
	var allFiles []string
	for _, f := range opts.Files {
		if cf := cleanRepoPath(f); cf != "" {
			allFiles = append(allFiles, cf)
		}
	}
	allFiles = append(allFiles, queryFileCands...)

	type candidate struct {
		rec        TeamEntryRecord
		baseScore  float64
		fileMatch  bool
		errorMatch bool
	}
	var cands []candidate
	for _, rec := range entries {
		if allowedTeamID != "" && rec.TeamID != allowedTeamID {
			continue
		}
		if !matchesTeamProject(rec.ProjectKey, targetProjectKey, opts.Project) {
			continue
		}
		if rec.Expired || team.IsExpiredHandoff(rec.Card, now) {
			continue
		}
		exactFile := matchCardFiles(rec.Card, allFiles)
		exactSig, errMatch := matchCardErrorDetail(rec.Card, queryText, mode)
		if !allowCardForQuery(rec.Card, opts, mode, exactFile, errMatch) {
			continue
		}
		score, matched := scoreCardMatch(rec.Card, mode, queryText, terms, phrases, re, allFiles, exactFile, exactSig, errMatch)
		if !matched {
			continue
		}
		cands = append(cands, candidate{
			rec:        rec,
			baseScore:  score,
			fileMatch:  exactFile,
			errorMatch: errMatch,
		})
	}
	if len(cands) == 0 {
		return TeamQueryResult{TeamID: teamFilterName, ProjectKey: targetProjectKey}, nil
	}

	if opts.RepoDir != "" {
		cards := make([]team.Card, len(cands))
		for i, c := range cands {
			cards[i] = c.rec.Card
		}
		EvaluateCardsStaleness(ctx, opts.RepoDir, cards)
		for i := range cands {
			cands[i].rec.Stale = cards[i].Stale
			cands[i].rec.StaleFiles = cards[i].StaleFiles
		}
	}

	hits := make([]TeamHit, 0, len(cands))
	for _, c := range cands {
		hits = append(hits, TeamHit{
			TeamEntryRecord: c.rec,
			BaseScore:       c.baseScore,
			Score:           ApplyTeamRankBoost(c.baseScore, c.rec.Card),
			FileMatch:       c.fileMatch,
		})
	}
	slices.SortFunc(hits, func(a, b TeamHit) int {
		if a.Score != b.Score {
			if a.Score > b.Score {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(b.UpdatedTS, a.UpdatedTS); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	total := len(hits)
	if opts.Limit > 0 && len(hits) > opts.Limit {
		hits = hits[:opts.Limit]
	}
	return TeamQueryResult{
		Hits:       hits,
		Total:      total,
		TeamID:     teamFilterName,
		ProjectKey: targetProjectKey,
	}, nil
}

// LookupTeamCard retrieves a single active team card by full ID or unambiguous prefix.
func LookupTeamCard(ctx context.Context, dir, idOrPrefix, repoDir, teamOverride string) (*TeamEntryRecord, error) {
	return lookupTeamCardAt(ctx, dir, idOrPrefix, repoDir, teamOverride, time.Now().UTC())
}

func lookupTeamCardAt(ctx context.Context, dir, idOrPrefix, repoDir, teamOverride string, now time.Time) (*TeamEntryRecord, error) {
	if err := ensureTeamVaultUnlocked(dir); err != nil {
		return nil, err
	}
	if dir == "" {
		dir = DefaultDir()
	}
	cfg, err := team.LoadTeamsConfig()
	if err != nil {
		return nil, err
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if idxErr := ensureTeamIndexNoWaitAt(dir, false, now); idxErr != nil && !Unwritable(idxErr) {
		return nil, idxErr
	}
	entries, err := loadOrMaterializeEntries(dir, cfg, now)
	if err != nil {
		return nil, err
	}
	needle := strings.TrimSpace(idOrPrefix)
	if needle == "" {
		return nil, errors.New("missing team card ID")
	}
	var allowedTeamID string
	if strings.TrimSpace(teamOverride) != "" {
		entry, ok := team.FindTeam(cfg, teamOverride)
		if !ok {
			return nil, fmt.Errorf("unknown team %q", teamOverride)
		}
		allowedTeamID = entry.ID
	} else if repoDir != "" {
		tID, _, _, sErr := resolveTeamQueryScope(ctx, cfg, entries, TeamQueryOptions{RepoDir: repoDir})
		if sErr != nil {
			return nil, sErr
		}
		if tID != "" {
			allowedTeamID = tID
		}
	}

	var prefixMatches []TeamEntryRecord
	for _, rec := range entries {
		if allowedTeamID != "" && rec.TeamID != allowedTeamID {
			continue
		}
		if rec.Expired || team.IsExpiredHandoff(rec.Card, now) {
			continue
		}
		if rec.ID == needle {
			cp := rec
			if repoDir != "" {
				EvaluateCardStaleness(ctx, repoDir, &cp.Card)
			}
			return &cp, nil
		}
		if strings.HasPrefix(rec.ID, needle) {
			prefixMatches = append(prefixMatches, rec)
		}
	}
	if len(prefixMatches) == 1 {
		cp := prefixMatches[0]
		if repoDir != "" {
			EvaluateCardStaleness(ctx, repoDir, &cp.Card)
		}
		return &cp, nil
	}
	if len(prefixMatches) > 1 {
		return nil, fmt.Errorf("card ID prefix %q matches %d cards; pass more characters", needle, len(prefixMatches))
	}
	return nil, fmt.Errorf("team card %q not found", needle)
}

func collectTeamSources(cfg team.TeamsConfig) (teamSourcesSidecar, error) {
	sc := teamSourcesSidecar{
		V:          teamSidecarVer,
		ConfigPath: team.TeamsConfigPath(),
	}
	if fi, err := os.Stat(sc.ConfigPath); err == nil {
		sc.ConfigSize = fi.Size()
		sc.ConfigMod = fi.ModTime().UnixNano()
	}

	teamsSorted := slices.Clone(cfg.Teams)
	slices.SortFunc(teamsSorted, func(a, b team.Entry) int {
		return cmp.Compare(a.ID, b.ID)
	})
	for _, t := range teamsSorted {
		if t.LocalDir == "" {
			continue
		}
		mPath := filepath.Join(t.LocalDir, "manifest.json")
		if fi, err := os.Stat(mPath); err == nil {
			sc.Manifests = append(sc.Manifests, TeamSourceStamp{
				TeamID:  t.ID,
				Path:    mPath,
				Size:    fi.Size(),
				ModNano: fi.ModTime().UnixNano(),
			})
		}
		shardsDir := filepath.Join(t.LocalDir, "shards")
		ents, err := os.ReadDir(shardsDir)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return teamSourcesSidecar{}, err
		}
		for _, e := range ents {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}
			p := filepath.Join(shardsDir, e.Name())
			if fi, sErr := os.Stat(p); sErr == nil {
				sc.Shards = append(sc.Shards, TeamSourceStamp{
					TeamID:  t.ID,
					Path:    p,
					Size:    fi.Size(),
					ModNano: fi.ModTime().UnixNano(),
				})
			}
		}
	}
	sortStamps(sc.Manifests)
	sortStamps(sc.Shards)
	return sc, nil
}

func sortStamps(stamps []TeamSourceStamp) {
	slices.SortFunc(stamps, func(a, b TeamSourceStamp) int {
		if c := cmp.Compare(a.TeamID, b.TeamID); c != 0 {
			return c
		}
		return cmp.Compare(a.Path, b.Path)
	})
}

func teamSourcesEqual(a, b teamSourcesSidecar) bool {
	return a.V == b.V &&
		a.ConfigPath == b.ConfigPath &&
		a.ConfigSize == b.ConfigSize &&
		a.ConfigMod == b.ConfigMod &&
		slices.Equal(a.Manifests, b.Manifests) &&
		slices.Equal(a.Shards, b.Shards)
}

func materializeTeamEntries(cfg team.TeamsConfig, now time.Time) ([]TeamEntryRecord, error) {
	var all []TeamEntryRecord
	for _, entry := range cfg.Teams {
		if strings.TrimSpace(entry.LocalDir) == "" {
			continue
		}
		if mErr := validateTeamManifest(entry.LocalDir, entry.ID); mErr != nil {
			return nil, mErr
		}
		rep, err := team.ReplayDir(entry.LocalDir, team.ReplayOptions{Now: now})
		if err != nil {
			return nil, fmt.Errorf("replay team %s: %w", entry.ID, err)
		}
		name := entry.Name
		if name == "" {
			name = entry.ID
		}
		for _, c := range rep.Cards {
			if c.TeamID == "" {
				c.TeamID = entry.ID
			}
			all = append(all, TeamEntryRecord{
				Card:     c,
				TeamName: name,
			})
		}
	}
	slices.SortFunc(all, func(a, b TeamEntryRecord) int {
		if c := cmp.Compare(a.TeamID, b.TeamID); c != 0 {
			return c
		}
		if c := cmp.Compare(a.ProjectKey, b.ProjectKey); c != 0 {
			return c
		}
		if c := cmp.Compare(b.UpdatedTS, a.UpdatedTS); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return all, nil
}

func loadOrMaterializeEntries(dir string, cfg team.TeamsConfig, now time.Time) ([]TeamEntryRecord, error) {
	curSources, curErr := collectTeamSources(cfg)
	prevSources, sErr := readTeamSources(filepath.Join(dir, teamSourcesFile))
	if errors.Is(sErr, vault.ErrLocked) || errors.Is(sErr, vault.ErrKeyUnavailable) {
		return nil, sErr
	}
	sc, pErr := readTeamEntries(filepath.Join(dir, teamEntriesFile))
	if errors.Is(pErr, vault.ErrLocked) || errors.Is(pErr, vault.ErrKeyUnavailable) {
		return nil, pErr
	}
	if curErr == nil && sErr == nil && pErr == nil && teamSourcesEqual(prevSources, curSources) {
		return sc.Entries, nil
	}
	return materializeTeamEntries(cfg, now)
}

func readTeamEntries(p string) (teamEntriesSidecar, error) {
	raw, err := readIndexBytes(p)
	if err != nil {
		return teamEntriesSidecar{}, err
	}
	var sc teamEntriesSidecar
	if err := json.Unmarshal(raw, &sc); err != nil {
		return teamEntriesSidecar{}, err
	}
	if sc.V != teamSidecarVer {
		return teamEntriesSidecar{}, fmt.Errorf("unexpected team entries version %d", sc.V)
	}
	return sc, nil
}

func readTeamSources(p string) (teamSourcesSidecar, error) {
	raw, err := readIndexBytes(p)
	if err != nil {
		return teamSourcesSidecar{}, err
	}
	var sc teamSourcesSidecar
	if err := json.Unmarshal(raw, &sc); err != nil {
		return teamSourcesSidecar{}, err
	}
	if sc.V != teamSidecarVer {
		return teamSourcesSidecar{}, fmt.Errorf("unexpected team sources version %d", sc.V)
	}
	return sc, nil
}

func resolveTeamQueryScope(ctx context.Context, cfg team.TeamsConfig, entries []TeamEntryRecord, opts TeamQueryOptions) (teamID, projectKey, teamDisplay string, err error) {
	if strings.TrimSpace(opts.TeamID) != "" {
		entry, ok := team.FindTeam(cfg, opts.TeamID)
		if !ok {
			return "", "", "", fmt.Errorf("unknown team %q", opts.TeamID)
		}
		teamID = entry.ID
		teamDisplay = entry.ID
		if opts.RepoDir != "" && strings.TrimSpace(opts.Project) == "" {
			pk, mErr := resolveTeamRepoKey(ctx, opts.RepoDir, entry.LocalDir, entry.ID)
			if mErr != nil {
				return "", "", "", mErr
			}
			projectKey = pk
		}
		return teamID, projectKey, teamDisplay, nil
	}

	if strings.TrimSpace(opts.RepoDir) != "" {
		rawKey, _, _ := team.ResolveProjectKey(ctx, opts.RepoDir, nil)
		// First prefer a team whose manifest project_aliases explicitly rewrites this repo.
		for _, t := range cfg.Teams {
			aliasedKey, mErr := resolveTeamRepoKey(ctx, opts.RepoDir, t.LocalDir, t.ID)
			if mErr != nil {
				return "", "", "", mErr
			}
			if rawKey != "" && aliasedKey != "" && aliasedKey != rawKey {
				return t.ID, aliasedKey, t.ID, nil
			}
		}
		if entry, ok := team.ResolveTeamForRepo(ctx, cfg, opts.RepoDir, ""); ok {
			pk, mErr := resolveTeamRepoKey(ctx, opts.RepoDir, entry.LocalDir, entry.ID)
			if mErr != nil {
				return "", "", "", mErr
			}
			return entry.ID, pk, entry.ID, nil
		}
		// Next prefer a team holding indexed cards for the resolved project key when unbound.
		for _, t := range cfg.Teams {
			pk, mErr := resolveTeamRepoKey(ctx, opts.RepoDir, t.LocalDir, t.ID)
			if mErr != nil {
				return "", "", "", mErr
			}
			if pk == "" {
				continue
			}
			for _, rec := range entries {
				if rec.TeamID == t.ID && rec.ProjectKey == pk {
					return t.ID, pk, t.ID, nil
				}
			}
		}
		if rawKey != "" {
			return "", rawKey, "", nil
		}
	}
	return "", "", "", nil
}

func matchesTeamProject(cardProjectKey, resolvedProjectKey, explicitProject string) bool {
	if p := strings.TrimSpace(explicitProject); p != "" {
		np := strings.ToLower(strings.TrimSuffix(team.NormalizeRemoteURL(p, nil), ".git"))
		ck := strings.ToLower(cardProjectKey)
		if np != "" && ck == np {
			return true
		}
		if strings.EqualFold(cardProjectKey, p) {
			return true
		}
		return strings.HasSuffix(ck, "/"+strings.ToLower(strings.TrimPrefix(p, "/")))
	}
	if resolvedProjectKey != "" {
		return strings.EqualFold(cardProjectKey, resolvedProjectKey)
	}
	return true
}

func allowCardForQuery(card team.Card, opts TeamQueryOptions, mode string, exactFile, errMatch bool) bool {
	if len(opts.Kinds) > 0 && !slices.Contains(opts.Kinds, card.Kind) {
		return false
	}
	if opts.VerifiedOnly && card.Status != team.StatusVerified {
		return false
	}
	if card.Status != team.StatusUnverified || opts.IncludeUnverified {
		return true
	}
	switch mode {
	case "recall", "how", "orient", "handoff", "team-search":
		return false
	case "blame", "review":
		return exactFile
	case "fix":
		return errMatch || exactFile
	default:
		return exactFile || errMatch
	}
}

func cleanRepoPath(p string) string {
	p = filepath.ToSlash(strings.TrimSpace(p))
	p = strings.Trim(p, `"'`+"`()[]{}:,")
	p = strings.TrimPrefix(p, "./")
	return p
}

func extractQueryFileCandidates(q string) []string {
	var out []string
	for field := range strings.FieldsSeq(q) {
		cand := cleanRepoPath(field)
		if cand == "" || strings.ContainsAny(cand, "<>") || strings.HasPrefix(cand, "[") || cand == "(eval)" {
			continue
		}
		if strings.Contains(cand, "/") || (strings.Contains(cand, ".") && !strings.HasSuffix(cand, ".")) {
			out = append(out, cand)
		}
	}
	return out
}

func matchCardFiles(card team.Card, files []string) bool {
	if len(card.Files) == 0 || len(files) == 0 {
		return false
	}
	for _, ref := range card.Files {
		cp := cleanRepoPath(ref.Path)
		if cp == "" {
			continue
		}
		for _, want := range files {
			if want == "" {
				continue
			}
			if cp == want || strings.HasSuffix(want, "/"+cp) || strings.HasSuffix(cp, "/"+want) {
				return true
			}
		}
	}
	return false
}

func normalizeErrorSig(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

var fixBoilerplateTokens = map[string]bool{
	"traceback":        true,
	"most":             true,
	"recent":           true,
	"call":             true,
	"last":             true,
	"file":             true,
	"line":             true,
	"string":           true,
	"stdin":            true,
	"eval":             true,
	"module":           true,
	"error":            true,
	"invalid":          true,
	"syntax":           true,
	"syntaxerror":      true,
	"indentationerror": true,
	"taberror":         true,
	"unexpected":       true,
	"eof":              true,
	"while":            true,
	"parsing":          true,
	"token":            true,
	"command":          true,
	"failed":           true,
	"exit":             true,
	"status":           true,
	"code":             true,
	"goroutine":        true,
	"running":          true,
	"fail":             true,
}

func isFixBoilerplateToken(tok string) bool {
	tok = strings.ToLower(strings.TrimSpace(tok))
	if tok == "" || fixBoilerplateTokens[tok] {
		return true
	}
	for i := range len(tok) {
		if tok[i] < '0' || tok[i] > '9' {
			return false
		}
	}
	return true
}

func distinctiveFixTokens(terms []string) []string {
	var out []string
	seen := make(map[string]bool, len(terms))
	for _, t := range terms {
		low := strings.ToLower(strings.TrimSpace(t))
		if isFixBoilerplateToken(low) || seen[low] {
			continue
		}
		seen[low] = true
		out = append(out, t)
	}
	return out
}

func trimErrorDiagPrefix(nl string) string {
	for _, prefix := range []string{"fail: ", "error: ", "fatal: ", "panic: "} {
		if rest, ok := strings.CutPrefix(nl, prefix); ok {
			return strings.TrimSpace(rest)
		}
	}
	return nl
}

func matchCardErrorDetail(card team.Card, q, mode string) (exactSig, errMatch bool) {
	if (card.Kind != team.KindFix && card.Kind != team.KindGotcha) || strings.TrimSpace(q) == "" {
		return false, false
	}
	nq := normalizeErrorSig(q)
	if nq == "" {
		return false, false
	}
	hay := normalizeErrorSig(strings.Join([]string{card.Summary, card.Body, strings.Join(card.Commands, " ")}, "\n"))
	if strings.Contains(hay, nq) {
		return true, true
	}
	for line := range strings.SplitSeq(q, "\n") {
		nl := normalizeErrorSig(line)
		if len(nl) >= 12 && strings.Contains(hay, nl) {
			return true, true
		}
		if trimmed := trimErrorDiagPrefix(nl); trimmed != nl && len(trimmed) >= 12 && strings.Contains(hay, trimmed) {
			return true, true
		}
	}
	if mode != "fix" {
		return false, false
	}
	terms, _ := query.QueryParts(q)
	if dt := distinctiveFixTokens(terms); len(dt) >= 3 && query.MatchesParts(hay, dt, nil, nil) {
		return false, true
	}
	for line := range strings.SplitSeq(q, "\n") {
		lt, lp := query.QueryParts(line)
		dlt := distinctiveFixTokens(lt)
		var validPhrases []string
		for _, p := range lp {
			if len(distinctiveFixTokens(strings.Fields(p))) >= 2 {
				validPhrases = append(validPhrases, p)
			}
		}
		if (len(dlt) >= 3 || len(validPhrases) >= 1) && query.MatchesParts(hay, dlt, validPhrases, nil) {
			return false, true
		}
	}
	return false, false
}

func scoreCardMatch(card team.Card, mode, rawQuery string, terms, phrases []string, re *regexp.Regexp, files []string, exactFile, exactSig, errMatch bool) (float64, bool) {
	fileStrings := make([]string, len(card.Files))
	for i, f := range card.Files {
		fileStrings[i] = f.Path
	}
	titleText := strings.Join([]string{card.Kind, card.TopicKey, card.Summary}, "\n")
	fullText := strings.Join([]string{
		card.Kind,
		card.TopicKey,
		card.Summary,
		card.Body,
		strings.Join(fileStrings, "\n"),
		strings.Join(card.Commands, "\n"),
	}, "\n")

	if re != nil && !re.MatchString(fullText) {
		return 0, false
	}

	if mode == "fix" && !exactSig && !exactFile {
		if len(card.Files) > 0 && len(files) > 0 && !matchCardFiles(card, files) {
			return 0, false
		}
		if rawQuery != "" && len(distinctiveFixTokens(terms)) < 3 && len(phrases) == 0 {
			return 0, false
		}
	}

	if rawQuery == "" {
		if len(files) > 0 && !exactFile && !matchCardFiles(card, files) {
			if card.Status == team.StatusVerified {
				summaryBody := strings.ToLower(card.Summary + "\n" + card.Body)
				for _, want := range files {
					if !strings.Contains(want, "/") && !strings.Contains(want, ".") {
						continue
					}
					if strings.Contains(summaryBody, strings.ToLower(want)) {
						return 0.85, true
					}
				}
			}
			return 0, false
		}
		base := 1.0
		if exactFile {
			base += 0.35
		}
		return base, true
	}

	fixFallback := mode == "fix" && (exactSig || errMatch)
	if len(terms) == 0 && len(phrases) == 0 {
		if !strings.Contains(strings.ToLower(fullText), strings.ToLower(rawQuery)) && !exactFile && !fixFallback {
			return 0, false
		}
		base := 1.0
		if exactFile {
			base += 0.35
		}
		if mode == "fix" && exactSig {
			base += 0.75
		}
		return base, true
	}

	matchedAll := query.MatchesParts(fullText, terms, phrases, nil)
	if !matchedAll && !exactFile && !fixFallback {
		return 0, false
	}

	if !matchedAll && !exactFile && mode == "fix" && !exactSig && errMatch {
		return 0.9, true
	}

	base := 1.0
	if query.MatchesParts(titleText, terms, phrases, nil) {
		base += 0.5
	}
	if exactFile {
		base += 0.35
	}
	if mode == "fix" && exactSig {
		base += 0.75
	}
	return base, true
}

func parseGitLSTreeBlobs(out []byte) map[string]string {
	res := make(map[string]string)
	for rec := range strings.SplitSeq(string(out), "\x00") {
		if rec == "" {
			continue
		}
		tab := strings.IndexByte(rec, '\t')
		if tab <= 0 {
			continue
		}
		meta := strings.Fields(rec[:tab])
		if len(meta) < 3 {
			continue
		}
		path := cleanRepoPath(rec[tab+1:])
		if path != "" {
			res[path] = meta[2]
		}
	}
	return res
}
