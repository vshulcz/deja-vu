package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/team"
	"github.com/vshulcz/deja-vu/internal/usage"
)

func extractTeamCardID(t *testing.T, s string) string {
	t.Helper()
	_, rest, ok := strings.Cut(s, "team:")
	if !ok {
		t.Fatalf("expected team:<id> in %q", s)
	}
	fields := strings.FieldsFunc(rest, func(r rune) bool {
		return r == ' ' || r == '.' || r == ',' || r == ')' || r == ']' || r == '\n'
	})
	if len(fields) == 0 || !strings.HasPrefix(fields[0], "tm_") {
		t.Fatalf("could not parse tm_* id from %q", s)
	}
	return fields[0]
}

func TestTeamMCPToolSchema(t *testing.T) {
	hermeticEnv(t)
	resp := driveMCP(t, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	res, _ := resp[0]["result"].(map[string]any)
	tools, _ := res["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools/list count = %d, want 1", len(tools))
	}
	tool, _ := tools[0].(map[string]any)
	schema, _ := tool["inputSchema"].(map[string]any)
	props, _ := schema["properties"].(map[string]any)
	for _, want := range []string{"scope", "kind", "topic", "body"} {
		if _, ok := props[want]; !ok {
			t.Errorf("deja tool inputSchema missing property %q", want)
		}
	}
}

func TestTeamMCPRememberAndAllReadModes(t *testing.T) {
	hermeticEnv(t)
	tmp := t.TempDir()
	bareRemote := filepath.Join(tmp, "team-store.git")
	repoDir := filepath.Join(tmp, "repo")
	headSHA := initSyntheticProjectRepo(t, repoDir, "https://git.example.internal/acme/payments.git")

	home := setTeamTestMemberEnv(t, filepath.Join(tmp, "alice-env"), "alice")
	t.Chdir(repoDir)

	// Seed one personal Claude session referencing the repo so personal + all modes have session history.
	ts1 := time.Now().UTC().Add(-15 * time.Minute).Format(time.RFC3339)
	ts2 := time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339)
	writeClaudeFixture(t, filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "payments", "sess-mcp-001.jsonl"), "sess-mcp-001", []string{
		fixtureRow("sess-mcp-001", "user", ts1, repoDir, "Inspect PG16 pool settings in pkg/db/pool.go"),
		fixtureToolUse("sess-mcp-001", ts2, repoDir, "u1", "go test ./pkg/db/..."),
		fixtureRow("sess-mcp-001", "assistant", ts2, repoDir, "Personal note: keep pool soak checks fast."),
	})

	if _, _, err := captureRunBoth(t, "team", "init", "--bare", bareRemote, "--team", "acme-eng", "--member", "alice", "--json"); err != nil {
		t.Fatalf("team init failed: %v", err)
	}

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", false, nil); err != nil {
		t.Fatal(err)
	}

	// 1. MCP remember --scope team writes verified card.
	remArgs := mustMarshal(t, map[string]any{
		"mode":  "remember",
		"scope": "team",
		"kind":  "decision",
		"topic": "db-pool",
		"text":  "Cap PG16 pool max_conns at 20 on checkout cluster",
		"body":  "Keep max_conns <= 20 until PgBouncer lands.\nFiles: pkg/db/pool.go\nCommand: go test ./pkg/db/...",
	})
	remOut, err := callMCPTool(dir, "deja", remArgs)
	if err != nil {
		t.Fatalf("MCP remember scope=team failed: %v", err)
	}
	if !strings.Contains(remOut, "team:") {
		t.Fatalf("MCP remember output missing team:<id>: %q", remOut)
	}
	decisionID := extractTeamCardID(t, remOut)

	// MCP remember secret refusal leaves store unchanged.
	badArgs := mustMarshal(t, map[string]any{
		"mode":  "remember",
		"scope": "team",
		"kind":  "gotcha",
		"text":  "ghp_" + strings.Repeat("a1B2", 6),
	})
	if _, badErr := callMCPTool(dir, "deja", badArgs); badErr == nil {
		t.Fatal("expected error when saving secret-only summary via MCP remember scope=team")
	}

	// Add verified handoff and unverified fix cards to test verification gating across modes.
	cfg, err := team.LoadTeamsConfig()
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := team.FindTeam(cfg, "acme-eng")
	if !ok {
		t.Fatal("missing acme-eng in config")
	}
	ctx := context.Background()

	handoffRes, err := team.AppendEvent(ctx, entry, team.Event{
		ProjectKey: "git.example.internal/acme/payments",
		Kind:       team.KindHandoff,
		Summary:    "Finish pool drain retry test before release",
		Body:       "Remaining step: execute staging soak verification.",
		Files:      []team.FileRef{{Path: "pkg/db/pool.go"}},
		Status:     team.StatusVerified,
	}, team.WriteOptions{Scrub: team.ScrubOptions{HomeDirs: []string{home}, RepoRoot: repoDir}})
	if err != nil {
		t.Fatal(err)
	}
	handoffID := handoffRes.Event.ID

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
	unverifiedID := unverifiedRes.Event.ID

	if eErr := index.EnsureTeamIndex(dir, true); eErr != nil {
		t.Fatal(eErr)
	}

	assertFramed := func(name, out string) {
		t.Helper()
		if !strings.Contains(out, "<deja-recall>") || !strings.Contains(out, "</deja-recall>") {
			t.Fatalf("%s missing <deja-recall> framing:\n%s", name, out)
		}
	}

	// 2. recall: team includes verified card, excludes unverified; personal omits team cards.
	recallTeam, err := callMCPTool(dir, "deja", mustMarshal(t, map[string]any{"mode": "recall", "q": "max_conns", "scope": "team"}))
	if err != nil {
		t.Fatalf("MCP recall scope=team failed: %v", err)
	}
	assertFramed("recall(team)", recallTeam)
	if !strings.Contains(recallTeam, "[team:") || !strings.Contains(recallTeam, "[verified]") || !strings.Contains(recallTeam, decisionID) {
		t.Fatalf("MCP recall(team) missing verified card %s:\n%s", decisionID, recallTeam)
	}
	if strings.Contains(recallTeam, unverifiedID) {
		t.Fatalf("MCP recall(team) leaked unverified card:\n%s", recallTeam)
	}

	recallPers, err := callMCPTool(dir, "deja", mustMarshal(t, map[string]any{"mode": "recall", "q": "max_conns", "scope": "personal"}))
	if err != nil {
		t.Fatalf("MCP recall scope=personal failed: %v", err)
	}
	if strings.Contains(recallPers, "[team:") || strings.Contains(recallPers, decisionID) {
		t.Fatalf("MCP recall(personal) leaked team card:\n%s", recallPers)
	}

	// 3. context team:<id> expands full body.
	ctxOut, err := callMCPTool(dir, "deja", mustMarshal(t, map[string]any{"mode": "context", "q": "team:" + decisionID}))
	if err != nil {
		t.Fatalf("MCP context team:<id> failed: %v", err)
	}
	assertFramed("context", ctxOut)
	if !strings.Contains(ctxOut, "PgBouncer lands") {
		t.Fatalf("MCP context missing card body:\n%s", ctxOut)
	}

	// 4. blame: exact file surfaces both verified and unverified cards; commit SHA in scope=all works.
	for _, sc := range []string{"team", "all"} {
		blameFile, bErr := callMCPTool(dir, "deja", mustMarshal(t, map[string]any{"mode": "blame", "q": "pkg/db/pool.go", "scope": sc}))
		if bErr != nil {
			t.Fatalf("MCP blame file scope=%s failed: %v", sc, bErr)
		}
		assertFramed("blame(file,"+sc+")", blameFile)
		if !strings.Contains(blameFile, "[team:") || !strings.Contains(blameFile, "[verified]") || !strings.Contains(blameFile, "[unverified]") {
			t.Fatalf("MCP blame(file,%s) expected verified + unverified cards:\n%s", sc, blameFile)
		}
	}
	blameCommit, err := callMCPTool(dir, "deja", mustMarshal(t, map[string]any{"mode": "blame", "q": headSHA, "scope": "all"}))
	if err != nil {
		t.Fatalf("MCP blame commit scope=all failed: %v", err)
	}
	assertFramed("blame(commit)", blameCommit)
	if !strings.Contains(blameCommit, decisionID) {
		t.Fatalf("MCP blame(commit) missing decision card %s:\n%s", decisionID, blameCommit)
	}

	// 5. fix: surfaces unverified matching fix card.
	fixOut, err := callMCPTool(dir, "deja", mustMarshal(t, map[string]any{"mode": "fix", "q": "pq: sorry, too many clients already", "scope": "team"}))
	if err != nil {
		t.Fatalf("MCP fix scope=team failed: %v", err)
	}
	assertFramed("fix(team)", fixOut)
	if !strings.Contains(fixOut, unverifiedID) {
		t.Fatalf("MCP fix(team) missing matching unverified fix card %s:\n%s", unverifiedID, fixOut)
	}

	// 6. how: verified card shown, unverified excluded.
	howOut, err := callMCPTool(dir, "deja", mustMarshal(t, map[string]any{"mode": "how", "q": "pool", "scope": "team"}))
	if err != nil {
		t.Fatalf("MCP how scope=team failed: %v", err)
	}
	assertFramed("how(team)", howOut)
	if !strings.Contains(howOut, decisionID) || strings.Contains(howOut, unverifiedID) {
		t.Fatalf("MCP how(team) gating mismatch:\n%s", howOut)
	}

	// 7. orient: includes "Team knowledge:" with verified card, excludes unverified card.
	for _, sc := range []string{"team", "all"} {
		orientOut, oErr := callMCPTool(dir, "deja", mustMarshal(t, map[string]any{"mode": "orient", "scope": sc}))
		if oErr != nil {
			t.Fatalf("MCP orient scope=%s failed: %v", sc, oErr)
		}
		assertFramed("orient("+sc+")", orientOut)
		if !strings.Contains(orientOut, "Team knowledge:") || !strings.Contains(orientOut, decisionID) {
			t.Fatalf("MCP orient(%s) missing Team knowledge / decision %s:\n%s", sc, decisionID, orientOut)
		}
		if strings.Contains(orientOut, unverifiedID) {
			t.Fatalf("MCP orient(%s) leaked unverified card:\n%s", sc, orientOut)
		}
	}

	// 8. handoff: includes verified handoff card and supports team:<id>.
	handoffTeam, err := callMCPTool(dir, "deja", mustMarshal(t, map[string]any{"mode": "handoff", "scope": "team"}))
	if err != nil {
		t.Fatalf("MCP handoff scope=team failed: %v", err)
	}
	assertFramed("handoff(team)", handoffTeam)
	if !strings.Contains(handoffTeam, handoffID) {
		t.Fatalf("MCP handoff(team) missing %s:\n%s", handoffID, handoffTeam)
	}
	handoffSel, err := callMCPTool(dir, "deja", mustMarshal(t, map[string]any{"mode": "handoff", "q": "team:" + handoffID}))
	if err != nil {
		t.Fatalf("MCP handoff team:<id> failed: %v", err)
	}
	assertFramed("handoff(team:<id>)", handoffSel)
	if !strings.Contains(handoffSel, "staging soak verification") {
		t.Fatalf("MCP handoff team:<id> missing body:\n%s", handoffSel)
	}

	// 9. review HEAD: surfaces cards touching pkg/db/pool.go.
	reviewOut, err := callMCPTool(dir, "deja", mustMarshal(t, map[string]any{"mode": "review", "q": "HEAD", "scope": "team"}))
	if err != nil {
		t.Fatalf("MCP review HEAD scope=team failed: %v", err)
	}
	assertFramed("review(team)", reviewOut)
	if !strings.Contains(reviewOut, decisionID) || !strings.Contains(reviewOut, unverifiedID) {
		t.Fatalf("MCP review(team) missing cards touching pkg/db/pool.go:\n%s", reviewOut)
	}

	// Verify usage telemetry attributes served MCP calls to team:<id> and canonical project key.
	var sawTeamSession, sawProject bool
	wantSession := "team:" + decisionID
	for _, ev := range usage.Events(dir, 0) {
		if !ev.Empty && slices.Contains(ev.SessionIDs, wantSession) {
			sawTeamSession = true
			break
		}
	}
	for _, snap := range usage.Snapshots(dir, 0) {
		if slices.Contains(snap.Projects, "git.example.internal/acme/payments") {
			sawProject = true
			break
		}
	}
	if !sawTeamSession || !sawProject {
		t.Fatalf("usage telemetry missing attribution for %s (sawTeamSession=%v, sawProject=%v)", wantSession, sawTeamSession, sawProject)
	}
}
