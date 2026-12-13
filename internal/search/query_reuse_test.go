package search

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
	"github.com/vshulcz/deja-vu/internal/usage"
)

func wordCount(s string) int {
	return len(strings.Fields(s))
}

func TestRunAndPoolKeepMultiTopicMarathonLiftScopedToQuery(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "index.db")
	now := time.Now().UTC()

	marathonMsgs := []model.Message{
		{Role: "assistant", Text: "jwt refresh token rotation uses single-use family tracking", Time: now},
		{Role: "assistant", Text: "pgbouncer transaction pool timeout requires resetting prepared statements", Time: now.Add(time.Second)},
		{Role: "assistant", Text: "formatting notes and release changelog cleanup checklist across docs", Time: now.Add(2 * time.Second)},
	}
	jwtFocusedMsgs := []model.Message{
		{Role: "assistant", Text: "jwt refresh token rotation handles concurrent browser tabs safely", Time: now},
		{Role: "assistant", Text: "session cookie expiry notes and staging smoke test verification", Time: now.Add(time.Second)},
	}
	pgFocusedMsgs := []model.Message{
		{Role: "assistant", Text: "pgbouncer transaction pool timeout resolves cleanly with pool size tuning", Time: now},
		{Role: "assistant", Text: "worker concurrency notes and health probe readiness check timing", Time: now.Add(time.Second)},
	}

	jwtWords := 0
	for _, m := range jwtFocusedMsgs {
		jwtWords += wordCount(m.Text)
	}
	pgWords := 0
	for _, m := range pgFocusedMsgs {
		pgWords += wordCount(m.Text)
	}
	marathonWords := 0
	for _, m := range marathonMsgs {
		marathonWords += wordCount(m.Text)
	}
	marathon := model.Session{
		Harness: "claude", ID: "s-marathon", Project: "app", Updated: now,
		Held: len(marathonMsgs), Words: marathonWords, Messages: marathonMsgs,
	}
	jwtFocused := model.Session{
		Harness: "claude", ID: "s-jwt-focused", Project: "app", Updated: now,
		Held: len(jwtFocusedMsgs), Words: jwtWords, Messages: jwtFocusedMsgs,
	}
	pgFocused := model.Session{
		Harness: "claude", ID: "s-pg-focused", Project: "app", Updated: now,
		Held: len(pgFocusedMsgs), Words: pgWords, Messages: pgFocusedMsgs,
	}
	allSessions := []model.Session{marathon, jwtFocused, pgFocused}

	// Verify baseline without reuse: focused shorter sessions lead on each topic.
	jwtQ := "jwt refresh token rotation"
	pgQ := "pgbouncer transaction pool timeout"
	baseJWT, err := Run(allSessions, Options{Query: jwtQ})
	if err != nil {
		t.Fatal(err)
	}
	if len(baseJWT) != 2 || baseJWT[0].Session.ID != "s-jwt-focused" {
		t.Fatalf("baseline JWT ranking = %v, want s-jwt-focused first", hitIDs(baseJWT))
	}
	basePG, err := Run(allSessions, Options{Query: pgQ})
	if err != nil {
		t.Fatal(err)
	}
	if len(basePG) != 2 || basePG[0].Session.ID != "s-pg-focused" {
		t.Fatalf("baseline PG ranking = %v, want s-pg-focused first", hitIDs(basePG))
	}

	// Record recalls of s-marathon specifically on the JWT topic, from eight
	// agent sessions: global WornSessions counts each receiving session once.
	for i := range 8 {
		usage.RecordServedQueryFromInto(dir, usage.KindRecall, jwtQ, "digest-jwt", fmt.Sprintf("agent-%d", i+1), 1, 1000, []string{"s-marathon"}, []string{"app"}, "local-only")
	}

	// Control check: global WornSessions would wrongly lift s-marathon on PG too.
	globalPG, err := Run(allSessions, Options{Query: pgQ, RecallWorn: usage.WornSessions(dir)})
	if err != nil {
		t.Fatal(err)
	}
	if globalPG[0].Session.ID != "s-marathon" {
		t.Fatalf("expected global WornSessions control to lift s-marathon over s-pg-focused, got %v", hitIDs(globalPG))
	}

	// With query-scoped reuse, Run lifts s-marathon on JWT and leaves PG focused first.
	scopedJWT, err := Run(allSessions, Options{Query: jwtQ, RecallWorn: usage.WornSessionsForQuery(dir, jwtQ)})
	if err != nil {
		t.Fatal(err)
	}
	if scopedJWT[0].Session.ID != "s-marathon" || scopedJWT[0].Reused != 8 {
		t.Fatalf("scoped JWT Run = %v (reused=%d), want s-marathon first with Reused=8", hitIDs(scopedJWT), scopedJWT[0].Reused)
	}

	scopedPG, err := Run(allSessions, Options{Query: pgQ, RecallWorn: usage.WornSessionsForQuery(dir, pgQ)})
	if err != nil {
		t.Fatal(err)
	}
	if scopedPG[0].Session.ID != "s-pg-focused" {
		t.Fatalf("scoped PG Run = %v, want s-pg-focused first (s-marathon reused=%d)", hitIDs(scopedPG), scopedPG[1].Reused)
	}

	// Pool selection must agree with Run on both queries.
	jwtCands := []PoolCandidate{
		{Session: marathon, Records: 1},
		{Session: jwtFocused, Records: 1},
	}
	keepJWT, _ := Pool(jwtCands, Options{Query: jwtQ, RecallWorn: usage.WornSessionsForQuery(dir, jwtQ)}, 1, 0.05)
	if len(keepJWT) != 2 || !keepJWT[0] || keepJWT[1] {
		t.Fatalf("scoped JWT Pool keep = %v, want [true false] (s-marathon selected)", keepJWT)
	}

	pgCands := []PoolCandidate{
		{Session: marathon, Records: 1},
		{Session: pgFocused, Records: 1},
	}
	keepPG, _ := Pool(pgCands, Options{Query: pgQ, RecallWorn: usage.WornSessionsForQuery(dir, pgQ)}, 1, 0.05)
	if len(keepPG) != 2 || keepPG[0] || !keepPG[1] {
		t.Fatalf("scoped PG Pool keep = %v, want [false true] (s-pg-focused selected)", keepPG)
	}
}

func hitIDs(hits []Hit) []string {
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.Session.ID
	}
	return out
}
