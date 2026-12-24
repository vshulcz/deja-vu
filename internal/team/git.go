package team

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/proc"
)

const defaultGitTimeout = 20 * time.Second

// InitOptions configures creating and registering a team repository.
type InitOptions struct {
	TeamID   string
	Name     string
	Remote   string
	Mode     string
	MemberID string
	LocalDir string
	BindRepo string
	Bare     bool
	BarePath string
	GitName  string
	GitEmail string
	Offline  bool
	NoPush   bool
	DryRun   bool
}

// JoinOptions configures cloning and registering an existing team repository.
type JoinOptions struct {
	Remote   string
	TeamID   string
	MemberID string
	LocalDir string
	BindRepo string
	Mode     string
	GitName  string
	GitEmail string
	DryRun   bool
}

// SyncOptions configures pull/commit/push behavior for SyncTeam.
type SyncOptions struct {
	PullOnly bool
	NoPush   bool
	Offline  bool
	DryRun   bool
	HomeDirs []string
}

// SyncResult summarizes the outcome of SyncTeam.
type SyncResult struct {
	TeamID      string
	DryRun      bool
	Offline     bool
	VaultLocked bool
	Skipped     bool
	Committed   bool
	Pulled      bool
	Pushed      bool
	WouldCommit bool
	WouldPush   bool
	BeforeRev   string
	AfterRev    string
	CardsCount  int
}

// DetectProviderCLI reports an installed Forge CLI ("gh" or "glab") for interactive init hints.
// It is never required or invoked during sync, join, or --bare workflows.
func DetectProviderCLI() string {
	for _, bin := range []string{"gh", "glab"} {
		if _, err := proc.LookPath(bin); err == nil {
			return bin
		}
	}
	return ""
}

// InitTeam initializes a team repository (optional local --bare or configured --remote) and registers it.
func InitTeam(ctx context.Context, opts InitOptions) (Entry, error) {
	if err := ensureVaultUnlocked(); err != nil {
		return Entry{}, err
	}
	teamID := sanitizeHandle(opts.TeamID)
	if teamID == "" && opts.Remote != "" {
		teamID = sanitizeHandle(cleanRemotePath(filepath.Base(opts.Remote)))
	}
	if teamID == "" {
		teamID = "team"
	}
	mode := opts.Mode
	if mode == "" {
		mode = ModeAutopilot
	}
	if mode != ModeAutopilot && mode != ModeManual {
		return Entry{}, fmt.Errorf("invalid mode %q (expected autopilot or manual)", mode)
	}

	localDir := strings.TrimSpace(opts.LocalDir)
	if localDir == "" {
		localDir = CheckoutDir(teamID)
	}
	remote := strings.TrimSpace(opts.Remote)
	barePath := strings.TrimSpace(opts.BarePath)
	if opts.Bare {
		if barePath == "" {
			barePath = localDir + ".git"
		}
		if err := validateGitRemote(barePath); err != nil {
			return Entry{}, fmt.Errorf("invalid bare repository path: %w", err)
		}
		remote = barePath
	} else if remote != "" {
		if err := validateGitRemote(remote); err != nil {
			return Entry{}, err
		}
	}

	if opts.DryRun {
		return Entry{
			ID:       teamID,
			Name:     opts.Name,
			Remote:   remote,
			LocalDir: localDir,
			MemberID: MemberID(ctx, localDir, opts.MemberID),
			Mode:     mode,
		}, nil
	}

	if opts.Bare {
		if err := atomicfile.MkdirSharedAll(filepath.Dir(barePath)); err != nil {
			return Entry{}, err
		}
		if _, err := runGit(ctx, "", "init", "--bare", "--", barePath); err != nil {
			return Entry{}, fmt.Errorf("git init --bare: %w", err)
		}
	}

	if err := atomicfile.MkdirSharedAll(localDir); err != nil {
		return Entry{}, err
	}
	if _, err := os.Stat(filepath.Join(localDir, ".git")); errors.Is(err, os.ErrNotExist) {
		if _, err := runGit(ctx, localDir, "init"); err != nil {
			return Entry{}, fmt.Errorf("git init: %w", err)
		}
	}
	if err := ensureRepoGitIdentity(ctx, localDir, opts.GitName, opts.GitEmail); err != nil {
		return Entry{}, err
	}

	memberID := MemberID(ctx, localDir, opts.MemberID)
	shardsDir := filepath.Join(localDir, "shards")
	if err := atomicfile.MkdirSharedAll(shardsDir); err != nil {
		return Entry{}, err
	}
	shardFile := filepath.Join(localDir, ShardRelPath(memberID))
	if _, err := os.Stat(shardFile); errors.Is(err, os.ErrNotExist) {
		if err := atomicfile.Write(shardFile, nil, 0o644); err != nil {
			return Entry{}, err
		}
	}

	manifest := Manifest{
		V:      SchemaVersion,
		TeamID: teamID,
		Name:   opts.Name,
		Remote: remote,
		Mode:   mode,
	}
	if err := SaveManifest(localDir, manifest); err != nil {
		return Entry{}, err
	}
	readmePath := filepath.Join(localDir, "README.md")
	if _, err := os.Stat(readmePath); errors.Is(err, os.ErrNotExist) {
		readme := fmt.Sprintf("# %s team memory\n\nManaged by `deja team`. Member shards live under `shards/<member>.jsonl`.\n", teamID)
		if err := atomicfile.Write(readmePath, []byte(readme), 0o644); err != nil {
			return Entry{}, err
		}
	}
	gitignorePath := filepath.Join(localDir, ".gitignore")
	if _, err := os.Stat(gitignorePath); errors.Is(err, os.ErrNotExist) {
		if err := atomicfile.Write(gitignorePath, []byte(".DS_Store\n*.tmp-*\n"), 0o644); err != nil {
			return Entry{}, err
		}
	}

	if remote != "" {
		if cur, err := runGit(ctx, localDir, "remote", "get-url", "origin"); err != nil {
			if _, err := runGit(ctx, localDir, "remote", "add", "--", "origin", remote); err != nil {
				return Entry{}, err
			}
		} else if cur != remote {
			if _, err := runGit(ctx, localDir, "remote", "set-url", "--", "origin", remote); err != nil {
				return Entry{}, err
			}
		}
	}

	initPaths := []string{"manifest.json", "README.md", ".gitignore", ShardRelPath(memberID)}
	addArgs := append([]string{"add", "--"}, initPaths...)
	if _, err := runGit(ctx, localDir, addArgs...); err != nil {
		return Entry{}, err
	}
	if hasStagedChanges(ctx, localDir, initPaths...) {
		commitArgs := append([]string{"commit", "-m", "chore(team): initialize " + teamID, "--"}, initPaths...)
		if _, err := runGit(ctx, localDir, commitArgs...); err != nil {
			return Entry{}, err
		}
	}

	if remote != "" && !opts.Offline && !opts.NoPush && !isOfflineEnv() {
		branch := currentBranch(ctx, localDir)
		if branch != "" {
			if err := validateGitRefName(branch); err != nil {
				return Entry{}, err
			}
			if _, err := runGit(ctx, localDir, "push", "-u", "origin", "refs/heads/"+branch); err != nil {
				return Entry{}, fmt.Errorf("initial push failed (is remote non-empty? try `deja team join`): %w", err)
			}
		}
	}

	entry := Entry{
		ID:       teamID,
		Name:     opts.Name,
		Remote:   remote,
		LocalDir: localDir,
		MemberID: memberID,
		Mode:     mode,
	}
	if err := UpsertTeamEntry(entry, true); err != nil {
		return Entry{}, err
	}
	if bindDir := strings.TrimSpace(opts.BindRepo); bindDir != "" {
		if err := BindRepoToTeam(ctx, entry.ID, bindDir); err != nil {
			return Entry{}, err
		}
		if cfg, err := LoadTeamsConfig(); err == nil {
			if updated, ok := FindTeam(cfg, entry.ID); ok {
				entry = *updated
			}
		}
	}
	return entry, nil
}

// JoinTeam clones remote into a managed local checkout and registers it in teams.json.
func JoinTeam(ctx context.Context, opts JoinOptions) (Entry, error) {
	if err := ensureVaultUnlocked(); err != nil {
		return Entry{}, err
	}
	remote := strings.TrimSpace(opts.Remote)
	if err := validateGitRemote(remote); err != nil {
		return Entry{}, err
	}
	if isOfflineEnv() {
		return Entry{}, errors.New("cannot join remote team while DEJA_OFFLINE=1")
	}

	tentativeID := sanitizeHandle(opts.TeamID)
	if tentativeID == "" {
		tentativeID = sanitizeHandle(cleanRemotePath(filepath.Base(remote)))
	}
	if tentativeID == "" {
		tentativeID = "team"
	}
	if opts.DryRun {
		dir := opts.LocalDir
		if dir == "" {
			dir = CheckoutDir(tentativeID)
		}
		return Entry{
			ID:       tentativeID,
			Remote:   remote,
			LocalDir: dir,
			MemberID: MemberID(ctx, "", opts.MemberID),
			Mode:     ModeAutopilot,
		}, nil
	}

	baseDir := DefaultTeamsDir()
	if err := atomicfile.MkdirSharedAll(baseDir); err != nil {
		return Entry{}, err
	}
	stageParent, err := os.MkdirTemp(baseDir, ".join-*")
	if err != nil {
		return Entry{}, err
	}
	defer func() {
		_ = os.RemoveAll(stageParent)
	}()
	stageDir := filepath.Join(stageParent, "repo")

	if _, cloneErr := runGit(ctx, "", "clone", "--", remote, stageDir); cloneErr != nil {
		return Entry{}, fmt.Errorf("git clone %q: %w", remote, cloneErr)
	}

	manifest, err := LoadManifest(stageDir)
	if err != nil && !errors.Is(err, ErrManifestNotFound) {
		return Entry{}, err
	}
	teamID := sanitizeHandle(opts.TeamID)
	var teamName string
	mode := opts.Mode
	if manifest != nil {
		if teamID == "" && manifest.TeamID != "" {
			teamID = sanitizeHandle(manifest.TeamID)
		}
		teamName = manifest.Name
		if mode == "" && manifest.Mode != "" {
			mode = manifest.Mode
		}
	}
	if teamID == "" {
		teamID = tentativeID
	}
	if mode == "" {
		mode = ModeAutopilot
	}

	finalDir := strings.TrimSpace(opts.LocalDir)
	if finalDir == "" {
		finalDir = CheckoutDir(teamID)
	}
	if err := atomicfile.MkdirSharedAll(filepath.Dir(finalDir)); err != nil {
		return Entry{}, err
	}
	if entries, statErr := os.ReadDir(finalDir); statErr == nil {
		if len(entries) > 0 {
			return Entry{}, fmt.Errorf("team checkout directory %s already exists and is non-empty", finalDir)
		}
		if rmErr := os.Remove(finalDir); rmErr != nil {
			return Entry{}, rmErr
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return Entry{}, statErr
	}
	if err := atomicfile.Publish(stageDir, finalDir); err != nil {
		return Entry{}, err
	}

	if err := ensureRepoGitIdentity(ctx, finalDir, opts.GitName, opts.GitEmail); err != nil {
		return Entry{}, err
	}
	memberID := MemberID(ctx, finalDir, opts.MemberID)
	if err := atomicfile.MkdirSharedAll(filepath.Join(finalDir, "shards")); err != nil {
		return Entry{}, err
	}

	entry := Entry{
		ID:       teamID,
		Name:     teamName,
		Remote:   remote,
		LocalDir: finalDir,
		MemberID: memberID,
		Mode:     mode,
	}
	if err := UpsertTeamEntry(entry, true); err != nil {
		return Entry{}, err
	}
	if bindDir := strings.TrimSpace(opts.BindRepo); bindDir != "" {
		if err := BindRepoToTeam(ctx, entry.ID, bindDir); err != nil {
			return Entry{}, err
		}
		if cfg, err := LoadTeamsConfig(); err == nil {
			if updated, ok := FindTeam(cfg, entry.ID); ok {
				entry = *updated
			}
		}
	}
	return entry, nil
}

// SyncTeam runs pre-push redaction auditing, pulls remote shard updates with rebase, and pushes caller's shard.
func SyncTeam(ctx context.Context, entry *Entry, opts SyncOptions) (SyncResult, error) {
	if entry == nil || strings.TrimSpace(entry.ID) == "" {
		return SyncResult{}, errors.New("team entry is required")
	}
	res := SyncResult{TeamID: entry.ID}

	if err := ensureVaultUnlocked(); err != nil {
		res.VaultLocked = true
		res.Skipped = true
		return res, err
	}

	if err := withAdvisoryLock(teamSyncLockPath(entry.ID), func() error {
		res.BeforeRev, _ = gitHeadRev(ctx, entry.LocalDir)
		res.AfterRev = res.BeforeRev

		relShard := ShardRelPath(entry.MemberID)
		shardAbs := filepath.Join(entry.LocalDir, relShard)
		if err := AuditShardFile(shardAbs, opts.HomeDirs); err != nil {
			_ = recordSyncError(entry.ID, err)
			return fmt.Errorf("pre-push audit failed: %w", err)
		}

		hasRemote := hasOriginRemote(ctx, entry.LocalDir)
		dirty, _ := hasDirtyWorktree(ctx, entry.LocalDir)

		if opts.DryRun {
			res.DryRun = true
			res.WouldCommit = dirty
			res.WouldPush = hasRemote && !opts.PullOnly && !opts.NoPush && dirty
			rep, _ := ReplayDir(entry.LocalDir, ReplayOptions{})
			res.CardsCount = len(rep.Cards)
			return nil
		}

		if opts.Offline || isOfflineEnv() {
			res.Offline = true
			res.Skipped = true
			rep, _ := ReplayDir(entry.LocalDir, ReplayOptions{})
			res.CardsCount = len(rep.Cards)
			_ = SaveSyncState(SyncState{
				TeamID:         entry.ID,
				LastLocalRev:   res.AfterRev,
				PendingPush:    dirty,
				OfflineSkipped: true,
			})
			return nil
		}

		if dirty {
			addArgs := managedRepoPaths(entry.LocalDir)
			if len(addArgs) > 0 {
				fullAdd := append([]string{"add", "--"}, addArgs...)
				if _, err := runGit(ctx, entry.LocalDir, fullAdd...); err != nil {
					_ = recordSyncError(entry.ID, err)
					return err
				}
			}
			if len(addArgs) > 0 && hasStagedChanges(ctx, entry.LocalDir, addArgs...) {
				commitArgs := append([]string{"commit", "-m", "chore(team): sync " + entry.MemberID, "--"}, addArgs...)
				if _, err := runGit(ctx, entry.LocalDir, commitArgs...); err != nil {
					_ = recordSyncError(entry.ID, err)
					return err
				}
				res.Committed = true
			}
		}

		branch := currentBranch(ctx, entry.LocalDir)
		if branch != "" {
			if err := validateGitRefName(branch); err != nil {
				_ = recordSyncError(entry.ID, err)
				return err
			}
		}
		var remoteRev string
		if hasRemote {
			if _, err := runGit(ctx, entry.LocalDir, "fetch", "--prune", "origin"); err != nil {
				_ = recordSyncError(entry.ID, err)
				return fmt.Errorf("git fetch origin: %w", err)
			}
			if branch != "" && remoteBranchExists(ctx, entry.LocalDir, branch) {
				beforePull, _ := gitHeadRev(ctx, entry.LocalDir)
				if _, err := runGit(ctx, entry.LocalDir, "pull", "--rebase", "--autostash", "origin", branch); err != nil {
					_, _ = runGit(ctx, entry.LocalDir, "rebase", "--abort")
					_ = recordSyncError(entry.ID, err)
					return fmt.Errorf("git pull --rebase origin %s: %w", branch, err)
				}
				afterPull, _ := gitHeadRev(ctx, entry.LocalDir)
				res.Pulled = afterPull != beforePull
			}
			if err := AuditShardFile(shardAbs, opts.HomeDirs); err != nil {
				_ = recordSyncError(entry.ID, err)
				return fmt.Errorf("post-pull audit failed: %w", err)
			}
			if !opts.PullOnly && !opts.NoPush && branch != "" {
				if _, err := runGit(ctx, entry.LocalDir, "push", "-u", "origin", "refs/heads/"+branch); err != nil {
					_ = recordSyncError(entry.ID, err)
					return fmt.Errorf("git push origin %s: %w", branch, err)
				}
				res.Pushed = true
			}
			remoteRev, _ = gitRev(ctx, entry.LocalDir, "refs/remotes/origin/"+branch)
		}

		res.AfterRev, _ = gitHeadRev(ctx, entry.LocalDir)
		rep, _ := ReplayDir(entry.LocalDir, ReplayOptions{})
		res.CardsCount = len(rep.Cards)

		nowTS := time.Now().UTC().Format(time.RFC3339)
		entry.LastSyncTS = nowTS
		updated, uErr := UpdateTeamSyncTimestamp(entry.ID, nowTS)
		if uErr != nil {
			return uErr
		}
		if updated {
			_ = SaveSyncState(SyncState{
				TeamID:         entry.ID,
				LastSyncTS:     nowTS,
				LastRemoteRev:  remoteRev,
				LastLocalRev:   res.AfterRev,
				PendingPush:    false,
				OfflineSkipped: false,
			})
		}
		return nil
	}); err != nil {
		return res, err
	}
	return res, nil
}

// LeaveTeam deregisters teamID and cleans its out-of-worktree state (and checkout when purgeCheckout is true).
func LeaveTeam(teamID string, purgeCheckout bool) (Entry, error) {
	removed, found, err := RemoveTeamEntry(teamID)
	if err != nil {
		return Entry{}, err
	}
	if !found {
		return Entry{}, fmt.Errorf("team %q not configured", teamID)
	}
	_ = os.RemoveAll(StateDir(removed.ID))
	if purgeCheckout && removed.LocalDir != "" {
		_ = os.RemoveAll(removed.LocalDir)
	}
	return removed, nil
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultGitTimeout)
		defer cancel()
	}
	full := make([]string, 0, len(args)+2)
	if strings.TrimSpace(dir) != "" {
		full = append(full, "-C", dir)
	}
	full = append(full, args...)

	cmd := proc.CommandContext(ctx, "git", full...)
	cmd.Env = nonInteractiveGitEnv()
	out, err := cmd.CombinedOutput()
	trimmed := strings.TrimSpace(string(out))
	if err != nil {
		if trimmed != "" {
			return trimmed, fmt.Errorf("%w: %s", err, trimmed)
		}
		return "", err
	}
	return trimmed, nil
}

func nonInteractiveGitEnv() []string {
	base := os.Environ()
	out := make([]string, 0, len(base)+4)
	hasSSHCommand := false
	for _, kv := range base {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		switch k {
		case "GIT_ASKPASS", "SSH_ASKPASS", "GIT_TERMINAL_PROMPT", "GIT_OPTIONAL_LOCKS", "GIT_NO_LAZY_FETCH":
			continue
		case "GIT_SSH_COMMAND", "GIT_SSH":
			if strings.TrimSpace(v) != "" {
				hasSSHCommand = true
			}
		}
		out = append(out, kv)
	}
	out = append(out,
		"GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0",
		"GIT_NO_LAZY_FETCH=1",
	)
	if !hasSSHCommand {
		out = append(out, "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	}
	return out
}

func ensureRepoGitIdentity(ctx context.Context, dir, gitName, gitEmail string) error {
	if strings.TrimSpace(gitName) != "" {
		if _, err := runGit(ctx, dir, "config", "user.name", gitName); err != nil {
			return err
		}
	} else if cur, err := runGit(ctx, dir, "config", "user.name"); err != nil || cur == "" {
		fallback := strings.TrimSpace(os.Getenv("USER"))
		if fallback == "" {
			fallback = strings.TrimSpace(os.Getenv("USERNAME"))
		}
		if fallback == "" {
			fallback = "deja-member"
		}
		_, _ = runGit(ctx, dir, "config", "user.name", fallback)
	}

	if strings.TrimSpace(gitEmail) != "" {
		if _, err := runGit(ctx, dir, "config", "user.email", gitEmail); err != nil {
			return err
		}
	} else if cur, err := runGit(ctx, dir, "config", "user.email"); err != nil || cur == "" {
		_, _ = runGit(ctx, dir, "config", "user.email", "member@localhost")
	}
	return nil
}

func currentBranch(ctx context.Context, dir string) string {
	b, err := runGit(ctx, dir, "symbolic-ref", "--short", "HEAD")
	if err == nil && b != "" {
		return b
	}
	b, err = runGit(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err == nil && b != "" && b != "HEAD" {
		return b
	}
	return ""
}

func hasOriginRemote(ctx context.Context, dir string) bool {
	u, err := runGit(ctx, dir, "remote", "get-url", "origin")
	return err == nil && strings.TrimSpace(u) != ""
}

func remoteBranchExists(ctx context.Context, dir, branch string) bool {
	_, err := runGit(ctx, dir, "rev-parse", "--verify", "refs/remotes/origin/"+branch)
	return err == nil
}

func managedRepoPaths(dir string) []string {
	var paths []string
	for _, rel := range []string{"manifest.json", "shards"} {
		if _, err := os.Stat(filepath.Join(dir, rel)); err == nil {
			paths = append(paths, rel)
		}
	}
	return paths
}

func hasDirtyWorktree(ctx context.Context, dir string) (bool, error) {
	paths := managedRepoPaths(dir)
	if len(paths) == 0 {
		return false, nil
	}
	args := append([]string{"status", "--porcelain", "--"}, paths...)
	out, err := runGit(ctx, dir, args...)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) != "", nil
}

func hasStagedChanges(ctx context.Context, dir string, paths ...string) bool {
	args := []string{"diff", "--cached", "--quiet"}
	if len(paths) > 0 {
		args = append(args, "--")
		args = append(args, paths...)
	}
	_, err := runGit(ctx, dir, args...)
	return err != nil
}

func gitHeadRev(ctx context.Context, dir string) (string, error) {
	return gitRev(ctx, dir, "HEAD")
}

func gitRev(ctx context.Context, dir, ref string) (string, error) {
	return runGit(ctx, dir, "rev-parse", ref)
}

func isOfflineEnv() bool {
	v := strings.TrimSpace(os.Getenv("DEJA_OFFLINE"))
	return v == "1" || strings.EqualFold(v, "true")
}

func recordSyncError(teamID string, syncErr error) error {
	st, _ := LoadSyncState(teamID)
	st.TeamID = teamID
	st.LastError = syncErr.Error()
	return SaveSyncState(st)
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func validateGitRemote(remote string) error {
	remote = strings.TrimSpace(remote)
	if remote == "" {
		return errors.New("--remote URL or path is required")
	}
	if strings.HasPrefix(remote, "-") {
		return fmt.Errorf("invalid git remote %q: leading dash not allowed", remote)
	}
	if hasControlChars(remote) {
		return fmt.Errorf("invalid git remote %q: control characters not allowed", remote)
	}
	lower := strings.ToLower(remote)
	if strings.HasPrefix(lower, "ext::") || strings.HasPrefix(lower, "fd::") {
		return fmt.Errorf("unsupported git transport in %q", remote)
	}
	return nil
}

func validateGitRefName(ref string) error {
	if ref == "" || strings.HasPrefix(ref, "-") || strings.HasPrefix(ref, ".") ||
		strings.HasSuffix(ref, ".") || strings.HasSuffix(ref, ".lock") || strings.HasSuffix(ref, "/") {
		return fmt.Errorf("invalid git branch/ref name %q", ref)
	}
	if hasControlChars(ref) || strings.Contains(ref, "..") || strings.Contains(ref, "@{") ||
		strings.ContainsAny(ref, " ~^:?*[\\") {
		return fmt.Errorf("invalid git branch/ref name %q", ref)
	}
	return nil
}
