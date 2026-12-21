package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/sources"
	"github.com/vshulcz/deja-vu/internal/team"
	"github.com/vshulcz/deja-vu/internal/tui"
	"github.com/vshulcz/deja-vu/internal/vault"
)

func setupTUITeamEnv(t *testing.T) (dir string, teamsDir string) {
	t.Helper()
	dir, _ = tuiStore(t)
	root := t.TempDir()
	teamsDir = filepath.Join(root, "teams")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "data"))
	t.Setenv("DEJA_TEAMS_FILE", filepath.Join(root, "config", "teams.json"))
	t.Setenv("DEJA_TEAMS_DIR", teamsDir)
	t.Setenv("DEJA_TEAM_DIR", "")
	t.Setenv("DEJA_TEAM_STATE_DIR", filepath.Join(root, "state"))
	t.Setenv("DEJA_OFFLINE", "1")
	t.Setenv("DEJA_INDEX", dir)
	return dir, teamsDir
}

func seedTUITeamCards(t *testing.T, dir, teamsDir string) string {
	t.Helper()
	localDir := filepath.Join(teamsDir, "acme")
	if err := os.MkdirAll(filepath.Join(localDir, "shards"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := team.SaveManifest(localDir, team.Manifest{
		V:      team.SchemaVersion,
		TeamID: "acme",
		Name:   "Acme Core",
		Mode:   team.ModeAutopilot,
	}); err != nil {
		t.Fatal(err)
	}
	entry := team.Entry{
		ID:       "acme",
		Name:     "Acme Core",
		LocalDir: localDir,
		MemberID: "alice-111111",
		Mode:     team.ModeAutopilot,
	}
	if err := team.UpsertTeamEntry(entry, true); err != nil {
		t.Fatal(err)
	}

	ev1 := team.Event{
		V:             team.SchemaVersion,
		Op:            team.OpUpsert,
		TeamID:        entry.ID,
		ProjectKey:    "git.example.internal/acme/api",
		Author:        "alice-111111",
		TS:            "2026-03-04T10:00:00Z",
		Kind:          team.KindDecision,
		TopicKey:      "db/pool",
		Summary:       "Use pgxpool with MaxConns=25",
		Body:          "## Rationale\nHigher pool caps exhausted pgbouncer slots.\n\n```go\ncfg.MaxConns = 25\n```\n",
		Files:         []team.FileRef{{Path: "internal/db/pool.go", Blob: "deadbeef"}},
		Commands:      []string{"go test ./internal/db"},
		Status:        team.StatusVerified,
		Confirmations: []string{"alice-111111"},
	}
	if _, err := team.AppendEvent(context.Background(), &entry, ev1, team.WriteOptions{Direct: true}); err != nil {
		t.Fatalf("append decision: %v", err)
	}

	bobEntry := entry
	bobEntry.MemberID = "bob-222222"
	ev2 := team.Event{
		V:          team.SchemaVersion,
		Op:         team.OpUpsert,
		TeamID:     entry.ID,
		ProjectKey: "git.example.internal/acme/api",
		Author:     "bob-222222",
		TS:         "2026-03-04T11:00:00Z",
		Kind:       team.KindFix,
		Summary:    "Retry HTTP 429 with jittered backoff",
		Body:       "## Symptoms\nBurst uploads hit rate limit.\n\n## Remedy\nAdd jitter to backoff loop.\n",
		Files:      []team.FileRef{{Path: "internal/http/retry.go", Blob: "cafebabe"}},
		Status:     team.StatusUnverified,
	}
	res2, err := team.AppendEvent(context.Background(), &bobEntry, ev2, team.WriteOptions{Direct: true})
	if err != nil {
		t.Fatalf("append fix: %v", err)
	}
	if err := index.EnsureTeamIndex(dir, true); err != nil {
		t.Fatalf("EnsureTeamIndex: %v", err)
	}
	return res2.Event.ID
}

func TestTUITeamTabStatesAndPalette(t *testing.T) {
	dir, _ := setupTUITeamEnv(t)
	a := newTestTUI(t, dir)
	a.setScope(scopeHere)
	if a.scope != scopeHere {
		t.Fatalf("scope = %d, want scopeHere", a.scope)
	}
	// Tab cycles Here -> All -> Team -> Kept -> Here.
	for _, want := range []int{scopeAll, scopeTeam, scopeKept, scopeHere} {
		a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyTab})
		if a.scope == scopeTeam {
			drain(t, a)
		}
		if a.scope != want {
			t.Fatalf("after Tab scope = %d, want %d", a.scope, want)
		}
	}
	// BackTab wraps Here -> Kept -> Team.
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyBackTab})
	if a.scope != scopeKept {
		t.Fatalf("after BackTab scope = %d, want scopeKept", a.scope)
	}
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyBackTab})
	drain(t, a)
	if a.scope != scopeTeam {
		t.Fatalf("after 2nd BackTab scope = %d, want scopeTeam", a.scope)
	}

	s := screen(a.frame(120, 36))
	wantOnScreen(t, s, "Team", "No teams configured")

	foundPalette := false
	a.scope = scopeAll
	for _, it := range a.paletteItems() {
		if it.label == "Show team memory" {
			foundPalette = true
			break
		}
	}
	if !foundPalette {
		t.Fatal("paletteItems missing \"Show team memory\"")
	}

	// Vault lock shows locked empty state on Team tab.
	oldIter := vault.KDFIterations
	vault.KDFIterations = 1000
	t.Cleanup(func() {
		vault.KDFIterations = oldIter
		vault.ClearCache()
	})
	t.Setenv("DEJA_VAULT_FILE", filepath.Join(filepath.Dir(dir), "vault.json"))
	t.Setenv("DEJA_VAULT_BACKEND", "passphrase")
	t.Setenv("DEJA_VAULT_PASSPHRASE", "tui-team-pass")
	if _, err := vault.Init(dir, "tui-team-pass", 0); err != nil {
		t.Fatalf("vault.Init: %v", err)
	}
	if err := vault.Lock(dir, "tui-team-pass"); err != nil {
		t.Fatalf("vault.Lock: %v", err)
	}
	a.setScope(scopeTeam)
	drain(t, a)
	wantOnScreen(t, screen(a.frame(120, 36)), "Vault is locked")
}

func TestTUITeamListPreviewFilterAndReader(t *testing.T) {
	dir, teamsDir := setupTUITeamEnv(t)
	fixID := seedTUITeamCards(t, dir, teamsDir)

	a := newTestTUI(t, dir)
	a.setScope(scopeTeam)
	drain(t, a)

	if len(a.rows) != 2 {
		t.Fatalf("len(rows) = %d, want 2", len(a.rows))
	}
	// Force stale flag on the decision card to confirm badge rendering.
	for i := range a.rows {
		if a.rows[i].team != nil && a.rows[i].team.Kind == team.KindDecision {
			a.rows[i].team.Stale = true
			a.rows[i].team.StaleFiles = []string{"internal/db/pool.go"}
		}
	}
	s := screen(a.frame(120, 36))
	wantOnScreen(t, s,
		"Use pgxpool with MaxConns=25",
		"Retry HTTP 429 with jittered backoff",
		"[verified]",
		"[unverified]",
		"[stale]",
	)

	// Live query filter narrows to the matching card.
	for _, r := range "jitter" {
		a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyRune, Rune: r})
	}
	drain(t, a)
	if len(a.rows) != 1 || a.rows[0].team == nil || a.rows[0].team.ID != fixID {
		t.Fatalf("filtered rows = %+v, want only %s", a.rows, fixID)
	}
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyEsc})
	drain(t, a)
	if len(a.rows) != 2 {
		t.Fatalf("after Esc len(rows) = %d, want 2", len(a.rows))
	}

	// Select decision card and open the Markdown reader.
	for i, r := range a.rows {
		if r.team != nil && r.team.Kind == team.KindDecision {
			a.sel = i
			break
		}
	}
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyEnter})
	if a.view != viewReader || !a.reader.team {
		t.Fatalf("expected team reader open, view=%d team=%v", a.view, a.reader.team)
	}
	rs := screen(a.frame(100, 24))
	wantOnScreen(t, rs, "Rationale", "cfg.MaxConns = 25", "db/pool", "internal/db/pool.go", "Use pgxpool with MaxConns=25")

	// Find inside the team card with / and step with n / N.
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyRune, Rune: '/'})
	wantOnScreen(t, screen(a.frame(100, 24)), "find in this card")
	for _, r := range "pgbouncer" {
		a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyRune, Rune: r})
	}
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyEnter})
	if len(a.reader.hits) == 0 {
		t.Fatal("expected find hit for pgbouncer")
	}
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyRune, Rune: 'n'})
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyRune, Rune: 'N'})
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyEsc})
	if a.view != viewList {
		t.Fatalf("after Esc view = %d, want viewList", a.view)
	}
}

func TestTUITeamVerifyRetractAndCopy(t *testing.T) {
	dir, teamsDir := setupTUITeamEnv(t)
	fixID := seedTUITeamCards(t, dir, teamsDir)

	var copied []string
	a := newTestTUI(t, dir)
	a.copy = func(s string) error {
		copied = append(copied, s)
		return nil
	}
	a.setScope(scopeTeam)
	drain(t, a)

	// Select unverified fix card and focus list.
	for i, r := range a.rows {
		if r.team != nil && r.team.ID == fixID {
			a.sel = i
			break
		}
	}
	a.listFocus = true

	// Copy full card (c) and id (i).
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyRune, Rune: 'c'})
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyRune, Rune: 'i'})
	if len(copied) != 2 {
		t.Fatalf("copied len = %d, want 2", len(copied))
	}
	if !strings.Contains(copied[0], "team:"+fixID) || !strings.Contains(copied[0], "Retry HTTP 429 with jittered backoff") {
		t.Fatalf("unexpected copied card: %q", copied[0])
	}
	if copied[1] != "team:"+fixID {
		t.Fatalf("copied id = %q, want %q", copied[1], "team:"+fixID)
	}

	// Open reader, verify card with v, confirm toast, confirmations, and reader badge flip.
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyEnter})
	a.frame(100, 24)
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyRune, Rune: 'v'})
	drain(t, a)
	if a.reader.teamCard.Status != team.StatusVerified {
		t.Fatalf("reader status = %q, want verified", a.reader.teamCard.Status)
	}
	if len(a.reader.teamCard.Confirmations) == 0 {
		t.Fatalf("expected reader confirmations updated after verify, got %+v", a.reader.teamCard.Confirmations)
	}
	wantOnScreen(t, screen(a.frame(100, 24)), "verified team:"+fixID, "[verified]")

	// Open retract modal with x, cancel with esc, Enter (safe default), and n.
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyRune, Rune: 'x'})
	if a.modal != modalRetract {
		t.Fatalf("modal = %d, want modalRetract", a.modal)
	}
	wantOnScreen(t, screen(a.frame(100, 24)), "Retract this team card?")
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyEsc})
	if a.modal != modalNone {
		t.Fatalf("after esc modal = %d, want modalNone", a.modal)
	}
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyRune, Rune: 'x'})
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyEnter})
	if a.modal != modalNone || a.view != viewReader {
		t.Fatalf("after Enter modal=%d view=%d, want none/reader (keep card)", a.modal, a.view)
	}
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyRune, Rune: 'x'})
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyRune, Rune: 'n'})
	if a.modal != modalNone || a.view != viewReader {
		t.Fatalf("after n modal=%d view=%d, want none/reader", a.modal, a.view)
	}

	// Confirm retract with y: exits reader, removes card, shows toast.
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyRune, Rune: 'x'})
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyRune, Rune: 'y'})
	drain(t, a)
	if a.view != viewList {
		t.Fatalf("after retract view = %d, want viewList", a.view)
	}
	for _, r := range a.rows {
		if r.team != nil && r.team.ID == fixID {
			t.Fatalf("retracted card %s still listed", fixID)
		}
	}
	wantOnScreen(t, screen(a.frame(120, 36)), "retracted team:"+fixID)
}

func TestTUITeamOutsideRepoSearchInFilterAndSortGuard(t *testing.T) {
	dir, teamsDir := setupTUITeamEnv(t)
	fixID := seedTUITeamCards(t, dir, teamsDir)

	a := newTestTUI(t, dir)
	a.cwd = t.TempDir()
	a.setScope(scopeTeam)
	drain(t, a)
	if len(a.rows) != 2 {
		t.Fatalf("expected 2 fallback team cards outside repo, got %d", len(a.rows))
	}

	// Typing a query outside a matching repo still returns matching team cards.
	for _, r := range "jitter" {
		a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyRune, Rune: r})
	}
	drain(t, a)
	if len(a.rows) != 1 || a.rows[0].team == nil || a.rows[0].team.ID != fixID {
		t.Fatalf("outside-repo search rows = %+v, want %s", a.rows, fixID)
	}

	// Ctrl+S on scopeTeam while searching must not replace team rows with personal sessions.
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyCtrl, Rune: 's'})
	if len(a.rows) != 1 || a.rows[0].team == nil || a.rows[0].team.ID != fixID {
		t.Fatalf("after ^s rows = %+v, want team row %s intact", a.rows, fixID)
	}
	wantOnScreen(t, screen(a.frame(120, 36)), "Team cards rank verified and current project first.")

	// in:<project> filters by project key or team display name.
	a.query = []rune("in:acme jitter")
	a.reload()
	drain(t, a)
	if len(a.rows) != 1 || a.rows[0].team == nil || a.rows[0].team.ID != fixID {
		t.Fatalf("in:acme jitter rows = %+v, want %s", a.rows, fixID)
	}
	a.query = []rune("in:other jitter")
	a.reload()
	drain(t, a)
	if len(a.rows) != 0 {
		t.Fatalf("in:other jitter rows = %d, want 0", len(a.rows))
	}
}

func TestTUITeamEmptyBodyClampAndDisplaySanitization(t *testing.T) {
	r := readerState{
		team: true,
		teamCard: index.TeamHit{
			TeamEntryRecord: index.TeamEntryRecord{
				Card: team.Card{
					ID:       "card-1\x1b[31m",
					Kind:     team.KindDecision,
					Summary:  "Keep pool bounded\u202e",
					Author:   "alice\x1b[32m",
					TopicKey: "db/pool\u202e",
					Files:    []team.FileRef{{Path: "internal/db.go\x1b[0m"}},
					Commands: []string{"go test ./...\x1b[33m"},
					Status:   team.StatusVerified,
				},
				TeamName: "Acme\x1b[34m",
			},
		},
		hit:  5,
		hits: nil,
	}
	r.layoutTeam(100)
	if r.hit != 0 {
		t.Fatalf("expected r.hit clamped to 0 on empty body, got %d", r.hit)
	}
	txt := formatTeamCardText(r.teamCard)
	if strings.Contains(txt, "\x1b") || strings.Contains(txt, "\u202e") {
		t.Fatalf("formatTeamCardText leaked terminal control or bidi char: %q", txt)
	}
}

func TestCachedPersonalNotesRespectsVaultLock(t *testing.T) {
	dir, _ := setupTUITeamEnv(t)
	clearPersonalNotesMemo()
	t.Cleanup(func() {
		clearPersonalNotesMemo()
		vault.ClearCache()
	})
	if err := sources.AppendNote("demo", "use pgxpool max 25", time.Now().UTC()); err != nil {
		t.Fatalf("AppendNote: %v", err)
	}
	if got := cachedPersonalNotes(); len(got) == 0 {
		t.Fatal("expected personal notes loaded before vault lock")
	}

	oldIter := vault.KDFIterations
	vault.KDFIterations = 1000
	t.Cleanup(func() { vault.KDFIterations = oldIter })
	t.Setenv("DEJA_VAULT_FILE", filepath.Join(filepath.Dir(dir), "vault.json"))
	t.Setenv("DEJA_VAULT_BACKEND", "passphrase")
	t.Setenv("DEJA_VAULT_PASSPHRASE", "notes-pass")
	if _, err := vault.Init(dir, "notes-pass", 0); err != nil {
		t.Fatalf("vault.Init: %v", err)
	}
	if err := vault.Lock(dir, "notes-pass"); err != nil {
		t.Fatalf("vault.Lock: %v", err)
	}
	if got := cachedPersonalNotes(); got != nil {
		t.Fatalf("expected nil personal notes while locked, got %d entries", len(got))
	}
	if err := vault.Unlock(dir, "notes-pass"); err != nil {
		t.Fatalf("vault.Unlock: %v", err)
	}
	if got := cachedPersonalNotes(); len(got) == 0 {
		t.Fatal("expected personal notes reloaded after vault unlock")
	}
}

func TestTUITeamVerifyPreservesStaleness(t *testing.T) {
	origPATH := os.Getenv("PATH")
	dir, teamsDir := setupTUITeamEnv(t)
	t.Setenv("PATH", origPATH)
	repoDir := filepath.Join(t.TempDir(), "stale-repo")
	initSyntheticProjectRepo(t, repoDir, "https://git.example.internal/acme/api.git")
	pKey, _, err := team.ResolveProjectKey(context.Background(), repoDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	localDir := filepath.Join(teamsDir, "acme")
	if mkErr := os.MkdirAll(filepath.Join(localDir, "shards"), 0o755); mkErr != nil {
		t.Fatal(mkErr)
	}
	if saveErr := team.SaveManifest(localDir, team.Manifest{V: team.SchemaVersion, TeamID: "acme", Name: "Acme", Mode: team.ModeAutopilot}); saveErr != nil {
		t.Fatal(saveErr)
	}
	entry := team.Entry{ID: "acme", Name: "Acme", LocalDir: localDir, MemberID: "alice-111111", Mode: team.ModeAutopilot}
	if upErr := team.UpsertTeamEntry(entry, true); upErr != nil {
		t.Fatal(upErr)
	}
	bobEntry := entry
	bobEntry.MemberID = "bob-222222"
	res, err := team.AppendEvent(context.Background(), &bobEntry, team.Event{
		ProjectKey: pKey,
		Kind:       team.KindGotcha,
		Summary:    "Watch pool size in pkg/db/pool.go",
		Files:      []team.FileRef{{Path: "pkg/db/pool.go"}},
		Status:     team.StatusUnverified,
	}, team.WriteOptions{Direct: true, Scrub: team.ScrubOptions{RepoRoot: repoDir}})
	if err != nil {
		t.Fatal(err)
	}
	if writeErr := os.WriteFile(filepath.Join(repoDir, "pkg", "db", "pool.go"), []byte("package db\n\nconst MaxPoolConns = 64\n"), 0o644); writeErr != nil {
		t.Fatal(writeErr)
	}
	runTestGit(t, repoDir, "commit", "-am", "feat: raise pool constant")
	if idxErr := index.EnsureTeamIndex(dir, true); idxErr != nil {
		t.Fatal(idxErr)
	}

	a := newTestTUI(t, dir)
	a.cwd = repoDir
	a.setScope(scopeTeam)
	drain(t, a)
	for i, r := range a.rows {
		if r.team != nil && r.team.ID == res.Event.ID {
			a.sel = i
			break
		}
	}
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyEnter})
	_ = a.frame(100, 24)
	a.handle(tui.Event{Kind: tui.EvKey, Key: tui.KeyRune, Rune: 'v'})
	drain(t, a)
	if a.reader.teamCard.Status != team.StatusVerified {
		t.Fatalf("status = %q, want verified", a.reader.teamCard.Status)
	}
	if !a.reader.teamCard.Stale {
		t.Fatalf("expected stale=true preserved after TUI verify, got %+v", a.reader.teamCard.Card)
	}
}
