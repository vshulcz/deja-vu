package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/vshulcz/deja-vu/internal/atomicfile"
	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/proc"
	"github.com/vshulcz/deja-vu/internal/team"
	"github.com/vshulcz/deja-vu/internal/vault"
)

const (
	teamSyncAutoInterval = 30 * time.Minute
	teamSyncRetryBackoff = 5 * time.Minute
)

// startTeamSyncWorker is swapped in tests to intercept detached hook-team-sync spawns.
var startTeamSyncWorker = startRefresher

func teamSyncRunningPath(dir string) string {
	return embedSidecarBase(dir) + ".team-sync-running"
}

func teamSyncLastPath(dir string) string {
	return embedSidecarBase(dir) + ".team-sync-last"
}

func isTeamSyncOffline() bool {
	v := strings.TrimSpace(os.Getenv("DEJA_OFFLINE"))
	return v == "1" || strings.EqualFold(v, "true")
}

func hasConfiguredTeams() bool {
	cfg, err := team.LoadTeamsConfig()
	return err == nil && len(cfg.Teams) > 0
}

func teamHasLocalPendingChanges(entry *team.Entry, lastAt time.Time, hasLast bool) bool {
	if entry == nil {
		return false
	}
	if st, err := team.LoadSyncState(entry.ID); err == nil && st.PendingPush {
		return true
	}
	if !hasLast {
		return true
	}
	if entry.LocalDir == "" || entry.MemberID == "" {
		return false
	}
	shard := filepath.Join(entry.LocalDir, team.ShardRelPath(entry.MemberID))
	info, err := os.Stat(shard)
	return err == nil && info.ModTime().After(lastAt)
}

func syncJoinedTeamsBackground(dir string, quiet bool, out, errOut io.Writer) (int, error) {
	cfg, err := team.LoadTeamsConfig()
	if err != nil || len(cfg.Teams) == 0 {
		return 0, err
	}
	if isTeamSyncOffline() || (dir != "" && vault.IsLocked(dir)) || vault.IsLocked(index.DefaultDir()) {
		return 0, nil
	}

	var attempted int
	var synced int
	var failed int
	for i := range cfg.Teams {
		entry := &cfg.Teams[i]
		if strings.TrimSpace(entry.Remote) == "" {
			continue
		}
		attempted++
		res, sErr := team.SyncTeam(context.Background(), entry, team.SyncOptions{})
		if sErr != nil {
			failed++
			if !quiet && errOut != nil {
				fmt.Fprintf(errOut, "deja: team %s: %s\n", entry.ID, safeForStatusline(sErr.Error(), 200))
			}
			continue
		}
		if res.Skipped || res.VaultLocked || res.Offline {
			continue
		}
		synced++
		if !quiet && out != nil {
			fmt.Fprintf(out, "deja: team %s (%d cards)\n", entry.ID, res.CardsCount)
		}
	}

	if synced > 0 && dir != "" {
		_ = index.EnsureTeamIndexNoWait(dir, true)
	}
	if attempted > 0 && dir != "" {
		now := strconv.FormatInt(time.Now().UnixNano(), 10)
		_ = atomicfile.Write(teamSyncLastPath(dir), []byte(now), 0o600)
	}
	if !quiet && attempted > 0 && failed == attempted {
		return synced, fmt.Errorf("none of the %d joined teams could be synced", attempted)
	}
	return synced, nil
}

func validateNoArgsCommand(name string, rest []string) error {
	if len(rest) == 0 {
		return nil
	}
	a := rest[0]
	if strings.HasPrefix(a, "-") {
		return unknownFlag(name, a, []string{})
	}
	return fmt.Errorf("%s takes no arguments — got %q", name, a)
}

func runSyncTimer(dir string, rest []string) error {
	if err := validateNoArgsCommand("sync-timer", rest); err != nil {
		return err
	}
	_, _ = syncJoinedTeamsBackground(dir, true, io.Discard, io.Discard)
	return nil
}

func runHookTeamSync(dir string, rest []string) error {
	if err := validateNoArgsCommand("hook-team-sync", rest); err != nil {
		return err
	}
	if dir != "" {
		defer func() { _ = os.Remove(teamSyncRunningPath(dir)) }()
	}
	_, _ = syncJoinedTeamsBackground(dir, true, io.Discard, io.Discard)
	return nil
}

func requestDetachedTeamSync(dir string) {
	if dir == "" || os.Getenv("DEJA_HOOK_TEAM_SYNC") != "" || isTeamSyncOffline() || vault.IsLocked(dir) || vault.IsLocked(index.DefaultDir()) {
		return
	}
	cfg, err := team.LoadTeamsConfig()
	if err != nil || len(cfg.Teams) == 0 {
		return
	}

	lastAt, hasLast := readTimestampFile(teamSyncLastPath(dir), true)
	if hasLast && time.Since(lastAt) < teamSyncRetryBackoff {
		return
	}
	hasPending := false
	for i := range cfg.Teams {
		if teamHasLocalPendingChanges(&cfg.Teams[i], lastAt, hasLast) {
			hasPending = true
			break
		}
	}
	if !hasPending && hasLast && time.Since(lastAt) < teamSyncAutoInterval {
		return
	}

	sentinel := teamSyncRunningPath(dir)
	stamp, ok := claimDetachedSentinel(sentinel, embedClaimHeld)
	if !ok {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		_ = os.Remove(sentinel)
		return
	}
	cmd := proc.CommandContext(context.Background(), exe, "hook-team-sync")
	cmd.Env = setEnvPairs(os.Environ(), "DEJA_HOOK_TEAM_SYNC", "1", "DEJA_INDEX_DIR", dir)
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		_ = os.Remove(sentinel)
		return
	}
	defer func() { _ = devNull.Close() }()
	cmd.Stdout = devNull
	cmd.Stderr = devNull

	pid, err := startTeamSyncWorker(cmd)
	if err != nil {
		_ = os.Remove(sentinel)
		return
	}
	recordWarmupOwner(sentinel, stamp, pid)
}
