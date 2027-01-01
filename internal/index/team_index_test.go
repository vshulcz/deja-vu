package index

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/proc"
	"github.com/vshulcz/deja-vu/internal/query"
	"github.com/vshulcz/deja-vu/internal/team"
	"github.com/vshulcz/deja-vu/internal/vault"
)

func setupTeamIndexEnv(t *testing.T) (idxDir, teamsDir string) {
	t.Helper()
	root := t.TempDir()
	idxDir = filepath.Join(root, "index")
	teamsDir = filepath.Join(root, "teams")
	cfgFile := filepath.Join(root, "config", "teams.json")
	stateDir := filepath.Join(root, "teams-state")
	if err := os.MkdirAll(idxDir, 0o700); err != nil {
		t.Fatal(err)
	}
	setHome(t, filepath.Join(root, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "data"))
	t.Setenv("DEJA_TEAMS_FILE", cfgFile)
	t.Setenv("DEJA_TEAMS_DIR", teamsDir)
	t.Setenv("DEJA_TEAM_DIR", "")
	t.Setenv("DEJA_TEAM_STATE_DIR", stateDir)
	t.Setenv("DEJA_OFFLINE", "1")
	t.Setenv("DEJA_INDEX", idxDir)
	return idxDir, teamsDir
}

func runGitForIndexTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := proc.CommandContext(context.Background(), "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Alice Example",
		"GIT_AUTHOR_EMAIL=alice@example.com",
		"GIT_COMMITTER_NAME=Alice Example",
		"GIT_COMMITTER_EMAIL=alice@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s failed: %v\n%s", args, dir, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func initTestRepoWithOrigin(t *testing.T, remoteURL string) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(filepath.Join(repo, "cmd"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGitForIndexTest(t, repo, "init", "-b", "main")
	if remoteURL != "" {
		runGitForIndexTest(t, repo, "remote", "add", "origin", remoteURL)
	}
	if err := os.WriteFile(filepath.Join(repo, "cmd", "worker.go"), []byte("package main\nfunc work() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForIndexTest(t, repo, "add", ".")
	runGitForIndexTest(t, repo, "commit", "-m", "initial")
	return repo
}

func makeSignedTeamEvent(t *testing.T, teamID, projectKey, author, ts, kind, topic, summary, body, status string, files []team.FileRef, cmds []string) team.Event {
	t.Helper()
	ev := team.Event{
		V:          team.SchemaVersion,
		Op:         team.OpUpsert,
		TeamID:     teamID,
		ProjectKey: projectKey,
		Author:     author,
		TS:         ts,
		Kind:       kind,
		TopicKey:   topic,
		Summary:    summary,
		Body:       body,
		Files:      files,
		Commands:   cmds,
		Status:     status,
	}
	if status == team.StatusVerified || status == "" {
		ev.Status = team.StatusVerified
		ev.Confirmations = []string{author}
	}
	ev.ID = team.ComputeEventID(ev)
	return ev
}

func setupLocalTeamCheckout(t *testing.T, teamsDir, id, name string, manifest *team.Manifest, register bool) team.Entry {
	t.Helper()
	localDir := filepath.Join(teamsDir, id)
	if err := os.MkdirAll(filepath.Join(localDir, "shards"), 0o755); err != nil {
		t.Fatal(err)
	}
	if manifest == nil {
		manifest = &team.Manifest{V: team.SchemaVersion, TeamID: id, Name: name, Mode: team.ModeAutopilot}
	}
	if err := team.SaveManifest(localDir, *manifest); err != nil {
		t.Fatal(err)
	}
	entry := team.Entry{
		ID:       id,
		Name:     name,
		LocalDir: localDir,
		MemberID: "alice-111111",
		Mode:     team.ModeAutopilot,
	}
	if register {
		if err := team.UpsertTeamEntry(entry, true); err != nil {
			t.Fatal(err)
		}
	}
	return entry
}

func TestTeamIndexRebuildVsIncrementalEquivalence(t *testing.T) {
	idxDir, teamsDir := setupTeamIndexEnv(t)
	entry := setupLocalTeamCheckout(t, teamsDir, "acme", "Acme", nil, true)
	pKey := "git.example.internal/acme/api"

	ev1 := makeSignedTeamEvent(t, entry.ID, pKey, "alice-111111", "2026-10-01T10:00:00Z",
		team.KindDecision, "db/pool", "Pool max conns is 25", "## Decision\nSet max pool conns to 25.", team.StatusVerified, nil, nil)
	ev2 := makeSignedTeamEvent(t, entry.ID, pKey, "bob-222222", "2026-10-01T11:00:00Z",
		team.KindGotcha, "", "Retry backoff uses jitter", "## Gotcha\nKeep jitter enabled.", team.StatusUnverified,
		[]team.FileRef{{Path: "cmd/worker.go", Blob: "abc123"}}, nil)

	if _, err := team.AppendEvent(context.Background(), &entry, ev1, team.WriteOptions{Direct: true}); err != nil {
		t.Fatalf("append ev1: %v", err)
	}
	bobEntry := entry
	bobEntry.MemberID = "bob-222222"
	if _, err := team.AppendEvent(context.Background(), &bobEntry, ev2, team.WriteOptions{Direct: true}); err != nil {
		t.Fatalf("append ev2: %v", err)
	}

	if err := EnsureTeamIndex(idxDir, false); err != nil {
		t.Fatalf("initial EnsureTeamIndex: %v", err)
	}
	for _, name := range []string{"team_entries.json", "team_sources.json"} {
		if _, err := os.Stat(filepath.Join(idxDir, name)); err != nil {
			t.Fatalf("missing sidecar %s: %v", name, err)
		}
	}

	// Mutate incrementally: revise topic key and retract ev2, then append another card.
	ev3 := makeSignedTeamEvent(t, entry.ID, pKey, "bob-222222", "2026-10-02T09:00:00Z",
		team.KindDecision, "db/pool", "Pool max conns raised to 40", "## Decision\nBumped to 40.", team.StatusVerified, nil, nil)
	if _, err := team.AppendEvent(context.Background(), &bobEntry, ev3, team.WriteOptions{Direct: true}); err != nil {
		t.Fatalf("append ev3: %v", err)
	}
	retractEv := team.Event{
		V:          team.SchemaVersion,
		Op:         team.OpRetract,
		TeamID:     entry.ID,
		ProjectKey: pKey,
		Author:     entry.MemberID,
		TS:         "2026-10-02T09:05:00Z",
		TargetID:   ev2.ID,
		Reason:     "superseded",
	}
	retractEv.ID = team.ComputeEventID(retractEv)
	if _, err := team.AppendEvent(context.Background(), &entry, retractEv, team.WriteOptions{Direct: true}); err != nil {
		t.Fatalf("retract ev2: %v", err)
	}

	if err := EnsureTeamIndex(idxDir, false); err != nil {
		t.Fatalf("incremental EnsureTeamIndex: %v", err)
	}
	incEntries, err := LoadTeamEntries(idxDir)
	if err != nil {
		t.Fatalf("LoadTeamEntries(incremental): %v", err)
	}

	rebuildDir := filepath.Join(t.TempDir(), "rebuild-idx")
	if mkErr := os.MkdirAll(rebuildDir, 0o700); mkErr != nil {
		t.Fatal(mkErr)
	}
	if idxErr := EnsureTeamIndex(rebuildDir, true); idxErr != nil {
		t.Fatalf("rebuild EnsureTeamIndex: %v", idxErr)
	}
	rebEntries, err := LoadTeamEntries(rebuildDir)
	if err != nil {
		t.Fatalf("LoadTeamEntries(rebuild): %v", err)
	}

	if !reflect.DeepEqual(incEntries, rebEntries) {
		t.Fatalf("incremental vs rebuild mismatch:\ninc=%+v\nreb=%+v", incEntries, rebEntries)
	}
	if len(incEntries) != 1 || incEntries[0].ID != ev3.ID {
		t.Fatalf("unexpected active entries after topic revision + retract: %+v", incEntries)
	}
}

func TestTeamIndexStalenessAndRankBoosting(t *testing.T) {
	idxDir, teamsDir := setupTeamIndexEnv(t)
	repo := initTestRepoWithOrigin(t, "https://git.example.internal/acme/api.git")
	oldBlob := runGitForIndexTest(t, repo, "rev-parse", "HEAD:cmd/worker.go")

	if err := os.MkdirAll(filepath.Join(repo, "cmd", "fresh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "cmd", "fresh", "ok.go"), []byte("package fresh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForIndexTest(t, repo, "add", "cmd/fresh/ok.go")
	runGitForIndexTest(t, repo, "commit", "-m", "add fresh")
	freshBlob := runGitForIndexTest(t, repo, "rev-parse", "HEAD:cmd/fresh/ok.go")

	// Update cmd/worker.go on HEAD so oldBlob becomes stale.
	if err := os.WriteFile(filepath.Join(repo, "cmd", "worker.go"), []byte("package main\nfunc work() int { return 2 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForIndexTest(t, repo, "add", "cmd/worker.go")
	runGitForIndexTest(t, repo, "commit", "-m", "modify worker")

	entry := setupLocalTeamCheckout(t, teamsDir, "acme", "Acme", nil, true)
	pKey, _, err := team.ResolveProjectKey(context.Background(), repo, nil)
	if err != nil {
		t.Fatalf("ResolveProjectKey: %v", err)
	}

	staleCard := makeSignedTeamEvent(t, entry.ID, pKey, "alice-111111", "2026-10-01T10:00:00Z",
		team.KindGotcha, "", "worker timeout rule (older)", "## Gotcha\nworker timeout rule details",
		team.StatusVerified, []team.FileRef{{Path: "cmd/worker.go", Blob: oldBlob}}, nil)
	freshCard := makeSignedTeamEvent(t, entry.ID, pKey, "alice-111111", "2026-10-01T10:05:00Z",
		team.KindGotcha, "", "worker timeout rule (fresh)", "## Gotcha\nworker timeout rule details",
		team.StatusVerified, []team.FileRef{{Path: "cmd/fresh/ok.go", Blob: freshBlob}}, nil)
	unverifiedCard := makeSignedTeamEvent(t, entry.ID, pKey, "bob-222222", "2026-10-01T10:10:00Z",
		team.KindFix, "", "worker timeout rule error", "## Fix\nworker timeout rule",
		team.StatusUnverified, []team.FileRef{{Path: "cmd/worker.go", Blob: freshBlob}}, []string{"go test ./cmd/..."})

	for _, ev := range []team.Event{staleCard, freshCard, unverifiedCard} {
		wEntry := entry
		wEntry.MemberID = ev.Author
		if _, appErr := team.AppendEvent(context.Background(), &wEntry, ev, team.WriteOptions{Direct: true}); appErr != nil {
			t.Fatalf("append: %v", appErr)
		}
	}
	if idxErr := EnsureTeamIndex(idxDir, false); idxErr != nil {
		t.Fatalf("EnsureTeamIndex: %v", idxErr)
	}

	// Verify direct EvaluateCardStaleness.
	c := team.Card{Files: []team.FileRef{{Path: "cmd/worker.go", Blob: oldBlob}}}
	if !EvaluateCardStaleness(context.Background(), repo, &c) || !c.Stale {
		t.Fatal("expected old worker blob to be marked stale")
	}
	cf := team.Card{Files: []team.FileRef{{Path: "cmd/fresh/ok.go", Blob: freshBlob}}}
	if EvaluateCardStaleness(context.Background(), repo, &cf) || cf.Stale {
		t.Fatal("expected fresh blob not to be stale")
	}

	res, err := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{
		Query:   "worker timeout rule",
		Scope:   query.ScopeTeam,
		Mode:    "fix",
		RepoDir: repo,
		Files:   []string{"cmd/worker.go"},
	})
	if err != nil {
		t.Fatalf("QueryTeamCards: %v", err)
	}
	if len(res.Hits) != 3 {
		t.Fatalf("got %d hits, want 3: %+v", len(res.Hits), res.Hits)
	}
	// Check rank multipliers and ordering: verified fresh (1.35) > unverified (0.85) > stale (0.45).
	if res.Hits[0].ID != freshCard.ID || res.Hits[0].Stale {
		t.Fatalf("expected fresh verified card first, got %+v", res.Hits[0])
	}
	if res.Hits[1].ID != unverifiedCard.ID || res.Hits[1].Status != team.StatusUnverified {
		t.Fatalf("expected unverified card second (0.85x > 0.45x stale), got %+v", res.Hits[1])
	}
	if res.Hits[2].ID != staleCard.ID || !res.Hits[2].Stale {
		t.Fatalf("expected stale verified card last with Stale=true, got %+v", res.Hits[2])
	}
	if got := FormatCardStatusBadge(res.Hits[2].Card); !strings.Contains(got, "[stale]") {
		t.Fatalf("FormatCardStatusBadge(stale) = %q, want [stale]", got)
	}
}

func TestTeamIndexUnverifiedGating(t *testing.T) {
	idxDir, teamsDir := setupTeamIndexEnv(t)
	repo := initTestRepoWithOrigin(t, "https://git.example.internal/acme/api.git")
	entry := setupLocalTeamCheckout(t, teamsDir, "acme", "Acme", nil, true)
	pKey, _, err := team.ResolveProjectKey(context.Background(), repo, nil)
	if err != nil {
		t.Fatal(err)
	}

	gotcha := makeSignedTeamEvent(t, entry.ID, pKey, "alice-111111", "2026-10-01T10:00:00Z",
		team.KindGotcha, "", "worker pool starvation under load", "## Gotcha\nCheck semaphore limit.",
		team.StatusUnverified, []team.FileRef{{Path: "cmd/worker.go"}}, nil)
	fixEv := makeSignedTeamEvent(t, entry.ID, pKey, "alice-111111", "2026-10-01T10:05:00Z",
		team.KindFix, "", "connection reset by peer on migrate", "## Fix\nWait for readiness probe.",
		team.StatusUnverified, nil, []string{"make migrate"})

	for _, ev := range []team.Event{gotcha, fixEv} {
		if _, appErr := team.AppendEvent(context.Background(), &entry, ev, team.WriteOptions{Direct: true}); appErr != nil {
			t.Fatal(appErr)
		}
	}
	if idxErr := EnsureTeamIndex(idxDir, false); idxErr != nil {
		t.Fatal(idxErr)
	}

	// Suppressed on general orient / handoff / recall / search.
	for _, mode := range []string{"orient", "handoff"} {
		mRes, qErr := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{
			Mode:    mode,
			Scope:   query.ScopeTeam,
			RepoDir: repo,
		})
		if qErr != nil {
			t.Fatal(qErr)
		}
		if len(mRes.Hits) != 0 {
			t.Fatalf("%s unexpectedly surfaced unverified cards: %+v", mode, mRes.Hits)
		}
	}
	res, err := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{
		Query:   "worker starvation",
		Mode:    "recall",
		Scope:   query.ScopeTeam,
		RepoDir: repo,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hits) != 0 {
		t.Fatalf("general recall unexpectedly surfaced unverified gotcha: %+v", res.Hits)
	}

	// Surfaced on blame with exact file path.
	blameRes, err := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{
		Query:   "cmd/worker.go",
		Files:   []string{"cmd/worker.go"},
		Mode:    "blame",
		Scope:   query.ScopeTeam,
		RepoDir: repo,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(blameRes.Hits) != 1 || blameRes.Hits[0].ID != gotcha.ID {
		t.Fatalf("blame exact file mismatch: %+v", blameRes.Hits)
	}

	// Surfaced on fix with normalized error signature.
	fixRes, err := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{
		Query:   "Connection Reset by Peer",
		Mode:    "fix",
		Scope:   query.ScopeTeam,
		RepoDir: repo,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(fixRes.Hits) != 1 || fixRes.Hits[0].ID != fixEv.ID {
		t.Fatalf("fix error match failed: %+v", fixRes.Hits)
	}

	// Confirm via second member => promoted to verified => visible in orient/recall.
	bobEntry := entry
	bobEntry.MemberID = "bob-222222"
	if _, vErr := team.VerifyCard(context.Background(), &bobEntry, gotcha.ID, team.WriteOptions{}); vErr != nil {
		t.Fatalf("VerifyCard: %v", vErr)
	}
	if idxErr := EnsureTeamIndex(idxDir, false); idxErr != nil {
		t.Fatal(idxErr)
	}
	orientRes, err := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{
		Mode:    "orient",
		Scope:   query.ScopeTeam,
		RepoDir: repo,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(orientRes.Hits) != 1 || orientRes.Hits[0].ID != gotcha.ID || orientRes.Hits[0].Status != team.StatusVerified {
		t.Fatalf("expected verified card in orient, got %+v", orientRes.Hits)
	}
}

func TestTeamIndexScopeMultiTeamAndProjectIsolation(t *testing.T) {
	idxDir, teamsDir := setupTeamIndexEnv(t)
	repoA := initTestRepoWithOrigin(t, "https://git.example.internal/acme/api-legacy.git")
	repoB := initTestRepoWithOrigin(t, "https://git.example.internal/oss/cli.git")

	teamA := setupLocalTeamCheckout(t, teamsDir, "team-a", "Team A", &team.Manifest{
		V:              team.SchemaVersion,
		TeamID:         "team-a",
		Name:           "Team A",
		Mode:           team.ModeAutopilot,
		ProjectAliases: map[string]string{"git.example.internal/acme/api-legacy": "git.example.internal/acme/api"},
	}, true)
	teamB := setupLocalTeamCheckout(t, teamsDir, "team-b", "Team B", &team.Manifest{
		V:      team.SchemaVersion,
		TeamID: "team-b",
		Name:   "Team B",
		Mode:   team.ModeAutopilot,
	}, false)
	if err := team.UpsertTeamEntry(teamB, false); err != nil {
		t.Fatal(err)
	}

	evA := makeSignedTeamEvent(t, "team-a", "git.example.internal/acme/api", "alice-111111", "2026-10-01T10:00:00Z",
		team.KindDecision, "auth/jwt", "Shared token verification rule", "Use EdDSA keys", team.StatusVerified, nil, nil)
	evB := makeSignedTeamEvent(t, "team-b", "git.example.internal/oss/cli", "alice-111111", "2026-10-01T10:00:00Z",
		team.KindDecision, "cli/flags", "Shared token CLI caching", "Cache flags locally", team.StatusVerified, nil, nil)
	if _, err := team.AppendEvent(context.Background(), &teamA, evA, team.WriteOptions{Direct: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := team.AppendEvent(context.Background(), &teamB, evB, team.WriteOptions{Direct: true}); err != nil {
		t.Fatal(err)
	}
	if idxErr := EnsureTeamIndex(idxDir, false); idxErr != nil {
		t.Fatal(idxErr)
	}

	// Scope=personal returns no team hits.
	pRes, err := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{
		Query:   "Shared token",
		Scope:   query.ScopePersonal,
		RepoDir: repoA,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(pRes.Hits) != 0 {
		t.Fatalf("scope personal leaked team hits: %+v", pRes.Hits)
	}

	// Scope=all inside repoA resolves via project_aliases to team-a card only.
	aRes, err := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{
		Query:   "Shared token",
		Scope:   query.ScopeAll,
		RepoDir: repoA,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(aRes.Hits) != 1 || aRes.Hits[0].ID != evA.ID || aRes.Hits[0].TeamID != "team-a" {
		t.Fatalf("repoA query leaked or missed aliased project: %+v", aRes.Hits)
	}

	// Inside repoB resolves strictly to team-b card only.
	bRes, err := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{
		Query:   "Shared token",
		Scope:   query.ScopeTeam,
		RepoDir: repoB,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bRes.Hits) != 1 || bRes.Hits[0].ID != evB.ID || bRes.Hits[0].TeamID != "team-b" {
		t.Fatalf("repoB query failed team isolation: %+v", bRes.Hits)
	}

	if _, err := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{Scope: "bogus"}); err == nil {
		t.Fatal("expected error for invalid scope")
	}
}

func TestTeamIndexVaultLockSuspension(t *testing.T) {
	idxDir, teamsDir := setupTeamIndexEnv(t)
	vault.ClearCache()
	invalidateSnapshot(idxDir)
	t.Cleanup(func() {
		vault.ClearCache()
		invalidateSnapshot(idxDir)
	})
	oldIter := vault.KDFIterations
	vault.KDFIterations = 1000
	t.Cleanup(func() { vault.KDFIterations = oldIter })
	t.Setenv("DEJA_VAULT_FILE", filepath.Join(filepath.Dir(idxDir), "vault.json"))
	t.Setenv("DEJA_VAULT_BACKEND", "passphrase")
	t.Setenv("DEJA_VAULT_PASSPHRASE", "team-vault-pass")

	if _, err := vault.Init(idxDir, "team-vault-pass", 0); err != nil {
		t.Fatalf("vault.Init: %v", err)
	}
	entry := setupLocalTeamCheckout(t, teamsDir, "acme", "Acme", nil, true)
	pKey := "git.example.internal/acme/api"

	ev1 := makeSignedTeamEvent(t, entry.ID, pKey, "alice-111111", "2026-10-01T10:00:00Z",
		team.KindDecision, "cache/ttl", "Initial cache note", "TTL is 5m", team.StatusVerified, nil, nil)
	if _, err := team.AppendEvent(context.Background(), &entry, ev1, team.WriteOptions{Direct: true}); err != nil {
		t.Fatal(err)
	}
	if err := EnsureTeamIndex(idxDir, false); err != nil {
		t.Fatalf("EnsureTeamIndex unlocked: %v", err)
	}

	// Verify sidecars are sealed at rest when vault is enabled.
	rawSidecar, err := os.ReadFile(filepath.Join(idxDir, teamEntriesFile))
	if err != nil || !vault.IsSealedBytes(rawSidecar) {
		t.Fatalf("expected sealed %s while vault enabled, err=%v", teamEntriesFile, err)
	}
	beforeSources, err := os.ReadFile(filepath.Join(idxDir, teamSourcesFile))
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("DEJA_VAULT_PASSPHRASE", "")
	if lErr := vault.Lock(idxDir, "team-vault-pass"); lErr != nil {
		t.Fatalf("vault.Lock: %v", lErr)
	}
	ev2 := makeSignedTeamEvent(t, entry.ID, pKey, "alice-111111", "2026-10-02T10:00:00Z",
		team.KindDecision, "cache/max", "Locked vault note", "Should not index while locked", team.StatusVerified, nil, nil)
	if _, aErr := team.AppendEvent(context.Background(), &entry, ev2, team.WriteOptions{Direct: true}); !errors.Is(aErr, vault.ErrLocked) {
		t.Fatalf("AppendEvent while locked = %v, want vault.ErrLocked", aErr)
	}
	// Simulate an already-present shard update on disk while locked; sidecar refresh and query must suspend.
	rawEv2, err := json.Marshal(ev2)
	if err != nil {
		t.Fatal(err)
	}
	shardFile := filepath.Join(entry.LocalDir, team.ShardRelPath(entry.MemberID))
	if f, oErr := os.OpenFile(shardFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); oErr != nil {
		t.Fatal(oErr)
	} else {
		_, wErr := f.Write(append(rawEv2, '\n'))
		_ = f.Close()
		if wErr != nil {
			t.Fatal(wErr)
		}
	}

	if idxErr := EnsureTeamIndex(idxDir, false); !errors.Is(idxErr, vault.ErrLocked) {
		t.Fatalf("EnsureTeamIndex while locked = %v, want vault.ErrLocked", idxErr)
	}
	if _, qErr := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{Query: "cache", Scope: query.ScopeTeam}); !errors.Is(qErr, vault.ErrLocked) {
		t.Fatalf("QueryTeamCards while locked = %v, want vault.ErrLocked", qErr)
	}
	if _, statErr := os.Stat(filepath.Join(idxDir, teamSourcesFile)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected %s to remain sealed while vault locked, err=%v", teamSourcesFile, statErr)
	}

	t.Setenv("DEJA_VAULT_PASSPHRASE", "team-vault-pass")
	if uErr := vault.Unlock(idxDir, "team-vault-pass"); uErr != nil {
		t.Fatalf("vault.Unlock: %v", uErr)
	}
	restoredSources, err := os.ReadFile(filepath.Join(idxDir, teamSourcesFile))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(beforeSources, restoredSources) {
		t.Fatal("team_sources.json changed while vault was locked")
	}
	if idxErr := EnsureTeamIndex(idxDir, false); idxErr != nil {
		t.Fatalf("EnsureTeamIndex after unlock: %v", idxErr)
	}
	res, err := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{Query: "Locked vault note", Scope: query.ScopeTeam})
	if err != nil {
		t.Fatalf("QueryTeamCards after unlock: %v", err)
	}
	if len(res.Hits) != 1 || res.Hits[0].ID != ev2.ID {
		t.Fatalf("expected ev2 after unlock, got %+v", res.Hits)
	}
}

func TestUpdateIndexMaintainsTeamSidecars(t *testing.T) {
	idxDir, teamsDir := setupTeamIndexEnv(t)
	entry := setupLocalTeamCheckout(t, teamsDir, "acme", "Acme", nil, true)
	ev := makeSignedTeamEvent(t, entry.ID, "git.example.internal/acme/api", "alice-111111", time.Now().UTC().Format(time.RFC3339),
		team.KindDecision, "go/version", "Target Go 1.25", "Keep module toolchain aligned", team.StatusVerified, nil, nil)
	if _, err := team.AppendEvent(context.Background(), &entry, ev, team.WriteOptions{Direct: true}); err != nil {
		t.Fatal(err)
	}
	if err := rebuild(idxDir, "", "", map[string]FileState{}, nil); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	if err := updateIndex(idxDir, "", "", map[string]FileState{}, false, nil); err != nil {
		t.Fatalf("updateIndex: %v", err)
	}
	entries, err := LoadTeamEntries(idxDir)
	if err != nil {
		t.Fatalf("LoadTeamEntries: %v", err)
	}
	if len(entries) != 1 || entries[0].ID != ev.ID {
		t.Fatalf("entries after updateIndex = %+v", entries)
	}
}

func TestSwapIndexDirCarriesTeamSidecars(t *testing.T) {
	idxDir, teamsDir := setupTeamIndexEnv(t)
	entry := setupLocalTeamCheckout(t, teamsDir, "acme", "Acme", nil, true)
	ev := makeSignedTeamEvent(t, entry.ID, "git.example.internal/acme/api", "alice-111111", "2026-10-05T10:00:00Z",
		team.KindDecision, "swap/sidecar", "Preserve sidecars across swap", "Keep team sidecars on swap", team.StatusVerified, nil, nil)
	if _, err := team.AppendEvent(context.Background(), &entry, ev, team.WriteOptions{Direct: true}); err != nil {
		t.Fatal(err)
	}
	if idxErr := EnsureTeamIndex(idxDir, false); idxErr != nil {
		t.Fatal(idxErr)
	}

	tmpDir := filepath.Join(filepath.Dir(idxDir), "index.tmp")
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "marker"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := swapIndexDir(idxDir, tmpDir); err != nil {
		t.Fatalf("swapIndexDir: %v", err)
	}
	for _, name := range []string{teamEntriesFile, teamSourcesFile, "marker"} {
		if _, err := os.Stat(filepath.Join(idxDir, name)); err != nil {
			t.Fatalf("missing %s after swapIndexDir: %v", name, err)
		}
	}
}

func TestCaptureTeamAutopilotIgnoresDisplayNoRedactAndSkipsSymlinkedCheckout(t *testing.T) {
	idxDir, teamsDir := setupTeamIndexEnv(t)
	repo := initTestRepoWithOrigin(t, "https://git.example.internal/acme/api.git")
	teamGitDir := initTestRepoWithOrigin(t, "https://git.example.internal/acme/team-memory.git")
	if err := os.MkdirAll(filepath.Join(teamGitDir, "shards"), 0o755); err != nil {
		t.Fatal(err)
	}
	entry := team.Entry{
		ID:        "acme",
		Name:      "Acme",
		LocalDir:  teamGitDir,
		MemberID:  "alice-111111",
		Mode:      team.ModeAutopilot,
		RepoRoots: []string{repo},
	}
	if err := team.UpsertTeamEntry(entry, true); err != nil {
		t.Fatal(err)
	}

	t.Setenv("DEJA_NO_REDACT", "1")
	tok := "ghp_" + strings.Repeat("a1B2", 6)
	now := time.Now().UTC()
	workFile := filepath.Join(repo, "cmd", "worker.go")
	workSession := model.Session{
		ID:      "sess-work-1",
		Harness: "claude",
		Path:    workFile,
		Started: now.Add(-2 * time.Minute),
		Updated: now,
		Touched: []string{workFile},
		Messages: []model.Message{
			{Role: model.RoleCommand, Text: "go test ./cmd/...", Time: now.Add(-90 * time.Second)},
			{Role: model.RoleToolOutput, Text: "Error: connection reset using token " + tok, Time: now.Add(-80 * time.Second)},
			{Role: model.RoleEdit, Text: workFile, Time: now.Add(-60 * time.Second)},
			{Role: model.RoleCommand, Text: "go test ./cmd/...", Time: now.Add(-30 * time.Second)},
			{Role: model.RoleToolOutput, Text: "ok github.com/acme/api/cmd 0.1s", Time: now.Add(-10 * time.Second)},
		},
	}

	linkRoot := filepath.Join(filepath.Dir(teamsDir), "team-checkout-link")
	if err := os.Symlink(teamGitDir, linkRoot); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	selfCheckoutSession := model.Session{
		ID:      "sess-self-1",
		Harness: "claude",
		Path:    filepath.Join(linkRoot, "shards", "alice.jsonl"),
		Started: now.Add(-2 * time.Minute),
		Updated: now,
		Messages: []model.Message{
			{Role: model.RoleCommand, Text: "go test ./...", Time: now.Add(-90 * time.Second)},
			{Role: model.RoleToolOutput, Text: "FAIL: shard checksum mismatch", Time: now.Add(-80 * time.Second)},
			{Role: model.RoleEdit, Text: filepath.Join(linkRoot, "shards", "alice.jsonl"), Time: now.Add(-60 * time.Second)},
			{Role: model.RoleCommand, Text: "go test ./...", Time: now.Add(-30 * time.Second)},
			{Role: model.RoleToolOutput, Text: "ok all tests passed", Time: now.Add(-10 * time.Second)},
		},
	}

	captured := CaptureTeamAutopilot(idxDir, []model.Session{selfCheckoutSession, workSession})
	if captured == 0 {
		t.Fatal("expected CaptureTeamAutopilot to capture workSession despite DEJA_NO_REDACT=1")
	}
	rep, err := team.ReplayDir(teamGitDir, team.ReplayOptions{IncludeExpired: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range rep.Cards {
		if strings.Contains(c.Summary+c.Body, tok) {
			t.Fatalf("expected outbound scrub even under DEJA_NO_REDACT=1, got card %+v", c)
		}
		if strings.Contains(strings.ToLower(c.Summary+c.Body), "shard checksum mismatch") {
			t.Fatalf("symlinked self-checkout session should have been skipped, got card %+v", c)
		}
	}
}

func TestTeamIndexFixExactErrorSignatureOutranksLexical(t *testing.T) {
	idxDir, teamsDir := setupTeamIndexEnv(t)
	repo := initTestRepoWithOrigin(t, "https://git.example.internal/acme/api.git")
	entry := setupLocalTeamCheckout(t, teamsDir, "acme", "Acme", nil, true)
	pKey, _, err := team.ResolveProjectKey(context.Background(), repo, nil)
	if err != nil {
		t.Fatal(err)
	}

	lexicalOnly := makeSignedTeamEvent(t, entry.ID, pKey, "alice-111111", "2026-10-01T10:00:00Z",
		team.KindFix, "", "dial tcp database socket retry loop",
		"Ensure pool retries dial failures on exit.", team.StatusVerified, nil, nil)
	exactMatch := makeSignedTeamEvent(t, entry.ID, pKey, "bob-222222", "2026-10-01T10:05:00Z",
		team.KindFix, "", "connection reset by peer on migrate",
		"Wait for database readiness probe before running migrations.", team.StatusVerified, nil, nil)

	for _, ev := range []team.Event{lexicalOnly, exactMatch} {
		w := entry
		w.MemberID = ev.Author
		if _, aErr := team.AppendEvent(context.Background(), &w, ev, team.WriteOptions{Direct: true}); aErr != nil {
			t.Fatal(aErr)
		}
	}
	if idxErr := EnsureTeamIndex(idxDir, false); idxErr != nil {
		t.Fatal(idxErr)
	}

	traceQuery := "goroutine 1 [running]:\nconnection reset by peer on migrate\ndial tcp retry"
	res, err := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{
		Query:   traceQuery,
		Mode:    "fix",
		Scope:   query.ScopeTeam,
		RepoDir: repo,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hits) < 2 {
		t.Fatalf("expected at least 2 fix hits, got %+v", res.Hits)
	}
	if res.Hits[0].ID != exactMatch.ID {
		t.Fatalf("expected exact error signature card %s first, got %s (hits=%+v)", exactMatch.ID, res.Hits[0].ID, res.Hits)
	}
}

func TestTeamIndexManifestMissingVsCorrupt(t *testing.T) {
	idxDir, teamsDir := setupTeamIndexEnv(t)
	localDir := filepath.Join(teamsDir, "acme")
	if err := os.MkdirAll(filepath.Join(localDir, "shards"), 0o755); err != nil {
		t.Fatal(err)
	}
	entry := team.Entry{
		ID:       "acme",
		Name:     "Acme",
		LocalDir: localDir,
		MemberID: "alice-111111",
		Mode:     team.ModeAutopilot,
	}
	if err := team.UpsertTeamEntry(entry, true); err != nil {
		t.Fatal(err)
	}

	// Absent manifest.json succeeds cleanly.
	if err := EnsureTeamIndex(idxDir, true); err != nil {
		t.Fatalf("EnsureTeamIndex with missing manifest.json: %v", err)
	}

	// Corrupt manifest.json surfaces an explicit error rather than being swallowed.
	if err := os.WriteFile(filepath.Join(localDir, "manifest.json"), []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := EnsureTeamIndex(idxDir, true); err == nil {
		t.Fatal("expected EnsureTeamIndex to fail on corrupt manifest.json")
	}
}

func TestTeamIndexQueryResultTotalBeforeLimit(t *testing.T) {
	idxDir, teamsDir := setupTeamIndexEnv(t)
	repo := initTestRepoWithOrigin(t, "https://git.example.internal/acme/api.git")
	entry := setupLocalTeamCheckout(t, teamsDir, "acme", "Acme", nil, true)
	pKey, _, err := team.ResolveProjectKey(context.Background(), repo, nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		ev := makeSignedTeamEvent(t, entry.ID, pKey, "alice-111111", "2026-10-01T10:0"+string(rune('0'+i))+":00Z",
			team.KindDecision, "", "Decision rule "+string(rune('A'+i)), "Details", team.StatusVerified, nil, nil)
		if _, appErr := team.AppendEvent(context.Background(), &entry, ev, team.WriteOptions{Direct: true}); appErr != nil {
			t.Fatal(appErr)
		}
	}
	if ensErr := EnsureTeamIndex(idxDir, true); ensErr != nil {
		t.Fatal(ensErr)
	}
	res, err := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{
		Scope:   query.ScopeTeam,
		Mode:    "orient",
		RepoDir: repo,
		Limit:   3,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Hits) != 3 || res.Total != 5 {
		t.Fatalf("len(Hits)=%d Total=%d, want 3 and 5", len(res.Hits), res.Total)
	}
}

func TestCaptureTeamAutopilotSkipsMultiRepoAndBasenameCollision(t *testing.T) {
	idxDir, _ := setupTeamIndexEnv(t)
	tmp := t.TempDir()
	teamRepo := filepath.Join(tmp, "acme", "api")
	privateRepo := filepath.Join(tmp, "private", "api")
	otherRepo := filepath.Join(tmp, "other", "service")
	teamGitDir := initTestRepoWithOrigin(t, "https://git.example.internal/acme/team-memory.git")
	for _, dir := range []string{teamRepo, privateRepo, otherRepo} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		runGitForIndexTest(t, dir, "init")
	}
	if err := os.MkdirAll(filepath.Join(teamGitDir, "shards"), 0o755); err != nil {
		t.Fatal(err)
	}
	entry := team.Entry{
		ID:        "acme",
		Name:      "Acme",
		LocalDir:  teamGitDir,
		MemberID:  "alice-111111",
		Mode:      team.ModeAutopilot,
		RepoRoots: []string{teamRepo},
	}
	if err := team.UpsertTeamEntry(entry, true); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	privateFile := filepath.Join(privateRepo, "main.go")
	teamFile := filepath.Join(teamRepo, "handler.go")
	otherFile := filepath.Join(otherRepo, "worker.go")
	makeFixSession := func(id, project string, touched []string, editFile string) model.Session {
		return model.Session{
			ID:      id,
			Harness: "claude",
			Project: project,
			Path:    filepath.Join(tmp, "transcripts", id+".jsonl"),
			Started: now.Add(-2 * time.Minute),
			Updated: now,
			Touched: touched,
			Messages: []model.Message{
				{Role: model.RoleCommand, Text: "go test ./...", Time: now.Add(-90 * time.Second)},
				{Role: model.RoleToolOutput, Text: "Error: connection refused in " + id, Time: now.Add(-80 * time.Second)},
				{Role: model.RoleEdit, Text: editFile, Time: now.Add(-60 * time.Second)},
				{Role: model.RoleCommand, Text: "go test ./...", Time: now.Add(-30 * time.Second)},
				{Role: model.RoleToolOutput, Text: "ok all tests passed", Time: now.Add(-10 * time.Second)},
			},
		}
	}

	privateSameBase := makeFixSession("sess-private-api", "api", []string{privateFile}, privateFile)
	multiRepo := makeFixSession("sess-multi-repo", "api", []string{teamFile, otherFile}, teamFile)
	if n := CaptureTeamAutopilot(idxDir, []model.Session{privateSameBase, multiRepo}); n != 0 {
		t.Fatalf("expected 0 captured events for unbound basename collision and multi-repo session, got %d", n)
	}
}

func TestCaptureTeamAutopilotDoesNotAdvanceCursorOnAppendFailure(t *testing.T) {
	idxDir, _ := setupTeamIndexEnv(t)
	tmp := t.TempDir()
	teamRepo := initTestRepoWithOrigin(t, "https://git.example.internal/acme/api.git")
	teamGitDir := initTestRepoWithOrigin(t, "https://git.example.internal/acme/team-memory.git")
	shardPath := filepath.Join(teamGitDir, team.ShardRelPath("alice-111111"))
	if err := os.MkdirAll(filepath.Dir(shardPath), 0o755); err != nil {
		t.Fatal(err)
	}
	entry := team.Entry{
		ID:        "acme",
		Name:      "Acme",
		LocalDir:  teamGitDir,
		MemberID:  "alice-111111",
		Mode:      team.ModeAutopilot,
		RepoRoots: []string{teamRepo},
	}
	if err := team.UpsertTeamEntry(entry, true); err != nil {
		t.Fatal(err)
	}
	// Replace shard file with a directory so AppendEvent fails deterministically.
	if err := os.MkdirAll(shardPath, 0o755); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	workFile := filepath.Join(teamRepo, "worker.go")
	s := model.Session{
		ID:      "sess-retry-1",
		Harness: "claude",
		Path:    filepath.Join(tmp, "sess-retry-1.jsonl"),
		Started: now.Add(-2 * time.Minute),
		Updated: now,
		Touched: []string{workFile},
		Messages: []model.Message{
			{Role: model.RoleCommand, Text: "go test ./...", Time: now.Add(-90 * time.Second)},
			{Role: model.RoleToolOutput, Text: "Error: transient append failure repro", Time: now.Add(-80 * time.Second)},
			{Role: model.RoleEdit, Text: workFile, Time: now.Add(-60 * time.Second)},
			{Role: model.RoleCommand, Text: "go test ./...", Time: now.Add(-30 * time.Second)},
			{Role: model.RoleToolOutput, Text: "ok all tests passed", Time: now.Add(-10 * time.Second)},
		},
	}

	if n := CaptureTeamAutopilot(idxDir, []model.Session{s}); n != 0 {
		t.Fatalf("expected 0 captured events while shard path is blocked, got %d", n)
	}
	cursorPath := filepath.Join(team.StateDir(entry.ID), "autopilot_cursors.json")
	if data, err := os.ReadFile(cursorPath); err == nil && strings.Contains(string(data), s.Key()) {
		t.Fatalf("cursor advanced despite AppendEvent failure: %s", string(data))
	}

	if err := os.RemoveAll(shardPath); err != nil {
		t.Fatal(err)
	}
	if n := CaptureTeamAutopilot(idxDir, []model.Session{s}); n == 0 {
		t.Fatal("expected CaptureTeamAutopilot to retry and capture event once shard path recovered")
	}
}

func TestCaptureTeamAutopilotProcessesMultipleSessionsAndAdvancesCursors(t *testing.T) {
	idxDir, _ := setupTeamIndexEnv(t)
	tmp := t.TempDir()
	teamRepo := initTestRepoWithOrigin(t, "https://git.example.internal/acme/api.git")
	teamGitDir := initTestRepoWithOrigin(t, "https://git.example.internal/acme/team-memory.git")
	entry := team.Entry{
		ID:        "acme",
		Name:      "Acme",
		LocalDir:  teamGitDir,
		MemberID:  "alice-111111",
		Mode:      team.ModeAutopilot,
		RepoRoots: []string{teamRepo},
	}
	if err := team.UpsertTeamEntry(entry, true); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	workFile := filepath.Join(teamRepo, "worker.go")
	s1 := model.Session{
		ID:      "sess-multi-1",
		Harness: "claude",
		Path:    filepath.Join(tmp, "sess-multi-1.jsonl"),
		Started: now.Add(-4 * time.Minute),
		Updated: now.Add(-2 * time.Minute),
		Touched: []string{workFile, workFile},
		Messages: []model.Message{
			{Role: model.RoleCommand, Text: "go test ./...", Time: now.Add(-3 * time.Minute)},
			{Role: model.RoleToolOutput, Text: "Error: multi session alpha failure", Time: now.Add(-170 * time.Second)},
			{Role: model.RoleEdit, Text: workFile, Time: now.Add(-160 * time.Second)},
			{Role: model.RoleCommand, Text: "go test ./...", Time: now.Add(-150 * time.Second)},
			{Role: model.RoleToolOutput, Text: "ok all tests passed", Time: now.Add(-140 * time.Second)},
		},
	}
	s2 := model.Session{
		ID:      "sess-multi-2",
		Harness: "codex",
		Path:    filepath.Join(tmp, "sess-multi-2.jsonl"),
		Started: now.Add(-2 * time.Minute),
		Updated: now,
		Touched: []string{workFile, filepath.Join(teamRepo, "missing.go")},
		Messages: []model.Message{
			{Role: model.RoleCommand, Text: "go vet ./...", Time: now.Add(-90 * time.Second)},
			{Role: model.RoleToolOutput, Text: "Error: multi session beta failure", Time: now.Add(-80 * time.Second)},
			{Role: model.RoleEdit, Text: workFile, Time: now.Add(-60 * time.Second)},
			{Role: model.RoleCommand, Text: "go vet ./...", Time: now.Add(-30 * time.Second)},
			{Role: model.RoleToolOutput, Text: "ok all tests passed", Time: now.Add(-10 * time.Second)},
		},
	}

	if n := CaptureTeamAutopilot(idxDir, []model.Session{s1, s2}); n < 2 {
		t.Fatalf("CaptureTeamAutopilot captured %d events across 2 sessions, want >= 2", n)
	}
	cursorPath := filepath.Join(team.StateDir(entry.ID), "autopilot_cursors.json")
	data, err := os.ReadFile(cursorPath)
	if err != nil {
		t.Fatalf("read cursors: %v", err)
	}
	raw := string(data)
	for _, key := range []string{s1.Key(), s2.Key()} {
		if !strings.Contains(raw, key) {
			t.Fatalf("cursor file missing %s: %s", key, raw)
		}
	}
	if n := CaptureTeamAutopilot(idxDir, []model.Session{s1, s2}); n != 0 {
		t.Fatalf("second CaptureTeamAutopilot pass captured %d events, want 0", n)
	}
}

func TestTeamIndexExpiresHandoffByClockAndBypassesStaleReadOnlySidecar(t *testing.T) {
	idxDir, teamsDir := setupTeamIndexEnv(t)
	repo := initTestRepoWithOrigin(t, "https://git.example.internal/acme/api.git")
	entry := setupLocalTeamCheckout(t, teamsDir, "acme", "Acme", nil, true)
	pKey, _, err := team.ResolveProjectKey(context.Background(), repo, nil)
	if err != nil {
		t.Fatal(err)
	}

	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	handoff := makeSignedTeamEvent(t, entry.ID, pKey, "alice-111111", t0.Format(time.RFC3339),
		team.KindHandoff, "", "Finish cache TTL check", "Pending review", team.StatusVerified, nil, nil)
	handoff.TTLDays = 1
	if _, err := team.AppendEvent(context.Background(), &entry, handoff, team.WriteOptions{Direct: true, Now: t0}); err != nil {
		t.Fatal(err)
	}
	decision := makeSignedTeamEvent(t, entry.ID, pKey, "alice-111111", t0.Add(time.Minute).Format(time.RFC3339),
		team.KindDecision, "", "Keep WAL enabled", "Avoid lock stalls", team.StatusVerified, nil, nil)
	if _, err := team.AppendEvent(context.Background(), &entry, decision, team.WriteOptions{Direct: true, Now: t0.Add(time.Minute)}); err != nil {
		t.Fatal(err)
	}

	activeAt := t0.Add(time.Hour)
	if err := EnsureTeamIndexAt(idxDir, true, activeAt); err != nil {
		t.Fatal(err)
	}
	if res, err := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{
		Scope:   query.ScopeTeam,
		Query:   "cache TTL check",
		RepoDir: repo,
		Now:     activeAt,
	}); err != nil || len(res.Hits) != 1 {
		t.Fatalf("expected active handoff at +1h, got hits=%d err=%v", len(res.Hits), err)
	}
	if _, err := lookupTeamCardAt(context.Background(), idxDir, handoff.ID, repo, entry.ID, activeAt); err != nil {
		t.Fatalf("expected lookupTeamCardAt to find active handoff at +1h: %v", err)
	}

	expiredAt := t0.Add(25 * time.Hour)
	if res, err := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{
		Scope:   query.ScopeTeam,
		Query:   "cache TTL check",
		RepoDir: repo,
		Now:     expiredAt,
	}); err != nil || len(res.Hits) != 0 {
		t.Fatalf("expected expired handoff hidden at +25h without source changes, got hits=%d err=%v", len(res.Hits), err)
	}
	if rec, err := lookupTeamCardAt(context.Background(), idxDir, handoff.ID, repo, entry.ID, expiredAt); err == nil {
		t.Fatalf("expected expired handoff hidden from lookupTeamCardAt at +25h, got %+v", rec)
	}

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return
	}
	if err := EnsureTeamIndex(idxDir, true); err != nil {
		t.Fatal(err)
	}
	retract := team.Event{
		V:          team.SchemaVersion,
		Op:         team.OpRetract,
		TeamID:     entry.ID,
		ProjectKey: pKey,
		Author:     "alice-111111",
		TS:         time.Now().UTC().Format(time.RFC3339),
		TargetID:   decision.ID,
		Reason:     "obsolete",
	}
	retract.ID = team.ComputeEventID(retract)
	if _, err := team.AppendEvent(context.Background(), &entry, retract, team.WriteOptions{Direct: true}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(idxDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(idxDir, 0o700) })

	if res, err := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{
		Scope:   query.ScopeTeam,
		Query:   "WAL enabled",
		RepoDir: repo,
	}); err != nil || len(res.Hits) != 0 {
		t.Fatalf("retracted card leaked from stale read-only sidecar in QueryTeamCards: hits=%d err=%v", len(res.Hits), err)
	}
	if rec, err := LookupTeamCard(context.Background(), idxDir, decision.ID, repo, entry.ID); err == nil {
		t.Fatalf("retracted card leaked from stale read-only sidecar in LookupTeamCard: %+v", rec)
	}
}

func TestTeamIndexFixRejectsBoilerplateAndMismatchedFileCards(t *testing.T) {
	idxDir, teamsDir := setupTeamIndexEnv(t)
	repo := initTestRepoWithOrigin(t, "https://git.example.internal/acme/api.git")
	entry := setupLocalTeamCheckout(t, teamsDir, "acme", "Acme", nil, true)
	pKey, _, err := team.ResolveProjectKey(context.Background(), repo, nil)
	if err != nil {
		t.Fatal(err)
	}

	boilerplateCard := makeSignedTeamEvent(t, entry.ID, pKey, "alice-111111", "2026-10-01T10:00:00Z",
		team.KindFix, "", "module string syntax helper",
		"Check line parsing inside ingest_incremental.go when handling invalid input.",
		team.StatusVerified, []team.FileRef{{Path: "internal/index/ingest_incremental.go"}}, nil)
	lexicalOnly := makeSignedTeamEvent(t, entry.ID, pKey, "bob-222222", "2026-10-01T10:05:00Z",
		team.KindFix, "", "dial tcp database socket retry loop",
		"Ensure pool retries dial failures on exit.", team.StatusVerified, nil, nil)
	pinnedMismatch := makeSignedTeamEvent(t, entry.ID, pKey, "alice-111111", "2026-10-01T10:10:00Z",
		team.KindFix, "", "pool saturation retry timeout",
		"Adjust queue limits for worker backoff.",
		team.StatusVerified, []team.FileRef{{Path: "internal/index/ingest_incremental.go"}}, nil)

	for _, ev := range []team.Event{boilerplateCard, lexicalOnly, pinnedMismatch} {
		w := entry
		w.MemberID = ev.Author
		if _, aErr := team.AppendEvent(context.Background(), &w, ev, team.WriteOptions{Direct: true}); aErr != nil {
			t.Fatal(aErr)
		}
	}
	if idxErr := EnsureTeamIndex(idxDir, false); idxErr != nil {
		t.Fatal(idxErr)
	}

	// 1. Python inline traceback boilerplate returns 0 hits.
	pyTrace := "Traceback (most recent call last):\n  File \"<string>\", line 1, in <module>\nSyntaxError: invalid syntax"
	if res, qErr := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{
		Query:   pyTrace,
		Mode:    "fix",
		Scope:   query.ScopeTeam,
		RepoDir: repo,
	}); qErr != nil || len(res.Hits) != 0 {
		t.Fatalf("inline traceback unexpectedly matched team fix cards: hits=%+v err=%v", res.Hits, qErr)
	}

	// 2. Single distinctive token ("dial exit") returns 0 hits against unpinned card.
	if res, qErr := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{
		Query:   "dial exit",
		Mode:    "fix",
		Scope:   query.ScopeTeam,
		RepoDir: repo,
	}); qErr != nil || len(res.Hits) != 0 {
		t.Fatalf("1-token query unexpectedly matched unpinned fix card: hits=%+v err=%v", res.Hits, qErr)
	}

	// 3. Error naming cmd/worker/main.go with 3 overlapping words skips card pinned to ingest_incremental.go.
	if res, qErr := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{
		Query:   "cmd/worker/main.go: pool saturation retry timeout happened during startup",
		Mode:    "fix",
		Scope:   query.ScopeTeam,
		RepoDir: repo,
	}); qErr != nil || len(res.Hits) != 0 {
		t.Fatalf("mismatched file-pinned card unexpectedly matched: hits=%+v err=%v", res.Hits, qErr)
	}
}

func TestIsInlineOrBareSyntaxFailureMatrix(t *testing.T) {
	cases := []struct {
		name string
		cmd  string
		out  string
		want bool
	}{
		{"empty_output", `python3 -c "1+"`, "   \n", false},
		{"wrapper_python312", `FOO=1 env time rtk python3.12 -c "import sys"`, "SyntaxError: invalid syntax", true},
		{"uv_run_python", `uv run python -c "1+"`, "SyntaxError: expected ':'", true},
		{"node_short_eval", `node -e "foo("`, "SyntaxError: Unexpected token '}'", true},
		{"node_long_eval_eq", `node --eval="foo("`, "SyntaxError: unexpected token", true},
		{"bun_print", `bun -p "1+"`, "SyntaxError: invalid decimal literal", true},
		{"nodejs_print", `nodejs --print "x"`, "SyntaxError: cannot assign to literal", true},
		{"ruby_eval", `ruby -e "end"`, "syntax error, unexpected token", true},
		{"perl_eval", `perl -e "{"`, "syntax error, unexpected token", true},
		{"lua_eval", `lua -e "then"`, "syntax error, unexpected token", true},
		{"php_eval", `php -r "$x="`, "syntax error, unexpected token", true},
		{"stop_at_double_dash", `python3 -- -c "1+"`, "ModuleNotFoundError: foo", false},
		{"stop_at_positional", `python3 app.py -c "1+"`, "ModuleNotFoundError: foo", false},
		{"single_token_cmd", `python3`, "ModuleNotFoundError: foo", false},
		{"non_eval_cmd", `go test ./...`, "ModuleNotFoundError: foo", false},
		{"pseudo_stdin_single_quote", "", "File '<stdin>', line 1\nIndentationError: unexpected indent", true},
		{"pseudo_eval_node", "", "[eval]:1\nSyntaxError: Unexpected token '}'", true},
		{"pseudo_stdin_node", "", "[stdin]:1\nTabError: inconsistent use of tabs", true},
		{"pseudo_dash_e", "", "-e:1: unterminated string literal", true},
		{"pseudo_paren_eval", "", "(eval):1: unexpected token", true},
		{"real_source_path_wins", `python3 -c "1+"`, "/work/app/parser.py:42:9: SyntaxError: invalid syntax", false},
		{"trailing_colon_and_non_digit", `python3 -c "1+"`, "foo: bar:baz [eval] <stdin>\nSyntaxError: invalid syntax", true},
		{"bare_multiline_with_caret", "", "Traceback (most recent call last):\n  File \"<string>\", line 1\n    ^^^~~~\nSyntaxError: invalid syntax", true},
		{"bare_multiline_with_extra_line", "", "Traceback (most recent call last):\n    foo = bar(\nSyntaxError: invalid syntax", false},
		{"non_inline_non_syntax", `go test ./...`, "FAIL: TestAlpha\nexpected 1 got 2", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsInlineOrBareSyntaxFailure(tc.cmd, tc.out); got != tc.want {
				t.Fatalf("IsInlineOrBareSyntaxFailure(%q, %q) = %v, want %v", tc.cmd, tc.out, got, tc.want)
			}
		})
	}
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"", false},
		{"   \t ", false},
		{"  ^~ ", true},
		{"  ^x ", false},
	} {
		if got := isCaretPointerLine(tc.in); got != tc.want {
			t.Fatalf("isCaretPointerLine(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestFixStoreRejectsInlineSyntaxQueries(t *testing.T) {
	dir := t.TempDir()
	trace := "File \"<string>\", line 1\nSyntaxError: invalid syntax"
	if got := FixesForCommand(dir, `python3 -c "1+"`, "SyntaxError: invalid syntax", 3, nil); got != nil {
		t.Fatalf("FixesForCommand returned %v, want nil", got)
	}
	if FixCandidateSeen(dir, trace, nil) {
		t.Fatal("FixCandidateSeen returned true for inline syntax failure")
	}
	if FixWithheldAsIrreversible(dir, trace, nil) {
		t.Fatal("FixWithheldAsIrreversible returned true for inline syntax failure")
	}
}

func TestFixBoilerplateAndDiagPrefixHelpers(t *testing.T) {
	for _, tc := range []struct {
		tok  string
		want bool
	}{
		{"", true},
		{"Traceback", true},
		{"12345", true},
		{"err42", false},
		{"sqlite", false},
	} {
		if got := isFixBoilerplateToken(tc.tok); got != tc.want {
			t.Fatalf("isFixBoilerplateToken(%q) = %v, want %v", tc.tok, got, tc.want)
		}
	}
	if got := distinctiveFixTokens([]string{"Traceback", "123", "sqlite", "SQLITE", "wal"}); !slices.Equal(got, []string{"sqlite", "wal"}) {
		t.Fatalf("distinctiveFixTokens = %#v, want [sqlite wal]", got)
	}
	for _, tc := range []struct {
		in, want string
	}{
		{"error: bad flag", "bad flag"},
		{"fatal: repository not found", "repository not found"},
		{"panic: nil deref", "nil deref"},
		{"fail: TestX", "TestX"},
		{"plain message", "plain message"},
	} {
		if got := trimErrorDiagPrefix(tc.in); got != tc.want {
			t.Fatalf("trimErrorDiagPrefix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestLookupGitRootPureGoHandlesWorktreesAndManyDirsFast(t *testing.T) {
	idxDir, _ := setupTeamIndexEnv(t)
	tmp := t.TempDir()
	mainRepo := initTestRepoWithOrigin(t, "https://git.example.internal/acme/api.git")
	otherRepo := initTestRepoWithOrigin(t, "https://git.example.internal/acme/web.git")
	teamGitDir := initTestRepoWithOrigin(t, "https://git.example.internal/acme/team-memory.git")

	wtDir := filepath.Join(tmp, "wt-checkout")
	runGitForIndexTest(t, mainRepo, "worktree", "add", "-b", "feature/check", wtDir)
	wtSub := filepath.Join(wtDir, "cmd")
	mainSub := filepath.Join(mainRepo, "cmd")
	gitHooks := filepath.Join(mainRepo, ".git", "hooks")
	if err := os.MkdirAll(gitHooks, 0o755); err != nil {
		t.Fatal(err)
	}
	plainRoot := filepath.Join(tmp, "plain")
	nonGitSub := make([]string, 0, 300)
	for i := range 300 {
		d := filepath.Join(plainRoot, "sub-"+strconv.Itoa(i))
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		nonGitSub = append(nonGitSub, filepath.Join(d, "notes.txt"))
	}

	entry := team.Entry{
		ID:        "acme",
		Name:      "Acme",
		LocalDir:  teamGitDir,
		MemberID:  "alice-111111",
		Mode:      team.ModeAutopilot,
		RepoRoots: []string{mainRepo},
	}
	if err := team.UpsertTeamEntry(entry, true); err != nil {
		t.Fatal(err)
	}
	cfg, err := team.LoadTeamsConfig()
	if err != nil {
		t.Fatal(err)
	}

	canon := func(p string) string {
		if r, e := filepath.EvalSymlinks(p); e == nil {
			return filepath.Clean(r)
		}
		return filepath.Clean(p)
	}
	gitRootCache := make(map[string]string)
	statCache := make(map[string]uint8)
	if got := lookupGitRoot(mainSub, cfg, gitRootCache, statCache); got != canon(mainRepo) {
		t.Fatalf("mainSub root = %q, want %q", got, canon(mainRepo))
	}
	if got := lookupGitRoot(wtSub, cfg, gitRootCache, statCache); got != canon(wtDir) {
		t.Fatalf("wtSub root = %q, want %q", got, canon(wtDir))
	}
	for _, tc := range []struct {
		name string
		dir  string
	}{
		{"git_hooks", gitHooks},
		{"team_repo", teamGitDir},
		{"plain_dir", filepath.Join(plainRoot, "sub-0")},
		{"missing_dir", filepath.Join(tmp, "deleted-wt", "pkg")},
	} {
		if got := lookupGitRoot(tc.dir, cfg, gitRootCache, statCache); got != "" {
			t.Fatalf("%s root = %q, want empty", tc.name, got)
		}
	}

	touched := make([]string, 0, 2302)
	for i := range 2000 {
		touched = append(touched, filepath.Join(tmp, "deleted-"+strconv.Itoa(i), "pkg", "file.go"))
	}
	touched = append(touched, nonGitSub...)
	touched = append(touched, filepath.Join(mainSub, "worker.go"), filepath.Join(otherRepo, "cmd", "worker.go"))

	now := time.Now().UTC()
	s := model.Session{
		ID:      "sess-many-dirs",
		Harness: "claude",
		Path:    filepath.Join(tmp, "sess-many-dirs.jsonl"),
		Started: now.Add(-2 * time.Minute),
		Updated: now,
		Touched: touched,
		Messages: []model.Message{
			{Role: model.RoleCommand, Text: "go test ./...", Time: now.Add(-90 * time.Second)},
			{Role: model.RoleToolOutput, Text: "Error: simulated failure", Time: now.Add(-80 * time.Second)},
			{Role: model.RoleEdit, Text: filepath.Join(mainSub, "worker.go"), Time: now.Add(-60 * time.Second)},
			{Role: model.RoleCommand, Text: "go test ./...", Time: now.Add(-30 * time.Second)},
			{Role: model.RoleToolOutput, Text: "ok all tests passed", Time: now.Add(-10 * time.Second)},
		},
	}

	start := time.Now()
	if n := CaptureTeamAutopilot(idxDir, []model.Session{s}); n != 0 {
		t.Fatalf("CaptureTeamAutopilot captured %d events for multi-repo session, want 0", n)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("CaptureTeamAutopilot took %v across 2300+ dirs, want <= 2s", elapsed)
	}
}
