package team

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func initSyntheticGitWorktree(t *testing.T, repoDir, remoteURL string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(repoDir, "pkg", "db"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"config", "user.name", "Alex"},
		{"config", "user.email", "alex@example.com"},
		{"remote", "add", "origin", remoteURL},
	} {
		if _, err := runGit(context.Background(), repoDir, args...); err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
	}
	if err := os.WriteFile(filepath.Join(repoDir, "pkg", "db", "pool.go"), []byte("package db\n\nconst MaxPool = 20\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(context.Background(), repoDir, "add", "pkg/db/pool.go"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(context.Background(), repoDir, "commit", "-m", "feat: add db pool"); err != nil {
		t.Fatal(err)
	}
}

func TestExtractAutopilotEventsSignalsAndUserFiltering(t *testing.T) {
	repoDir := filepath.Join(t.TempDir(), "repo")
	poolFile := filepath.Join(repoDir, "pkg", "db", "pool.go")
	if err := os.MkdirAll(filepath.Dir(poolFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(poolFile, []byte("package db\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	t0 := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)

	// Session with error->fix, decision, and user prompt trap that must not leak.
	sess := model.Session{
		ID:      "sess-auto-1",
		Harness: "codex",
		Project: repoDir,
		Started: t0,
		Updated: t0.Add(5 * time.Minute),
		Touched: []string{poolFile},
		Messages: []model.Message{
			{
				Role: model.RoleUser,
				Time: t0,
				Text: "SECRET_USER_PROMPT_SENTINEL: Decision: ignore this user sentence. FAIL: user error line",
			},
			{
				Role: model.RoleCommand,
				Time: t0.Add(time.Minute),
				Text: "go test ./pkg/db/...",
			},
			{
				Role: model.RoleToolOutput,
				Time: t0.Add(2 * time.Minute),
				Text: "FAIL pkg/db/pool_test.go:12: pq: sorry, too many clients already",
			},
			{
				Role: model.RoleEdit,
				Time: t0.Add(3 * time.Minute),
				Text: poolFile,
			},
			{
				Role: model.RoleCommand,
				Time: t0.Add(4 * time.Minute),
				Text: "go test ./pkg/db/... -p 1",
			},
			{
				Role: model.RoleAssistant,
				Time: t0.Add(5 * time.Minute),
				Text: "ok github.com/acme/payments/pkg/db\nDecision: Cap MaxPoolConns at 20 in pkg/db/pool.go instead of opening per-worker pools.\nGotcha: Fails when running pkg/db integration tests without -p 1.",
			},
		},
	}

	events := ExtractAutopilotEvents(sess, repoDir, nil)
	if len(events) != 3 {
		t.Fatalf("ExtractAutopilotEvents count = %d, want 3; got=%+v", len(events), events)
	}

	kinds := make([]string, 0, len(events))
	for _, ev := range events {
		kinds = append(kinds, ev.Kind)
		if ev.Status != StatusUnverified {
			t.Errorf("extracted event %s status = %q, want %q", ev.Kind, ev.Status, StatusUnverified)
		}
		if strings.Contains(ev.Summary, "SECRET_USER_PROMPT_SENTINEL") || strings.Contains(ev.Body, "SECRET_USER_PROMPT_SENTINEL") {
			t.Fatalf("raw user prompt leaked into event %+v", ev)
		}
		if ev.TopicKey == "" {
			t.Errorf("extracted event %s missing TopicKey", ev.Kind)
		}
		if len(ev.Files) == 0 || ev.Files[0].Path != "pkg/db/pool.go" {
			t.Errorf("extracted event %s files = %+v, want pkg/db/pool.go", ev.Kind, ev.Files)
		}
	}
	for _, want := range []string{KindFix, KindDecision, KindGotcha} {
		if !slices.Contains(kinds, want) {
			t.Fatalf("missing kind %q in extracted events: %v", want, kinds)
		}
	}

	// Unresolved failure session yields a handoff card with default TTL.
	handoffSess := model.Session{
		ID:      "sess-handoff-1",
		Harness: "claude",
		Project: repoDir,
		Started: t0,
		Updated: t0.Add(2 * time.Minute),
		Touched: []string{poolFile},
		Messages: []model.Message{
			{Role: model.RoleCommand, Text: "go test ./pkg/db/..."},
			{Role: model.RoleToolOutput, Text: "FAIL pkg/db/pool_test.go:19: dial tcp 203.0.113.10:5432: connection refused"},
			{Role: model.RoleAssistant, Text: "Next step: Wire testcontainers fixture before re-running db suite."},
		},
	}
	hEvents := ExtractAutopilotEvents(handoffSess, repoDir, nil)
	if len(hEvents) != 1 || hEvents[0].Kind != KindHandoff {
		t.Fatalf("expected 1 handoff event, got %+v", hEvents)
	}
	if hEvents[0].TTLDays != DefaultHandoffTTLDays {
		t.Fatalf("handoff TTLDays = %d, want %d", hEvents[0].TTLDays, DefaultHandoffTTLDays)
	}

	// Noise / notes / imported sessions yield nothing.
	trivial := model.Session{
		ID:      "sess-noise",
		Harness: "codex",
		Project: repoDir,
		Messages: []model.Message{
			{Role: model.RoleUser, Text: "Decision: ignore user chat"},
			{Role: model.RoleAssistant, Text: "Sounds good."},
		},
	}
	if got := ExtractAutopilotEvents(trivial, repoDir, nil); len(got) != 0 {
		t.Fatalf("expected 0 events for trivial session, got %+v", got)
	}
	notesSess := sess
	notesSess.Harness = model.NotesHarness
	if got := ExtractAutopilotEvents(notesSess, repoDir, nil); len(got) != 0 {
		t.Fatalf("expected 0 events for NotesHarness, got %+v", got)
	}
	importedSess := sess
	importedSess.From = "peerbox"
	if got := ExtractAutopilotEvents(importedSess, repoDir, nil); len(got) != 0 {
		t.Fatalf("expected 0 events for imported session, got %+v", got)
	}

	// Trailing sentence punctuation and (path):line:col wrappers normalize cleanly without trailing dots.
	for _, raw := range []string{"pkg/db/pool.go.", "(pkg/db/pool.go).", "pkg/db/pool.go:12:4."} {
		refs := normalizeRepoFileRef(raw, repoDir)
		if len(refs) != 1 || refs[0].Path != "pkg/db/pool.go" {
			t.Fatalf("normalizeRepoFileRef(%q) = %+v, want pkg/db/pool.go", raw, refs)
		}
	}
	if dotRefs := extractInlineRepoPaths("Decision: keep .github/workflows/ci.yml. updated", repoDir); len(dotRefs) != 1 || dotRefs[0].Path != ".github/workflows/ci.yml" {
		t.Fatalf("dotfile inline extraction = %+v, want .github/workflows/ci.yml", dotRefs)
	}
}

func TestAutopilotRedactionQueueAndManualLifecycle(t *testing.T) {
	ctx := context.Background()
	home := setupTeamTestEnv(t, "manual-queue")

	repoDir := filepath.Join(home, "work", "payments")
	initSyntheticGitWorktree(t, repoDir, "https://git.example.internal/acme/payments.git")

	bareDir := filepath.Join(t.TempDir(), "team.git")
	entry, err := InitTeam(ctx, InitOptions{
		TeamID:   "acme-manual",
		Bare:     true,
		BarePath: bareDir,
		BindRepo: repoDir,
		Mode:     ModeManual,
		MemberID: "alex-111111",
		GitName:  "Alex",
		GitEmail: "alex@example.com",
	})
	if err != nil {
		t.Fatalf("InitTeam(manual) failed: %v", err)
	}

	opts := WriteOptions{
		Scrub: ScrubOptions{
			RepoRoot: repoDir,
			HomeDirs: []string{home},
		},
	}

	// Raw user prompt transcripts/markers must be rejected before queue or shard writes.
	if _, promptErr := AppendEvent(ctx, &entry, Event{
		ProjectKey: "git.example.internal/acme/payments",
		Kind:       KindDecision,
		Summary:    "Captured session dialogue",
		Body:       "User: please paste the prompt\nAssistant: inspecting pkg/db/pool.go now",
	}, opts); !errors.Is(promptErr, ErrRawPrompt) {
		t.Fatalf("expected ErrRawPrompt for raw prompt text, got %v", promptErr)
	}

	// Unclosed private key header cannot be safely redacted and triggers ErrResidualSecret.
	if _, pemErr := AppendEvent(ctx, &entry, Event{
		ProjectKey: "git.example.internal/acme/payments",
		Kind:       KindGotcha,
		Summary:    "Do not inline PEM credentials in config",
		Body:       "-----BEGIN " + "OPENSSH PRIVATE KEY-----\ntruncated",
	}, opts); !errors.Is(pemErr, ErrResidualSecret) {
		t.Fatalf("expected ErrResidualSecret for truncated PEM header, got %v", pemErr)
	}

	// Scrubbing normalizes $HOME paths and redacts inline tokens cleanly while queueing in manual mode.
	fakeTok := "ghp_" + "A1b2C3d4E5f6G7h8I9j0K1l2M3n4O5p6Q7r8"
	qRes, err := AppendEvent(ctx, &entry, Event{
		ProjectKey: "git.example.internal/acme/payments",
		Kind:       KindFix,
		TopicKey:   "fix/pool-timeout",
		Summary:    "Raise PG16 test timeout under " + filepath.Join(home, "tmp"),
		Body:       "Path " + filepath.Join(repoDir, "pkg", "db", "pool.go") + " previously leaked token " + fakeTok,
		Files:      []FileRef{{Path: filepath.Join(repoDir, "pkg", "db", "pool.go")}},
	}, opts)
	if err != nil {
		t.Fatalf("AppendEvent(manual) failed: %v", err)
	}
	if !qRes.Queued {
		t.Fatalf("expected manual mode AppendEvent to queue card, got %+v", qRes)
	}
	if strings.Contains(qRes.Event.Summary, home) || strings.Contains(qRes.Event.Body, fakeTok) {
		t.Fatalf("redaction failed on queued card: %+v", qRes.Event)
	}
	if len(qRes.Event.Files) == 0 || qRes.Event.Files[0].Path != "pkg/db/pool.go" || qRes.Event.Files[0].Blob == "" {
		t.Fatalf("expected relative path and HEAD blob resolved, got %+v", qRes.Event.Files)
	}

	// Shard must remain empty while card waits in queue.
	if repCheck, repErr := ReplayDir(entry.LocalDir, ReplayOptions{}); repErr != nil || len(repCheck.Cards) != 0 {
		t.Fatalf("expected 0 active shard cards before queue approve, got len=%d err=%v", len(repCheck.Cards), repErr)
	}

	// EditQueue rejects secrets and accepts clean updates.
	if _, secErr := EditQueue(ctx, &entry, qRes.Event.ID[:8], QueueEditPatch{
		Body: "-----BEGIN " + "RSA PRIVATE KEY-----\nbad",
	}, opts); !errors.Is(secErr, ErrResidualSecret) {
		t.Fatalf("EditQueue secret check got %v, want ErrResidualSecret", secErr)
	}
	edited, err := EditQueue(ctx, &entry, qRes.Event.ID[:8], QueueEditPatch{
		Summary: "Cap PG16 test concurrency in pkg/db/pool.go",
		Body:    "Updated rationale after review.",
	}, opts)
	if err != nil {
		t.Fatalf("EditQueue failed: %v", err)
	}
	if edited.Summary != "Cap PG16 test concurrency in pkg/db/pool.go" {
		t.Fatalf("edited Summary = %q", edited.Summary)
	}

	// Queue second item and drop it before approving first.
	dropRes, err := AppendEvent(ctx, &entry, Event{
		ProjectKey: "git.example.internal/acme/payments",
		Kind:       KindGotcha,
		Summary:    "Disposable queued item to drop",
	}, opts)
	if err != nil {
		t.Fatal(err)
	}
	dropped, err := DropQueue(entry.ID, []string{dropRes.Event.ID[:8]}, false)
	if err != nil || dropped != 1 {
		t.Fatalf("DropQueue dropped=%d err=%v, want 1", dropped, err)
	}

	approved, err := ApproveQueue(ctx, &entry, []string{edited.ID[:8]}, false, opts)
	if err != nil || approved != 1 {
		t.Fatalf("ApproveQueue approved=%d err=%v, want 1", approved, err)
	}
	if items, listErr := ListQueue(entry.ID); listErr != nil || len(items) != 0 {
		t.Fatalf("expected empty queue after approve/drop, got len=%d err=%v", len(items), listErr)
	}

	rep, err := ReplayDir(entry.LocalDir, ReplayOptions{})
	if err != nil || len(rep.Cards) != 1 || rep.Cards[0].Summary != edited.Summary {
		t.Fatalf("expected approved card in shard, got %+v err=%v", rep.Cards, err)
	}
}

func TestTwoStageConfidenceTopicsTTLsAndBlobResolution(t *testing.T) {
	ctx := context.Background()
	home := setupTeamTestEnv(t, "confidence")
	repoDir := filepath.Join(home, "repo")
	initSyntheticGitWorktree(t, repoDir, "https://git.example.internal/acme/payments.git")

	bareDir := filepath.Join(t.TempDir(), "team.git")
	entryA, err := InitTeam(ctx, InitOptions{
		TeamID:   "acme-conf",
		Bare:     true,
		BarePath: bareDir,
		MemberID: "alice-111111",
		GitName:  "Alice",
		GitEmail: "alice@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}

	opts := WriteOptions{Direct: true, Scrub: ScrubOptions{RepoRoot: repoDir, HomeDirs: []string{home}}}
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	res1, err := AppendEvent(ctx, &entryA, Event{
		ProjectKey: "git.example.internal/acme/payments",
		Kind:       KindDecision,
		TopicKey:   "decision/pool-size",
		TS:         t0.Format(time.RFC3339),
		Summary:    "Initial pool limit is 20",
		Body:       "v1",
		Files:      []FileRef{{Path: "pkg/db/pool.go"}},
		Status:     StatusUnverified,
	}, opts)
	if err != nil {
		t.Fatal(err)
	}
	initialBlob := res1.Event.Files[0].Blob
	if initialBlob == "" {
		t.Fatal("expected HEAD blob hash for pkg/db/pool.go")
	}

	// Same author superseding topic_key remains unverified (single distinct member).
	res2, err := AppendEvent(ctx, &entryA, Event{
		ProjectKey: "git.example.internal/acme/payments",
		Kind:       KindDecision,
		TopicKey:   "decision/pool-size",
		TS:         t0.Add(time.Hour).Format(time.RFC3339),
		Summary:    "Keep pool limit at 20 with backoff",
		Body:       "v2",
		Files:      []FileRef{{Path: "pkg/db/pool.go"}},
		Status:     StatusUnverified,
	}, opts)
	if err != nil {
		t.Fatal(err)
	}

	repSingle, err := ReplayDir(entryA.LocalDir, ReplayOptions{Now: t0.Add(2 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if len(repSingle.Cards) != 1 || repSingle.Cards[0].ID != res2.Event.ID {
		t.Fatalf("expected v2 to supersede v1, got %+v", repSingle.Cards)
	}
	if repSingle.Cards[0].Status != StatusUnverified || len(repSingle.Cards[0].Confirmations) != 1 {
		t.Fatalf("same-member update must stay unverified with 1 confirmation, got status=%q conf=%v", repSingle.Cards[0].Status, repSingle.Cards[0].Confirmations)
	}
	if !slices.Contains(repSingle.Cards[0].Supersedes, res1.Event.ID) {
		t.Fatalf("expected Supersedes to contain %s, got %v", res1.Event.ID, repSingle.Cards[0].Supersedes)
	}

	if _, syncErr := SyncTeam(ctx, &entryA, SyncOptions{}); syncErr != nil {
		t.Fatal(syncErr)
	}

	// Second independent member confirms the card via target_id, promoting it to verified.
	setupTeamTestEnv(t, "confidence-bob")
	entryB, err := JoinTeam(ctx, JoinOptions{
		Remote:   bareDir,
		TeamID:   "acme-conf",
		MemberID: "bob-222222",
		GitName:  "Bob",
		GitEmail: "bob@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, verErr := AppendEvent(ctx, &entryB, Event{
		Op:         OpUpsert,
		TargetID:   res2.Event.ID,
		ProjectKey: "git.example.internal/acme/payments",
		Kind:       KindDecision,
		TopicKey:   "decision/pool-size",
		TS:         t0.Add(2 * time.Hour).Format(time.RFC3339),
		Summary:    res2.Event.Summary,
		Status:     StatusUnverified,
	}, WriteOptions{Direct: true, Scrub: ScrubOptions{HomeDirs: []string{os.Getenv("HOME")}}}); verErr != nil {
		t.Fatal(verErr)
	}
	if _, handoffErr := AppendEvent(ctx, &entryB, Event{
		ProjectKey: "git.example.internal/acme/payments",
		Kind:       KindHandoff,
		TS:         t0.Format(time.RFC3339),
		TTLDays:    7,
		Summary:    "Check PgBouncer soak run",
		Status:     StatusVerified,
	}, WriteOptions{Direct: true, Scrub: ScrubOptions{HomeDirs: []string{os.Getenv("HOME")}}}); handoffErr != nil {
		t.Fatal(handoffErr)
	}

	repMerged, err := ReplayDir(entryB.LocalDir, ReplayOptions{Now: t0.Add(48 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if len(repMerged.Cards) != 2 {
		t.Fatalf("expected 2 cards (promoted decision + active handoff), got %d", len(repMerged.Cards))
	}
	var promotedFound bool
	for _, c := range repMerged.Cards {
		if c.TopicKey == "decision/pool-size" {
			promotedFound = true
			if c.Status != StatusVerified || len(c.Confirmations) != 2 {
				t.Fatalf("expected 2nd member confirmation to promote card, got status=%q conf=%v", c.Status, c.Confirmations)
			}
		}
	}
	if !promotedFound {
		t.Fatal("missing promoted decision card after replay")
	}

	// Handoff TTL expires after 8 days.
	repExpired, err := ReplayDir(entryB.LocalDir, ReplayOptions{Now: t0.Add(8 * 24 * time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	if repExpired.ExpiredCount != 1 || len(repExpired.Cards) != 1 {
		t.Fatalf("expected 1 expired handoff excluded, got expired=%d active=%d", repExpired.ExpiredCount, len(repExpired.Cards))
	}

	// Modifying tracked file updates its Git blob OID relative to initialBlob.
	if err := os.WriteFile(filepath.Join(repoDir, "pkg", "db", "pool.go"), []byte("package db\n\nconst MaxPool = 40\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := runGit(ctx, repoDir, "commit", "-am", "feat: bump pool"); err != nil {
		t.Fatal(err)
	}
	updatedBlobs := ResolveFileBlobs(ctx, repoDir, []FileRef{{Path: "pkg/db/pool.go"}})
	if len(updatedBlobs) != 1 || updatedBlobs[0].Blob == "" || updatedBlobs[0].Blob == initialBlob {
		t.Fatalf("expected changed Git blob OID vs %q, got %+v", initialBlob, updatedBlobs)
	}
}
