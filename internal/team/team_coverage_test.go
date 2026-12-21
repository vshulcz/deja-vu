package team

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/vault"
)

func TestTeamStoreLifecycleRetractApproveAndLeave(t *testing.T) {
	ctx := context.Background()
	home := setupTeamTestEnv(t, "lifecycle")
	repoA := filepath.Join(home, "work", "payments")
	initSyntheticGitWorktree(t, repoA, "https://git.example.internal/acme/payments.git")
	repoB := filepath.Join(home, "work", "billing")
	initSyntheticGitWorktree(t, repoB, "https://git.example.internal/acme/billing.git")

	// Missing manifest returns ErrManifestNotFound; corrupt JSON returns parse error.
	emptyDir := t.TempDir()
	if _, err := LoadManifest(emptyDir); !errors.Is(err, ErrManifestNotFound) {
		t.Fatalf("LoadManifest(empty) = %v, want ErrManifestNotFound", err)
	}
	if err := os.WriteFile(filepath.Join(emptyDir, "manifest.json"), []byte("{bad-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadManifest(emptyDir); err == nil || errors.Is(err, ErrManifestNotFound) {
		t.Fatalf("LoadManifest(corrupt) = %v, want JSON error", err)
	}

	bareA := filepath.Join(t.TempDir(), "a.git")
	entryA, err := InitTeam(ctx, InitOptions{
		TeamID:   "alpha",
		Name:     "Alpha Team",
		Bare:     true,
		BarePath: bareA,
		BindRepo: repoA,
		Mode:     ModeManual,
		MemberID: "alice-111111",
		GitName:  "Alice",
		GitEmail: "alice@example.com",
	})
	if err != nil {
		t.Fatalf("InitTeam(alpha) failed: %v", err)
	}

	// Corrupt sync_state.json returns error rather than silently zeroing it.
	if wErr := atomicfileWriteHelper(SyncStatePath(entryA.ID), []byte("{corrupt")); wErr != nil {
		t.Fatal(wErr)
	}
	if _, stErr := LoadSyncState(entryA.ID); stErr == nil {
		t.Fatal("LoadSyncState(corrupt) = nil, want parse error")
	}

	// Queue an unverified event and verify ApproveQueue promotes StatusVerified and adds Confirmations.
	qRes, err := AppendEvent(ctx, &entryA, Event{
		ProjectKey: "git.example.internal/acme/payments",
		Kind:       KindGotcha,
		TopicKey:   "gotcha/db-locks",
		Summary:    "Always sort slice keys before batch locking",
		Status:     StatusUnverified,
	}, WriteOptions{Scrub: ScrubOptions{RepoRoot: repoA, HomeDirs: []string{home}}})
	if err != nil || !qRes.Queued {
		t.Fatalf("expected queued event, got res=%+v err=%v", qRes, err)
	}
	approved, err := ApproveQueue(ctx, &entryA, []string{qRes.Event.ID[:8]}, false, WriteOptions{})
	if err != nil || approved != 1 {
		t.Fatalf("ApproveQueue = (%d, %v), want (1, nil)", approved, err)
	}

	// Second card for ambiguous/prefix retract checks.
	resSecond, err := AppendEvent(ctx, &entryA, Event{
		ID:         qRes.Event.ID + "_extra",
		ProjectKey: "git.example.internal/acme/payments",
		Kind:       KindDecision,
		TopicKey:   "decision/retry",
		Summary:    "Use exponential backoff for remote fetch",
		Status:     StatusVerified,
	}, WriteOptions{Direct: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, ambErr := RetractCard(ctx, &entryA, qRes.Event.ID[:8], "ambiguous prefix test", WriteOptions{}); ambErr == nil {
		t.Fatal("expected ambiguous prefix error on shared card ID prefix")
	}
	if _, missErr := RetractCard(ctx, &entryA, "tm_doesnotexist", "missing test", WriteOptions{}); missErr == nil {
		t.Fatal("expected not-found error on missing prefix")
	}
	if _, nilErr := RetractCard(ctx, nil, resSecond.Event.ID, "nil entry", WriteOptions{}); nilErr == nil {
		t.Fatal("expected error for nil entry in RetractCard")
	}

	repBeforeRetract, err := ReplayDir(entryA.LocalDir, ReplayOptions{})
	if err != nil || len(repBeforeRetract.Cards) != 2 {
		t.Fatalf("ReplayDir before retract = (%d, %v), want 2 cards", len(repBeforeRetract.Cards), err)
	}
	for _, c := range repBeforeRetract.Cards {
		if c.ID == qRes.Event.ID {
			if c.Status != StatusVerified || !slices.Contains(c.Confirmations, entryA.MemberID) {
				t.Fatalf("ApproveQueue failed to promote card: status=%q conf=%v", c.Status, c.Confirmations)
			}
		}
	}

	if _, retErr := RetractCard(ctx, &entryA, resSecond.Event.ID, "superseded by retry v2", WriteOptions{}); retErr != nil {
		t.Fatalf("RetractCard failed: %v", retErr)
	}
	repAfterRetract, err := ReplayDir(entryA.LocalDir, ReplayOptions{})
	if err != nil || len(repAfterRetract.Cards) != 1 || repAfterRetract.Cards[0].ID != qRes.Event.ID {
		t.Fatalf("expected 1 card remaining after retract, got %+v err=%v", repAfterRetract.Cards, err)
	}

	// Second team + repo resolution & FindTeam coverage.
	bareB := filepath.Join(t.TempDir(), "b.git")
	entryB, err := InitTeam(ctx, InitOptions{
		TeamID:   "beta",
		Name:     "Beta Team",
		Bare:     true,
		BarePath: bareB,
		BindRepo: repoB,
		MemberID: "bob-222222",
		GitName:  "Bob",
		GitEmail: "bob@example.com",
	})
	if err != nil {
		t.Fatalf("InitTeam(beta) failed: %v", err)
	}
	cfg, err := LoadTeamsConfig()
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := ResolveTeamForRepo(ctx, cfg, repoA, ""); !ok || got.ID != entryA.ID {
		t.Fatalf("ResolveTeamForRepo(repoA) = (%+v, %v), want %s", got, ok, entryA.ID)
	}
	if got, ok := ResolveTeamForAutopilot(ctx, cfg, repoB); !ok || got.ID != entryB.ID {
		t.Fatalf("ResolveTeamForAutopilot(repoB) = (%+v, %v), want %s", got, ok, entryB.ID)
	}
	if got, ok := ResolveTeamForRepo(ctx, cfg, "", "Beta Team"); !ok || got.ID != entryB.ID {
		t.Fatalf("ResolveTeamForRepo(name override) = (%+v, %v), want %s", got, ok, entryB.ID)
	}
	if _, ok := ResolveTeamForRepo(ctx, cfg, filepath.Join(home, "work", "unbound"), ""); ok {
		t.Fatal("expected multi-team unbound dir not to match any team")
	}
	if _, ok := ResolveTeamForAutopilot(ctx, cfg, entryA.LocalDir); ok {
		t.Fatal("expected ResolveTeamForAutopilot inside team checkout to skip")
	}

	// LeaveTeam without purge keeps LocalDir; LeaveTeam with purge removes LocalDir; leaving missing team fails.
	if _, leaveErr := LeaveTeam("alpha", false); leaveErr != nil {
		t.Fatalf("LeaveTeam(alpha, false) failed: %v", leaveErr)
	}
	if _, statErr := os.Stat(entryA.LocalDir); statErr != nil {
		t.Fatalf("expected LocalDir %s to remain when purgeCheckout=false: %v", entryA.LocalDir, statErr)
	}
	if _, statErr := os.Stat(StateDir(entryA.ID)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected StateDir removed on LeaveTeam, got %v", statErr)
	}
	if _, leaveErr := LeaveTeam("beta", true); leaveErr != nil {
		t.Fatalf("LeaveTeam(beta, true) failed: %v", leaveErr)
	}
	if _, statErr := os.Stat(entryB.LocalDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected LocalDir %s purged when purgeCheckout=true, got %v", entryB.LocalDir, statErr)
	}
	if _, leaveErr := LeaveTeam("does-not-exist", false); leaveErr == nil {
		t.Fatal("expected LeaveTeam(unknown) error")
	}
}

func atomicfileWriteHelper(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func TestGitValidationJoinGuardAndEnvCoverage(t *testing.T) {
	ctx := context.Background()
	setupTeamTestEnv(t, "git-guard")

	// DetectProviderCLI with fake gh on PATH and with empty PATH.
	origPath := os.Getenv("PATH")
	binDir := t.TempDir()
	binName := "gh"
	if runtime.GOOS == "windows" {
		binName = "gh.exe"
	}
	if err := os.WriteFile(filepath.Join(binDir, binName), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	if got := DetectProviderCLI(); got != "gh" {
		t.Fatalf("DetectProviderCLI = %q, want gh", got)
	}
	t.Setenv("PATH", t.TempDir())
	if got := DetectProviderCLI(); got != "" {
		t.Fatalf("DetectProviderCLI(empty PATH) = %q, want empty", got)
	}
	t.Setenv("PATH", origPath)

	// validateGitRemote cases.
	for _, badRemote := range []string{"", "-upload-pack=evil", "https://example.com/\x00repo", "ext::sh -c evil", "FD::123"} {
		if err := validateGitRemote(badRemote); err == nil {
			t.Errorf("validateGitRemote(%q) = nil, want error", badRemote)
		}
	}
	for _, goodRemote := range []string{"https://github.com/acme/team.git", "git@git.example.internal:acme/team.git", "/tmp/bare.git"} {
		if err := validateGitRemote(goodRemote); err != nil {
			t.Errorf("validateGitRemote(%q) failed: %v", goodRemote, err)
		}
	}

	// validateGitRefName cases.
	for _, badRef := range []string{"", "-main", ".hidden", "main.", "main.lock", "feat/", "a..b", "a@{0}", "a b", "a~1", "a^2", "a:b", "a?b", "a*b", "a[0", `a\b`, "a\nb"} {
		if err := validateGitRefName(badRef); err == nil {
			t.Errorf("validateGitRefName(%q) = nil, want error", badRef)
		}
	}
	for _, goodRef := range []string{"main", "feat/team-memory"} {
		if err := validateGitRefName(goodRef); err != nil {
			t.Errorf("validateGitRefName(%q) failed: %v", goodRef, err)
		}
	}

	// InitTeam validation & dry-run edges.
	if _, err := InitTeam(ctx, InitOptions{TeamID: "badmode", Mode: "unknown"}); err == nil {
		t.Fatal("expected invalid mode error")
	}
	if _, err := InitTeam(ctx, InitOptions{TeamID: "badbare", Bare: true, BarePath: "-evil.git"}); err == nil {
		t.Fatal("expected invalid bare path error")
	}
	if _, err := InitTeam(ctx, InitOptions{TeamID: "badrem", Remote: "ext::sh"}); err == nil {
		t.Fatal("expected invalid remote error")
	}
	dryEntry, err := InitTeam(ctx, InitOptions{TeamID: "dry", Remote: "https://git.example.internal/acme/dry.git", DryRun: true})
	if err != nil || dryEntry.ID != "dry" {
		t.Fatalf("InitTeam(DryRun) = (%+v, %v)", dryEntry, err)
	}
	if _, syncErr := SyncTeam(ctx, nil, SyncOptions{}); syncErr == nil {
		t.Fatal("SyncTeam(nil) = nil, want error")
	}

	// nonInteractiveGitEnv default vs preserved SSH command.
	t.Setenv("GIT_ASKPASS", "prompt-me")
	t.Setenv("GIT_SSH_COMMAND", "")
	t.Setenv("GIT_SSH", "")
	envDefault := strings.Join(nonInteractiveGitEnv(), "\n")
	if !strings.Contains(envDefault, "GIT_SSH_COMMAND=ssh -o BatchMode=yes") || strings.Contains(envDefault, "GIT_ASKPASS=") {
		t.Fatalf("unexpected default nonInteractiveGitEnv:\n%s", envDefault)
	}
	t.Setenv("GIT_SSH_COMMAND", "ssh -i /tmp/id_team -o IdentitiesOnly=yes")
	envCustom := strings.Join(nonInteractiveGitEnv(), "\n")
	if !strings.Contains(envCustom, "GIT_SSH_COMMAND=ssh -i /tmp/id_team -o IdentitiesOnly=yes") {
		t.Fatalf("expected custom GIT_SSH_COMMAND preserved:\n%s", envCustom)
	}
}

func TestJoinTeamRefusesNonEmptyDirAndHandlesNoManifest(t *testing.T) {
	ctx := context.Background()
	setupTeamTestEnv(t, "join-guard")

	// Create a bare remote cloned from a repo without manifest.json.
	srcRepo := filepath.Join(t.TempDir(), "src")
	if err := os.MkdirAll(srcRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, srcRepo, "init", "-b", "main"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("USER", "")
	t.Setenv("USERNAME", "winuser")
	if err := ensureRepoGitIdentity(ctx, srcRepo, "", ""); err != nil {
		t.Fatalf("ensureRepoGitIdentity failed: %v", err)
	}
	if nameOut, nameErr := runGit(ctx, srcRepo, "config", "user.name"); nameErr != nil || nameOut != "winuser" {
		t.Fatalf("user.name = %q err=%v, want winuser", nameOut, nameErr)
	}
	if err := os.WriteFile(filepath.Join(srcRepo, "README.md"), []byte("no manifest\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, srcRepo, "add", "--", "README.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, srcRepo, "commit", "-m", "init"); err != nil {
		t.Fatal(err)
	}

	bareRemote := filepath.Join(t.TempDir(), "nomani.git")
	if _, err := runGit(ctx, "", "init", "--bare", "--", bareRemote); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, srcRepo, "remote", "add", "--", "origin", bareRemote); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, srcRepo, "push", "-u", "origin", "refs/heads/main"); err != nil {
		t.Fatal(err)
	}

	// Refuse overwriting non-empty LocalDir and keep sentinel file intact.
	nonEmptyDir := filepath.Join(t.TempDir(), "existing")
	if err := os.MkdirAll(nonEmptyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(nonEmptyDir, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := JoinTeam(ctx, JoinOptions{Remote: bareRemote, TeamID: "nomani", LocalDir: nonEmptyDir}); err == nil {
		t.Fatal("expected JoinTeam to refuse non-empty LocalDir")
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("sentinel file removed on failed join: %v", err)
	}

	// Empty LocalDir is accepted cleanly even without manifest.json.
	emptyTarget := filepath.Join(t.TempDir(), "empty-target")
	if err := os.MkdirAll(emptyTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	entry, err := JoinTeam(ctx, JoinOptions{
		Remote:   bareRemote,
		TeamID:   "nomani",
		LocalDir: emptyTarget,
		MemberID: "winuser-333333",
	})
	if err != nil {
		t.Fatalf("JoinTeam(empty target, no manifest) failed: %v", err)
	}
	if entry.Mode != ModeAutopilot {
		t.Fatalf("joined mode = %q, want %q", entry.Mode, ModeAutopilot)
	}
	if _, err := JoinTeam(ctx, JoinOptions{Remote: bareRemote, DryRun: true}); err != nil {
		t.Fatalf("JoinTeam(DryRun) failed: %v", err)
	}
}

func TestProjectRedactReplayAndAutopilotEdges(t *testing.T) {
	ctx := context.Background()

	// NormalizeRemoteURL file://, local path, ports, SCP brackets, and empty cases.
	if got := NormalizeRemoteURL("", nil); got != "" {
		t.Errorf("NormalizeRemoteURL empty = %q", got)
	}
	if got := NormalizeRemoteURL("file:///work/acme/payments.git", nil); !strings.HasPrefix(got, "local:payments-") {
		t.Errorf("NormalizeRemoteURL(file://) = %q, want local:payments-*", got)
	}
	if got := NormalizeRemoteURL("/work/acme/billing", nil); !strings.HasPrefix(got, "local:billing-") {
		t.Errorf("NormalizeRemoteURL(local path) = %q, want local:billing-*", got)
	}
	if got := NormalizeRemoteURL("ssh://git@git.example.internal:22/acme/payments.git", nil); got != "git.example.internal/acme/payments" {
		t.Errorf("NormalizeRemoteURL(ssh:22) = %q", got)
	}
	if got := NormalizeRemoteURL("[git.example.internal]:acme/payments.git", nil); got != "git.example.internal/acme/payments" {
		t.Errorf("NormalizeRemoteURL(scp bracket) = %q", got)
	}

	// Non-origin remote resolution + MemberID USERNAME fallback.
	repo := filepath.Join(t.TempDir(), "non-origin")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"remote", "add", "--", "upstream", "https://github.com/acme/upstream-repo.git"},
	} {
		if _, err := runGit(ctx, repo, args...); err != nil {
			t.Fatal(err)
		}
	}
	key, _, err := ResolveProjectKeyWithOptions(ctx, repo, ProjectResolveOptions{})
	if err != nil || key != "github.com/acme/upstream-repo" {
		t.Fatalf("ResolveProjectKeyWithOptions(non-origin) = (%q, %v), want github.com/acme/upstream-repo", key, err)
	}
	if _, _, errMissing := ResolveProjectKeyWithOptions(ctx, filepath.Join(t.TempDir(), "missing"), ProjectResolveOptions{}); errMissing == nil {
		t.Fatal("expected error for non-git dir")
	}
	t.Setenv("USER", "")
	t.Setenv("USERNAME", "CI_Runner")
	if mid := MemberID(ctx, t.TempDir(), ""); !strings.HasPrefix(mid, "ci-runner-") {
		t.Errorf("MemberID(USERNAME fallback) = %q, want ci_runner-*", mid)
	}

	// ShardRelPath preserves 31-char <handle>-<6hex> and strips traversal.
	longID := strings.Repeat("a", 24) + "-1a2b3c"
	if got := ShardRelPath(longID); got != "shards/"+longID+".jsonl" {
		t.Errorf("ShardRelPath(31 chars) = %q", got)
	}
	if got := ShardRelPath("../../etc/passwd"); strings.Contains(got, "..") || strings.Count(got, "/") != 1 {
		t.Errorf("ShardRelPath traversal not stripped: %q", got)
	}
	if got := ShardRelPath("!!!"); got != "shards/member.jsonl" {
		t.Errorf("ShardRelPath(empty sanitized) = %q, want shards/member.jsonl", got)
	}

	// ScrubEvent & AuditShardLines on ProjectKey, single-line raw prompt, symlinked RepoRoot, ReplayDir edges.
	realRoot := filepath.Join(t.TempDir(), "realrepo")
	if mkErr := os.MkdirAll(filepath.Join(realRoot, "pkg"), 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}
	linkRoot := filepath.Join(t.TempDir(), "linkrepo")
	if symErr := os.Symlink(realRoot, linkRoot); symErr == nil {
		scrubbed, sErr := ScrubEvent(Event{
			ProjectKey: "git.example.internal/acme/api",
			Kind:       KindGotcha,
			Summary:    "Fix path handling",
			Files:      []FileRef{{Path: filepath.Join(realRoot, "pkg", "main.go")}},
		}, ScrubOptions{RepoRoot: linkRoot})
		if sErr != nil || len(scrubbed.Files) == 0 || scrubbed.Files[0].Path != "pkg/main.go" {
			t.Fatalf("ScrubEvent(symlink RepoRoot) = (%+v, %v)", scrubbed, sErr)
		}
	}
	if _, rpErr := ScrubEvent(Event{ProjectKey: "github.com/acme/api", Summary: "User: paste key"}, ScrubOptions{}); !errors.Is(rpErr, ErrRawPrompt) {
		t.Fatalf("single-line User: in Summary err = %v, want ErrRawPrompt", rpErr)
	}
	if _, pkErr := ScrubEvent(Event{ProjectKey: "10.0.0.8/acme/api", Summary: "Private IP leaked in project key"}, ScrubOptions{}); pkErr == nil {
		t.Fatal("expected error when ProjectKey contains private IP")
	}
	if pkAuditErr := auditProjectKey("alex@acme.com/api", []string{"/Users/alex"}); pkAuditErr == nil {
		t.Fatal("expected auditProjectKey error on email")
	}
	if errFile := AuditShardFile(filepath.Join(t.TempDir(), "missing.jsonl"), nil); errFile != nil {
		t.Fatalf("AuditShardFile(missing) = %v, want nil", errFile)
	}
	emptyReplay, errEmpty := ReplayDir(t.TempDir(), ReplayOptions{})
	if errEmpty != nil || len(emptyReplay.Cards) != 0 {
		t.Fatalf("ReplayDir(no shards) = (%+v, %v)", emptyReplay, errEmpty)
	}

	// ValidateEvent error branches.
	for _, ev := range []*Event{
		nil,
		{V: 99, TeamID: "a", ProjectKey: "b", Author: "c"},
		{ProjectKey: "b", Author: "c"},
		{TeamID: "a", Author: "c"},
		{TeamID: "a", ProjectKey: "b"},
		{TeamID: "a", ProjectKey: "b", Author: "c", TS: "not-a-time"},
		{TeamID: "a", ProjectKey: "b", Author: "c", Op: OpRetract},
		{TeamID: "a", ProjectKey: "b", Author: "c", Op: OpUpsert, Kind: "bogus"},
		{TeamID: "a", ProjectKey: "b", Author: "c", Op: OpUpsert, Kind: KindFix, Summary: ""},
		{TeamID: "a", ProjectKey: "b", Author: "c", Op: OpUpsert, Kind: KindFix, Summary: "a\nb"},
		{TeamID: "a", ProjectKey: "b", Author: "c", Op: OpUpsert, Kind: KindFix, Summary: "ok", Status: "draft"},
		{TeamID: "a", ProjectKey: "b", Author: "c", Op: "unknown"},
	} {
		if vErr := ValidateEvent(ev); vErr == nil {
			t.Errorf("ValidateEvent(%+v) = nil, want error", ev)
		}
	}

	// Autopilot helpers: file://localhost, Windows drive URI, hasLaterPass, sameErrorStem, strconvError.
	refsLocalhost := normalizeRepoFileRef("file://localhost/repo/pkg/a.go:42:7", "/repo")
	if len(refsLocalhost) != 1 || refsLocalhost[0].Path != "pkg/a.go" {
		t.Errorf("normalizeRepoFileRef(file://localhost) = %+v, want pkg/a.go", refsLocalhost)
	}
	if refsWin := normalizeRepoFileRef("file:///C:/repo/pkg/a.go:10", ""); len(refsWin) != 0 {
		t.Errorf("normalizeRepoFileRef(Windows abs without root) = %+v, want nil", refsWin)
	}
	if refsHTTP := normalizeRepoFileRef("https://example.com/a.go", "/repo"); len(refsHTTP) != 0 {
		t.Errorf("normalizeRepoFileRef(https) = %+v, want nil", refsHTTP)
	}
	if !sameErrorStem("FAIL pkg/db", "fail pkg/db (1.2s)") || sameErrorStem("", "x") {
		t.Errorf("sameErrorStem failed")
	}
	if errNotInt.Error() != "not an integer" {
		t.Errorf("errNotInt.Error() = %q", errNotInt.Error())
	}
	msgs := []model.Message{
		{Role: model.RoleCommand, Text: "go test ./pkg/db"},
		{Role: model.RoleTool, Text: "FAIL pkg/db: timeout connecting"},
		{Role: model.RoleUser, Text: "try again"},
		{Role: model.RoleAssistant, Text: "All tests passed after adding connection retry.\n"},
		{Role: model.RoleCommand, Text: "go test ./pkg/api"},
		{Role: model.RoleTool, Text: "FAIL pkg/api: context deadline exceeded"},
	}
	if !hasLaterPass(msgs, 1, nil) {
		t.Error("hasLaterPass = false, want true")
	}
	if !isIgnoredAutopilotPath(".claude/settings.json") || isIgnoredAutopilotPath("pkg/db/pool.go") {
		t.Error("isIgnoredAutopilotPath unexpected result")
	}

	// ImportLegacyRepo on missing repo dir & malformed JSONL.
	if _, impErr := ImportLegacyRepo(ctx, nil, repo, WriteOptions{}); impErr == nil {
		t.Fatal("ImportLegacyRepo(nil) = nil, want error")
	}
	noDejaDir := t.TempDir()
	entryTmp := Entry{ID: "t", LocalDir: t.TempDir(), MemberID: "a-111111"}
	repNone, errNone := ImportLegacyRepo(ctx, &entryTmp, noDejaDir, WriteOptions{})
	if errNone != nil || repNone.Imported != 0 {
		t.Fatalf("ImportLegacyRepo(no .deja) = (%+v, %v)", repNone, errNone)
	}
}

func TestTeamFoldCaseConfigQueueSyncAndAutopilotHelpers(t *testing.T) {
	ctx := context.Background()
	setupTeamTestEnv(t, "extra-cov")

	// 1. Fold-case path helpers (exercising Windows and POSIX modes uniformly).
	if rel, err := filepathRelFoldWith(`/Users/Alex/Repo`, `/Users/alex/repo/Pkg/Main.go`, true); err != nil || rel != `Pkg/Main.go` {
		t.Errorf("filepathRelFoldWith(true) = (%q, %v)", rel, err)
	}
	if rel, err := filepathRelFoldWith(`/Users/Alex/Repo`, `/other/path`, true); err != nil || !strings.HasPrefix(rel, "..") {
		t.Errorf("filepathRelFoldWith(outside) = (%q, %v)", rel, err)
	}
	if got := replacePathPrefixWith(`C:\Users\Alex\app\a.go`, `c:\users\alex\`, `~/`, true); got != `~/app\a.go` {
		t.Errorf("replacePathPrefixWith(true) = %q", got)
	}
	if got := replacePathPrefixWith(`unchanged`, ``, `x`, false); got != `unchanged` {
		t.Errorf("replacePathPrefixWith(empty needle) = %q", got)
	}
	if !containsPathWith(`Path C:\Users\Alex\code`, `c:\users\alex`, true) || containsPathWith(`Path /tmp`, `/home`, false) {
		t.Error("containsPathWith failed")
	}
	if !isSubpathOrEqualWith(`/Repo/Pkg/a.go`, `/repo`, true) || isSubpathOrEqualWith(`/other/a.go`, `/repo`, true) || isSubpathOrEqualWith("", `/repo`, false) {
		t.Error("isSubpathOrEqualWith failed")
	}
	if got := appendUniqueStringTestHelper(); len(got) != 2 {
		t.Errorf("appendUniqueString helper = %v, want 2 elements", got)
	}

	// 2. TeamsConfig Load/Save/FindTeam & corrupt JSON recovery.
	if err := SaveTeamsConfig(TeamsConfig{
		ActiveTeam: "team-b",
		Teams: []Entry{
			{ID: "team-a", Name: "Alpha"},
			{ID: "team-b", Name: "Beta"},
		},
	}); err != nil {
		t.Fatalf("SaveTeamsConfig: %v", err)
	}
	cfg, err := LoadTeamsConfig()
	if err != nil {
		t.Fatalf("LoadTeamsConfig: %v", err)
	}
	if got, ok := FindTeam(cfg, ""); !ok || got.ID != "team-b" {
		t.Errorf("FindTeam(active) = (%+v, %v), want team-b", got, ok)
	}
	cfgNoActive := TeamsConfig{Teams: cfg.Teams}
	if got, ok := FindTeam(cfgNoActive, ""); !ok || got.ID != "team-a" {
		t.Errorf("FindTeam(first fallback) = (%+v, %v), want team-a", got, ok)
	}
	if _, ok := FindTeam(TeamsConfig{}, ""); ok {
		t.Error("FindTeam(empty config) = true, want false")
	}
	if _, ok := FindTeam(cfg, "missing-team"); ok {
		t.Error("FindTeam(unknown) = true, want false")
	}
	if wErr := atomicfileWriteHelper(TeamsConfigPath(), []byte("{not-json")); wErr != nil {
		t.Fatal(wErr)
	}
	if _, badCfgErr := LoadTeamsConfig(); badCfgErr == nil {
		t.Error("expected parse error for corrupt teams.json")
	}
	_ = os.Remove(TeamsConfigPath())

	// 3. InitTeam + VerifyCard + EditQueue + DropQueue + SyncTeam PullOnly/NoPush/VaultLocked + detached HEAD.
	repo := filepath.Join(t.TempDir(), "svc")
	initSyntheticGitWorktree(t, repo, "https://git.example.internal/acme/svc.git")
	bare := filepath.Join(t.TempDir(), "svc-team.git")
	entry, err := InitTeam(ctx, InitOptions{
		TeamID:   "svc-team",
		Name:     "Service Team",
		Bare:     true,
		BarePath: bare,
		BindRepo: repo,
		Mode:     ModeManual,
		MemberID: "alice-111111",
		GitName:  "Alice",
		GitEmail: "alice@example.com",
	})
	if err != nil {
		t.Fatalf("InitTeam: %v", err)
	}
	if mErr := SaveManifest(entry.LocalDir, Manifest{TeamID: entry.ID, Name: entry.Name}); mErr != nil {
		t.Fatalf("SaveManifest: %v", mErr)
	}

	// Queue two events to test EditQueue, DropQueue, and VerifyCard.
	q1, err := AppendEvent(ctx, &entry, Event{
		ProjectKey: "git.example.internal/acme/svc",
		Kind:       KindGotcha,
		Summary:    "Queued item one for edit",
		Status:     StatusUnverified,
	}, WriteOptions{})
	if err != nil || !q1.Queued {
		t.Fatalf("AppendEvent q1: (%+v, %v)", q1, err)
	}
	q2, err := AppendEvent(ctx, &entry, Event{
		ID:         q1.Event.ID + "_second",
		ProjectKey: "git.example.internal/acme/svc",
		Kind:       KindFix,
		Summary:    "Queued item two for drop",
		Status:     StatusUnverified,
	}, WriteOptions{})
	if err != nil || !q2.Queued {
		t.Fatalf("AppendEvent q2: (%+v, %v)", q2, err)
	}

	edited, err := EditQueue(ctx, &entry, q1.Event.ID, QueueEditPatch{
		Kind:     KindTopic,
		TopicKey: "arch/db-retry",
		SetTopic: true,
		Summary:  "Updated topic card summary",
		Body:     "## Outcome\n- Updated body.",
		SetBody:  true,
	}, WriteOptions{})
	if err != nil || edited.Kind != KindTopic || edited.TopicKey != "arch/db-retry" || edited.Summary != "Updated topic card summary" {
		t.Fatalf("EditQueue = (%+v, %v)", edited, err)
	}
	if _, eErr := EditQueue(ctx, &entry, "", QueueEditPatch{}, WriteOptions{}); eErr == nil {
		t.Error("EditQueue(empty ID) = nil, want error")
	}
	if _, eErr := EditQueue(ctx, nil, q1.Event.ID, QueueEditPatch{}, WriteOptions{}); eErr == nil {
		t.Error("EditQueue(nil entry) = nil, want error")
	}
	if _, eErr := EditQueue(ctx, &entry, "missing-id", QueueEditPatch{}, WriteOptions{}); eErr == nil {
		t.Error("EditQueue(missing) = nil, want error")
	}
	if _, eErr := EditQueue(ctx, &entry, q1.Event.ID[:8], QueueEditPatch{}, WriteOptions{}); eErr == nil {
		t.Error("EditQueue(ambiguous prefix) = nil, want error")
	}

	if dropped, dErr := DropQueue(entry.ID, []string{q2.Event.ID}, false); dErr != nil || dropped != 1 {
		t.Fatalf("DropQueue(single) = (%d, %v), want (1, nil)", dropped, dErr)
	}
	if droppedAll, dErr := DropQueue(entry.ID, nil, true); dErr != nil || droppedAll != 1 {
		t.Fatalf("DropQueue(all) = (%d, %v), want (1, nil)", droppedAll, dErr)
	}

	// VerifyCard happy path + errors.
	unverified, err := AppendEvent(ctx, &entry, Event{
		ProjectKey: "git.example.internal/acme/svc",
		Kind:       KindGotcha,
		Summary:    "Card waiting verification",
		Status:     StatusUnverified,
	}, WriteOptions{Direct: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, vErr := VerifyCard(ctx, nil, unverified.Event.ID, WriteOptions{}); vErr == nil {
		t.Error("VerifyCard(nil) = nil, want error")
	}
	if _, vErr := VerifyCard(ctx, &entry, "tm_unknown", WriteOptions{}); vErr == nil {
		t.Error("VerifyCard(missing) = nil, want error")
	}
	if _, vErr := VerifyCard(ctx, &entry, unverified.Event.ID[:10], WriteOptions{}); vErr != nil {
		t.Fatalf("VerifyCard(prefix) = %v", vErr)
	}

	// SyncTeam PullOnly, NoPush, missing entry, and VaultLocked.
	if _, sErr := SyncTeam(ctx, nil, SyncOptions{}); sErr == nil {
		t.Error("SyncTeam(nil) = nil, want error")
	}
	if sRes, sErr := SyncTeam(ctx, &entry, SyncOptions{NoPush: true}); sErr != nil || sRes.Pushed || !sRes.Committed {
		t.Errorf("SyncTeam(NoPush) = (%+v, %v), want Committed=true Pushed=false", sRes, sErr)
	}
	if sRes, sErr := SyncTeam(ctx, &entry, SyncOptions{PullOnly: true}); sErr != nil || sRes.Pushed {
		t.Errorf("SyncTeam(PullOnly) = (%+v, %v), want Pushed=false", sRes, sErr)
	}

	// Vault locked blocks SyncTeam, EditQueue, and ImportLegacyRepo.
	vaultPath := os.Getenv("DEJA_VAULT_FILE")
	if wErr := atomicfileWriteHelper(vaultPath, []byte(`{"version":1,"locked":true}`)); wErr != nil {
		t.Fatal(wErr)
	}
	vault.ClearCache()
	if sRes, sErr := SyncTeam(ctx, &entry, SyncOptions{}); !errors.Is(sErr, vault.ErrLocked) || !sRes.VaultLocked {
		t.Errorf("SyncTeam(vault locked) = (%+v, %v), want ErrLocked", sRes, sErr)
	}
	if _, eErr := EditQueue(ctx, &entry, "x", QueueEditPatch{}, WriteOptions{}); !errors.Is(eErr, vault.ErrLocked) {
		t.Errorf("EditQueue(vault locked) = %v, want ErrLocked", eErr)
	}
	if _, impErr := ImportLegacyRepo(ctx, &entry, repo, WriteOptions{}); !errors.Is(impErr, vault.ErrLocked) {
		t.Errorf("ImportLegacyRepo(vault locked) = %v, want ErrLocked", impErr)
	}
	if rErr := os.Remove(vaultPath); rErr != nil {
		t.Fatalf("remove vault.json: %v", rErr)
	}
	vault.ClearCache()

	// Detached HEAD in currentBranch returns "".
	if headRev, err := gitHeadRev(ctx, entry.LocalDir); err == nil && headRev != "" {
		if _, cErr := runGit(ctx, entry.LocalDir, "checkout", "--detach", headRev); cErr == nil {
			if b := currentBranch(ctx, entry.LocalDir); b != "" {
				t.Errorf("currentBranch(detached) = %q, want empty", b)
			}
		}
	}

	// 4. ImportLegacyRepo with malformed JSON, notes.jsonl, live_rules.jsonl, and duplicates.
	dejaDir := filepath.Join(repo, ".deja")
	if mkErr := os.MkdirAll(dejaDir, 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}
	notesContent := strings.Join([]string{
		"",
		"{bad-json",
		`{"summary":"","text":""}`,
		`{"kind":"topic","topic":"","rule":"Use context timeout on HTTP calls","files":["pkg/http.go"],"commands":["go test ./pkg"]}`,
		`{"kind":"fix","summary":"Duplicate summary","text":"detail body","status":"unverified"}`,
	}, "\n")
	rulesContent := `{"rule":"Duplicate summary"}` + "\n" + `{"summary":"Never ignore errcheck on WriteSync","kind":"decision","detail":"Check write errors explicitly"}` + "\n"
	if err := os.WriteFile(filepath.Join(dejaDir, "notes.jsonl"), []byte(notesContent), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dejaDir, "live_rules.jsonl"), []byte(rulesContent), 0o600); err != nil {
		t.Fatal(err)
	}
	impRep, impErr := ImportLegacyRepo(ctx, &entry, repo, WriteOptions{Scrub: ScrubOptions{RepoRoot: repo}})
	if impErr != nil || impRep.Imported != 3 || impRep.Skipped < 3 || impRep.FilesRead != 2 {
		t.Fatalf("ImportLegacyRepo(mixed) = (%+v, %v)", impRep, impErr)
	}

	// 5. ParseSSHConfig / splitSSHDirective variants.
	sshCfg := strings.Join([]string{
		"# comment",
		"HostName=global.example.internal",
		"Host corp *.wild !excluded",
		"  HostName = corp-git.example.internal",
		"  Port=2222",
		`  User="gituser"`,
		"Match host something",
		"  HostName ignored.example.internal",
	}, "\n")
	parsedSSH := ParseSSHConfig(sshCfg)
	if parsedSSH["corp"].HostName != "corp-git.example.internal" || parsedSSH["corp"].Port != "2222" || parsedSSH["corp"].User != "gituser" {
		t.Errorf("ParseSSHConfig = %+v", parsedSSH["corp"])
	}

	// 6. Autopilot helpers edge cases.
	msgTime := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)
	if got := autopilotSessionTS(model.Session{Messages: []model.Message{{Time: msgTime}}}); got != "2026-05-01T10:00:00Z" {
		t.Errorf("autopilotSessionTS(msg) = %q", got)
	}
	if got := autopilotSessionTS(model.Session{Started: msgTime}); got != "2026-05-01T10:00:00Z" {
		t.Errorf("autopilotSessionTS(started) = %q", got)
	}
	if got := autopilotSessionTS(model.Session{}); got != "" {
		t.Errorf("autopilotSessionTS(empty) = %q, want empty", got)
	}
	if sent := lastAssistantSentence(model.Session{Messages: []model.Message{
		{Role: model.RoleUser, Text: "ignored user text"},
		{Role: model.RoleAssistant, Text: "short"},
		{Role: model.RoleAssistant, Text: "- **Checked lock order carefully to avoid deadlocks across workers."},
	}}); sent != "Checked lock order carefully to avoid deadlocks across workers." {
		t.Errorf("lastAssistantSentence = %q", sent)
	}
	if got := lastAssistantSentence(model.Session{}); got != "" {
		t.Errorf("lastAssistantSentence(empty) = %q", got)
	}
	if len(capFileRefs([]FileRef{{Path: "a"}, {Path: "b"}, {Path: "c"}}, 2)) != 2 {
		t.Error("capFileRefs failed")
	}
	if len(capStrings([]string{"a", "b", "c"}, 2)) != 2 {
		t.Error("capStrings failed")
	}
	longCmd := "\n   \n" + strings.Repeat("x", 180)
	if got := cleanSingleCommand(longCmd); len([]rune(got)) > 160 {
		t.Errorf("cleanSingleCommand did not truncate: len=%d", len(got))
	}
	if got := cleanSingleCommand("   \n\t "); got != "" {
		t.Errorf("cleanSingleCommand(blank) = %q", got)
	}
	if got := cleanTechnicalSentence(strings.Repeat("word ", 60)); len([]rune(got)) > 180 {
		t.Errorf("cleanTechnicalSentence did not truncate: len=%d", len(got))
	}
	if got := buildFixSummary("panic: nil", "go test", "", []FileRef{{Path: "pkg/a.go"}}); !strings.Contains(got, "pkg/a.go") {
		t.Errorf("buildFixSummary(files+cmd) = %q", got)
	}
	if got := buildFixSummary("panic: nil", "go test", "", nil); !strings.Contains(got, "go test") {
		t.Errorf("buildFixSummary(cmd only) = %q", got)
	}
	if got := buildFixSummary("panic: nil", "", "", []FileRef{{Path: "pkg/a.go"}}); !strings.Contains(got, "pkg/a.go") {
		t.Errorf("buildFixSummary(files only) = %q", got)
	}
	if got := buildFixSummary("panic: nil", "", "", nil); got != "Fix panic: nil" {
		t.Errorf("buildFixSummary(default) = %q", got)
	}
	if got := deriveTopicKey("gotcha", nil, "Use explicit timeouts!"); got != "gotcha/use-explicit-timeouts" {
		t.Errorf("deriveTopicKey = %q", got)
	}
	if got := deriveTopicKey("gotcha", nil, "   !!!"); got != "gotcha" {
		t.Errorf("deriveTopicKey(empty slug) = %q", got)
	}
	if got := truncateBodyBytes("abc "+strings.Repeat("б", 200), 50); len(got) > 50 {
		t.Errorf("truncateBodyBytes len = %d > 50", len(got))
	}
	if got := truncateRunes("abcdefghij", 4); len([]rune(got)) > 4 {
		t.Errorf("truncateRunes(4) = %q", got)
	}
	if got := truncateRunes("abcdefghij", 3); got != "abc" {
		t.Errorf("truncateRunes(3) = %q", got)
	}
}

func appendUniqueStringTestHelper() []string {
	var list []string
	list, _ = appendUniqueString(list, "  ", true)
	list, _ = appendUniqueString(list, "Foo", true)
	list, _ = appendUniqueString(list, "foo", true)
	list, _ = appendUniqueString(list, "Bar", false)
	return list
}

func TestTeamGitDryRunDefaultsReplayAuditAndAutopilotGaveUp(t *testing.T) {
	ctx := context.Background()

	// Default path resolution without DEJA_* overrides.
	tmp := t.TempDir()
	home := filepath.Join(tmp, "default-paths-home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("DEJA_TEAMS_FILE", "")
	t.Setenv("DEJA_TEAMS_DIR", "")
	t.Setenv("DEJA_TEAM_STATE_DIR", "")
	t.Setenv("DEJA_VAULT_FILE", filepath.Join(home, ".config", "deja", "vault.json"))
	t.Setenv("DEJA_OFFLINE", "")

	if !strings.HasSuffix(TeamsConfigPath(), filepath.Join("deja", "teams.json")) {
		t.Errorf("default TeamsConfigPath = %q", TeamsConfigPath())
	}
	if !strings.HasSuffix(DefaultTeamsDir(), filepath.Join("deja", "teams")) {
		t.Errorf("default DefaultTeamsDir = %q", DefaultTeamsDir())
	}
	if !strings.HasSuffix(CheckoutDir("acme"), filepath.Join("deja", "teams", "acme")) {
		t.Errorf("default CheckoutDir = %q", CheckoutDir("acme"))
	}
	if !strings.HasSuffix(StateDir("acme"), filepath.Join("deja", "teams", ".state", "acme")) {
		t.Errorf("default StateDir = %q", StateDir("acme"))
	}

	// InitTeam & JoinTeam validation + DryRun + Offline + remote derivation.
	if _, err := InitTeam(ctx, InitOptions{Mode: "invalid-mode"}); err == nil {
		t.Error("InitTeam(invalid mode) = nil, want error")
	}
	dryInit, err := InitTeam(ctx, InitOptions{
		Remote: "https://git.example.internal/acme/platform-team.git",
		DryRun: true,
	})
	if err != nil || dryInit.ID != "platform-team" {
		t.Fatalf("InitTeam(DryRun) = (%+v, %v)", dryInit, err)
	}
	dryJoin, err := JoinTeam(ctx, JoinOptions{
		Remote: "https://git.example.internal/acme/platform-team.git",
		DryRun: true,
	})
	if err != nil || dryJoin.ID != "platform-team" {
		t.Fatalf("JoinTeam(DryRun) = (%+v, %v)", dryJoin, err)
	}

	t.Setenv("DEJA_OFFLINE", "1")
	if _, err = JoinTeam(ctx, JoinOptions{Remote: "https://git.example.internal/acme/a.git"}); err == nil {
		t.Error("JoinTeam(DEJA_OFFLINE=1) = nil, want error")
	}
	t.Setenv("DEJA_OFFLINE", "")

	// InitTeam bare without BarePath derives bare path from CheckoutDir; re-init with updated remote updates origin URL.
	eBare, err := InitTeam(ctx, InitOptions{
		TeamID:   "core",
		Bare:     true,
		MemberID: "alex-111111",
		GitName:  "Alex",
		GitEmail: "alex@example.com",
	})
	if err != nil {
		t.Fatalf("InitTeam(Bare default path) = %v", err)
	}
	bare2 := filepath.Join(t.TempDir(), "core2.git")
	if _, err = runGit(ctx, "", "init", "--bare", "--", bare2); err != nil {
		t.Fatal(err)
	}
	eUpdated, err := InitTeam(ctx, InitOptions{
		TeamID:   "core",
		Remote:   bare2,
		LocalDir: eBare.LocalDir,
		MemberID: "alex-111111",
		NoPush:   true,
	})
	if err != nil || eUpdated.Remote != bare2 {
		t.Fatalf("InitTeam(update remote) = (%+v, %v)", eUpdated, err)
	}

	// SyncTeam DryRun & Offline branches.
	drySync, err := SyncTeam(ctx, &eUpdated, SyncOptions{DryRun: true})
	if err != nil || !drySync.DryRun {
		t.Fatalf("SyncTeam(DryRun) = (%+v, %v)", drySync, err)
	}
	offSync, err := SyncTeam(ctx, &eUpdated, SyncOptions{Offline: true})
	if err != nil || !offSync.Offline || !offSync.Skipped {
		t.Fatalf("SyncTeam(Offline) = (%+v, %v)", offSync, err)
	}

	// JoinTeam reading TeamID from manifest.json and binding repo.
	repoApp := filepath.Join(tmp, "app-repo")
	initSyntheticGitWorktree(t, repoApp, "https://git.example.internal/acme/app-repo.git")
	bareJoin := filepath.Join(tmp, "join-remote.git")
	origEntry, err := InitTeam(ctx, InitOptions{
		TeamID:   "manifest-team",
		Name:     "Manifest Team",
		Bare:     true,
		BarePath: bareJoin,
		Mode:     ModeManual,
		LocalDir: filepath.Join(tmp, "origin-checkout"),
		MemberID: "alex-111111",
		GitName:  "Alex",
		GitEmail: "alex@example.com",
	})
	if err != nil {
		t.Fatalf("InitTeam(origin) = %v", err)
	}
	// Reset config so member B joins cleanly from bareJoin.
	_ = os.Remove(TeamsConfigPath())
	_ = origEntry
	joined, err := JoinTeam(ctx, JoinOptions{
		Remote:   bareJoin,
		BindRepo: repoApp,
		MemberID: "sam-222222",
		GitName:  "Sam",
		GitEmail: "sam@example.com",
	})
	if err != nil || joined.ID != "manifest-team" || joined.Name != "Manifest Team" || joined.Mode != ModeManual {
		t.Fatalf("JoinTeam(manifest) = (%+v, %v)", joined, err)
	}

	// AuditShardFile / AuditShardLines / ReplayDir malformed JSON line skipped.
	shardClean := filepath.Join(t.TempDir(), "shards", "clean-111111.jsonl")
	if mkErr := os.MkdirAll(filepath.Dir(shardClean), 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}
	validLine := `{"v":1,"id":"ev1","ts":"2026-05-01T10:00:00Z","team_id":"t","project_key":"github.com/acme/app","author":"sam-222222","op":"upsert","kind":"gotcha","summary":"Safe card","status":"verified"}`
	if wErr := os.WriteFile(shardClean, []byte("\n"+validLine+"\n"), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	if aErr := AuditShardFile(shardClean, []string{"/Users/alex"}); aErr != nil {
		t.Fatalf("AuditShardFile(clean) = %v", aErr)
	}
	for _, badLine := range []string{
		`{"summary":"leak /Users/alex/secret/file.go"}`,
		`{"summary":"token ` + syntheticToken() + `"}`,
		`{broken`,
		`{"team_id":"t","project_key":"github.com/acme/app","summary":"User: raw prompt","status":"verified"}`,
		`{"team_id":"t","project_key":"github.com/acme/app","op":"upsert","summary":"[REDACTED]","status":"verified"}`,
		`{"team_id":"t","project_key":"10.0.0.8/acme/app","op":"upsert","summary":"Private IP project","status":"verified"}`,
		`{"team_id":"t","project_key":"github.com/acme/app","op":"upsert","summary":"Contact ops@internal-corp.com","status":"verified"}`,
	} {
		if aErr := AuditShardLines(ShardRelPath("sam-222222"), []string{badLine}, []string{"/Users/alex"}); aErr == nil {
			t.Errorf("AuditShardLines(%s) = nil, want error", badLine)
		}
	}

	replayTeamDir := t.TempDir()
	if mkErr := os.MkdirAll(filepath.Join(replayTeamDir, "shards"), 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}
	if wErr := os.WriteFile(filepath.Join(replayTeamDir, "shards", "sam-222222.jsonl"), []byte("{broken-line\n"+validLine+"\n"), 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	repMal, repErr := ReplayDir(replayTeamDir, ReplayOptions{IncludeExpired: true})
	if repErr != nil || len(repMal.Cards) != 1 || len(repMal.MalformedLines) != 1 {
		t.Fatalf("ReplayDir(malformed shard) = (%+v, %v)", repMal, repErr)
	}

	// Custom errorLineFn, hasNextToolError, and ResolveTeamForRepo edge cases.
	if got := detectAutopilotErrorLine("first\nCUSTOM_FAIL: port 8080 busy", func(s string) string {
		if strings.Contains(s, "CUSTOM_FAIL") {
			return "CUSTOM_FAIL: port 8080 busy"
		}
		return ""
	}); got != "CUSTOM_FAIL: port 8080 busy" {
		t.Errorf("detectAutopilotErrorLine(fn) = %q", got)
	}
	if !hasNextToolError([]model.Message{
		{Role: model.RoleCommand, Text: "make test"},
		{Role: model.RoleUser, Text: "wait"},
		{Role: model.RoleTool, Text: "FAIL pkg/a"},
	}, 0, nil) {
		t.Error("hasNextToolError = false, want true")
	}
	if _, ok := ResolveTeamForRepo(ctx, TeamsConfig{}, repoApp, ""); ok {
		t.Error("ResolveTeamForRepo(empty) = true, want false")
	}
	if _, err := InitTeam(ctx, InitOptions{TeamID: "bad-remote", Remote: "-bad"}); err == nil {
		t.Error("InitTeam(bad remote) = nil, want error")
	}
	if _, err := InitTeam(ctx, InitOptions{TeamID: "bad-bare", Bare: true, BarePath: "-bad"}); err == nil {
		t.Error("InitTeam(bad bare) = nil, want error")
	}
	if wErr := atomicfileWriteHelper(os.Getenv("DEJA_VAULT_FILE"), []byte(`{"version":1,"locked":true}`)); wErr != nil {
		t.Fatal(wErr)
	}
	vault.ClearCache()
	if _, vErr := InitTeam(ctx, InitOptions{TeamID: "locked"}); !errors.Is(vErr, vault.ErrLocked) {
		t.Errorf("InitTeam(locked) = %v, want ErrLocked", vErr)
	}
	if _, vErr := JoinTeam(ctx, JoinOptions{Remote: bareJoin}); !errors.Is(vErr, vault.ErrLocked) {
		t.Errorf("JoinTeam(locked) = %v, want ErrLocked", vErr)
	}
	_ = os.Remove(os.Getenv("DEJA_VAULT_FILE"))
	vault.ClearCache()

	// ExtractAutopilotEvents: GaveUp decision + unresolved error + Next step handoff + far recurrence check.
	gaveUpSess := model.Session{
		GaveUp:  true,
		Touched: []string{filepath.Join(repoApp, "internal", "worker.go")},
		Messages: []model.Message{
			{Role: model.RoleCommand, Text: "go test ./internal/worker"},
			{Role: model.RoleToolOutput, Text: "FAIL internal/worker: deadlock in queue"},
			{Role: model.RoleAssistant, Text: "Reverted speculative worker pool rewrite because lock inversion remained unresolved."},
			{Role: model.RoleAssistant, Text: "Next step: split queue mutex from metrics lock before re-enabling worker pool."},
		},
	}
	evGaveUp := ExtractAutopilotEvents(gaveUpSess, repoApp, nil)
	var sawGaveUpDecision, sawHandoff bool
	for _, ev := range evGaveUp {
		if ev.Kind == KindDecision && strings.HasPrefix(ev.Summary, "Abandoned path:") {
			sawGaveUpDecision = true
		}
		if ev.Kind == KindHandoff && strings.Contains(ev.Summary, "unresolved:") {
			sawHandoff = true
		}
	}
	if !sawGaveUpDecision || !sawHandoff {
		t.Errorf("ExtractAutopilotEvents(GaveUp+Handoff) got %+v, want gaveUp decision & handoff", evGaveUp)
	}

	// Far recurrence (>15 msgs later) with FAIL stem recurring and no later pass suppresses false fix emission.
	longMsgs := make([]model.Message, 0, 23)
	longMsgs = append(longMsgs,
		model.Message{Role: model.RoleCommand, Text: "go test ./pkg/db"},
		model.Message{Role: model.RoleToolOutput, Text: "FAIL pkg/db: timeout connecting to replica"},
		model.Message{Role: model.RoleEdit, Text: "pkg/db/pool.go"},
		model.Message{Role: model.RoleCommand, Text: "go test ./pkg/db"},
		model.Message{Role: model.RoleAssistant, Text: "All tests passed on first retry."},
	)
	for range 16 {
		longMsgs = append(longMsgs, model.Message{Role: model.RoleAssistant, Text: "Working on unrelated docs formatting update."})
	}
	longMsgs = append(longMsgs,
		model.Message{Role: model.RoleCommand, Text: "go test ./pkg/db"},
		model.Message{Role: model.RoleToolOutput, Text: "FAIL pkg/db: timeout connecting to replica"},
	)
	fixes, unresolved, _, _ := extractAutopilotFixes(model.Session{Messages: longMsgs}, repoApp, nil, nil)
	if len(fixes) != 0 || !strings.Contains(unresolved, "FAIL pkg/db") {
		t.Errorf("extractAutopilotFixes(far recurrence) = (fixes=%d, unresolved=%q), want 0 fixes", len(fixes), unresolved)
	}

	// Project helpers, ResolveAlias, MemberID fallback, ApproveQueue errors, and SyncTeam rebase-conflict recovery.
	var nilManifest *Manifest
	if got := nilManifest.ResolveAlias("github.com/acme/a"); got != "github.com/acme/a" {
		t.Errorf("nil Manifest.ResolveAlias = %q", got)
	}
	mAlias := Manifest{ProjectAliases: map[string]string{"github.com/acme/old": "github.com/acme/new"}}
	if got := mAlias.ResolveAlias("github.com/acme/old"); got != "github.com/acme/new" {
		t.Errorf("Manifest.ResolveAlias(hit) = %q", got)
	}
	if got := localProjectKey("."); !strings.HasPrefix(got, "local:repo-") {
		t.Errorf("localProjectKey('.') = %q", got)
	}
	if got := joinNormalizedHostPath("", "", "a/b"); got != "a/b" {
		t.Errorf("joinNormalizedHostPath(empty host) = %q", got)
	}
	if got := joinNormalizedHostPath("git.example.internal", "2222", ""); got != "git.example.internal:2222" {
		t.Errorf("joinNormalizedHostPath(empty path) = %q", got)
	}
	if isFormattedMemberID("short") || isFormattedMemberID("alex-zzzzzz") || !isFormattedMemberID("alex-1a2b3c") {
		t.Error("isFormattedMemberID boundary mismatch")
	}

	// Fallback git user from USERNAME when git config and USER are unset.
	origUser := os.Getenv("USER")
	t.Setenv("USER", "")
	t.Setenv("USERNAME", "CI_User")
	emptyRepo := t.TempDir()
	if _, rErr := runGit(ctx, emptyRepo, "init"); rErr != nil {
		t.Fatal(rErr)
	}
	if idErr := ensureRepoGitIdentity(ctx, emptyRepo, "", ""); idErr != nil {
		t.Fatalf("ensureRepoGitIdentity: %v", idErr)
	}
	t.Setenv("USER", origUser)

	// SyncTeam rebase conflict recovery records LastError cleanly.
	conflictBare := filepath.Join(tmp, "conflict.git")
	cA, cErr := InitTeam(ctx, InitOptions{
		TeamID:   "conflict-team",
		Bare:     true,
		BarePath: conflictBare,
		LocalDir: filepath.Join(tmp, "conflict-a"),
		MemberID: "alex-111111",
		GitName:  "Alex",
		GitEmail: "alex@example.com",
	})
	if cErr != nil {
		t.Fatalf("InitTeam(conflict-a): %v", cErr)
	}
	cBDir := filepath.Join(tmp, "conflict-b")
	if _, cErr = runGit(ctx, "", "clone", "--", conflictBare, cBDir); cErr != nil {
		t.Fatal(cErr)
	}
	_ = ensureRepoGitIdentity(ctx, cBDir, "Bob", "bob@example.com")
	if wErr := SaveManifest(cBDir, Manifest{
		V:      SchemaVersion,
		TeamID: "conflict-team",
		Name:   "Remote Team",
		Remote: conflictBare,
		Mode:   ModeAutopilot,
	}); wErr != nil {
		t.Fatal(wErr)
	}
	if _, rErr := runGit(ctx, cBDir, "add", "manifest.json"); rErr != nil {
		t.Fatal(rErr)
	}
	if _, rErr := runGit(ctx, cBDir, "commit", "-m", "remote change"); rErr != nil {
		t.Fatal(rErr)
	}
	if _, rErr := runGit(ctx, cBDir, "push"); rErr != nil {
		t.Fatal(rErr)
	}
	if wErr := SaveManifest(cA.LocalDir, Manifest{
		V:      SchemaVersion,
		TeamID: "conflict-team",
		Name:   "Local Conflicting Team",
		Remote: conflictBare,
		Mode:   ModeAutopilot,
	}); wErr != nil {
		t.Fatal(wErr)
	}
	if _, syncConflictErr := SyncTeam(ctx, &cA, SyncOptions{}); syncConflictErr == nil {
		t.Error("SyncTeam(conflict) = nil, want pull --rebase error")
	}
	stAfterConflict, stLoadErr := LoadSyncState(cA.ID)
	if stLoadErr != nil || stAfterConflict.LastError == "" {
		t.Errorf("LoadSyncState after conflict = (%+v, %v), want LastError", stAfterConflict, stLoadErr)
	}

	// ApproveQueue error paths (nil, empty).
	if _, aErr := ApproveQueue(ctx, nil, nil, true, WriteOptions{}); aErr == nil {
		t.Error("ApproveQueue(nil) = nil, want error")
	}
	if n, aErr := ApproveQueue(ctx, &cA, nil, true, WriteOptions{}); aErr != nil || n != 0 {
		t.Errorf("ApproveQueue(empty) = (%d, %v), want (0, nil)", n, aErr)
	}

	// stripRepoPrefix, extractPathsFromText, ResolveProjectKey fallback remotes, BindRepoToTeam & dedupe.
	if got := stripRepoPrefix("outside", ""); got != "outside" {
		t.Errorf("stripRepoPrefix(empty root) = %q", got)
	}
	if got := stripRepoPrefix(`C:\repo\pkg\a.go`, `C:\repo\`); got != `pkg\a.go` {
		t.Errorf("stripRepoPrefix(windows sep) = %q", got)
	}
	if got := extractPathsFromText("\nedited "+filepath.Join(repoApp, "cmd", "main.go")+":12\n", repoApp); len(got) == 0 || got[0].Path != "cmd/main.go" {
		t.Errorf("extractPathsFromText(edited+line) = %+v", got)
	}
	if !containsHomeDir(`path "/Users/alex"`, []string{"/Users/alex"}) {
		t.Error("containsHomeDir(quoted) = false, want true")
	}
	if got := cleanParagraphExcept("skip\nline1\nline2\nline3\nline4\nline5", "skip"); strings.Contains(got, "line5") {
		t.Errorf("cleanParagraphExcept did not cap at 4 lines: %q", got)
	}
	if got := dedupeNonEmpty([]string{" a ", "", "a", "b"}); len(got) != 2 {
		t.Errorf("dedupeNonEmpty = %v", got)
	}
	if bErr := BindRepoToTeam(ctx, "nonexistent", repoApp); bErr == nil {
		t.Error("BindRepoToTeam(nonexistent) = nil, want error")
	}
	if bErr := BindRepoToTeam(ctx, cA.ID, ""); bErr != nil {
		t.Errorf("BindRepoToTeam(empty repoDir) = %v", bErr)
	}
	if bErr := BindRepoToTeam(ctx, cA.ID, cA.LocalDir); bErr != nil {
		t.Errorf("BindRepoToTeam(self dir) = %v", bErr)
	}

	// ResolveProjectKeyWithOptions: non-origin remote fallback + root-commit fallback when no remotes exist.
	altRepo := filepath.Join(tmp, "alt-remote-repo")
	initSyntheticGitWorktree(t, altRepo, "https://git.example.internal/acme/alt.git")
	_, _ = runGit(ctx, altRepo, "remote", "rename", "origin", "upstream")
	if pk, _, pkErr := ResolveProjectKey(ctx, altRepo, nil); pkErr != nil || pk != "git.example.internal/acme/alt" {
		t.Errorf("ResolveProjectKey(upstream fallback) = (%q, %v)", pk, pkErr)
	}
	_, _ = runGit(ctx, altRepo, "remote", "remove", "upstream")
	if pk, _, pkErr := ResolveProjectKey(ctx, altRepo, nil); pkErr != nil || !strings.HasPrefix(pk, "root:") {
		t.Errorf("ResolveProjectKey(root fallback) = (%q, %v)", pk, pkErr)
	}
	if got := NormalizeRemoteURL("file:///srv/git/myrepo.git", nil); !strings.HasPrefix(got, "local:myrepo-") {
		t.Errorf("NormalizeRemoteURL(file://) = %q", got)
	}
	if got := NormalizeRemoteURL("/srv/git/localrepo.git", nil); !strings.HasPrefix(got, "local:localrepo-") {
		t.Errorf("NormalizeRemoteURL(local path) = %q", got)
	}
	if got := NormalizeRemoteURL("", nil); got != "" {
		t.Errorf("NormalizeRemoteURL(empty) = %q", got)
	}

	// SyncState roundtrip with omitted team_id populates TeamID; resolveTeamByRepo via projectKey; ResolveTeamForRepo with unknown override.
	if wErr := atomicfileWriteHelper(SyncStatePath("custom-id"), []byte(`{"last_sync_ts":"2026-05-01T10:00:00Z"}`)); wErr != nil {
		t.Fatal(wErr)
	}
	if loadedSt, lErr := LoadSyncState("custom-id"); lErr != nil || loadedSt.TeamID != "custom-id" {
		t.Errorf("LoadSyncState(omitted team_id) = (%+v, %v)", loadedSt, lErr)
	}
	cfgMulti := TeamsConfig{
		ActiveTeam: "t1",
		Teams: []Entry{
			{ID: "t1", Name: "One", Projects: []string{"git.example.internal/acme/alt"}},
			{ID: "t2", Name: "Two", Projects: []string{"git.example.internal/acme/app-repo"}},
		},
	}
	if got, ok := ResolveTeamForRepo(ctx, cfgMulti, repoApp, ""); !ok || got.ID != "t2" {
		t.Errorf("ResolveTeamForRepo(by projectKey) = (%+v, %v), want t2", got, ok)
	}
	if _, ok := ResolveTeamForRepo(ctx, cfgMulti, repoApp, "no-such-team"); ok {
		t.Error("ResolveTeamForRepo(unknown override) = true, want false")
	}
	if _, ok := ResolveTeamForRepo(ctx, TeamsConfig{Teams: []Entry{{ID: "solo", Projects: []string{"other/repo"}}}}, repoApp, ""); ok {
		t.Error("ResolveTeamForRepo(single bound mismatch) = true, want false")
	}
	if got, ok := ResolveTeamForRepo(ctx, TeamsConfig{Teams: []Entry{{ID: "solo-unbound"}}}, repoApp, ""); !ok || got.ID != "solo-unbound" {
		t.Errorf("ResolveTeamForRepo(single unbound fallback) = (%+v, %v), want solo-unbound", got, ok)
	}
	if got, ok := ResolveTeamForRepo(ctx, TeamsConfig{Teams: []Entry{{ID: "solo-empty-dir"}}}, "", ""); !ok || got.ID != "solo-empty-dir" {
		t.Errorf("ResolveTeamForRepo(empty repoDir) = (%+v, %v)", got, ok)
	}
	if _, wErr := AppendEvent(ctx, &joined, Event{
		ProjectKey: "git.example.internal/acme/app-repo",
		Kind:       KindGotcha,
		Summary:    "Seeded card for replay-based autopilot repo resolution",
		Status:     StatusVerified,
	}, WriteOptions{Direct: true}); wErr != nil {
		t.Fatal(wErr)
	}
	if got, ok := ResolveTeamForAutopilot(ctx, TeamsConfig{Teams: []Entry{{ID: "seeded", LocalDir: joined.LocalDir}}}, repoApp); !ok || got.ID != "seeded" {
		t.Errorf("ResolveTeamForAutopilot(already seeded replay fallback) = (%+v, %v)", got, ok)
	}
	if _, ok := ResolveTeamForAutopilot(ctx, TeamsConfig{}, repoApp); ok {
		t.Error("ResolveTeamForAutopilot(empty) = true, want false")
	}
	// Decision/Gotcha labels with empty stripped rest and file blobs missing repo files.
	if blobs := ResolveFileBlobs(ctx, repoApp, []FileRef{{Path: "does-not-exist.go"}}); len(blobs) != 1 || blobs[0].Blob != "" {
		t.Errorf("ResolveFileBlobs(missing) = %+v", blobs)
	}
	evArch := ExtractAutopilotEvents(model.Session{
		GaveUp: false,
		Messages: []model.Message{
			{Role: model.RoleWrote, Text: "wrote " + filepath.Join(repoApp, "internal", "cfg.go")},
			{Role: model.RoleAssistant, Text: "- Architecture: keep team shards append-only per member to avoid merge conflicts."},
		},
	}, repoApp, nil)
	if len(evArch) == 0 || evArch[0].Kind != KindDecision {
		t.Errorf("ExtractAutopilotEvents(Architecture) = %+v", evArch)
	}
}
