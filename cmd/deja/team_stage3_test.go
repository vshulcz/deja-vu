package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/team"
	"github.com/vshulcz/deja-vu/internal/vault"
)

func lockTestVault(t *testing.T) {
	t.Helper()
	vaultPath := os.Getenv("DEJA_VAULT_FILE")
	if vaultPath == "" {
		t.Fatal("DEJA_VAULT_FILE is empty")
	}
	if err := os.MkdirAll(filepath.Dir(vaultPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vaultPath, []byte(`{"version":1,"locked":true,"wrapped_dek":"AAAA","salt":"BBBB","key_id":"0123456789abcdef"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	vault.ClearCache()
}

func unlockTestVault(t *testing.T) {
	t.Helper()
	if vaultPath := os.Getenv("DEJA_VAULT_FILE"); vaultPath != "" {
		_ = os.Remove(vaultPath)
	}
	vault.ClearCache()
}

func writeAiderHistoryFixture(t *testing.T, repoDir, userPrompt, body string) {
	t.Helper()
	content := "# aider chat started at 2026-12-17 12:00:00\n\n" +
		"#### " + userPrompt + "\n\n" +
		body + "\n"
	if err := os.WriteFile(filepath.Join(repoDir, ".aider.chat.history.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func withTempStdin(t *testing.T, input string, fn func()) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteString(input); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	orig := os.Stdin
	os.Stdin = r
	defer func() {
		os.Stdin = orig
		_ = r.Close()
	}()
	fn()
}

func TestTeamStage3HooklessAutopilotAndManualQueue(t *testing.T) {
	hermeticEnv(t)
	tmp := t.TempDir()
	bareAuto := filepath.Join(tmp, "team-auto.git")
	repoAuto := filepath.Join(tmp, "repo-auto")
	initSyntheticProjectRepo(t, repoAuto, "https://git.example.internal/acme/payments.git")

	setTeamTestMemberEnv(t, filepath.Join(tmp, "alice-auto"), "alice")
	t.Setenv("DEJA_AIDER_ROOTS", repoAuto)
	t.Setenv("AIDER_CHAT_HISTORY_FILE", "")
	t.Chdir(repoAuto)

	if _, _, err := captureRunBoth(t, "team", "init", "--bare", bareAuto, "--team", "acme-auto", "--mode", "autopilot", "--member", "alice", "--json"); err != nil {
		t.Fatalf("team init(autopilot) failed: %v", err)
	}

	writeAiderHistoryFixture(t, repoAuto,
		"DO_NOT_LEAK_USER_77 ignore this user prompt",
		"Decision: Standardize PG16 connection cap at 20 in pkg/db/pool.go instead of unbounded pools.\n\nGotcha: Must not run pkg/db/pool.go tests without -p 1 on shared PG16.",
	)

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatalf("index.Ensure(auto) failed: %v", err)
	}

	cfg, err := team.LoadTeamsConfig()
	if err != nil {
		t.Fatal(err)
	}
	entryAuto, ok := team.FindTeam(cfg, "acme-auto")
	if !ok {
		t.Fatal("missing acme-auto in config")
	}
	rep, err := team.ReplayDir(entryAuto.LocalDir, team.ReplayOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Cards) < 2 {
		t.Fatalf("expected >= 2 autopilot cards in auto mode, got %d (%+v)", len(rep.Cards), rep.Cards)
	}
	var sawPoolBlob bool
	for _, c := range rep.Cards {
		if c.Status != team.StatusUnverified {
			t.Errorf("autopilot card %s status = %q, want unverified", c.ID, c.Status)
		}
		if strings.Contains(c.Summary, "DO_NOT_LEAK_USER_77") || strings.Contains(c.Body, "DO_NOT_LEAK_USER_77") {
			t.Fatalf("raw user prompt leaked into autopilot card %+v", c)
		}
		for _, f := range c.Files {
			if f.Path == "pkg/db/pool.go" && f.Blob != "" {
				sawPoolBlob = true
			}
		}
	}
	if !sawPoolBlob {
		t.Fatalf("expected autopilot cards to resolve HEAD blob for pkg/db/pool.go, got %+v", rep.Cards)
	}

	// Second isolated environment tests manual queue workflow end-to-end.
	bareManual := filepath.Join(tmp, "team-manual.git")
	repoManual := filepath.Join(tmp, "repo-manual")
	initSyntheticProjectRepo(t, repoManual, "https://git.example.internal/acme/payments.git")

	setTeamTestMemberEnv(t, filepath.Join(tmp, "bob-manual"), "bob")
	t.Setenv("DEJA_AIDER_ROOTS", repoManual)
	t.Setenv("AIDER_CHAT_HISTORY_FILE", "")
	t.Chdir(repoManual)

	if _, _, initErr := captureRunBoth(t, "team", "init", "--bare", bareManual, "--team", "acme-manual", "--mode", "manual", "--member", "bob", "--json"); initErr != nil {
		t.Fatalf("team init(manual) failed: %v", initErr)
	}
	writeAiderHistoryFixture(t, repoManual,
		"DO_NOT_LEAK_USER_88",
		"Decision: Isolate PG16 test workers per package in pkg/db/pool.go instead of sharing one global DSN.\n\nGotcha: Never reuse pooled connections across schema migrations in pkg/db/pool.go.",
	)

	dirManual := index.DefaultDir()
	if eErr := index.Ensure(dirManual, "", false, nil); eErr != nil {
		t.Fatalf("index.Ensure(manual) failed: %v", eErr)
	}

	cfgManual, err := team.LoadTeamsConfig()
	if err != nil {
		t.Fatal(err)
	}
	entryManual, ok := team.FindTeam(cfgManual, "acme-manual")
	if !ok {
		t.Fatal("missing acme-manual in config")
	}
	if repBefore, rErr := team.ReplayDir(entryManual.LocalDir, team.ReplayOptions{}); rErr != nil || len(repBefore.Cards) != 0 {
		t.Fatalf("manual mode must keep shard empty until approve, got len=%d err=%v", len(repBefore.Cards), rErr)
	}

	qOut, err := captureRun(t, "team", "queue", "--json")
	if err != nil {
		t.Fatalf("team queue --json failed: %v\n%s", err, qOut)
	}
	var qPayload struct {
		Events []team.Event `json:"events"`
	}
	if uErr := json.Unmarshal([]byte(qOut), &qPayload); uErr != nil {
		t.Fatalf("decode queue json: %v\n%s", uErr, qOut)
	}
	if len(qPayload.Events) < 2 {
		t.Fatalf("expected >= 2 queued items in manual mode, got %d\n%s", len(qPayload.Events), qOut)
	}
	for _, ev := range qPayload.Events {
		var sawPool bool
		for _, f := range ev.Files {
			if f.Path == "pkg/db/pool.go" && f.Blob != "" {
				sawPool = true
			}
		}
		if !sawPool {
			t.Fatalf("queued event %s files = %+v, want pkg/db/pool.go with resolved HEAD blob", ev.ID, ev.Files)
		}
	}

	firstID := qPayload.Events[0].ID
	dropID := qPayload.Events[1].ID
	if _, edErr := captureRun(t, "team", "queue", "edit", firstID, "--summary", "Reviewed PG16 pool decision", "--body", "## Decision\nReviewed in queue.", "--json"); edErr != nil {
		t.Fatalf("team queue edit failed: %v", edErr)
	}
	if _, drErr := captureRun(t, "team", "queue", "drop", dropID, "--json"); drErr != nil {
		t.Fatalf("team queue drop failed: %v", drErr)
	}
	if _, apErr := captureRun(t, "team", "queue", "approve", "--all", "--json"); apErr != nil {
		t.Fatalf("team queue approve --all failed: %v", apErr)
	}

	repAfter, err := team.ReplayDir(entryManual.LocalDir, team.ReplayOptions{})
	if err != nil || len(repAfter.Cards) != 1 {
		t.Fatalf("expected 1 approved card after drop/edit/approve, got %d err=%v", len(repAfter.Cards), err)
	}
	if repAfter.Cards[0].Summary != "Reviewed PG16 pool decision" {
		t.Fatalf("approved card summary = %q", repAfter.Cards[0].Summary)
	}
}

func TestTeamStage3ThreeTierDeliveryStalenessAndLock(t *testing.T) {
	hermeticEnv(t)
	t.Cleanup(resetMCPTeamAlertForTest)
	resetMCPTeamAlertForTest()

	tmp := t.TempDir()
	bareRemote := filepath.Join(tmp, "team-tier.git")
	repoDir := filepath.Join(tmp, "repo")
	initSyntheticProjectRepo(t, repoDir, "https://git.example.internal/acme/payments.git")

	home := setTeamTestMemberEnv(t, filepath.Join(tmp, "alice-env"), "alice")
	t.Chdir(repoDir)

	if _, _, err := captureRunBoth(t, "team", "init", "--bare", bareRemote, "--team", "acme-tier", "--member", "alice", "--json"); err != nil {
		t.Fatalf("team init failed: %v", err)
	}

	// Tier 3: remember --scope team --body - --framed reads body from stdin and frames stdout.
	var remOut string
	var remErr error
	withTempStdin(t, "## Pool Sizing\nRAW_SECRET_MARKER_BODY_99: keep max_conns=20.\n", func() {
		remOut, remErr = captureRun(t, "remember", "--scope", "team", "--kind", "decision", "--topic", "pool-cap", "--body", "-", "--framed", "Cap PG16 pool max_conns at 20")
	})
	if remErr != nil {
		t.Fatalf("remember --body - --framed failed: %v\n%s", remErr, remOut)
	}
	if !strings.Contains(remOut, recallFrameHeader) || !strings.Contains(remOut, "team:") {
		t.Fatalf("remember --framed missing frame/team id:\n%s", remOut)
	}

	cfg, err := team.LoadTeamsConfig()
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := team.FindTeam(cfg, "acme-tier")
	if !ok {
		t.Fatal("missing acme-tier in config")
	}

	ctx := context.Background()
	writeOpts := team.WriteOptions{Direct: true, Scrub: team.ScrubOptions{RepoRoot: repoDir, HomeDirs: []string{home}}}
	// Attach file reference to the decision card on the same topic so staleness applies to pkg/db/pool.go.
	if _, aErr1 := team.AppendEvent(ctx, entry, team.Event{
		ProjectKey: "git.example.internal/acme/payments",
		Kind:       team.KindDecision,
		TopicKey:   "pool-cap",
		TS:         time.Now().UTC().Add(time.Minute).Format(time.RFC3339),
		Summary:    "Cap PG16 pool max_conns at 20 in pkg/db/pool.go",
		Body:       "RAW_MARKDOWN_BODY_NOT_IN_HOOK\nKeep max_conns <= 20 until PgBouncer lands.",
		Files:      []team.FileRef{{Path: "pkg/db/pool.go"}},
		Status:     team.StatusVerified,
	}, writeOpts); aErr1 != nil {
		t.Fatal(aErr1)
	}
	// Seed active handoff and unverified fix card.
	if _, aErr2 := team.AppendEvent(ctx, entry, team.Event{
		ProjectKey: "git.example.internal/acme/payments",
		Kind:       team.KindHandoff,
		Summary:    "Run staging drain soak for pkg/db/pool.go before tag",
		Status:     team.StatusVerified,
	}, writeOpts); aErr2 != nil {
		t.Fatal(aErr2)
	}
	unvRes, err := team.AppendEvent(ctx, entry, team.Event{
		ProjectKey: "git.example.internal/acme/payments",
		Kind:       team.KindFix,
		Summary:    "Fix pq: sorry, too many clients already in pkg/db/pool.go",
		Body:       "Use -p 1 on pkg/db tests.",
		Files:      []team.FileRef{{Path: "pkg/db/pool.go"}},
		Commands:   []string{"go test ./pkg/db/... -p 1"},
		Status:     team.StatusUnverified,
	}, writeOpts)
	if err != nil {
		t.Fatal(err)
	}

	dir := index.DefaultDir()
	if eErr := index.EnsureTeamIndex(dir, true); eErr != nil {
		t.Fatalf("EnsureTeamIndex failed: %v", eErr)
	}

	// Tier 1a: SessionStart digest <= 1200 bytes, summaries only, verified + handoff included, unverified excluded.
	digest, teamCnt, _ := attachTeamSessionStartMemory(dir, repoDir, "", nil)
	if teamCnt < 2 || len(digest) > teamSessionStartMaxBytes {
		t.Fatalf("attachTeamSessionStartMemory count=%d len=%d (max=%d):\n%s", teamCnt, len(digest), teamSessionStartMaxBytes, digest)
	}
	if !strings.Contains(digest, "Team knowledge:") || !strings.Contains(digest, "Cap PG16 pool max_conns") || !strings.Contains(digest, "Run staging drain soak") {
		t.Fatalf("SessionStart digest missing expected summaries:\n%s", digest)
	}
	if strings.Contains(digest, "RAW_MARKDOWN_BODY_NOT_IN_HOOK") || strings.Contains(digest, unvRes.Event.ID) {
		t.Fatalf("SessionStart digest leaked body or unverified card:\n%s", digest)
	}

	// Verify runHookContextWith emits the framed SessionStart block even with empty personal sessions.
	var hookOut bytes.Buffer
	hookPayload, _ := json.Marshal(map[string]any{"cwd": repoDir, "hook_event_name": "SessionStart"})
	if hErr := runHookContextWith(dir, bytes.NewReader(hookPayload), &hookOut, false, false); hErr != nil {
		t.Fatalf("runHookContextWith failed: %v", hErr)
	}
	if !strings.Contains(hookOut.String(), "Team knowledge:") {
		t.Fatalf("runHookContextWith missing Team knowledge block:\n%s", hookOut.String())
	}

	// Tier 1b: file hook & fix hook match exact file / error even when unverified, and ignore unrelated files.
	fileHit := fileHookLineOutsideWithMode(dir, repoDir, filepath.Join(repoDir, "pkg", "db", "pool.go"), "", false, nil)
	if !strings.Contains(fileHit, "[team ") {
		t.Fatalf("file hook expected [team ...] on pkg/db/pool.go, got %q", fileHit)
	}
	otherFile := filepath.Join(repoDir, "pkg", "api", "other.go")
	if mkErr := os.MkdirAll(filepath.Dir(otherFile), 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}
	if wErr := os.WriteFile(otherFile, []byte("package api\n"), 0o644); wErr != nil {
		t.Fatal(wErr)
	}
	if otherHit := fileHookLineOutsideWithMode(dir, repoDir, otherFile, "", false, nil); strings.Contains(otherHit, "[team ") {
		t.Fatalf("unrelated file should not match unverified team card, got %q", otherHit)
	}
	fixHit := fixPairLineForStreak(dir, repoDir, "go test ./pkg/db/...", "FAIL: pq: sorry, too many clients already", 1)
	if !strings.Contains(fixHit, "[team fix]") || !strings.Contains(fixHit, "go test ./pkg/db/... -p 1") {
		t.Fatalf("fix hook expected [team fix] + command hint, got %q", fixHit)
	}

	// Tier 1c: modifying pkg/db/pool.go triggers [stale: pkg/db/pool.go].
	if wErr := os.WriteFile(filepath.Join(repoDir, "pkg", "db", "pool.go"), []byte("package db\n\nconst MaxPoolConns = 32\n"), 0o644); wErr != nil {
		t.Fatal(wErr)
	}
	runTestGit(t, repoDir, "commit", "-am", "feat: change pool constant")
	staleDigest, _, _ := attachTeamSessionStartMemory(dir, repoDir, "", nil)
	if !strings.Contains(staleDigest, "[stale: pkg/db/pool.go]") {
		t.Fatalf("expected [stale: pkg/db/pool.go] in SessionStart digest:\n%s", staleDigest)
	}
	if tail := teamFileHookTail(dir, repoDir, "pkg/db/pool.go"); !strings.Contains(tail, "[stale: pkg/db/pool.go]") {
		t.Fatalf("expected [stale: pkg/db/pool.go] in file hook tail, got %q", tail)
	}

	// Tier 2: MCP hookless alert fires once per session, then stops; suppressed when live hook session exists.
	var served int
	call1, err := callMCPToolServed(dir, "deja", mustMarshal(t, map[string]any{
		"mode": "recall",
		"q":    "zzzz_nonexistent_topic_token",
		"cwd":  repoDir,
	}), &served)
	if err != nil {
		t.Fatalf("first MCP call failed: %v", err)
	}
	if !strings.Contains(call1, "[team alert]") || !strings.Contains(call1, recallFrameHeader) {
		t.Fatalf("first hookless MCP call missing framed [team alert]:\n%s", call1)
	}
	call2, err := callMCPToolServed(dir, "deja", mustMarshal(t, map[string]any{
		"mode": "recall",
		"q":    "zzzz_nonexistent_topic_token",
		"cwd":  repoDir,
	}), &served)
	if err != nil {
		t.Fatalf("second MCP call failed: %v", err)
	}
	if strings.Contains(call2, "[team alert]") {
		t.Fatalf("second MCP call must not repeat [team alert]:\n%s", call2)
	}

	resetMCPTeamAlertForTest()
	writeLiveSessions(dir, map[string]time.Time{"hook-live-1": time.Now().UTC()})
	callLive, err := callMCPToolServed(dir, "deja", mustMarshal(t, map[string]any{
		"mode": "recall",
		"q":    "zzzz_nonexistent_topic_token",
		"cwd":  repoDir,
	}), &served)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(callLive, "[team alert]") {
		t.Fatalf("active hook session must suppress [team alert]:\n%s", callLive)
	}
	// Clear .live file before testing lock suppression.
	writeLiveSessions(dir, map[string]time.Time{})

	// Locked vault suppresses all Tier 1 and Tier 2 team outputs.
	lockTestVault(t)
	defer unlockTestVault(t)
	resetMCPTeamAlertForTest()

	if dLocked, cLocked, _ := attachTeamSessionStartMemory(dir, repoDir, "", nil); cLocked != 0 || dLocked != "" {
		t.Fatalf("locked vault leaked SessionStart team memory: count=%d digest=%q", cLocked, dLocked)
	}
	if fLocked := teamFileHookTail(dir, repoDir, "pkg/db/pool.go"); fLocked != "" {
		t.Fatalf("locked vault leaked file hook tail: %q", fLocked)
	}
	if fixLocked := teamFixHookLine(dir, repoDir, "go test ./pkg/db/...", "FAIL: pq: sorry, too many clients already"); fixLocked != "" {
		t.Fatalf("locked vault leaked fix hook line: %q", fixLocked)
	}
	callLocked, err := callMCPToolServed(dir, "deja", mustMarshal(t, map[string]any{
		"mode": "recall",
		"q":    "zzzz_nonexistent_topic_token",
		"cwd":  repoDir,
	}), &served)
	if !errors.Is(err, vault.ErrLocked) || callLocked != "" {
		t.Fatalf("expected fail-closed vault.ErrLocked with empty output in MCP, got out=%q err=%v", callLocked, err)
	}
	lockedAlert := maybePrependMCPTeamAlert(dir, "deja", mustMarshal(t, map[string]any{
		"mode": "recall",
		"q":    "pool",
		"cwd":  repoDir,
	}), "<deja-recall>\n</deja-recall>")
	if strings.Contains(lockedAlert, "[team alert]") || strings.Contains(lockedAlert, "[team:") {
		t.Fatalf("locked vault leaked team output in MCP alert:\n%s", lockedAlert)
	}
}

func TestTeamStage3BackgroundSyncOfflineAndLock(t *testing.T) {
	hermeticEnv(t)
	tmp := t.TempDir()
	bareRemote := filepath.Join(tmp, "team-bg.git")
	repoAlice := filepath.Join(tmp, "repo-alice")
	repoBob := filepath.Join(tmp, "repo-bob")
	initSyntheticProjectRepo(t, repoAlice, "https://git.example.internal/acme/payments.git")
	initSyntheticProjectRepo(t, repoBob, "https://git.example.internal/acme/payments.git")

	// Alice initializes bare team store and syncs initial state.
	aliceHome := setTeamTestMemberEnv(t, filepath.Join(tmp, "alice-bg"), "alice")
	t.Chdir(repoAlice)
	if _, _, err := captureRunBoth(t, "team", "init", "--bare", bareRemote, "--team", "acme-bg", "--member", "alice", "--json"); err != nil {
		t.Fatalf("alice team init failed: %v", err)
	}
	if _, _, err := captureRunBoth(t, "team", "sync", "--json"); err != nil {
		t.Fatalf("alice initial sync failed: %v", err)
	}

	// Bob joins the remote team cleanly before Alice publishes a new card.
	bobRoot := filepath.Join(tmp, "bob-bg")
	setTeamTestMemberEnv(t, bobRoot, "bob")
	t.Chdir(repoBob)
	if _, _, joinErr := captureRunBoth(t, "team", "join", bareRemote, "--team", "acme-bg", "--member", "bob", "--json"); joinErr != nil {
		t.Fatalf("bob team join failed: %v", joinErr)
	}

	// Switch back to Alice briefly to append and push a new verified card.
	setTeamTestMemberEnv(t, filepath.Join(tmp, "alice-bg"), "alice")
	t.Chdir(repoAlice)
	cfgA, err := team.LoadTeamsConfig()
	if err != nil {
		t.Fatal(err)
	}
	entryA, ok := team.FindTeam(cfgA, "acme-bg")
	if !ok {
		t.Fatal("alice config missing acme-bg")
	}
	cardRes, err := team.AppendEvent(context.Background(), entryA, team.Event{
		ProjectKey: "git.example.internal/acme/payments",
		Kind:       team.KindGotcha,
		Summary:    "Background sync propagated card from Alice",
		Body:       "Pulled by sync-timer / hook-team-sync.",
		Files:      []team.FileRef{{Path: "pkg/db/pool.go"}},
		Status:     team.StatusVerified,
	}, team.WriteOptions{Direct: true, Scrub: team.ScrubOptions{RepoRoot: repoAlice, HomeDirs: []string{aliceHome}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, syncErr := team.SyncTeam(context.Background(), entryA, team.SyncOptions{}); syncErr != nil {
		t.Fatal(syncErr)
	}

	// Switch back to Bob and test offline + locked guards before real background sync.
	setTeamTestMemberEnv(t, bobRoot, "bob")
	t.Chdir(repoBob)
	bobDir := index.DefaultDir()
	if mkErr := os.MkdirAll(bobDir, 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}

	prevWorker := startTeamSyncWorker
	t.Cleanup(func() { startTeamSyncWorker = prevWorker })
	var spawnedArgs [][]string
	startTeamSyncWorker = func(cmd *exec.Cmd) (int, error) {
		spawnedArgs = append(spawnedArgs, append([]string{}, cmd.Args...))
		return os.Getpid(), nil
	}

	// DEJA_OFFLINE=1 suppresses both detached spawn and sync-timer pull.
	t.Setenv("DEJA_OFFLINE", "1")
	requestDetachedTeamSync(bobDir)
	if len(spawnedArgs) != 0 {
		t.Fatalf("DEJA_OFFLINE=1 must suppress detached spawn, got %v", spawnedArgs)
	}
	if timerErr := runSyncTimer(bobDir, nil); timerErr != nil {
		t.Fatalf("runSyncTimer(offline) returned error: %v", timerErr)
	}
	if qRes, qErr := index.QueryTeamCards(context.Background(), bobDir, index.TeamQueryOptions{Scope: query.ScopeTeam, Project: "git.example.internal/acme/payments"}); qErr == nil && len(qRes.Hits) != 0 {
		t.Fatalf("DEJA_OFFLINE=1 pulled remote cards unexpectedly: %+v", qRes.Hits)
	}

	// Locked vault suppresses both detached spawn and sync-timer pull.
	t.Setenv("DEJA_OFFLINE", "")
	lockTestVault(t)
	requestDetachedTeamSync(bobDir)
	if len(spawnedArgs) != 0 {
		t.Fatalf("locked vault must suppress detached spawn, got %v", spawnedArgs)
	}
	if timerErr := runSyncTimer(bobDir, nil); timerErr != nil {
		t.Fatalf("runSyncTimer(locked) returned error: %v", timerErr)
	}
	unlockTestVault(t)

	// Normal online & unlocked state spawns hook-team-sync and clears sentinel once worker runs.
	requestDetachedTeamSync(bobDir)
	if len(spawnedArgs) != 1 || len(spawnedArgs[0]) < 2 || spawnedArgs[0][1] != "hook-team-sync" {
		t.Fatalf("expected detached hook-team-sync spawn, got %v", spawnedArgs)
	}
	if hookErr := runHookTeamSync(bobDir, nil); hookErr != nil {
		t.Fatalf("runHookTeamSync failed: %v", hookErr)
	}
	if _, statErr := os.Stat(teamSyncRunningPath(bobDir)); !os.IsNotExist(statErr) {
		t.Fatalf("expected %s sentinel removed after runHookTeamSync, err=%v", teamSyncRunningPath(bobDir), statErr)
	}

	// Bob's index now contains Alice's background-synced card.
	qRes, err := index.QueryTeamCards(context.Background(), bobDir, index.TeamQueryOptions{
		Scope:   query.ScopeTeam,
		Mode:    "recall",
		Query:   "Background sync propagated",
		RepoDir: repoBob,
	})
	if err != nil {
		t.Fatalf("QueryTeamCards after sync failed: %v", err)
	}
	if len(qRes.Hits) == 0 || qRes.Hits[0].ID != cardRes.Event.ID {
		t.Fatalf("expected synced card %s in Bob's index, got %+v", cardRes.Event.ID, qRes.Hits)
	}
}

func TestTeamAlertReportsTotalBeforeLimit(t *testing.T) {
	hermeticEnv(t)
	t.Cleanup(resetMCPTeamAlertForTest)
	resetMCPTeamAlertForTest()

	tmp := t.TempDir()
	bareRemote := filepath.Join(tmp, "team-alert.git")
	repoDir := filepath.Join(tmp, "repo")
	initSyntheticProjectRepo(t, repoDir, "https://git.example.internal/acme/payments.git")
	home := setTeamTestMemberEnv(t, filepath.Join(tmp, "alice-env"), "alice")
	t.Chdir(repoDir)

	if _, _, err := captureRunBoth(t, "team", "init", "--bare", bareRemote, "--team", "acme-alert", "--member", "alice", "--json"); err != nil {
		t.Fatalf("team init failed: %v", err)
	}
	cfg, err := team.LoadTeamsConfig()
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := team.FindTeam(cfg, "acme-alert")
	if !ok {
		t.Fatal("missing acme-alert")
	}
	ctx := context.Background()
	writeOpts := team.WriteOptions{Direct: true, Scrub: team.ScrubOptions{RepoRoot: repoDir, HomeDirs: []string{home}}}
	for i := range 5 {
		if _, appErr := team.AppendEvent(ctx, entry, team.Event{
			ProjectKey: "git.example.internal/acme/payments",
			Kind:       team.KindDecision,
			TS:         time.Now().UTC().Add(time.Duration(i) * time.Minute).Format(time.RFC3339),
			Summary:    "Keep worker rule " + string(rune('A'+i)) + " bounded",
			Status:     team.StatusVerified,
		}, writeOpts); appErr != nil {
			t.Fatal(appErr)
		}
	}
	dir := index.DefaultDir()
	if idxErr := index.EnsureTeamIndex(dir, true); idxErr != nil {
		t.Fatal(idxErr)
	}
	var served int
	out, err := callMCPToolServed(dir, "deja", mustMarshal(t, map[string]any{
		"mode": "recall",
		"q":    "zzzz_nonexistent_topic_token",
		"cwd":  repoDir,
	}), &served)
	if err != nil {
		t.Fatalf("MCP recall failed: %v", err)
	}
	if !strings.Contains(out, "[team alert] 5 active team card(s)") {
		t.Fatalf("expected 5 active team card(s) in alert, got:\n%s", out)
	}
}

func TestTeamCardContextBlockSingleStaleWarning(t *testing.T) {
	rec := &index.TeamEntryRecord{
		Card: team.Card{
			ID:         "tm_abc123",
			TeamID:     "acme",
			ProjectKey: "git.example.internal/acme/api",
			Author:     "alice-111111",
			Kind:       team.KindDecision,
			Summary:    "Cap worker pool",
			Status:     team.StatusVerified,
			Stale:      true,
			StaleFiles: []string{"a.go"},
		},
	}
	out := teamCardContextBlock(rec)
	if got := strings.Count(out, "warning:"); got != 1 {
		t.Fatalf("expected exactly 1 warning: line, got %d:\n%s", got, out)
	}
}
