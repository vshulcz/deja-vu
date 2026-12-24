package team

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/vshulcz/deja-vu/internal/gitread"
	"github.com/vshulcz/deja-vu/internal/vault"
)

func setupTeamTestEnv(t *testing.T, label string) string {
	t.Helper()
	tmp := t.TempDir()
	home := filepath.Join(tmp, label+"-home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(home, ".local", "state"))
	t.Setenv("DEJA_TEAMS_FILE", filepath.Join(home, ".config", "deja", "teams.json"))
	t.Setenv("DEJA_TEAMS_DIR", filepath.Join(home, ".local", "share", "deja", "teams"))
	t.Setenv("DEJA_TEAM_STATE_DIR", filepath.Join(home, ".local", "share", "deja", "teams", ".state"))
	t.Setenv("DEJA_VAULT_FILE", filepath.Join(home, ".config", "deja", "vault.json"))
	t.Setenv("DEJA_OFFLINE", "")
	return home
}

func TestInitJoinSyncTwoMembersViaBareGitAndPrePushAudit(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	bareDir := filepath.Join(tmp, "acme-team.git")

	// Member A environment & repo.
	homeA := filepath.Join(tmp, "home-a")
	t.Setenv("HOME", homeA)
	t.Setenv("USERPROFILE", homeA)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(homeA, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(homeA, ".local", "share"))
	t.Setenv("DEJA_TEAMS_FILE", filepath.Join(homeA, ".config", "deja", "teams.json"))
	t.Setenv("DEJA_TEAMS_DIR", filepath.Join(homeA, ".local", "share", "deja", "teams"))
	t.Setenv("DEJA_TEAM_STATE_DIR", filepath.Join(homeA, ".local", "share", "deja", "teams", ".state"))
	t.Setenv("DEJA_VAULT_FILE", filepath.Join(homeA, ".config", "deja", "vault.json"))
	t.Setenv("DEJA_OFFLINE", "")

	entryA, err := InitTeam(ctx, InitOptions{
		TeamID:   "acme",
		Name:     "Acme Eng",
		Bare:     true,
		BarePath: bareDir,
		MemberID: "alex-111111",
		GitName:  "Alex Rivera",
		GitEmail: "alex@example.com",
	})
	if err != nil {
		t.Fatalf("InitTeam failed: %v", err)
	}

	writeResA, err := AppendEvent(ctx, &entryA, Event{
		ProjectKey: "github.com/acme/payments",
		Kind:       KindGotcha,
		Summary:    "Run postgres tests with -p 1",
		Status:     StatusUnverified,
	}, WriteOptions{Scrub: ScrubOptions{HomeDirs: []string{homeA}}})
	if err != nil {
		t.Fatalf("AppendEvent A failed: %v", err)
	}

	// Dry-run sync leaves clean remote and reports pending changes.
	dryRes, err := SyncTeam(ctx, &entryA, SyncOptions{DryRun: true})
	if err != nil {
		t.Fatalf("SyncTeam(DryRun) failed: %v", err)
	}
	if !dryRes.DryRun || !dryRes.WouldCommit {
		t.Fatalf("expected DryRun=true WouldCommit=true, got %+v", dryRes)
	}

	// DEJA_OFFLINE=1 skips remote network push cleanly.
	t.Setenv("DEJA_OFFLINE", "1")
	offRes, err := SyncTeam(ctx, &entryA, SyncOptions{})
	if err != nil {
		t.Fatalf("SyncTeam(DEJA_OFFLINE=1) failed: %v", err)
	}
	if !offRes.Offline {
		t.Fatalf("expected Offline=true when DEJA_OFFLINE=1, got %+v", offRes)
	}
	t.Setenv("DEJA_OFFLINE", "")

	syncResA, err := SyncTeam(ctx, &entryA, SyncOptions{})
	if err != nil {
		t.Fatalf("SyncTeam A failed: %v", err)
	}
	if !syncResA.Pushed {
		t.Fatalf("expected A to push to bare remote, got %+v", syncResA)
	}

	// Checkout worktree must stay completely clean (queue/sync state sits in .state/).
	stOut, err := gitread.Command(ctx, "-C", entryA.LocalDir, "status", "--porcelain").Output()
	if err != nil {
		t.Fatalf("git status A: %v", err)
	}
	if strings.TrimSpace(string(stOut)) != "" {
		t.Fatalf("dirty team worktree after sync:\n%s", stOut)
	}

	// Member B isolated environment joins via --remote <bareDir>.
	homeB := filepath.Join(tmp, "home-b")
	t.Setenv("HOME", homeB)
	t.Setenv("USERPROFILE", homeB)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(homeB, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(homeB, ".local", "share"))
	t.Setenv("DEJA_TEAMS_FILE", filepath.Join(homeB, ".config", "deja", "teams.json"))
	t.Setenv("DEJA_TEAMS_DIR", filepath.Join(homeB, ".local", "share", "deja", "teams"))
	t.Setenv("DEJA_TEAM_STATE_DIR", filepath.Join(homeB, ".local", "share", "deja", "teams", ".state"))
	t.Setenv("DEJA_VAULT_FILE", filepath.Join(homeB, ".config", "deja", "vault.json"))

	entryB, err := JoinTeam(ctx, JoinOptions{
		Remote:   bareDir,
		MemberID: "sam-222222",
		GitName:  "Sam Lee",
		GitEmail: "sam@example.com",
	})
	if err != nil {
		t.Fatalf("JoinTeam B failed: %v", err)
	}
	if entryB.ID != "acme" {
		t.Fatalf("joined team ID = %q, want acme", entryB.ID)
	}

	// B sees A's card, verifies it, adds own decision, and pushes.
	if _, verifyErr := VerifyCard(ctx, &entryB, writeResA.Event.ID, WriteOptions{}); verifyErr != nil {
		t.Fatalf("VerifyCard B failed: %v", verifyErr)
	}
	if _, appendErr := AppendEvent(ctx, &entryB, Event{
		ProjectKey: "github.com/acme/payments",
		Kind:       KindDecision,
		TopicKey:   "ci/go-version",
		Summary:    "Pin CI toolchain to Go 1.24",
		Status:     StatusVerified,
	}, WriteOptions{}); appendErr != nil {
		t.Fatalf("AppendEvent B failed: %v", appendErr)
	}
	if _, syncErrB := SyncTeam(ctx, &entryB, SyncOptions{}); syncErrB != nil {
		t.Fatalf("SyncTeam B failed: %v", syncErrB)
	}

	// Member A pulls B's changes and verifies merged state; test pre-push secret audit blocks push!
	t.Setenv("HOME", homeA)
	t.Setenv("USERPROFILE", homeA)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(homeA, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(homeA, ".local", "share"))
	t.Setenv("DEJA_TEAMS_FILE", filepath.Join(homeA, ".config", "deja", "teams.json"))
	t.Setenv("DEJA_TEAMS_DIR", filepath.Join(homeA, ".local", "share", "deja", "teams"))
	t.Setenv("DEJA_TEAM_STATE_DIR", filepath.Join(homeA, ".local", "share", "deja", "teams", ".state"))
	t.Setenv("DEJA_VAULT_FILE", filepath.Join(homeA, ".config", "deja", "vault.json"))

	if _, syncErrA := SyncTeam(ctx, &entryA, SyncOptions{}); syncErrA != nil {
		t.Fatalf("SyncTeam A pull failed: %v", syncErrA)
	}
	replayed, err := ReplayDir(entryA.LocalDir, ReplayOptions{})
	if err != nil {
		t.Fatalf("ReplayDir A failed: %v", err)
	}
	if len(replayed.Cards) != 2 {
		t.Fatalf("got %d replayed cards, want 2: %+v", len(replayed.Cards), replayed.Cards)
	}
	var gotVerifiedA bool
	for _, c := range replayed.Cards {
		if c.ID == writeResA.Event.ID && c.Status == StatusVerified {
			gotVerifiedA = true
		}
	}
	if !gotVerifiedA {
		t.Fatalf("expected A's card to be verified after pulling B's verify event: %+v", replayed.Cards)
	}

	// Hand-edited secret inside shard MUST abort push before hitting bare remote.
	shardPathA := filepath.Join(entryA.LocalDir, ShardRelPath(entryA.MemberID))
	f, err := os.OpenFile(shardPathA, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	badLine := `{"v":1,"id":"tm_leak99","op":"upsert","team_id":"acme","project_key":"github.com/acme/payments","author":"alex-111111","ts":"2026-12-17T11:00:00Z","kind":"fix","summary":"Use ` + syntheticToken() + ` here","status":"verified"}` + "\n"
	if _, wErr := f.WriteString(badLine); wErr != nil {
		_ = f.Close()
		t.Fatal(wErr)
	}
	_ = f.Close()

	if _, secErr := SyncTeam(ctx, &entryA, SyncOptions{HomeDirs: []string{homeA}}); secErr == nil {
		t.Fatal("expected pre-push audit error when shard contains secret")
	}
}

func TestManualModeQueueApproveAndDrop(t *testing.T) {
	ctx := context.Background()
	home := setupTeamTestEnv(t, "manual")

	entry, err := InitTeam(ctx, InitOptions{
		TeamID:   "secops",
		Mode:     ModeManual,
		MemberID: "alex-111111",
		GitName:  "Alex Rivera",
		GitEmail: "alex@example.com",
	})
	if err != nil {
		t.Fatalf("InitTeam manual failed: %v", err)
	}

	w1, err := AppendEvent(ctx, &entry, Event{
		ProjectKey: "github.com/acme/sec",
		Kind:       KindGotcha,
		Summary:    "Rotate staging certs monthly",
		Status:     StatusUnverified,
	}, WriteOptions{Scrub: ScrubOptions{HomeDirs: []string{home}}})
	if err != nil {
		t.Fatalf("AppendEvent 1 failed: %v", err)
	}
	w2, err := AppendEvent(ctx, &entry, Event{
		ProjectKey: "github.com/acme/sec",
		Kind:       KindGotcha,
		Summary:    "Ignore temporary lint noise",
		Status:     StatusUnverified,
	}, WriteOptions{Scrub: ScrubOptions{HomeDirs: []string{home}}})
	if err != nil {
		t.Fatalf("AppendEvent 2 failed: %v", err)
	}
	if !w1.Queued || !w2.Queued {
		t.Fatalf("expected Queued=true in manual mode, got w1=%+v w2=%+v", w1, w2)
	}

	// Shard must not have queued events yet.
	rBefore, err := ReplayDir(entry.LocalDir, ReplayOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rBefore.Cards) != 0 {
		t.Fatalf("expected 0 committed cards before queue approve, got %d", len(rBefore.Cards))
	}

	queued, err := ListQueue(entry.ID)
	if err != nil || len(queued) != 2 {
		t.Fatalf("ListQueue = %d, err=%v; want 2", len(queued), err)
	}

	approved, err := ApproveQueue(ctx, &entry, []string{w1.Event.ID}, false, WriteOptions{Scrub: ScrubOptions{HomeDirs: []string{home}}})
	if err != nil || approved != 1 {
		t.Fatalf("ApproveQueue = %d, err=%v; want 1", approved, err)
	}
	dropped, err := DropQueue(entry.ID, []string{w2.Event.ID}, false)
	if err != nil || dropped != 1 {
		t.Fatalf("DropQueue = %d, err=%v; want 1", dropped, err)
	}

	queuedAfter, err := ListQueue(entry.ID)
	if err != nil || len(queuedAfter) != 0 {
		t.Fatalf("expected empty queue after approve+drop, got %d (err=%v)", len(queuedAfter), err)
	}
	rAfter, err := ReplayDir(entry.LocalDir, ReplayOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rAfter.Cards) != 1 || rAfter.Cards[0].ID != w1.Event.ID {
		t.Fatalf("unexpected cards after approve: %+v", rAfter.Cards)
	}
}

func TestVaultLockSuspendsTeamWritesAndSync(t *testing.T) {
	ctx := context.Background()
	home := setupTeamTestEnv(t, "vault")

	entry, err := InitTeam(ctx, InitOptions{
		TeamID:   "acme",
		MemberID: "alex-111111",
		GitName:  "Alex",
		GitEmail: "alex@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}

	vaultPath := os.Getenv("DEJA_VAULT_FILE")
	if err := os.MkdirAll(filepath.Dir(vaultPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vaultPath, []byte(`{"version":1,"locked":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := AppendEvent(ctx, &entry, Event{
		ProjectKey: "github.com/acme/api",
		Kind:       KindFix,
		Summary:    "Fix port conflict",
		Status:     StatusVerified,
	}, WriteOptions{Scrub: ScrubOptions{HomeDirs: []string{home}}}); !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("AppendEvent when locked err=%v, want vault.ErrLocked", err)
	}

	if _, err := SyncTeam(ctx, &entry, SyncOptions{}); !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("SyncTeam when locked err=%v, want vault.ErrLocked", err)
	}
}

func TestImportLegacyRepoPreservesSourceFiles(t *testing.T) {
	ctx := context.Background()
	home := setupTeamTestEnv(t, "import")

	entry, err := InitTeam(ctx, InitOptions{
		TeamID:   "acme",
		MemberID: "alex-111111",
		GitName:  "Alex",
		GitEmail: "alex@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}

	repo := filepath.Join(t.TempDir(), "legacy-app")
	if mkErr := os.MkdirAll(filepath.Join(repo, ".deja"), 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}
	for _, args := range [][]string{
		{"init"},
		{"config", "user.name", "Alex"},
		{"config", "user.email", "alex@example.com"},
		{"remote", "add", "origin", "https://github.com/acme/legacy-app.git"},
	} {
		cmd := gitread.Command(ctx, append([]string{"-C", repo}, args...)...)
		if out, gitErr := cmd.CombinedOutput(); gitErr != nil {
			t.Fatalf("git %v: %v\n%s", args, gitErr, out)
		}
	}

	memData := `{"kind":"decision","summary":"Use PostgreSQL 16 for billing ledger","text":"Verified pg16 partitioning in staging"}` + "\n" +
		`{"summary":"User: what broke\nAssistant: let me check"}` + "\n"
	notesData := `{"text":"Gotcha: run wire generate before build","project":"legacy-app"}` + "\n"
	rulesData := `{"rule":"Never call raw exec.Command outside internal/proc"}` + "\n"

	memPath := filepath.Join(repo, ".deja", "memory.jsonl")
	notesPath := filepath.Join(repo, ".deja", "notes.jsonl")
	rulesPath := filepath.Join(repo, ".deja", "live_rules.jsonl")
	if writeErr := os.WriteFile(memPath, []byte(memData), 0o644); writeErr != nil {
		t.Fatal(writeErr)
	}
	if writeErr := os.WriteFile(notesPath, []byte(notesData), 0o644); writeErr != nil {
		t.Fatal(writeErr)
	}
	if writeErr := os.WriteFile(rulesPath, []byte(rulesData), 0o644); writeErr != nil {
		t.Fatal(writeErr)
	}

	rep, err := ImportLegacyRepo(ctx, &entry, repo, WriteOptions{Scrub: ScrubOptions{HomeDirs: []string{home}}})
	if err != nil {
		t.Fatalf("ImportLegacyRepo failed: %v", err)
	}
	if rep.Imported != 3 || rep.Skipped == 0 {
		t.Fatalf("unexpected ImportReport: %+v", rep)
	}

	for _, p := range []string{memPath, notesPath, rulesPath} {
		if _, statErr := os.Stat(p); statErr != nil {
			t.Fatalf("legacy file %s was removed or unreadable: %v", p, statErr)
		}
	}

	replayed, err := ReplayDir(entry.LocalDir, ReplayOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(replayed.Cards) != 3 {
		t.Fatalf("expected 3 imported cards, got %d: %+v", len(replayed.Cards), replayed.Cards)
	}
}

func TestImportLegacyRepoLongMultilineNote(t *testing.T) {
	ctx := context.Background()
	home := setupTeamTestEnv(t, "import-long")

	entry, err := InitTeam(ctx, InitOptions{
		TeamID:   "acme",
		MemberID: "alex-111111",
		GitName:  "Alex",
		GitEmail: "alex@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}

	repo := filepath.Join(t.TempDir(), "long-app")
	if mkErr := os.MkdirAll(filepath.Join(repo, ".deja"), 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}
	for _, args := range [][]string{
		{"init"},
		{"config", "user.name", "Alex"},
		{"config", "user.email", "alex@example.com"},
		{"remote", "add", "origin", "https://github.com/acme/long-app.git"},
	} {
		cmd := gitread.Command(ctx, append([]string{"-C", repo}, args...)...)
		if out, gitErr := cmd.CombinedOutput(); gitErr != nil {
			t.Fatalf("git %v: %v\n%s", args, gitErr, out)
		}
	}

	firstLine := "Keep connection pooling bounded across API workers " + strings.Repeat("details ", 40)
	rawText := firstLine + "\nSecond line preserves full legacy context."
	longBody := strings.Repeat("ж", 2600) // >5000 UTF-8 bytes
	notesData := `{"text":"` + firstLine + `\nSecond line preserves full legacy context.","body":"` + longBody + `"}` + "\n"
	notesPath := filepath.Join(repo, ".deja", "notes.jsonl")
	if writeErr := os.WriteFile(notesPath, []byte(notesData), 0o644); writeErr != nil {
		t.Fatal(writeErr)
	}

	rep, err := ImportLegacyRepo(ctx, &entry, repo, WriteOptions{Scrub: ScrubOptions{HomeDirs: []string{home}}})
	if err != nil {
		t.Fatalf("ImportLegacyRepo failed: %v", err)
	}
	if rep.Imported != 1 || rep.Skipped != 0 {
		t.Fatalf("ImportReport = %+v, want Imported=1 Skipped=0", rep)
	}
	replayed, err := ReplayDir(entry.LocalDir, ReplayOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(replayed.Cards) != 1 {
		t.Fatalf("got %d cards, want 1", len(replayed.Cards))
	}
	card := replayed.Cards[0]
	if strings.ContainsAny(card.Summary, "\r\n") {
		t.Fatalf("Summary must be single-line, got %q", card.Summary)
	}
	if utf8.RuneCountInString(card.Summary) > MaxSummaryRunes {
		t.Fatalf("Summary rune count %d > %d", utf8.RuneCountInString(card.Summary), MaxSummaryRunes)
	}
	if len(card.Body) > MaxBodyBytes || !utf8.ValidString(card.Body) {
		t.Fatalf("Body len=%d validUTF8=%v (max %d)", len(card.Body), utf8.ValidString(card.Body), MaxBodyBytes)
	}
	if !strings.Contains(card.Body, "Second line preserves full legacy context.") {
		t.Fatalf("expected full legacy summary lines preserved in Body, got %q (raw %d)", card.Body[:min(len(card.Body), 120)], len(rawText))
	}
}

func TestSyncTeamStagesOnlyManagedPaths(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	bareDir := filepath.Join(tmp, "team-stage.git")
	home := setupTeamTestEnv(t, "stage-scope")

	entry, err := InitTeam(ctx, InitOptions{
		TeamID:   "acme",
		Bare:     true,
		BarePath: bareDir,
		MemberID: "alex-111111",
		GitName:  "Alex",
		GitEmail: "alex@example.com",
	})
	if err != nil {
		t.Fatalf("InitTeam: %v", err)
	}
	if _, appErr := AppendEvent(ctx, &entry, Event{
		ProjectKey: "github.com/acme/api",
		Kind:       KindDecision,
		Summary:    "Use explicit staging paths",
		Status:     StatusVerified,
	}, WriteOptions{Scrub: ScrubOptions{HomeDirs: []string{home}}}); appErr != nil {
		t.Fatalf("AppendEvent: %v", appErr)
	}
	stray := filepath.Join(entry.LocalDir, "stray.tmp")
	if writeErr := os.WriteFile(stray, []byte("stray-noise\n"), 0o644); writeErr != nil {
		t.Fatal(writeErr)
	}
	if _, syncErr := SyncTeam(ctx, &entry, SyncOptions{}); syncErr != nil {
		t.Fatalf("SyncTeam: %v", syncErr)
	}
	out, err := gitread.Command(ctx, "--git-dir", bareDir, "ls-tree", "-r", "--name-only", "HEAD").Output()
	if err != nil {
		t.Fatalf("git ls-tree bare repo: %v", err)
	}
	tree := string(out)
	if !strings.Contains(tree, "shards/alex-111111.jsonl") {
		t.Fatalf("bare repo missing shard file:\n%s", tree)
	}
	if strings.Contains(tree, "stray.tmp") {
		t.Fatalf("SyncTeam staged stray untracked file into bare repo:\n%s", tree)
	}
}

func TestSyncTeamPreservesConcurrentBindingsAndRespectsLeaveTeam(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	bareDir := filepath.Join(tmp, "team-sync-config.git")
	home := setupTeamTestEnv(t, "sync-config")

	entry, err := InitTeam(ctx, InitOptions{
		TeamID:   "acme",
		Bare:     true,
		BarePath: bareDir,
		MemberID: "alex-111111",
		GitName:  "Alex",
		GitEmail: "alex@example.com",
	})
	if err != nil {
		t.Fatalf("InitTeam: %v", err)
	}
	boundRepo := filepath.Join(tmp, "bound-during-sync")
	if err = os.MkdirAll(boundRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err = runGit(ctx, boundRepo, "init"); err != nil {
		t.Fatalf("git init boundRepo: %v", err)
	}
	if _, err = runGit(ctx, boundRepo, "remote", "add", "origin", "https://github.com/acme/bound-app.git"); err != nil {
		t.Fatalf("git remote add: %v", err)
	}
	snapshot := entry
	if err = BindRepoToTeam(ctx, entry.ID, boundRepo); err != nil {
		t.Fatalf("BindRepoToTeam: %v", err)
	}
	if _, err = SyncTeam(ctx, &snapshot, SyncOptions{}); err != nil {
		t.Fatalf("SyncTeam with stale snapshot: %v", err)
	}
	cfg, err := LoadTeamsConfig()
	if err != nil {
		t.Fatalf("LoadTeamsConfig: %v", err)
	}
	updated, ok := FindTeam(cfg, entry.ID)
	if !ok {
		t.Fatalf("team %q missing after SyncTeam", entry.ID)
	}
	if len(updated.Projects) == 0 || len(updated.RepoRoots) == 0 {
		t.Fatalf("SyncTeam overwrote concurrent BindRepoToTeam bindings: %+v", updated)
	}
	if updated.LastSyncTS == "" {
		t.Fatal("SyncTeam did not update LastSyncTS")
	}

	leftSnapshot := *updated
	if _, err = LeaveTeam(entry.ID, false); err != nil {
		t.Fatalf("LeaveTeam: %v", err)
	}
	if _, err = SyncTeam(ctx, &leftSnapshot, SyncOptions{HomeDirs: []string{home}}); err != nil {
		t.Fatalf("SyncTeam after LeaveTeam: %v", err)
	}
	cfgAfterLeave, err := LoadTeamsConfig()
	if err != nil {
		t.Fatalf("LoadTeamsConfig after leave: %v", err)
	}
	if len(cfgAfterLeave.Teams) != 0 {
		t.Fatalf("SyncTeam resurrected removed team: %+v", cfgAfterLeave.Teams)
	}
	if _, statErr := os.Stat(SyncStatePath(entry.ID)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("SyncTeam recreated sync state after LeaveTeam: %v", statErr)
	}
}

func TestInitAndSyncTeamDoNotCommitUnrelatedStagedFiles(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	bareDir := filepath.Join(tmp, "team-staged.git")
	localDir := filepath.Join(tmp, "team-staged-local")
	home := setupTeamTestEnv(t, "staged-unrelated")

	if err := os.MkdirAll(localDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, localDir, "init"); err != nil {
		t.Fatalf("git init localDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "unrelated.txt"), []byte("keep staged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, localDir, "add", "unrelated.txt"); err != nil {
		t.Fatalf("git add unrelated.txt: %v", err)
	}

	entry, err := InitTeam(ctx, InitOptions{
		TeamID:   "acme",
		Bare:     true,
		BarePath: bareDir,
		LocalDir: localDir,
		MemberID: "alex-111111",
		GitName:  "Alex",
		GitEmail: "alex@example.com",
	})
	if err != nil {
		t.Fatalf("InitTeam: %v", err)
	}
	treeInit, err := gitread.Command(ctx, "--git-dir", bareDir, "ls-tree", "-r", "--name-only", "HEAD").Output()
	if err != nil {
		t.Fatalf("git ls-tree after InitTeam: %v", err)
	}
	if strings.Contains(string(treeInit), "unrelated.txt") {
		t.Fatalf("InitTeam committed unrelated staged file:\n%s", string(treeInit))
	}
	cachedInit, err := runGit(ctx, localDir, "diff", "--cached", "--name-only")
	if err != nil {
		t.Fatalf("git diff --cached after InitTeam: %v", err)
	}
	if !strings.Contains(cachedInit, "unrelated.txt") {
		t.Fatalf("InitTeam dropped unrelated.txt from staging area, got %q", cachedInit)
	}

	if _, err = AppendEvent(ctx, &entry, Event{
		ProjectKey: "github.com/acme/api",
		Kind:       KindDecision,
		Summary:    "Commit only managed team paths",
		Status:     StatusVerified,
	}, WriteOptions{Scrub: ScrubOptions{HomeDirs: []string{home}}}); err != nil {
		t.Fatalf("AppendEvent: %v", err)
	}
	if _, err = SyncTeam(ctx, &entry, SyncOptions{}); err != nil {
		t.Fatalf("SyncTeam: %v", err)
	}
	treeSync, err := gitread.Command(ctx, "--git-dir", bareDir, "ls-tree", "-r", "--name-only", "HEAD").Output()
	if err != nil {
		t.Fatalf("git ls-tree after SyncTeam: %v", err)
	}
	if strings.Contains(string(treeSync), "unrelated.txt") {
		t.Fatalf("SyncTeam committed unrelated staged file:\n%s", string(treeSync))
	}
	cachedSync, err := runGit(ctx, localDir, "diff", "--cached", "--name-only")
	if err != nil {
		t.Fatalf("git diff --cached after SyncTeam: %v", err)
	}
	if !strings.Contains(cachedSync, "unrelated.txt") {
		t.Fatalf("SyncTeam dropped unrelated.txt from staging area, got %q", cachedSync)
	}
}
