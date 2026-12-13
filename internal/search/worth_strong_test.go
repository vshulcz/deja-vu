package search

import (
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/model"
)

func TestRecallWorthShowingStrongVetoOnUnseenSubject(t *testing.T) {
	commonOnly := map[string]float64{
		"build": 0.5,
		"tests": 0.5,
		"plan":  0.5,
	}
	withStrong := map[string]float64{
		"keycloak": 4.5,
		"build":    0.5,
		"tests":    0.5,
		"plan":     0.5,
	}
	terms := []string{"keycloak", "build", "tests", "plan"}

	// >3 terms naming an unseen identifier + ordinary matched words, strong == 0 must veto.
	if RecallWorthShowing(terms, 3, 0, commonOnly) {
		t.Fatal("RecallWorthShowing fired on >3 terms with unseen identifier and strong=0")
	}
	if RecallWorthShowingNaming(terms, 3, 0, 1, commonOnly) {
		t.Fatal("RecallWorthShowingNaming fired on >3 terms with unseen identifier and strong=0")
	}

	// strong == 1 (rare term actually matched in session) still allows recall.
	if !RecallWorthShowing(terms, 3, 1, commonOnly) {
		t.Fatal("RecallWorthShowing rejected session with strong=1")
	}

	// Known strong corpus term in query still allows recall.
	if !RecallWorthShowingNaming(terms, 2, 0, 1, withStrong) {
		t.Fatal("RecallWorthShowingNaming rejected query with known strong corpus term")
	}

	// matched=1, strong=0 on >3 terms must veto even when a known strong term was only named, not matched.
	if RecallWorthShowing(terms, 1, 0, withStrong) {
		t.Fatal("RecallWorthShowing fired with matched=1 and strong=0 on >3 terms")
	}

	// Small store (top = 0.4 < 2.0): known identifier subject passes; soleWorkingWord-only known vetoes.
	smallTerms := []string{"investigate", "pgbouncer", "prepared", "statement", "error"}
	smallWithSubject := map[string]float64{
		"pgbouncer": 0.1,
		"prepared":  0.1,
		"statement": 0.1,
		"error":     0.1,
	}
	if !RecallWorthShowingNamingTop(smallTerms, 4, 0, 1, smallWithSubject, 0.4) {
		t.Fatal("RecallWorthShowingNamingTop rejected small store with known identifier subject")
	}
	smallWorkingTerms := []string{"investigate", "keycloak", "prepared", "statement", "error"}
	smallWorkingOnly := map[string]float64{
		"prepared":  0.1,
		"statement": 0.1,
		"error":     0.1,
	}
	if RecallWorthShowingNamingTop(smallWorkingTerms, 3, 0, 0, smallWorkingOnly, 0.4) {
		t.Fatal("RecallWorthShowingNamingTop fired on small store with soleWorkingWord-only known terms")
	}

	// Tiny store (top = 0.4 < 0.75): shared identifier with collapsed idf=0.0 still passes.
	smallWithCollapsedIDF := map[string]float64{
		"pgbouncer": 0.0,
		"prepared":  0.0,
		"statement": 0.0,
		"error":     0.2,
	}
	if !RecallWorthShowingNamingTop(smallTerms, 4, 0, 1, smallWithCollapsedIDF, 0.4) {
		t.Fatal("RecallWorthShowingNamingTop rejected tiny store with known identifier at idf=0.0")
	}

	// Large store (top = 4.5 >= 2.0): two distinct known identifiers at 2.1 pass; single 2.1 + unseen vetoes.
	multiTerms := []string{"investigate", "kafka", "rebalance", "topic"}
	multiKnown := map[string]float64{
		"kafka":     2.1,
		"rebalance": 2.1,
		"topic":     1.5,
	}
	if !RecallWorthShowingNamingTop(multiTerms, 2, 0, 2, multiKnown, 4.5) {
		t.Fatal("RecallWorthShowingNamingTop rejected large store with two known informative identifiers")
	}
	singleKnownTerms := []string{"keycloak", "topic", "build", "tests"}
	singleKnown := map[string]float64{
		"topic": 2.1,
		"build": 0.5,
		"tests": 0.5,
	}
	if RecallWorthShowingNamingTop(singleKnownTerms, 2, 0, 1, singleKnown, 4.5) {
		t.Fatal("RecallWorthShowingNamingTop fired on large store with only one informative known identifier and unseen subject")
	}

	// Duplicate strong corpus term must deduplicate in seen[t] and pass the idf >= 3.0 bar.
	dupTerms := []string{"pgbouncer", "pgbouncer", "build", "tests"}
	dupKnown := map[string]float64{
		"pgbouncer": 3.4,
		"build":     0.5,
		"tests":     0.5,
	}
	if !RecallWorthShowingNamingTop(dupTerms, 2, 0, 1, dupKnown, 4.5) {
		t.Fatal("RecallWorthShowingNamingTop rejected duplicate strong corpus term at idf >= 3.0")
	}
}

func TestAutoRecallSessionSuppressesNearCopyEchoWhenConclusionsExist(t *testing.T) {
	now := time.Now()
	asked := "check worker pool retry limit"
	terms := []string{"unmatchedterm"}

	withConclusion := model.Session{
		ID:      "sess-echo-suppressed",
		Harness: "claude",
		Project: "/repo",
		Updated: now.Add(-time.Hour),
		Messages: []model.Message{
			{Role: "user", Text: "check worker pool retry limit"},
			{Role: "assistant", Text: "decision: cap retry budget at three attempts"},
		},
	}
	gotWithConclusion := autoRecallSessionForAsked(withConclusion, now, false, terms, asked)
	if !strings.Contains(gotWithConclusion, "cap retry budget") {
		t.Fatalf("missing assistant conclusion:\n%s", gotWithConclusion)
	}
	if strings.Contains(gotWithConclusion, "check worker pool retry limit") {
		t.Fatalf("near-copy user question should stay suppressed when conclusion exists:\n%s", gotWithConclusion)
	}

	userOnly := model.Session{
		ID:      "sess-echo-fallback",
		Harness: "claude",
		Project: "/repo",
		Updated: now.Add(-time.Hour),
		Messages: []model.Message{
			{Role: "user", Text: "check worker pool retry limit"},
		},
	}
	gotUserOnly := autoRecallSessionForAsked(userOnly, now, false, terms, asked)
	if !strings.Contains(gotUserOnly, "check worker pool retry limit") {
		t.Fatalf("1-message user-only fallback dropped near-copy question:\n%s", gotUserOnly)
	}
}
