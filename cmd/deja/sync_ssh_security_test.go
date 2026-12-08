package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/peers"
)

func hasDoubleDashBeforePositional(args []string) bool {
	for i := 0; i < len(args); i++ {
		if args[i] == "-o" {
			i++
			continue
		}
		if args[i] == "--" {
			return i+1 < len(args)
		}
		if strings.HasPrefix(args[i], "-") {
			continue
		}
		return false
	}
	return false
}

func TestSyncSSHRejectsLeadingDashAndPassesDoubleDash(t *testing.T) {
	setupLocalIndex(t)
	t.Setenv("DEJA_PEERS_FILE", os.Getenv("DEJA_INDEX_DIR")+"-peers.json")

	old := sshRunner
	defer func() { sshRunner = old }()
	called := false
	sshRunner = func(_ string, _ ...string) (string, error) {
		called = true
		return "", nil
	}

	if err := syncSSHHost(os.Getenv("DEJA_INDEX_DIR"), "-oProxyCommand=id", false, false, false); err == nil {
		t.Fatal("expected invalid host error for leading dash")
	}
	if called {
		t.Fatal("sshRunner should not be invoked for invalid host")
	}

	poisoned := `{"peers":[{"host":"-oProxyCommand=id"}]}`
	if err := os.WriteFile(peers.Path(), []byte(poisoned), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runSyncAll(os.Getenv("DEJA_INDEX_DIR"), false); err == nil {
		t.Fatal("expected error from runSyncAll with poisoned peer")
	}
	if called {
		t.Fatal("sshRunner must not run for poisoned peers.json host")
	}

	var seenCalls [][]string
	sshRunner = func(name string, args ...string) (string, error) {
		seenCalls = append(seenCalls, append([]string{name}, args...))
		if name == "ssh" && args[len(args)-1] == "mktemp -d" {
			return "/tmp/remote-out", nil
		}
		if name == "ssh" && strings.Contains(args[len(args)-1], "sync export") {
			return "deja: exported 1 records", nil
		}
		if name == "scp" {
			dest := strings.TrimSuffix(args[len(args)-1], "/")
			if fi, err := os.Stat(dest); err == nil && fi.IsDir() {
				f, err := os.Create(filepath.Join(dest, "deja-sync-remote-1.jsonl"))
				if err != nil {
					return "", err
				}
				enc := json.NewEncoder(f)
				if err := enc.Encode(index.SyncRecord{Harness: "claude", SessionID: "remote-1", Project: "otherbox", Role: "user", Text: "double dash needle", Time: time.Date(2026, 1, 3, 4, 5, 6, 0, time.UTC)}); err != nil {
					_ = f.Close()
					return "", err
				}
				_ = f.Close()
			}
			return "", nil
		}
		return "deja: imported 1 records", nil
	}

	if err := syncSSHHost(os.Getenv("DEJA_INDEX_DIR"), "minihost", false, false, true); err != nil {
		t.Fatalf("syncSSHHost both: %v", err)
	}
	if len(seenCalls) == 0 {
		t.Fatal("expected ssh/scp calls")
	}
	for _, call := range seenCalls {
		if !hasDoubleDashBeforePositional(call[1:]) {
			t.Fatalf("%s call missing `--` before host/target: %v", call[0], call)
		}
	}
}

func TestSyncSSHPushCleansRemoteTempDirOnSCPFailure(t *testing.T) {
	setupLocalIndex(t)
	old := sshRunner
	defer func() { sshRunner = old }()
	var cleanedRemote bool
	sshRunner = func(name string, args ...string) (string, error) {
		if name == "ssh" && args[len(args)-1] == "mktemp -d" {
			return "/tmp/remote-push-fail", nil
		}
		if name == "scp" {
			return "connection reset", errors.New("exit status 1")
		}
		last := args[len(args)-1]
		if name == "ssh" && strings.Contains(last, "rm -rf") && strings.Contains(last, "/tmp/remote-push-fail") {
			cleanedRemote = true
			return "", nil
		}
		return "", nil
	}
	err := syncSSHPush(os.Getenv("DEJA_INDEX_DIR"), "minihost", true)
	if err == nil {
		t.Fatal("expected scp failure")
	}
	if !cleanedRemote {
		t.Fatal("expected push scp failure to clean up remote temp dir")
	}
}

func TestSyncSSHPullFallsBackWhenUnknownFlagIsInStderr(t *testing.T) {
	setupLocalIndex(t)
	t.Setenv("DEJA_MACHINE", "laptop")
	old := sshRunner
	defer func() { sshRunner = old }()
	var exportCmds []string
	sshRunner = func(name string, args ...string) (string, error) {
		last := args[len(args)-1]
		if name == "ssh" && last == "mktemp -d" {
			return "/tmp/remote-out", nil
		}
		if name == "ssh" && strings.Contains(last, "sync export") {
			exportCmds = append(exportCmds, last)
			if strings.Contains(last, "--defer-watermark") || strings.Contains(last, "--peer") {
				return "", errors.New(`exit status 1: sync export: unknown flag "--peer"`)
			}
			return "deja: exported 0 records", nil
		}
		return "", nil
	}
	if err := runSyncSSH(os.Getenv("DEJA_INDEX_DIR"), []string{"mini", "--pull"}); err != nil {
		t.Fatalf("pull fallback from error string failed: %v", err)
	}
	if len(exportCmds) != 2 {
		t.Fatalf("exportCmds = %d (%v), want 2", len(exportCmds), exportCmds)
	}
}

func TestSyncSSHPullDefersRemoteWatermarkUntilLocalImportSucceeds(t *testing.T) {
	t.Run("modern_remote_scp_failure_skips_ack_and_avoids_advanced_warning", func(t *testing.T) {
		setupLocalIndex(t)
		old := sshRunner
		defer func() { sshRunner = old }()
		var commands []string
		sshRunner = func(name string, args ...string) (string, error) {
			last := args[len(args)-1]
			if name == "ssh" {
				commands = append(commands, last)
				if last == "mktemp -d" {
					return "/tmp/remote-defer", nil
				}
				if strings.Contains(last, "sync export") {
					return "deja: exported 1 records", nil
				}
				return "", nil
			}
			if name == "scp" {
				return "timeout", errors.New("exit status 1")
			}
			return "", nil
		}
		err := syncSSHPull(os.Getenv("DEJA_INDEX_DIR"), "minihost", false)
		if err == nil {
			t.Fatal("expected scp error")
		}
		if strings.Contains(err.Error(), "already advanced its watermark") {
			t.Fatalf("unexpected advanced-watermark warning when remote export used --defer-watermark: %v", err)
		}
		if !slices.ContainsFunc(commands, func(c string) bool { return strings.Contains(c, "--defer-watermark") }) {
			t.Fatalf("expected --defer-watermark in remote export command: %v", commands)
		}
		if slices.ContainsFunc(commands, func(c string) bool { return strings.Contains(c, "sync ack") }) {
			t.Fatalf("did not expect sync ack when scp failed: %v", commands)
		}
		if !slices.ContainsFunc(commands, func(c string) bool { return strings.Contains(c, "rm -rf") }) {
			t.Fatalf("expected remote cleanup on scp failure: %v", commands)
		}
	})

	t.Run("modern_remote_import_failure_skips_ack", func(t *testing.T) {
		setupLocalIndex(t)
		old := sshRunner
		defer func() { sshRunner = old }()
		var commands []string
		sshRunner = func(name string, args ...string) (string, error) {
			last := args[len(args)-1]
			if name == "ssh" {
				commands = append(commands, last)
				if last == "mktemp -d" {
					return "/tmp/remote-corrupt", nil
				}
				if strings.Contains(last, "sync export") {
					return "deja: exported 1 records", nil
				}
				return "", nil
			}
			if name == "scp" {
				dest := strings.TrimSuffix(args[len(args)-1], "/")
				if err := os.WriteFile(filepath.Join(dest, "deja-sync-bad-1.jsonl"), []byte("{not json\n"), 0o600); err != nil {
					return "", err
				}
				return "", nil
			}
			return "", nil
		}
		err := syncSSHPull(os.Getenv("DEJA_INDEX_DIR"), "minihost", false)
		if err == nil {
			t.Fatal("expected corrupt JSONL import error")
		}
		if strings.Contains(err.Error(), "already advanced its watermark") {
			t.Fatalf("unexpected advanced-watermark warning on deferred import error: %v", err)
		}
		if slices.ContainsFunc(commands, func(c string) bool { return strings.Contains(c, "sync ack") }) {
			t.Fatalf("did not expect sync ack on import failure: %v", commands)
		}
		if !slices.ContainsFunc(commands, func(c string) bool { return strings.Contains(c, "rm -rf") }) {
			t.Fatalf("expected remote cleanup on deferred import failure: %v", commands)
		}
	})

	t.Run("modern_remote_acks_only_after_import_succeeds", func(t *testing.T) {
		setupLocalIndex(t)
		old := sshRunner
		defer func() { sshRunner = old }()
		var commands []string
		sshRunner = func(name string, args ...string) (string, error) {
			last := args[len(args)-1]
			if name == "ssh" {
				commands = append(commands, last)
				if last == "mktemp -d" {
					return "/tmp/remote-ok", nil
				}
				if strings.Contains(last, "sync export") {
					return "deja: exported 1 records", nil
				}
				return "", nil
			}
			if name == "scp" {
				dest := strings.TrimSuffix(args[len(args)-1], "/")
				f, err := os.Create(filepath.Join(dest, "deja-sync-remote-1.jsonl"))
				if err != nil {
					return "", err
				}
				enc := json.NewEncoder(f)
				_ = enc.Encode(index.SyncRecord{Harness: "claude", SessionID: "remote-ack", Project: "otherbox", Role: "user", Text: "ack order needle", Time: time.Date(2026, 1, 3, 4, 5, 6, 0, time.UTC)})
				_ = f.Close()
				return "", nil
			}
			return "", nil
		}
		if err := syncSSHPull(os.Getenv("DEJA_INDEX_DIR"), "minihost", false); err != nil {
			t.Fatalf("syncSSHPull: %v", err)
		}
		ackIdx := slices.IndexFunc(commands, func(c string) bool { return strings.Contains(c, "sync ack") && strings.Contains(c, "rm -rf") })
		if ackIdx < 0 {
			t.Fatalf("expected remote sync ack + rm -rf after import: %v", commands)
		}
	})

	t.Run("medium_old_remote_without_defer_watermark_falls_back_and_keeps_warning", func(t *testing.T) {
		setupLocalIndex(t)
		t.Setenv("DEJA_MACHINE", "laptop")
		old := sshRunner
		defer func() { sshRunner = old }()
		var exportCmds []string
		var cleaned bool
		sshRunner = func(name string, args ...string) (string, error) {
			last := args[len(args)-1]
			if name == "ssh" && last == "mktemp -d" {
				return "/tmp/remote-med", nil
			}
			if name == "ssh" && strings.Contains(last, "sync export") {
				exportCmds = append(exportCmds, last)
				if strings.Contains(last, "--defer-watermark") {
					return `deja: sync export: unknown flag "--defer-watermark" — only --full, --include-imported and --peer are accepted`, errors.New("exit status 1")
				}
				return "deja: exported 1 records", nil
			}
			if name == "ssh" && strings.Contains(last, "rm -rf") {
				cleaned = true
				return "", nil
			}
			if name == "scp" {
				return "permission denied", errors.New("exit status 1")
			}
			return "", nil
		}
		err := syncSSHPull(os.Getenv("DEJA_INDEX_DIR"), "minihost", false)
		if err == nil || !strings.Contains(err.Error(), "already advanced its watermark") {
			t.Fatalf("expected legacy advanced-watermark hint when --defer-watermark rejected, got %v", err)
		}
		if len(exportCmds) != 2 || !strings.Contains(exportCmds[1], "--peer") || strings.Contains(exportCmds[1], "--defer-watermark") {
			t.Fatalf("unexpected fallback exportCmds: %v", exportCmds)
		}
		if !cleaned {
			t.Fatal("expected cleanup after legacy scp failure")
		}
	})
}

func TestRunSyncAllRejectsInvalidStoredPeerHost(t *testing.T) {
	setupLocalIndex(t)
	t.Setenv("DEJA_PEERS_FILE", os.Getenv("DEJA_INDEX_DIR")+"-peers.json")

	old := sshRunner
	defer func() { sshRunner = old }()
	called := false
	sshRunner = func(_ string, _ ...string) (string, error) {
		called = true
		return "", nil
	}

	raw := `{"peers":[{"host":"-oProxyCommand=id"}]}`
	if err := os.WriteFile(peers.Path(), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runSyncAll(os.Getenv("DEJA_INDEX_DIR"), false); err == nil {
		t.Fatal("expected runSyncAll to reject invalid stored peer host")
	}
	if called {
		t.Fatal("sshRunner must not be called for invalid stored peer host")
	}
}

// --pull beside --both read like a pull but ran a push first (#6419); the
// conflicting direction flags are refused before any SSH is attempted.
func TestSyncSSHRefusesPullBesideBoth(t *testing.T) {
	setupLocalIndex(t)
	old := sshRunner
	defer func() { sshRunner = old }()
	called := false
	sshRunner = func(_ string, _ ...string) (string, error) {
		called = true
		return "", nil
	}
	err := runSyncSSH(os.Getenv("DEJA_INDEX_DIR"), []string{"host.invalid", "--pull", "--both"})
	if err == nil {
		t.Fatal("expected a conflicting-flags error for --pull with --both")
	}
	if !strings.Contains(err.Error(), "--pull cannot be combined with --both") {
		t.Errorf("err = %v, want a conflicting-direction message", err)
	}
	if called {
		t.Fatal("sshRunner must not run when the direction flags conflict")
	}
}
