package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/search"
)

func encodeClaudeDirForTest(p string) string {
	var b strings.Builder
	for _, r := range p {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
		case r > 0xFFFF:
			b.WriteString("--")
		default:
			b.WriteByte('-')
		}
	}
	return b.String()
}

func writeClaudeSessionJSONL(t *testing.T, projDir, fileName, sid, cwd string, turns []struct {
	role, text, ts string
}) {
	t.Helper()
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	lines := make([]string, 0, len(turns))
	for _, turn := range turns {
		rec := map[string]any{
			"type":      turn.role,
			"sessionId": sid,
			"cwd":       cwd,
			"timestamp": turn.ts,
			"message": map[string]any{
				"role":    turn.role,
				"content": turn.text,
			},
		}
		b, err := json.Marshal(rec)
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(b))
	}
	p := filepath.Join(projDir, fileName)
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRecallCollapsesDivergedSiblingOnSharedTurnKeepsUniqueTurn(t *testing.T) {
	hermeticEnv(t)
	projDir := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-work-demo-app")
	const cwd = "/work/demo-app"

	writeClaudeSessionJSONL(t, projDir, "s1.jsonl", "aa111111-0000-4000-8000-000000000001", cwd, []struct {
		role, text, ts string
	}{
		{"user", "Investigate alphaPreforkToken retry backoff on worker queue", "2026-10-18T10:00:00Z"},
		{"assistant", "Measured alphaPreforkToken queue depth and capped batch size at 64 retries.", "2026-10-18T10:00:05Z"},
		{"user", "Separate follow-up for betaPrimaryOnly billing ledger check", "2026-10-18T10:05:00Z"},
	})
	writeClaudeSessionJSONL(t, projDir, "s2.jsonl", "bb222222-0000-4000-8000-000000000002", cwd, []struct {
		role, text, ts string
	}{
		{"user", "Investigate alphaPreforkToken retry backoff on worker queue", "2026-10-18T10:00:00Z"},
		{"assistant", "Measured alphaPreforkToken queue depth and capped batch size at 64 retries.", "2026-10-18T10:00:05Z"},
		{"user", "Diverged branch work on gammaSiblingOnly webhook signature verification", "2026-10-18T10:10:00Z"},
	})

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, io.Discard); err != nil {
		t.Fatal(err)
	}

	out, count, _, ids, _, err := recallTextResultIn(dir, "alphaPreforkToken", "", "demo-app", 5, 0, recallMCPBudget)
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 || len(ids) != 1 {
		t.Fatalf("shared pre-fork turn kept %d sibling hits (ids=%v), want 1:\n%s", count, ids, out)
	}

	out2, count2, _, ids2, _, err := recallTextResultIn(dir, "gammaSiblingOnly", "", "demo-app", 5, 0, recallMCPBudget)
	if err != nil {
		t.Fatal(err)
	}
	if count2 != 1 || len(ids2) != 1 || !strings.Contains(ids2[0], "bb222222") {
		t.Fatalf("unique post-fork sibling turn failed: count=%d ids=%v\n%s", count2, ids2, out2)
	}
}

func TestRecallAndContextCollapseCrossHarnessMigrationCopies(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not installed")
	}
	tmp := hermeticEnv(t)
	projDir := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-work-demo-app")
	const cwd = "/work/demo-app"
	const fullTurn = "Verified deltaMigrationCanary connection pool limits with idle timeout set to 45s across workershards before rotating TLS certificates."
	const truncTurn = "Verified deltaMigrationCanary connection pool limits with idle timeout set to 45s across workershards [... truncated]"

	writeClaudeSessionJSONL(t, projDir, "orig.jsonl", "f47ac10b-58cc-4372-a567-0e02b2c3d479", cwd, []struct {
		role, text, ts string
	}{
		{"user", "Check pool timeouts on worker shards", "2026-10-18T11:00:00Z"},
		{"assistant", fullTurn, "2026-10-18T11:00:10Z"},
	})

	db := filepath.Join(tmp, "hermes.db")
	t.Setenv("DEJA_HERMES_DB", db)
	ts1 := time.Date(2026, 10, 18, 11, 0, 0, 0, time.UTC).Unix()
	ts2 := time.Date(2026, 10, 18, 11, 0, 10, 0, time.UTC).Unix()
	sql := `create table sessions (id text primary key, source text, parent_session_id text, cwd text, model_config text);
create table messages (id integer primary key autoincrement, session_id text not null, role text not null, content text,
 tool_call_id text, tool_calls text, tool_name text, timestamp real not null, token_count integer, finish_reason text);
insert into sessions values('20261031_225739_mig_cl_f47ac10b','cli',NULL,'` + cwd + `','{}');
insert into messages (session_id,role,content,timestamp) values
 ('20261031_225739_mig_cl_f47ac10b','user','Check pool timeouts on worker shards',` + strconv.FormatInt(ts1, 10) + `),
 ('20261031_225739_mig_cl_f47ac10b','assistant','` + truncTurn + `',` + strconv.FormatInt(ts2, 10) + `);`
	if out, err := exec.CommandContext(t.Context(), "sqlite3", db, sql).CombinedOutput(); err != nil {
		t.Fatalf("sqlite: %v %s", err, out)
	}

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, io.Discard); err != nil {
		t.Fatal(err)
	}

	out, count, _, ids, _, err := recallTextResultIn(dir, "deltaMigrationCanary", "", "demo-app", 5, 0, recallMCPBudget)
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 || len(ids) != 1 {
		t.Fatalf("cross-harness migration copy was not collapsed: count=%d ids=%v\n%s", count, ids, out)
	}

	ctxOut, err := callMCPTool(dir, "recall_context", json.RawMessage(`{"query":"deltaMigrationCanary"}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(ctxOut, "other session") {
		t.Fatalf("recall_context counted collapsed migration duplicate as another session:\n%s", ctxOut)
	}
}

func TestRecallKeepsDistinctSessionsWithShortIdenticalCommand(t *testing.T) {
	hermeticEnv(t)
	projDir := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), "-work-demo-app")
	const cwd = "/work/demo-app"

	writeClaudeSessionJSONL(t, projDir, "d1.jsonl", "cc111111-0000-4000-8000-000000000001", cwd, []struct {
		role, text, ts string
	}{
		{"user", "Fix billing webhook retry scheduler", "2026-10-10T09:00:00Z"},
		{"assistant", "epsilonShortCanary ok", "2026-10-10T09:01:00Z"},
	})
	writeClaudeSessionJSONL(t, projDir, "d2.jsonl", "dd222222-0000-4000-8000-000000000002", cwd, []struct {
		role, text, ts string
	}{
		{"user", "Validate incoming parser header fields", "2026-10-15T14:00:00Z"},
		{"assistant", "epsilonShortCanary ok", "2026-10-15T14:01:00Z"},
	})

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, io.Discard); err != nil {
		t.Fatal(err)
	}

	out, count, _, ids, _, err := recallTextResultIn(dir, "epsilonShortCanary", "", "demo-app", 5, 0, recallMCPBudget)
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 || len(ids) != 2 {
		t.Fatalf("distinct sessions on different days collapsed: count=%d ids=%v\n%s", count, ids, out)
	}
}

func TestBlameCollapsesDivergedSiblingAndMigratedCopyPreservesOwnWriter(t *testing.T) {
	if _, err := exec.LookPath("sqlite3"); err != nil {
		t.Skip("sqlite3 not installed")
	}
	tmp := hermeticEnv(t)
	repoDir := filepath.Join(tmp, "work", "demo-app")
	targetRel := filepath.Join("pkg", "ledger", "balance.go")
	targetFile := filepath.Join(repoDir, targetRel)
	if err := os.MkdirAll(filepath.Dir(targetFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(targetFile, []byte("package ledger\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	projDir := filepath.Join(os.Getenv("DEJA_CLAUDE_ROOT"), encodeClaudeDirForTest(repoDir))
	const sharedMsg = "pkg/ledger/balance.go caps batch size at 64 rows because of lock contention in ledger writers"
	const truncMsg = "pkg/ledger/balance.go caps batch size at 64 rows because of lock [... truncated]"

	writeClaudeSessionJSONL(t, projDir, "b_src.jsonl", "ee111111-0000-4000-8000-000000000001", repoDir, []struct {
		role, text, ts string
	}{
		{"user", "Inspect ledger lock contention in pkg/ledger/balance.go", "2026-10-18T08:00:00Z"},
		{"assistant", sharedMsg, "2026-10-18T08:00:05Z"},
	})
	writeClaudeSessionJSONL(t, projDir, "b_sib.jsonl", "ee222222-0000-4000-8000-000000000002", repoDir, []struct {
		role, text, ts string
	}{
		{"user", "Inspect ledger lock contention in pkg/ledger/balance.go", "2026-10-18T08:00:00Z"},
		{"assistant", sharedMsg, "2026-10-18T08:00:05Z"},
		{"user", "Unrelated follow-up on docs changelog", "2026-10-18T08:15:00Z"},
	})
	writeClaudeSessionJSONL(t, projDir, "b_own.jsonl", "ee333333-0000-4000-8000-000000000003", repoDir, []struct {
		role, text, ts string
	}{
		{"user", "Optimize snapshot batching in pkg/ledger/balance.go", "2026-10-19T09:00:00Z"},
		{"assistant", "pkg/ledger/balance.go switched to streaming copy for ledger snapshots", "2026-10-19T09:00:10Z"},
	})

	db := filepath.Join(tmp, "hermes_blame.db")
	t.Setenv("DEJA_HERMES_DB", db)
	ts1 := time.Date(2026, 10, 18, 8, 0, 0, 0, time.UTC).Unix()
	ts2 := time.Date(2026, 10, 18, 8, 0, 5, 0, time.UTC).Unix()
	sql := `create table sessions (id text primary key, source text, parent_session_id text, cwd text, model_config text);
create table messages (id integer primary key autoincrement, session_id text not null, role text not null, content text,
 tool_call_id text, tool_calls text, tool_name text, timestamp real not null, token_count integer, finish_reason text);
insert into sessions values('20261031_225800_mig_cl_ee111111','cli',NULL,'` + repoDir + `','{}');
insert into messages (session_id,role,content,timestamp) values
 ('20261031_225800_mig_cl_ee111111','user','Inspect ledger lock contention in pkg/ledger/balance.go',` + strconv.FormatInt(ts1, 10) + `),
 ('20261031_225800_mig_cl_ee111111','assistant','` + truncMsg + `',` + strconv.FormatInt(ts2, 10) + `);`
	if out, err := exec.CommandContext(t.Context(), "sqlite3", db, sql).CombinedOutput(); err != nil {
		t.Fatalf("sqlite: %v %s", err, out)
	}

	dir := index.DefaultDir()
	if err := index.Ensure(dir, "", true, io.Discard); err != nil {
		t.Fatal(err)
	}

	out, count, ids, _, err := blameTextResultServedIn(dir, repoDir, search.BlameOptions{Project: "demo-app"}, targetRel, 10)
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 || len(ids) != 2 {
		t.Fatalf("blame did not collapse sibling/migration duplicates cleanly: count=%d ids=%v\n%s", count, ids, out)
	}
	if strings.Contains(out, "withheld") || strings.Contains(out, "hidden") {
		t.Fatalf("collapsed blame copies must not be reported as policy-hidden:\n%s", out)
	}
}

func TestRecallKeepsDistinctSameSecondBatchMigratedSessions(t *testing.T) {
	base := time.Date(2026, 10, 31, 22, 57, 39, 0, time.UTC)
	shared := "shared migration boilerplate message long enough for implicit dedup check"
	turnTime := base.Add(time.Minute)

	s1 := model.Session{
		ID:      "20261031_225739_mig_cl_11111111",
		Harness: "codex",
		Project: "/work/app",
		Started: base,
		Messages: []model.Message{
			{Role: "user", Text: shared, Time: turnTime},
		},
	}
	s2 := model.Session{
		ID:      "20261031_225739_mig_cl_22222222",
		Harness: "codex",
		Project: "/work/app",
		Started: base,
		Messages: []model.Message{
			{Role: "user", Text: shared, Time: turnTime.Add(200 * time.Millisecond)},
			{Role: "assistant", Text: "distinct second response for the second migrated origin session", Time: turnTime.Add(time.Second)},
		},
	}

	if sameSessionLineage(s1, s2) {
		t.Fatalf("sameSessionLineage(%q, %q) = true, want false for distinct _mig_ origins", s1.ID, s2.ID)
	}
	kept := collapseRedundantAgentHits("", []search.Hit{{Session: s1}, {Session: s2}})
	if len(kept) != 2 {
		t.Fatalf("collapseRedundantAgentHits collapsed distinct same-second _mig_ sessions to %d, want 2", len(kept))
	}

	sameOriginA := model.Session{
		ID:      "20261031_225739_mig_cl_deadbeef",
		Harness: "codex",
		Project: "/work/app",
		Started: base,
		Messages: []model.Message{
			{Role: "user", Text: shared, Time: turnTime},
		},
	}
	sameOriginB := model.Session{
		ID:      "20261031_225739_mig_cl_deadbeefcafe",
		Harness: "gemini",
		Project: "/work/app",
		Started: base,
		Messages: []model.Message{
			{Role: "user", Text: shared, Time: turnTime},
			{Role: "assistant", Text: "fuller cross-harness migration copy for deadbeef", Time: turnTime.Add(time.Second)},
		},
	}
	keptSame := collapseRedundantAgentHits("", []search.Hit{{Session: sameOriginA}, {Session: sameOriginB}})
	if len(keptSame) != 1 || keptSame[0].Session.ID != sameOriginB.ID {
		t.Fatalf("same-origin _mig_ copies collapsed to %+v, want [%s]", keptSame, sameOriginB.ID)
	}
}

func TestCollapseRedundantAgentHitsLargeBatchLatency(t *testing.T) {
	base1 := time.Date(2026, 10, 31, 22, 57, 39, 0, time.UTC)
	base2 := time.Date(2026, 10, 29, 9, 7, 25, 0, time.UTC)
	hits := make([]search.Hit, 0, 600)

	makeTurn := func(k int, tag string) model.Message {
		role := "user"
		if k%2 == 1 {
			role = "assistant"
		}
		return model.Message{
			Role: role,
			Text: fmt.Sprintf("turn %02d for %s discussing connection pool retry budget and migration checkpoint state", k, tag),
			Time: base2.Add(time.Duration(k) * time.Second),
		}
	}

	for i := range 300 {
		msgs := make([]model.Message, 20)
		msgs[0] = makeTurn(0, "shared-mig-boilerplate")
		for k := 1; k < 20; k++ {
			msgs[k] = makeTurn(k, fmt.Sprintf("mig-%03d", i))
		}
		hits = append(hits, search.Hit{
			Session: model.Session{
				ID:       fmt.Sprintf("20261031_225739_mig_cl_%08x", i+1),
				Harness:  "codex",
				Project:  "/work/app",
				Started:  base1,
				Messages: msgs,
			},
		})
	}

	prefixMsgs := make([]model.Message, 10)
	for k := range 10 {
		prefixMsgs[k] = makeTurn(k, "shared-fork")
	}
	hits = append(hits, search.Hit{
		Session: model.Session{
			ID:       "fork-checkpoint",
			Harness:  "antigravity",
			Project:  "/work/app",
			Started:  base2,
			Messages: prefixMsgs,
		},
	})
	superMsgs := make([]model.Message, 20)
	copy(superMsgs, prefixMsgs)
	for k := 10; k < 20; k++ {
		superMsgs[k] = makeTurn(k, "shared-fork-head")
	}
	hits = append(hits, search.Hit{
		Session: model.Session{
			ID:       "fork-head",
			Harness:  "antigravity",
			Project:  "/work/app",
			Started:  base2,
			Messages: superMsgs,
		},
	})
	for i := 2; i < 300; i++ {
		msgs := make([]model.Message, 20)
		copy(msgs, prefixMsgs)
		for k := 10; k < 20; k++ {
			msgs[k] = makeTurn(k, fmt.Sprintf("sibling-%03d", i))
		}
		hits = append(hits, search.Hit{
			Session: model.Session{
				ID:       fmt.Sprintf("fork-sibling-%03d", i),
				Harness:  "antigravity",
				Project:  "/work/app",
				Started:  base2,
				Messages: msgs,
			},
		})
	}

	start := time.Now()
	kept := collapseRedundantAgentHits("", hits)
	elapsed := time.Since(start)
	t.Logf("collapseRedundantAgentHits on 600 multi-turn hits took %s", elapsed)
	if len(kept) != 599 {
		t.Fatalf("len(kept) = %d, want 599 (300 distinct _mig_ + 299 shared-component survivors)", len(kept))
	}
	if elapsed > time.Second {
		t.Fatalf("collapseRedundantAgentHits on 600 multi-turn hits took %s, want < 1s", elapsed)
	}
}

func TestCollapseRedundantAgentHitsTruncatedAndMultiVictimOrder(t *testing.T) {
	base := time.Date(2026, 10, 29, 9, 7, 25, 0, time.UTC)
	turn0 := model.Message{Role: "user", Text: "shared root turn discussing schema migration plan", Time: base}
	turn1 := model.Message{Role: "assistant", Text: "first partial reply detailing schema migration plan [truncated]", Time: base.Add(time.Second)}
	turn1Full := model.Message{Role: "assistant", Text: "first partial reply detailing schema migration plan and rollback steps", Time: base.Add(time.Second)}
	turnAlt := model.Message{Role: "assistant", Text: "alternative sibling branch exploring cache warmup instead", Time: base.Add(2 * time.Second)}
	turn2 := model.Message{Role: "user", Text: "second checkpoint user instruction on verifying migration state", Time: base.Add(3 * time.Second)}
	turn3 := model.Message{Role: "assistant", Text: "final verification passed after updating migration state", Time: base.Add(4 * time.Second)}

	truncOnly := search.Hit{
		Session: model.Session{
			ID:       "trunc-only",
			Harness:  "antigravity",
			Project:  "/work/app",
			Started:  base,
			Messages: []model.Message{turn1},
		},
	}
	full := search.Hit{
		Session: model.Session{
			ID:       "full-session",
			Harness:  "antigravity",
			Project:  "/work/app",
			Started:  base,
			Messages: []model.Message{turn0, turn1Full, turn3},
		},
	}
	for name, in := range map[string][]search.Hit{
		"trunc-then-full": {truncOnly, full},
		"full-then-trunc": {full, truncOnly},
	} {
		got := collapseRedundantAgentHits("", in)
		if len(got) != 1 || got[0].Session.ID != "full-session" {
			t.Fatalf("%s: kept = %+v, want [full-session]", name, got)
		}
	}

	p1 := search.Hit{
		Session: model.Session{
			ID:       "partial-1",
			Harness:  "antigravity",
			Project:  "/work/app",
			Started:  base,
			Messages: []model.Message{turn0, turn1Full},
		},
	}
	unrelated := search.Hit{
		Session: model.Session{
			ID:       "sibling-unrelated",
			Harness:  "antigravity",
			Project:  "/work/app",
			Started:  base,
			Messages: []model.Message{turn0, turnAlt},
		},
	}
	p2 := search.Hit{
		Session: model.Session{
			ID:       "partial-2",
			Harness:  "antigravity",
			Project:  "/work/app",
			Started:  base,
			Messages: []model.Message{turn0, turn2},
		},
	}
	superset := search.Hit{
		Session: model.Session{
			ID:       "superset",
			Harness:  "antigravity",
			Project:  "/work/app",
			Started:  base,
			Messages: []model.Message{turn0, turn1Full, turn2, turn3},
		},
	}
	gotOrder := collapseRedundantAgentHits("", []search.Hit{p1, unrelated, p2, superset})
	if len(gotOrder) != 2 || gotOrder[0].Session.ID != "superset" || gotOrder[1].Session.ID != "sibling-unrelated" {
		ids := make([]string, len(gotOrder))
		for i, h := range gotOrder {
			ids[i] = h.Session.ID
		}
		t.Fatalf("multi-victim slot order = %v, want [superset sibling-unrelated]", ids)
	}
}
