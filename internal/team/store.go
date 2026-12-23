package team

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/ospaths"
	"github.com/vshulcz/deja-vu/internal/vault"
)

// ErrManifestNotFound reports that <teamDir>/manifest.json is absent.
var ErrManifestNotFound = errors.New("team manifest not found")

var advisoryProcLocks sync.Map

const (
	envTeamsFile     = "DEJA_TEAMS_FILE"
	envTeamsDir      = "DEJA_TEAMS_DIR"
	envTeamDir       = "DEJA_TEAM_DIR"
	envTeamStateDir  = "DEJA_TEAM_STATE_DIR"
	maxScanTokenSize = 1024 * 1024
)

// Entry registers a joined team checkout in ~/.config/deja/teams.json.
type Entry struct {
	ID         string   `json:"id"`
	Name       string   `json:"name,omitempty"`
	Remote     string   `json:"remote,omitempty"`
	LocalDir   string   `json:"local_dir"`
	MemberID   string   `json:"member_id"`
	Mode       string   `json:"mode,omitempty"`
	LastSyncTS string   `json:"last_sync_ts,omitempty"`
	Projects   []string `json:"projects,omitempty"`
	RepoRoots  []string `json:"repo_roots,omitempty"`
}

// QueueEditPatch updates fields on a queued manual-mode event before approval.
type QueueEditPatch struct {
	Kind     string
	TopicKey string
	Summary  string
	Body     string
	SetTopic bool
	SetBody  bool
}

// TeamsConfig stores all configured teams for the current user.
type TeamsConfig struct {
	V          int     `json:"v"`
	ActiveTeam string  `json:"active_team,omitempty"`
	Teams      []Entry `json:"teams"`
}

// SyncState stores local out-of-worktree sync status under .state/<team-id>/sync_state.json.
type SyncState struct {
	TeamID         string `json:"team_id"`
	LastSyncTS     string `json:"last_sync_ts,omitempty"`
	LastRemoteRev  string `json:"last_remote_rev,omitempty"`
	LastLocalRev   string `json:"last_local_rev,omitempty"`
	PendingPush    bool   `json:"pending_push,omitempty"`
	OfflineSkipped bool   `json:"offline_skipped,omitempty"`
	LastError      string `json:"last_error,omitempty"`
}

// WriteOptions controls scrubbing, queue bypass, and clock injection for team writes.
type WriteOptions struct {
	Scrub  ScrubOptions
	Direct bool
	Now    time.Time
}

// WriteResult describes where an appended event landed.
type WriteResult struct {
	Event     Event
	Queued    bool
	ShardPath string
}

// TeamsConfigPath returns the path to global teams.json (respecting DEJA_TEAMS_FILE and XDG_CONFIG_HOME).
func TeamsConfigPath() string {
	if p := strings.TrimSpace(os.Getenv(envTeamsFile)); p != "" {
		return filepath.Clean(p)
	}
	return filepath.Join(ospaths.ConfigHome(), "deja", "teams.json")
}

// DefaultTeamsDir returns the base directory for team repository checkouts.
func DefaultTeamsDir() string {
	if p := strings.TrimSpace(os.Getenv(envTeamsDir)); p != "" {
		return filepath.Clean(p)
	}
	return filepath.Join(ospaths.DataHome(), "deja", "teams")
}

// CheckoutDir returns the default local checkout path for teamID.
func CheckoutDir(teamID string) string {
	if p := strings.TrimSpace(os.Getenv(envTeamDir)); p != "" {
		return filepath.Clean(p)
	}
	return filepath.Join(DefaultTeamsDir(), sanitizeHandle(teamID))
}

// StateDir returns the out-of-worktree state directory (.state/<team-id>) so git status stays clean.
func StateDir(teamID string) string {
	base := strings.TrimSpace(os.Getenv(envTeamStateDir))
	if base == "" {
		base = filepath.Join(DefaultTeamsDir(), ".state")
	}
	return filepath.Join(filepath.Clean(base), sanitizeHandle(teamID))
}

// QueuePath returns <state-dir>/<team-id>/queue.jsonl.
func QueuePath(teamID string) string {
	return filepath.Join(StateDir(teamID), "queue.jsonl")
}

// SyncStatePath returns <state-dir>/<team-id>/sync_state.json.
func SyncStatePath(teamID string) string {
	return filepath.Join(StateDir(teamID), "sync_state.json")
}

func teamsConfigLockPath() string {
	return TeamsConfigPath() + ".lock"
}

func queueLockPath(teamID string) string {
	return QueuePath(teamID) + ".lock"
}

func syncStateLockPath(teamID string) string {
	return SyncStatePath(teamID) + ".lock"
}

func shardLockPath(teamID, memberID string) string {
	return filepath.Join(StateDir(teamID), "shard-"+cleanShardMemberID(memberID)+".lock")
}

func teamSyncLockPath(teamID string) string {
	return filepath.Join(StateDir(teamID), "sync.lock")
}

func withAdvisoryLock(lockPath string, fn func() error) error {
	cleanPath := filepath.Clean(lockPath)
	val, _ := advisoryProcLocks.LoadOrStore(cleanPath, &sync.Mutex{})
	mu, ok := val.(*sync.Mutex)
	if !ok {
		return fmt.Errorf("unexpected advisory lock entry type %T", val)
	}
	mu.Lock()
	defer mu.Unlock()

	if err := atomicfile.MkdirSharedAll(filepath.Dir(cleanPath)); err != nil {
		return err
	}
	release, ok, _ := atomicfile.TakeAdvisoryLock(cleanPath, true)
	if ok {
		defer release()
	}
	return fn()
}

// LoadTeamsConfig loads teams.json, returning an empty v1 config when absent.
func LoadTeamsConfig() (TeamsConfig, error) {
	return loadTeamsConfigUnlocked()
}

func loadTeamsConfigUnlocked() (TeamsConfig, error) {
	path := TeamsConfigPath()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return TeamsConfig{V: SchemaVersion}, nil
		}
		return TeamsConfig{}, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return TeamsConfig{V: SchemaVersion}, nil
	}
	var cfg TeamsConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return TeamsConfig{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if cfg.V == 0 {
		cfg.V = SchemaVersion
	}
	for i := range cfg.Teams {
		if cfg.Teams[i].Mode == "" {
			cfg.Teams[i].Mode = ModeAutopilot
		}
	}
	return cfg, nil
}

// SaveTeamsConfig atomically writes teams.json.
func SaveTeamsConfig(cfg TeamsConfig) error {
	return withAdvisoryLock(teamsConfigLockPath(), func() error {
		return saveTeamsConfigUnlocked(cfg)
	})
}

func saveTeamsConfigUnlocked(cfg TeamsConfig) error {
	if cfg.V == 0 {
		cfg.V = SchemaVersion
	}
	path := TeamsConfigPath()
	if err := atomicfile.MkdirSharedAll(filepath.Dir(path)); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return atomicfile.WriteSync(path, raw, 0o600)
}

// UpsertTeamEntry adds or replaces a team entry in teams.json.
func UpsertTeamEntry(entry Entry, setActive bool) error {
	if entry.Mode == "" {
		entry.Mode = ModeAutopilot
	}
	return withAdvisoryLock(teamsConfigLockPath(), func() error {
		cfg, err := loadTeamsConfigUnlocked()
		if err != nil {
			return err
		}
		replaced := false
		for i := range cfg.Teams {
			if cfg.Teams[i].ID == entry.ID {
				if len(entry.Projects) == 0 {
					entry.Projects = cfg.Teams[i].Projects
				}
				if len(entry.RepoRoots) == 0 {
					entry.RepoRoots = cfg.Teams[i].RepoRoots
				}
				cfg.Teams[i] = entry
				replaced = true
				break
			}
		}
		if !replaced {
			cfg.Teams = append(cfg.Teams, entry)
		}
		if setActive || cfg.ActiveTeam == "" {
			cfg.ActiveTeam = entry.ID
		}
		return saveTeamsConfigUnlocked(cfg)
	})
}

// RemoveTeamEntry removes teamID from teams.json.
func RemoveTeamEntry(teamID string) (Entry, bool, error) {
	var removed Entry
	var found bool
	err := withAdvisoryLock(teamsConfigLockPath(), func() error {
		cfg, err := loadTeamsConfigUnlocked()
		if err != nil {
			return err
		}
		filtered := make([]Entry, 0, len(cfg.Teams))
		for _, t := range cfg.Teams {
			if t.ID == teamID {
				removed = t
				found = true
				continue
			}
			filtered = append(filtered, t)
		}
		if !found {
			return nil
		}
		cfg.Teams = filtered
		if cfg.ActiveTeam == teamID {
			if len(cfg.Teams) > 0 {
				cfg.ActiveTeam = cfg.Teams[0].ID
			} else {
				cfg.ActiveTeam = ""
			}
		}
		return saveTeamsConfigUnlocked(cfg)
	})
	if err != nil || !found {
		return Entry{}, false, err
	}
	return removed, true, nil
}

// UpdateTeamSyncTimestamp updates only LastSyncTS for teamID when it is still configured.
// It returns false without writing when teamID has been removed from teams.json.
func UpdateTeamSyncTimestamp(teamID, lastSyncTS string) (bool, error) {
	q := strings.TrimSpace(teamID)
	if q == "" {
		return false, nil
	}
	var updated bool
	err := withAdvisoryLock(teamsConfigLockPath(), func() error {
		cfg, loadErr := loadTeamsConfigUnlocked()
		if loadErr != nil {
			return loadErr
		}
		for i := range cfg.Teams {
			if cfg.Teams[i].ID == q {
				cfg.Teams[i].LastSyncTS = lastSyncTS
				updated = true
				return saveTeamsConfigUnlocked(cfg)
			}
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return updated, nil
}

// FindTeam locates a configured team by exact ID or case-insensitive Name.
func FindTeam(cfg TeamsConfig, idOrName string) (*Entry, bool) {
	q := strings.TrimSpace(idOrName)
	if q == "" {
		if cfg.ActiveTeam != "" {
			for i := range cfg.Teams {
				if cfg.Teams[i].ID == cfg.ActiveTeam {
					cp := cfg.Teams[i]
					return &cp, true
				}
			}
		}
		if len(cfg.Teams) > 0 {
			cp := cfg.Teams[0]
			return &cp, true
		}
		return nil, false
	}
	for i := range cfg.Teams {
		if cfg.Teams[i].ID == q || strings.EqualFold(cfg.Teams[i].Name, q) {
			cp := cfg.Teams[i]
			return &cp, true
		}
	}
	return nil, false
}

// BindRepoToTeam binds a code repository's root and project key to teamID in teams.json.
// Binding is skipped when repoDir is empty or points inside the team's own checkout directory.
func BindRepoToTeam(ctx context.Context, teamID, repoDir string) error {
	cleanIn := strings.TrimSpace(repoDir)
	if cleanIn == "" {
		return nil
	}
	return withAdvisoryLock(teamsConfigLockPath(), func() error {
		cfg, err := loadTeamsConfigUnlocked()
		if err != nil {
			return err
		}
		idx := -1
		q := strings.TrimSpace(teamID)
		for i := range cfg.Teams {
			if cfg.Teams[i].ID == q || strings.EqualFold(cfg.Teams[i].Name, q) {
				idx = i
				break
			}
		}
		if idx < 0 {
			return fmt.Errorf("team %q not configured", teamID)
		}

		normIn := canonicalRepoPath(cleanIn)
		teamLocal := canonicalRepoPath(cfg.Teams[idx].LocalDir)
		if isSubpathOrEqual(normIn, teamLocal) {
			return nil
		}

		var manifest *Manifest
		if m, mErr := LoadManifest(cfg.Teams[idx].LocalDir); mErr == nil {
			manifest = m
		}
		pKey, gitRoot, kErr := ResolveProjectKey(ctx, cleanIn, manifest)
		root := normIn
		if kErr == nil && gitRoot != "" {
			root = canonicalRepoPath(gitRoot)
		}
		if isSubpathOrEqual(root, teamLocal) {
			return nil
		}

		changed := false
		if pKey != "" {
			var added bool
			cfg.Teams[idx].Projects, added = appendUniqueString(cfg.Teams[idx].Projects, pKey, true)
			changed = changed || added
		}
		if root != "" {
			var added bool
			cfg.Teams[idx].RepoRoots, added = appendUniqueString(cfg.Teams[idx].RepoRoots, root, false)
			changed = changed || added
		}
		if !changed {
			return nil
		}
		return saveTeamsConfigUnlocked(cfg)
	})
}

// ResolveTeamForRepo picks the requested or active team matching repoDir.
// Unbound single-team setups keep the fallback to the sole team; multi-team or bound setups enforce repo matching.
func ResolveTeamForRepo(ctx context.Context, cfg TeamsConfig, repoDir, teamOverride string) (*Entry, bool) {
	if len(cfg.Teams) == 0 {
		return nil, false
	}
	if strings.TrimSpace(teamOverride) != "" {
		return FindTeam(cfg, teamOverride)
	}
	if strings.TrimSpace(repoDir) != "" {
		if matched, ok := resolveTeamByRepo(ctx, cfg, repoDir); ok {
			return matched, true
		}
		if len(cfg.Teams) == 1 && len(cfg.Teams[0].Projects) == 0 && len(cfg.Teams[0].RepoRoots) == 0 {
			cp := cfg.Teams[0]
			return &cp, true
		}
		return nil, false
	}
	return FindTeam(cfg, "")
}

// ResolveTeamForAutopilot strictly matches repoDir to a bound or already-seeded team without blind fallback.
func ResolveTeamForAutopilot(ctx context.Context, cfg TeamsConfig, repoDir string) (*Entry, bool) {
	if len(cfg.Teams) == 0 || strings.TrimSpace(repoDir) == "" {
		return nil, false
	}
	return resolveTeamByRepo(ctx, cfg, repoDir)
}

func resolveTeamByRepo(ctx context.Context, cfg TeamsConfig, repoDir string) (*Entry, bool) {
	normDir := canonicalRepoPath(repoDir)
	if normDir == "" {
		return nil, false
	}

	bestIdx := -1
	bestRootLen := -1
	for i := range cfg.Teams {
		if isSubpathOrEqual(normDir, canonicalRepoPath(cfg.Teams[i].LocalDir)) {
			continue
		}
		for _, r := range cfg.Teams[i].RepoRoots {
			cand := canonicalRepoPath(r)
			if cand != "" && isSubpathOrEqual(normDir, cand) {
				if len(cand) > bestRootLen || (len(cand) == bestRootLen && cfg.Teams[i].ID == cfg.ActiveTeam) {
					bestIdx = i
					bestRootLen = len(cand)
				}
			}
		}
	}
	if bestIdx >= 0 {
		cp := cfg.Teams[bestIdx]
		return &cp, true
	}

	baseKey, gitRoot, err := ResolveProjectKey(ctx, repoDir, nil)
	if err != nil || baseKey == "" {
		return nil, false
	}
	normGitRoot := canonicalRepoPath(gitRoot)

	for i := range cfg.Teams {
		if isSubpathOrEqual(normDir, canonicalRepoPath(cfg.Teams[i].LocalDir)) || isSubpathOrEqual(normGitRoot, canonicalRepoPath(cfg.Teams[i].LocalDir)) {
			continue
		}
		rk := baseKey
		if manifest, mErr := LoadManifest(cfg.Teams[i].LocalDir); mErr == nil {
			rk = manifest.ResolveAlias(baseKey)
		}
		for _, p := range cfg.Teams[i].Projects {
			if strings.EqualFold(strings.TrimSpace(p), rk) || strings.EqualFold(strings.TrimSpace(p), baseKey) {
				cp := cfg.Teams[i]
				return &cp, true
			}
		}
	}

	for i := range cfg.Teams {
		if isSubpathOrEqual(normDir, canonicalRepoPath(cfg.Teams[i].LocalDir)) || isSubpathOrEqual(normGitRoot, canonicalRepoPath(cfg.Teams[i].LocalDir)) {
			continue
		}
		rk := baseKey
		if manifest, mErr := LoadManifest(cfg.Teams[i].LocalDir); mErr == nil {
			rk = manifest.ResolveAlias(baseKey)
		}
		if rep, rErr := ReplayDir(cfg.Teams[i].LocalDir, ReplayOptions{ProjectKey: rk}); rErr == nil && len(rep.Cards) > 0 {
			cp := cfg.Teams[i]
			return &cp, true
		}
	}
	return nil, false
}

func canonicalRepoPath(p string) string {
	s := strings.TrimSpace(p)
	if s == "" {
		return ""
	}
	if abs, err := filepath.Abs(s); err == nil {
		s = abs
	}
	s = filepath.Clean(s)
	if resolved, err := filepath.EvalSymlinks(s); err == nil {
		return filepath.Clean(resolved)
	}
	// Resolve symlinks on the deepest existing ancestor so non-existent tails
	// under /tmp or /var match real paths once created.
	cur := s
	var suffix []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := append([]string{resolved}, make([]string, 0, len(suffix))...)
			for _, seg := range slices.Backward(suffix) {
				parts = append(parts, seg)
			}
			return filepath.Clean(filepath.Join(parts...))
		}
	}
	return s
}

func isSubpathOrEqual(path, root string) bool {
	return isSubpathOrEqualWith(path, root, runtime.GOOS == "windows")
}

func isSubpathOrEqualWith(path, root string, foldCase bool) bool {
	if path == "" || root == "" {
		return false
	}
	p, r := path, root
	if foldCase {
		p = strings.ToLower(p)
		r = strings.ToLower(r)
	}
	if p == r {
		return true
	}
	rel, err := filepath.Rel(r, p)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func appendUniqueString(list []string, val string, foldCase bool) ([]string, bool) {
	v := strings.TrimSpace(val)
	if v == "" {
		return list, false
	}
	for _, cur := range list {
		if cur == v || (foldCase && strings.EqualFold(cur, v)) {
			return list, false
		}
	}
	return append(list, v), true
}

// LoadManifest reads <teamDir>/manifest.json, returning ErrManifestNotFound when absent.
func LoadManifest(teamDir string) (*Manifest, error) {
	if strings.TrimSpace(teamDir) == "" {
		return nil, ErrManifestNotFound
	}
	path := filepath.Join(teamDir, "manifest.json")
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrManifestNotFound
		}
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return &m, nil
}

// SaveManifest atomically writes <teamDir>/manifest.json.
func SaveManifest(teamDir string, m Manifest) error {
	if m.V == 0 {
		m.V = SchemaVersion
	}
	if err := atomicfile.MkdirSharedAll(teamDir); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return atomicfile.WriteSync(filepath.Join(teamDir, "manifest.json"), raw, 0o644)
}

// LoadSyncState loads .state/<team-id>/sync_state.json.
func LoadSyncState(teamID string) (SyncState, error) {
	path := SyncStatePath(teamID)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return SyncState{TeamID: teamID}, nil
		}
		return SyncState{}, err
	}
	var st SyncState
	if parseErr := json.Unmarshal(data, &st); parseErr != nil {
		return SyncState{}, fmt.Errorf("parse %s: %w", path, parseErr)
	}
	if st.TeamID == "" {
		st.TeamID = teamID
	}
	return st, nil
}

// SaveSyncState writes .state/<team-id>/sync_state.json outside the git worktree.
func SaveSyncState(st SyncState) error {
	return withAdvisoryLock(syncStateLockPath(st.TeamID), func() error {
		path := SyncStatePath(st.TeamID)
		if err := atomicfile.MkdirSharedAll(filepath.Dir(path)); err != nil {
			return err
		}
		raw, err := json.MarshalIndent(st, "", "  ")
		if err != nil {
			return err
		}
		raw = append(raw, '\n')
		return atomicfile.WriteSync(path, raw, 0o600)
	})
}

// ResolveFileBlobs resolves current HEAD Git blob hashes for relative file paths without failing on missing files.
func ResolveFileBlobs(ctx context.Context, repoRoot string, files []FileRef) []FileRef {
	if len(files) == 0 || strings.TrimSpace(repoRoot) == "" {
		return files
	}
	out := slices.Clone(files)
	for i := range out {
		if out[i].Blob != "" || out[i].Path == "" {
			continue
		}
		rel := strings.TrimPrefix(filepath.ToSlash(out[i].Path), "./")
		line, err := gitStdout(ctx, repoRoot, "ls-tree", "HEAD", "--", rel)
		if err != nil || line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[1] == "blob" && len(fields[2]) >= 7 {
			out[i].Blob = fields[2]
		}
	}
	return out
}

// AppendEvent scrubs, validates, and writes ev either into the manual queue or caller's member shard.
func AppendEvent(ctx context.Context, entry *Entry, ev Event, opts WriteOptions) (WriteResult, error) {
	if entry == nil || strings.TrimSpace(entry.ID) == "" {
		return WriteResult{}, errors.New("team entry is required")
	}
	if err := ensureVaultUnlocked(); err != nil {
		return WriteResult{}, err
	}
	return appendEventWithLock(ctx, entry, ev, opts)
}

func appendEventWithLock(ctx context.Context, entry *Entry, ev Event, opts WriteOptions) (WriteResult, error) {
	scrubbed, raw, err := prepareAndAuditEvent(ctx, entry, ev, opts)
	if err != nil {
		return WriteResult{}, err
	}

	mode := entry.Mode
	if mode == "" {
		mode = ModeAutopilot
	}
	if mode == ModeManual && !opts.Direct {
		qPath := QueuePath(entry.ID)
		err = withAdvisoryLock(queueLockPath(entry.ID), func() error {
			return appendJSONLLine(qPath, raw)
		})
		if err != nil {
			return WriteResult{}, err
		}
		return WriteResult{Event: scrubbed, Queued: true}, nil
	}

	shardPath := filepath.Join(entry.LocalDir, ShardRelPath(entry.MemberID))
	err = withAdvisoryLock(shardLockPath(entry.ID, entry.MemberID), func() error {
		return appendJSONLLine(shardPath, raw)
	})
	if err != nil {
		return WriteResult{}, err
	}
	return WriteResult{Event: scrubbed, ShardPath: shardPath}, nil
}

func prepareAndAuditEvent(ctx context.Context, entry *Entry, ev Event, opts WriteOptions) (Event, []byte, error) {
	now := opts.Now.UTC()
	if opts.Now.IsZero() {
		now = time.Now().UTC()
	}
	if ev.V == 0 {
		ev.V = SchemaVersion
	}
	if ev.Op == "" {
		ev.Op = OpUpsert
	}
	if ev.TeamID == "" {
		ev.TeamID = entry.ID
	}
	if ev.Author == "" {
		ev.Author = entry.MemberID
	}
	if ev.TS == "" {
		ev.TS = now.Format(time.RFC3339)
	}
	if ev.Op == OpUpsert && ev.Status == "" {
		ev.Status = StatusUnverified
	}
	if len(ev.Files) > 0 && opts.Scrub.RepoRoot != "" {
		ev.Files = ResolveFileBlobs(ctx, opts.Scrub.RepoRoot, ev.Files)
	}

	scrubbed, err := ScrubEvent(ev, opts.Scrub)
	if err != nil {
		return Event{}, nil, err
	}
	if scrubbed.ID == "" {
		scrubbed.ID = ComputeEventID(scrubbed)
	}
	if valErr := ValidateEvent(&scrubbed); valErr != nil {
		return Event{}, nil, valErr
	}

	raw, err := json.Marshal(scrubbed)
	if err != nil {
		return Event{}, nil, err
	}
	relShard := ShardRelPath(entry.MemberID)
	if err := AuditShardLines(relShard, []string{string(raw)}, opts.Scrub.HomeDirs); err != nil {
		return Event{}, nil, err
	}
	return scrubbed, raw, nil
}

// VerifyCard promotes an unverified card in entry's team repo using the caller's shard.
func VerifyCard(ctx context.Context, entry *Entry, cardID string, opts WriteOptions) (WriteResult, error) {
	if entry == nil {
		return WriteResult{}, errors.New("team entry is required")
	}
	res, err := ReplayDir(entry.LocalDir, ReplayOptions{IncludeExpired: true})
	if err != nil {
		return WriteResult{}, err
	}
	card, err := findCardByPrefix(res.Cards, cardID)
	if err != nil {
		return WriteResult{}, err
	}
	opts.Direct = true
	return AppendEvent(ctx, entry, Event{
		Op:            OpUpsert,
		TargetID:      card.ID,
		ProjectKey:    card.ProjectKey,
		Kind:          card.Kind,
		TopicKey:      card.TopicKey,
		Summary:       card.Summary,
		Status:        StatusVerified,
		Confirmations: []string{entry.MemberID},
	}, opts)
}

// RetractCard writes an append-only op=retract tombstone targeting cardID.
func RetractCard(ctx context.Context, entry *Entry, cardID, reason string, opts WriteOptions) (WriteResult, error) {
	if entry == nil {
		return WriteResult{}, errors.New("team entry is required")
	}
	res, err := ReplayDir(entry.LocalDir, ReplayOptions{IncludeExpired: true})
	if err != nil {
		return WriteResult{}, err
	}
	card, err := findCardByPrefix(res.Cards, cardID)
	if err != nil {
		return WriteResult{}, err
	}
	opts.Direct = true
	return AppendEvent(ctx, entry, Event{
		Op:         OpRetract,
		TargetID:   card.ID,
		ProjectKey: card.ProjectKey,
		Reason:     reason,
	}, opts)
}

// ListQueue returns pending manual-mode events stored under .state/<team-id>/queue.jsonl.
func ListQueue(teamID string) ([]Event, error) {
	var out []Event
	err := withAdvisoryLock(queueLockPath(teamID), func() error {
		var lErr error
		out, lErr = listQueueUnlocked(teamID)
		return lErr
	})
	return out, err
}

func listQueueUnlocked(teamID string) ([]Event, error) {
	qPath := QueuePath(teamID)
	data, err := os.ReadFile(qPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []Event
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	scanner.Buffer(make([]byte, 0, 64*1024), maxScanTokenSize)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev Event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		out = append(out, ev)
	}
	return out, scanner.Err()
}

// ApproveQueue promotes matching (or all) pending events to verified in entry's shard and removes them from queue.jsonl.
func ApproveQueue(ctx context.Context, entry *Entry, ids []string, all bool, opts WriteOptions) (int, error) {
	if entry == nil {
		return 0, errors.New("team entry is required")
	}
	if err := ensureVaultUnlocked(); err != nil {
		return 0, err
	}
	opts.Direct = true
	approved := 0
	err := withAdvisoryLock(queueLockPath(entry.ID), func() error {
		items, lErr := listQueueUnlocked(entry.ID)
		if lErr != nil || len(items) == 0 {
			return lErr
		}
		var remaining []Event
		for _, ev := range items {
			if !all && !matchesAnyID(ev.ID, ids) {
				remaining = append(remaining, ev)
				continue
			}
			if ev.Status == "" || ev.Status == StatusUnverified {
				ev.Status = StatusVerified
			}
			if entry.MemberID != "" && !slices.Contains(ev.Confirmations, entry.MemberID) {
				ev.Confirmations = append(ev.Confirmations, entry.MemberID)
			}
			if _, wErr := appendEventWithLock(ctx, entry, ev, opts); wErr != nil {
				return wErr
			}
			approved++
		}
		return writeQueueUnlocked(entry.ID, remaining)
	})
	return approved, err
}

// EditQueue modifies fields of a queued manual-mode event matched by idPrefix, re-scrubs and validates it, and persists queue.jsonl.
func EditQueue(ctx context.Context, entry *Entry, idPrefix string, patch QueueEditPatch, opts WriteOptions) (Event, error) {
	if entry == nil || strings.TrimSpace(entry.ID) == "" {
		return Event{}, errors.New("team entry is required")
	}
	if err := ensureVaultUnlocked(); err != nil {
		return Event{}, err
	}
	q := strings.TrimSpace(idPrefix)
	if q == "" {
		return Event{}, errors.New("queued event id is required")
	}
	var result Event
	err := withAdvisoryLock(queueLockPath(entry.ID), func() error {
		items, lErr := listQueueUnlocked(entry.ID)
		if lErr != nil {
			return lErr
		}
		matchIdx := -1
		var matches []int
		for i := range items {
			if items[i].ID == q {
				matchIdx = i
				break
			}
			if strings.HasPrefix(items[i].ID, q) {
				matches = append(matches, i)
			}
		}
		if matchIdx < 0 {
			switch len(matches) {
			case 0:
				return fmt.Errorf("queued event %q not found", q)
			case 1:
				matchIdx = matches[0]
			default:
				return fmt.Errorf("queued event prefix %q is ambiguous (%d matches)", q, len(matches))
			}
		}

		ev := items[matchIdx]
		if k := strings.TrimSpace(patch.Kind); k != "" {
			ev.Kind = k
		}
		if patch.SetTopic || strings.TrimSpace(patch.TopicKey) != "" {
			ev.TopicKey = strings.TrimSpace(patch.TopicKey)
		}
		if s := strings.TrimSpace(patch.Summary); s != "" {
			ev.Summary = s
		}
		if patch.SetBody || strings.TrimSpace(patch.Body) != "" {
			ev.Body = strings.TrimSpace(patch.Body)
		}

		scrubbed, _, pErr := prepareAndAuditEvent(ctx, entry, ev, opts)
		if pErr != nil {
			return pErr
		}
		items[matchIdx] = scrubbed
		if wErr := writeQueueUnlocked(entry.ID, items); wErr != nil {
			return wErr
		}
		result = scrubbed
		return nil
	})
	return result, err
}

// DropQueue discards matching (or all) queued events without touching any team shard.
func DropQueue(teamID string, ids []string, all bool) (int, error) {
	dropped := 0
	err := withAdvisoryLock(queueLockPath(teamID), func() error {
		items, lErr := listQueueUnlocked(teamID)
		if lErr != nil || len(items) == 0 {
			return lErr
		}
		var remaining []Event
		for _, ev := range items {
			if all || matchesAnyID(ev.ID, ids) {
				dropped++
				continue
			}
			remaining = append(remaining, ev)
		}
		return writeQueueUnlocked(teamID, remaining)
	})
	return dropped, err
}

func writeQueueUnlocked(teamID string, items []Event) error {
	qPath := QueuePath(teamID)
	if len(items) == 0 {
		if err := os.Remove(qPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := atomicfile.MkdirSharedAll(filepath.Dir(qPath)); err != nil {
		return err
	}
	var b strings.Builder
	for _, ev := range items {
		raw, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		b.Write(raw)
		b.WriteByte('\n')
	}
	return atomicfile.WriteSync(qPath, []byte(b.String()), 0o600)
}

func appendJSONLLine(path string, line []byte) error {
	if err := atomicfile.MkdirSharedAll(filepath.Dir(path)); err != nil {
		return err
	}
	needNewlinePrefix := false
	if rf, err := os.Open(path); err == nil {
		needNewlinePrefix = atomicfile.EndsMidLine(rf)
		_ = rf.Close()
	}
	f, err := atomicfile.OpenSharedFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	var buf []byte
	if needNewlinePrefix {
		buf = append(buf, '\n')
	}
	buf = append(buf, line...)
	buf = append(buf, '\n')
	_, err = f.Write(buf)
	return err
}

func findCardByPrefix(cards []Card, query string) (Card, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return Card{}, errors.New("card id is required")
	}
	var matches []Card
	for _, c := range cards {
		if c.ID == q {
			return c, nil
		}
		if strings.HasPrefix(c.ID, q) {
			matches = append(matches, c)
		}
	}
	switch len(matches) {
	case 0:
		return Card{}, fmt.Errorf("team card %q not found", q)
	case 1:
		return matches[0], nil
	default:
		return Card{}, fmt.Errorf("team card prefix %q is ambiguous (%d matches)", q, len(matches))
	}
}

func matchesAnyID(id string, patterns []string) bool {
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if id == p || strings.HasPrefix(id, p) {
			return true
		}
	}
	return false
}

func ensureVaultUnlocked() error {
	return vault.EnsureUnlocked("")
}
