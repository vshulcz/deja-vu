package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
)

func TestUntouchedGiveUpTurnsFiltersToEditScope(t *testing.T) {
	tmp := hermeticEnv(t)
	t.Setenv("DEJA_INDEX_DIR", filepath.Join(tmp, "index.db"))
	root := os.Getenv("DEJA_CLAUDE_ROOT")

	ledger := filepath.Join(tmp, "work", "ledger")
	other := filepath.Join(tmp, "work", "other")
	for _, dir := range []string{ledger, other} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	reverted := "We reverted optimistic batching because concurrent writers deadlocked under burst load."
	// Neither session edits a file, so both stay untouched and reach the
	// scoped filter before GiveUpRecordsForKeys.
	writeClaudeFixture(t, filepath.Join(root, "ledger", "s1.jsonl"), "s1", []string{
		fmt.Sprintf(`{"type":"user","sessionId":"s1","cwd":%q,"timestamp":"2026-03-02T10:00:00Z","message":{"role":"user","content":"try optimistic batching"}}`, ledger),
		fmt.Sprintf(`{"type":"assistant","sessionId":"s1","cwd":%q,"timestamp":"2026-03-02T10:02:00Z","message":{"role":"assistant","content":%q}}`, ledger, reverted),
	})
	writeClaudeFixture(t, filepath.Join(root, "other", "s2.jsonl"), "s2", []string{
		fmt.Sprintf(`{"type":"user","sessionId":"s2","cwd":%q,"timestamp":"2026-03-02T11:00:00Z","message":{"role":"user","content":"try optimistic batching"}}`, other),
		fmt.Sprintf(`{"type":"assistant","sessionId":"s2","cwd":%q,"timestamp":"2026-03-02T11:02:00Z","message":{"role":"assistant","content":%q}}`, other, reverted),
	})
	if _, err := captureRun(t, "index"); err != nil {
		t.Fatal(err)
	}
	dir := index.DefaultDir()
	if metas := untouchedGaveUpMetas(dir); len(metas) != 2 {
		t.Fatalf("expected 2 untouched gave-up sessions in the store, got %d: %+v", len(metas), metas)
	}

	scoped := untouchedGiveUpTurns(dir, filepath.Join(ledger, "outbox_relay.go"), []string{"work/ledger", "ledger"}, policy.Load())
	if len(scoped) != 1 {
		t.Fatalf("expected 1 scoped gave-up entry, got %d: %+v", len(scoped), scoped)
	}
	if scoped[0].meta.Project == "work/other" {
		t.Fatalf("scoped entries include another project's session: %+v", scoped[0].meta)
	}
	if len(scoped[0].candidates) == 0 {
		t.Fatalf("expected reversal candidates for the in-scope session, got %+v", scoped[0])
	}

	// Asking about the other project returns only its session.
	scopedOther := untouchedGiveUpTurns(dir, filepath.Join(other, "outbox_relay.go"), []string{"work/other", "other"}, policy.Load())
	if len(scopedOther) != 1 || scopedOther[0].meta.Project == scoped[0].meta.Project {
		t.Fatalf("expected the other project's single gave-up entry, got %+v", scopedOther)
	}
}
