package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/team"
)

func setTeamTestMemberEnv(t *testing.T, memberRoot, memberName string) string {
	t.Helper()
	home := filepath.Join(memberRoot, "home")
	for _, d := range []string{
		home,
		filepath.Join(home, ".config", "deja"),
		filepath.Join(home, ".local", "share", "deja", "teams"),
		filepath.Join(home, ".cache"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("DEJA_INDEX_DIR", filepath.Join(memberRoot, "index.db"))
	t.Setenv("DEJA_NOTES_FILE", filepath.Join(memberRoot, "notes.jsonl"))
	t.Setenv("DEJA_CLAUDE_ROOT", filepath.Join(memberRoot, "claude"))
	t.Setenv("DEJA_TEAMS_FILE", filepath.Join(home, ".config", "deja", "teams.json"))
	t.Setenv("DEJA_TEAMS_DIR", filepath.Join(home, ".local", "share", "deja", "teams"))
	t.Setenv("DEJA_TEAM_STATE_DIR", filepath.Join(home, ".local", "share", "deja", "teams", ".state"))
	t.Setenv("DEJA_VAULT_FILE", filepath.Join(home, ".config", "deja", "vault.json"))
	t.Setenv("DEJA_OFFLINE", "")
	t.Setenv("DEJA_VAULT_PASSPHRASE", "")
	t.Setenv("GIT_AUTHOR_NAME", memberName)
	t.Setenv("GIT_AUTHOR_EMAIL", memberName+"@example.com")
	t.Setenv("GIT_COMMITTER_NAME", memberName)
	t.Setenv("GIT_COMMITTER_EMAIL", memberName+"@example.com")
	return home
}

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Alice Tester",
		"GIT_AUTHOR_EMAIL=alice@example.com",
		"GIT_COMMITTER_NAME=Alice Tester",
		"GIT_COMMITTER_EMAIL=alice@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func initSyntheticProjectRepo(t *testing.T, dir, remoteURL string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "pkg", "db"), 0o755); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, dir, "init", "-b", "main")
	runTestGit(t, dir, "remote", "add", "origin", remoteURL)
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("# payments\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, dir, "add", "README.md")
	runTestGit(t, dir, "commit", "-m", "chore: init repo")

	poolSrc := "package db\n\nconst MaxPoolConns = 20\n"
	if err := os.WriteFile(filepath.Join(dir, "pkg", "db", "pool.go"), []byte(poolSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, dir, "add", "pkg/db/pool.go")
	runTestGit(t, dir, "commit", "-m", "feat: configure db pool")
	return runTestGit(t, dir, "rev-parse", "HEAD")
}

func TestTeamCLITwoMemberSyncVerifyRetract(t *testing.T) {
	hermeticEnv(t)
	tmp := t.TempDir()
	bareRemote := filepath.Join(tmp, "team-store.git")
	repoAlice := filepath.Join(tmp, "repo-alice")
	repoBob := filepath.Join(tmp, "repo-bob")

	initSyntheticProjectRepo(t, repoAlice, "https://git.example.internal/acme/payments.git")
	initSyntheticProjectRepo(t, repoBob, "https://git.example.internal/acme/payments.git")

	// Alice initializes bare team store, remembers a verified decision, appends an unverified card, and syncs.
	aliceRoot := filepath.Join(tmp, "alice-env")
	aliceHome := setTeamTestMemberEnv(t, aliceRoot, "alice")
	t.Chdir(repoAlice)

	initOut, initErr, err := captureRunBoth(t, "team", "init", "--bare", bareRemote, "--team", "acme-eng", "--member", "alice", "--json")
	if err != nil {
		t.Fatalf("alice team init failed: %v\nstdout: %s\nstderr: %s", err, initOut, initErr)
	}
	var initPayload struct {
		Team team.Entry `json:"team"`
	}
	if uErr := json.Unmarshal([]byte(initOut), &initPayload); uErr != nil {
		t.Fatalf("decode team init JSON: %v\n%s", uErr, initOut)
	}
	if initPayload.Team.ID != "acme-eng" {
		t.Fatalf("team init id = %q, want acme-eng", initPayload.Team.ID)
	}

	remOut, err := captureRun(t, "remember", "--scope", "team", "--kind", "decision", "--topic", "db-pool",
		"--body", "Keep pool max_conns <= 20 on PG16; revisit only after PgBouncer lands.\nFiles: pkg/db/pool.go\nCommand: go test ./pkg/db/...",
		"Cap PG16 pool max_conns at 20")
	if err != nil {
		t.Fatalf("alice remember --scope team failed: %v\n%s", err, remOut)
	}
	if !strings.Contains(remOut, "team:") {
		t.Fatalf("expected team:<id> confirmation, got %q", remOut)
	}

	cfg, err := team.LoadTeamsConfig()
	if err != nil {
		t.Fatal(err)
	}
	entryA, ok := team.FindTeam(cfg, "acme-eng")
	if !ok {
		t.Fatal("alice config missing acme-eng")
	}
	ctx := context.Background()
	unverifiedRes, err := team.AppendEvent(ctx, entryA, team.Event{
		ProjectKey: "git.example.internal/acme/payments",
		Kind:       team.KindFix,
		Summary:    "pq: sorry, too many clients already — raise test pool wait timeout",
		Body:       "Run `go test ./pkg/db/... -p 1` when shared PG16 container saturates.",
		Files:      []team.FileRef{{Path: "pkg/db/pool.go"}},
		Commands:   []string{"go test ./pkg/db/... -p 1"},
		Status:     team.StatusUnverified,
	}, team.WriteOptions{Scrub: team.ScrubOptions{HomeDirs: []string{aliceHome}, RepoRoot: repoAlice}})
	if err != nil {
		t.Fatalf("append unverified card: %v", err)
	}
	unverifiedID := unverifiedRes.Event.ID

	if syncOut, _, sErr := captureRunBoth(t, "team", "sync", "--json"); sErr != nil {
		t.Fatalf("alice team sync failed: %v\n%s", sErr, syncOut)
	}

	// Switch to Bob's completely separate DEJA env & repo clone.
	bobRoot := filepath.Join(tmp, "bob-env")
	setTeamTestMemberEnv(t, bobRoot, "bob")
	t.Chdir(repoBob)

	joinOut, joinErr, err := captureRunBoth(t, "team", "join", bareRemote, "--team", "acme-eng", "--member", "bob", "--json")
	if err != nil {
		t.Fatalf("bob team join failed: %v\nstdout: %s\nstderr: %s", err, joinOut, joinErr)
	}

	statusOut, err := captureRun(t, "team", "status", "--json")
	if err != nil {
		t.Fatalf("bob team status failed: %v", err)
	}
	var statusPayload struct {
		Teams []teamStatusRow `json:"teams"`
	}
	if uErr := json.Unmarshal([]byte(statusOut), &statusPayload); uErr != nil {
		t.Fatalf("decode team status JSON: %v\n%s", uErr, statusOut)
	}
	if len(statusPayload.Teams) != 1 || statusPayload.Teams[0].CardsActive != 2 || statusPayload.Teams[0].CardsVerified != 1 || statusPayload.Teams[0].CardsDraft != 1 {
		t.Fatalf("unexpected team status counts: %+v", statusPayload.Teams)
	}

	// Default team search shows both verified and unverified unless --verified-only is passed.
	verifiedOnlyOut, err := captureRun(t, "team", "search", "--verified-only", "--json", "clients")
	if err != nil {
		t.Fatalf("team search --verified-only failed: %v", err)
	}
	var verifiedSearch struct {
		Hits []index.TeamHit `json:"hits"`
	}
	if uErr := json.Unmarshal([]byte(verifiedOnlyOut), &verifiedSearch); uErr != nil {
		t.Fatal(uErr)
	}
	if len(verifiedSearch.Hits) != 0 {
		t.Fatalf("--verified-only unexpectedly returned unverified card: %+v", verifiedSearch.Hits)
	}

	includeOut, err := captureRun(t, "team", "search", "--include-unverified", "--json", "clients")
	if err != nil {
		t.Fatalf("team search --include-unverified failed: %v", err)
	}
	var includeSearch struct {
		Hits []index.TeamHit `json:"hits"`
	}
	if uErr := json.Unmarshal([]byte(includeOut), &includeSearch); uErr != nil {
		t.Fatal(uErr)
	}
	if len(includeSearch.Hits) != 1 || includeSearch.Hits[0].ID != unverifiedID {
		t.Fatalf("--include-unverified hits = %+v, want %s", includeSearch.Hits, unverifiedID)
	}

	// Bob verifies the unverified card and confirms status becomes verified.
	if verOut, _, vErr := captureRunBoth(t, "team", "verify", unverifiedID, "--json"); vErr != nil {
		t.Fatalf("team verify failed: %v\n%s", vErr, verOut)
	}
	if _, _, sErr := captureRunBoth(t, "team", "sync", "--json"); sErr != nil {
		t.Fatalf("bob team sync after verify failed: %v", sErr)
	}
	showOut, err := captureRun(t, "team", "show", unverifiedID, "--json")
	if err != nil {
		t.Fatalf("team show failed: %v", err)
	}
	var showPayload struct {
		Card *index.TeamEntryRecord `json:"card"`
	}
	if uErr := json.Unmarshal([]byte(showOut), &showPayload); uErr != nil {
		t.Fatal(uErr)
	}
	if showPayload.Card == nil || showPayload.Card.Status != team.StatusVerified {
		t.Fatalf("expected card %s status=verified, got %+v", unverifiedID, showPayload.Card)
	}

	// Bob retracts the card with a reason and confirms it disappears from active search and increments retracted count.
	if retOut, _, rErr := captureRunBoth(t, "team", "retract", unverifiedID, "--reason", "PgBouncer deployed", "--json"); rErr != nil {
		t.Fatalf("team retract failed: %v\n%s", rErr, retOut)
	}
	afterRetractSearch, err := captureRun(t, "team", "search", "--include-unverified", "--json", "clients")
	if err != nil {
		t.Fatal(err)
	}
	var retractedHits struct {
		Hits []index.TeamHit `json:"hits"`
	}
	if uErr := json.Unmarshal([]byte(afterRetractSearch), &retractedHits); uErr != nil {
		t.Fatal(uErr)
	}
	if len(retractedHits.Hits) != 0 {
		t.Fatalf("retracted card still returned by team search: %+v", retractedHits.Hits)
	}
	afterStatusOut, err := captureRun(t, "team", "status", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var afterStatus struct {
		Teams []teamStatusRow `json:"teams"`
	}
	if err := json.Unmarshal([]byte(afterStatusOut), &afterStatus); err != nil {
		t.Fatal(err)
	}
	if len(afterStatus.Teams) != 1 || afterStatus.Teams[0].Retracted < 1 {
		t.Fatalf("expected retracted >= 1 in status, got %+v", afterStatus.Teams)
	}

	if leaveOut, _, err := captureRunBoth(t, "team", "leave", "--team", "acme-eng", "--json"); err != nil {
		t.Fatalf("team leave failed: %v\n%s", err, leaveOut)
	}
}

func TestTeamCLIManualQueueImportAndRedaction(t *testing.T) {
	hermeticEnv(t)
	tmp := t.TempDir()
	bareRemote := filepath.Join(tmp, "sec-store.git")
	repoDir := filepath.Join(tmp, "repo")
	initSyntheticProjectRepo(t, repoDir, "https://git.example.internal/acme/sec.git")

	home := setTeamTestMemberEnv(t, filepath.Join(tmp, "alice-env"), "alice")
	t.Chdir(repoDir)

	if _, _, err := captureRunBoth(t, "team", "init", "--bare", bareRemote, "--team", "sec-team", "--member", "alice", "--mode", "manual", "--json"); err != nil {
		t.Fatalf("team init manual mode failed: %v", err)
	}

	tok := "ghp_" + strings.Repeat("a1B2", 6)
	note := "Never pass " + home + "/keys or " + tok + " against 10.20.30.40; keep 203.0.113.10 only"
	remOut, remErr, err := captureRunBoth(t, "remember", "--scope", "team", "--kind", "gotcha", note)
	if err != nil {
		t.Fatalf("remember in manual mode failed: %v\nstdout: %s\nstderr: %s", err, remOut, remErr)
	}
	if !strings.Contains(remOut, "queued") {
		t.Fatalf("expected queued notice, got %q", remOut)
	}

	qOut, err := captureRun(t, "team", "queue", "list", "--json")
	if err != nil {
		t.Fatalf("team queue list failed: %v", err)
	}
	if strings.Contains(qOut, home) || strings.Contains(qOut, tok) || strings.Contains(qOut, "10.20.30.40") {
		t.Fatalf("queue JSON leaked sensitive string:\n%s", qOut)
	}
	var qPayload struct {
		Events []team.Event `json:"events"`
	}
	if uErr := json.Unmarshal([]byte(qOut), &qPayload); uErr != nil {
		t.Fatal(uErr)
	}
	if len(qPayload.Events) != 1 || !strings.Contains(qPayload.Events[0].Summary, "203.0.113.10") {
		t.Fatalf("unexpected queue events: %+v", qPayload.Events)
	}

	if appOut, _, aErr := captureRunBoth(t, "team", "queue", "approve", "--all", "--json"); aErr != nil {
		t.Fatalf("team queue approve --all failed: %v\n%s", aErr, appOut)
	}

	// Secret-only and truncated PEM inputs must be refused outright with no shard/queue mutation.
	if _, _, badErr1 := captureRunBoth(t, "remember", "--scope", "team", "--kind", "fix", tok); badErr1 == nil {
		t.Fatal("expected refusal for secret-only summary")
	}
	if _, _, badErr2 := captureRunBoth(t, "remember", "--scope", "team", "--kind", "gotcha",
		"--body", "-----BEGIN "+"OPENSSH PRIVATE KEY-----\ntruncated", "Do not commit keys"); badErr2 == nil {
		t.Fatal("expected refusal for partial private key body")
	}
	qAfterOut, err := captureRun(t, "team", "queue", "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var qAfter struct {
		Events []team.Event `json:"events"`
	}
	if uErr := json.Unmarshal([]byte(qAfterOut), &qAfter); uErr != nil {
		t.Fatal(uErr)
	}
	if len(qAfter.Events) != 0 {
		t.Fatalf("expected empty queue after approve + refusals, got %+v", qAfter.Events)
	}

	// Inspect shard JSONL directly on disk to confirm neither home dir nor raw token landed there.
	cfg, err := team.LoadTeamsConfig()
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := team.FindTeam(cfg, "sec-team")
	if !ok {
		t.Fatal("missing sec-team in config")
	}
	shardMatches, err := filepath.Glob(filepath.Join(entry.LocalDir, "shards", "*.jsonl"))
	if err != nil || len(shardMatches) == 0 {
		t.Fatalf("expected shard files in %s, err=%v", entry.LocalDir, err)
	}
	shardBytes, err := os.ReadFile(shardMatches[0])
	if err != nil {
		t.Fatal(err)
	}
	shardText := string(shardBytes)
	if strings.Contains(shardText, home) || strings.Contains(shardText, tok) || strings.Contains(shardText, "10.20.30.40") {
		t.Fatalf("shard leaked sensitive data:\n%s", shardText)
	}

	// Legacy .deja/*.jsonl import leaves working-tree files intact and indexes imported cards.
	legacyDir := filepath.Join(repoDir, ".deja")
	if mkErr := os.MkdirAll(legacyDir, 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}
	memLine := `{"id":"mem-1","kind":"decision","topic":"webhooks","summary":"Use exponential backoff on webhooks","body":"Retry 5xx responses with jitter."}` + "\n"
	notesLine := `{"id":"note-1","text":"Keep webhook timeout at 5s","files":["pkg/db/pool.go"]}` + "\n"
	if wErr := os.WriteFile(filepath.Join(legacyDir, "memory.jsonl"), []byte(memLine), 0o644); wErr != nil {
		t.Fatal(wErr)
	}
	if wErr := os.WriteFile(filepath.Join(legacyDir, "notes.jsonl"), []byte(notesLine), 0o644); wErr != nil {
		t.Fatal(wErr)
	}

	impOut, _, err := captureRunBoth(t, "team", "import-repo", "--json")
	if err != nil {
		t.Fatalf("team import-repo failed: %v\n%s", err, impOut)
	}
	var impPayload struct {
		Report team.ImportReport `json:"report"`
	}
	if uErr := json.Unmarshal([]byte(impOut), &impPayload); uErr != nil {
		t.Fatalf("decode import-repo JSON: %v\n%s", uErr, impOut)
	}
	if impPayload.Report.Imported != 2 {
		t.Fatalf("imported = %d, want 2 (%+v)", impPayload.Report.Imported, impPayload.Report)
	}
	if _, stErr := os.Stat(filepath.Join(legacyDir, "memory.jsonl")); stErr != nil {
		t.Fatalf("legacy .deja/memory.jsonl was modified or removed: %v", stErr)
	}
	impSearchOut, err := captureRun(t, "team", "search", "--include-unverified", "--json", "webhooks")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(impSearchOut, "exponential backoff") {
		t.Fatalf("imported card missing from team search:\n%s", impSearchOut)
	}
}

func TestTeamCLIReadModesScopeParity(t *testing.T) {
	hermeticEnv(t)
	tmp := t.TempDir()
	bareRemote := filepath.Join(tmp, "team-store.git")
	repoDir := filepath.Join(tmp, "repo")
	headSHA := initSyntheticProjectRepo(t, repoDir, "https://git.example.internal/acme/payments.git")

	home := setTeamTestMemberEnv(t, filepath.Join(tmp, "alice-env"), "alice")
	t.Chdir(repoDir)

	// Seed one personal Claude session referencing the same repo so --scope personal/all have personal data.
	ts1 := time.Now().UTC().Add(-15 * time.Minute).Format(time.RFC3339)
	ts2 := time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339)
	sessionFile := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "payments", "sess-personal-001.jsonl")
	writeClaudeFixture(t, sessionFile, "sess-personal-001", []string{
		fixtureRow("sess-personal-001", "user", ts1, repoDir, "Check PG16 pool config in pkg/db/pool.go"),
		fixtureToolUse("sess-personal-001", ts2, repoDir, "use-1", "go test ./pkg/db/..."),
		fixtureRow("sess-personal-001", "assistant", ts2, repoDir, "Personal discovery note: pool tests pass with -p 1."),
	})

	if _, _, err := captureRunBoth(t, "team", "init", "--bare", bareRemote, "--team", "acme-eng", "--member", "alice", "--json"); err != nil {
		t.Fatalf("team init failed: %v", err)
	}

	dir := index.DefaultDir()
	cfg, err := team.LoadTeamsConfig()
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := team.FindTeam(cfg, "acme-eng")
	if !ok {
		t.Fatal("missing acme-eng in config")
	}
	ctx := context.Background()

	decRes, err := team.AppendEvent(ctx, entry, team.Event{
		ProjectKey: "git.example.internal/acme/payments",
		Kind:       team.KindDecision,
		TopicKey:   "db-pool",
		Summary:    "Cap PG16 pool max_conns at 20 on checkout cluster",
		Body:       "Keep max_conns <= 20 until PgBouncer rollout finishes.\nVerified via `go test ./pkg/db/...`.",
		Files:      []team.FileRef{{Path: "pkg/db/pool.go"}},
		Commands:   []string{"go test ./pkg/db/..."},
		Status:     team.StatusVerified,
	}, team.WriteOptions{Scrub: team.ScrubOptions{HomeDirs: []string{home}, RepoRoot: repoDir}})
	if err != nil {
		t.Fatal(err)
	}
	verifiedDecisionID := decRes.Event.ID

	handoffRes, err := team.AppendEvent(ctx, entry, team.Event{
		ProjectKey: "git.example.internal/acme/payments",
		Kind:       team.KindHandoff,
		Summary:    "Finish pool drain retry test before release",
		Body:       "Remaining step: run drain soak test in staging.",
		Files:      []team.FileRef{{Path: "pkg/db/pool.go"}},
		Status:     team.StatusVerified,
	}, team.WriteOptions{Scrub: team.ScrubOptions{HomeDirs: []string{home}, RepoRoot: repoDir}})
	if err != nil {
		t.Fatal(err)
	}
	verifiedHandoffID := handoffRes.Event.ID

	unverifiedRes, err := team.AppendEvent(ctx, entry, team.Event{
		ProjectKey: "git.example.internal/acme/payments",
		Kind:       team.KindFix,
		Summary:    "pq: sorry, too many clients already — restart stale test containers",
		Body:       "Run `go test ./pkg/db/... -count=1` after draining test DB.",
		Files:      []team.FileRef{{Path: "pkg/db/pool.go"}},
		Commands:   []string{"go test ./pkg/db/... -count=1"},
		Status:     team.StatusUnverified,
	}, team.WriteOptions{Scrub: team.ScrubOptions{HomeDirs: []string{home}, RepoRoot: repoDir}})
	if err != nil {
		t.Fatal(err)
	}
	unverifiedFixSummary := unverifiedRes.Event.Summary

	if eErr := index.Ensure(dir, "", false, nil); eErr != nil {
		t.Fatal(eErr)
	}
	if tErr := index.EnsureTeamIndex(dir, true); tErr != nil {
		t.Fatal(tErr)
	}

	// 1. search --scope
	searchTeamOut, err := captureRun(t, "--scope", "team", "--json", "checkout")
	if err != nil {
		t.Fatalf("search --scope team failed: %v\n%s", err, searchTeamOut)
	}
	if !strings.Contains(searchTeamOut, `"team_cards"`) || !strings.Contains(searchTeamOut, verifiedDecisionID) {
		t.Fatalf("search --scope team missing team_cards/decision:\n%s", searchTeamOut)
	}
	searchPersOut, err := captureRun(t, "--scope", "personal", "--json", "checkout")
	if err != nil {
		t.Fatalf("search --scope personal failed: %v\n%s", err, searchPersOut)
	}
	if strings.Contains(searchPersOut, `"team_cards"`) {
		t.Fatalf("search --scope personal unexpectedly contained team_cards:\n%s", searchPersOut)
	}

	// 2. recall --scope
	recallTeamOut, err := captureRun(t, "recall", "--scope", "team", "max_conns")
	if err != nil {
		t.Fatalf("recall --scope team failed: %v", err)
	}
	if !strings.Contains(recallTeamOut, "[team:") || !strings.Contains(recallTeamOut, "[verified]") || strings.Contains(recallTeamOut, unverifiedFixSummary) {
		t.Fatalf("recall --scope team unexpected output:\n%s", recallTeamOut)
	}
	recallPersOut, err := captureRun(t, "recall", "--scope", "personal", "checkout")
	if err != nil {
		t.Fatalf("recall --scope personal failed: %v", err)
	}
	if strings.Contains(recallPersOut, "[team:") {
		t.Fatalf("recall --scope personal leaked team card:\n%s", recallPersOut)
	}

	// 3. context team:<id>
	ctxTeamOut, err := captureRun(t, "context", "--scope", "team", "team:"+verifiedDecisionID)
	if err != nil {
		t.Fatalf("context team:<id> failed: %v\n%s", err, ctxTeamOut)
	}
	if !strings.Contains(ctxTeamOut, "PgBouncer rollout finishes") {
		t.Fatalf("context missing full card body:\n%s", ctxTeamOut)
	}

	// 4. blame <file> preserves top-level JSON array for both default and --scope team;
	// exact file match includes unverified cards.
	blameDefaultJSON, err := captureRun(t, "blame", "--json", "pkg/db/pool.go")
	if err != nil {
		t.Fatalf("blame --json failed: %v\n%s", err, blameDefaultJSON)
	}
	if !strings.HasPrefix(strings.TrimSpace(blameDefaultJSON), "[") {
		t.Fatalf("default blame --json broke top-level JSON array contract:\n%s", blameDefaultJSON)
	}
	blameTeamJSON, err := captureRun(t, "blame", "--scope", "team", "--json", "pkg/db/pool.go")
	if err != nil {
		t.Fatalf("blame --scope team --json failed: %v\n%s", err, blameTeamJSON)
	}
	if !strings.HasPrefix(strings.TrimSpace(blameTeamJSON), "[") || !strings.Contains(blameTeamJSON, verifiedDecisionID) || !strings.Contains(blameTeamJSON, unverifiedRes.Event.ID) {
		t.Fatalf("blame --scope team --json missing exact-file array hits:\n%s", blameTeamJSON)
	}
	blameCommitOut, err := captureRun(t, "blame", "--scope", "team", headSHA)
	if err != nil {
		t.Fatalf("blame <commit> --scope team failed: %v\n%s", err, blameCommitOut)
	}
	if !strings.Contains(blameCommitOut, verifiedDecisionID) {
		t.Fatalf("blame <commit> --scope team missing decision card:\n%s", blameCommitOut)
	}

	// 5. fix surfaces matching unverified fix cards.
	fixTeamOut, err := captureRun(t, "fix", "--scope", "team", "--json", "pq: sorry, too many clients already")
	if err != nil {
		t.Fatalf("fix --scope team --json failed: %v\n%s", err, fixTeamOut)
	}
	if !strings.Contains(fixTeamOut, `"team_cards"`) || !strings.Contains(fixTeamOut, unverifiedRes.Event.ID) {
		t.Fatalf("fix --scope team --json missing matching unverified fix card:\n%s", fixTeamOut)
	}

	// 6. how includes verified card and excludes unverified card.
	howTeamOut, err := captureRun(t, "how", "--scope", "team", "--json", "pool")
	if err != nil {
		t.Fatalf("how --scope team --json failed: %v\n%s", err, howTeamOut)
	}
	if !strings.Contains(howTeamOut, verifiedDecisionID) || strings.Contains(howTeamOut, unverifiedRes.Event.ID) {
		t.Fatalf("how --scope team --json gating mismatch:\n%s", howTeamOut)
	}

	// 7. orient includes verified card and excludes unverified card.
	orientTeamOut, err := captureRun(t, "orient", "--scope", "team", "--json")
	if err != nil {
		t.Fatalf("orient --scope team --json failed: %v\n%s", err, orientTeamOut)
	}
	if !strings.Contains(orientTeamOut, verifiedDecisionID) || strings.Contains(orientTeamOut, unverifiedRes.Event.ID) {
		t.Fatalf("orient --scope team --json gating mismatch:\n%s", orientTeamOut)
	}

	// 8. handoff includes verified handoff card and supports handoff team:<id>.
	handoffTeamJSON, err := captureRun(t, "handoff", "--scope", "team", "--json")
	if err != nil {
		t.Fatalf("handoff --scope team --json failed: %v\n%s", err, handoffTeamJSON)
	}
	if !strings.Contains(handoffTeamJSON, verifiedHandoffID) || strings.Contains(handoffTeamJSON, unverifiedRes.Event.ID) {
		t.Fatalf("handoff --scope team --json mismatch:\n%s", handoffTeamJSON)
	}
	handoffSelOut, err := captureRun(t, "handoff", "team:"+verifiedHandoffID)
	if err != nil {
		t.Fatalf("handoff team:<id> failed: %v\n%s", err, handoffSelOut)
	}
	if !strings.Contains(handoffSelOut, "drain soak test in staging") {
		t.Fatalf("handoff team:<id> missing body:\n%s", handoffSelOut)
	}

	// 9. review HEAD --scope team includes cards touching pkg/db/pool.go.
	reviewTeamOut, err := captureRun(t, "review", "--scope", "team", "--json", headSHA)
	if err != nil {
		t.Fatalf("review HEAD --scope team --json failed: %v\n%s", err, reviewTeamOut)
	}
	if !strings.Contains(reviewTeamOut, verifiedDecisionID) || !strings.Contains(reviewTeamOut, unverifiedRes.Event.ID) {
		t.Fatalf("review HEAD --scope team --json missing cards touching pkg/db/pool.go:\n%s", reviewTeamOut)
	}
}
