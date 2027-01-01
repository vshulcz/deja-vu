package index

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/team"
)

func TestQueryAndLookupTeamCardsDoNotBlockOnIndexLock(t *testing.T) {
	idxDir, teamsDir := setupTeamIndexEnv(t)
	entry := setupLocalTeamCheckout(t, teamsDir, "acme", "Acme", nil, true)
	pKey := "git.example.internal/acme/api"

	ev1 := makeSignedTeamEvent(t, entry.ID, pKey, "alice-111111", "2026-10-01T10:00:00Z",
		team.KindDecision, "db/pool", "Pool max conns is 25", "## Decision\nSet max pool conns to 25.", team.StatusVerified, nil, nil)
	if _, err := team.AppendEvent(context.Background(), &entry, ev1, team.WriteOptions{Direct: true}); err != nil {
		t.Fatalf("append ev1: %v", err)
	}
	if err := EnsureTeamIndex(idxDir, true); err != nil {
		t.Fatalf("initial EnsureTeamIndex: %v", err)
	}

	ev2 := makeSignedTeamEvent(t, entry.ID, pKey, "alice-111111", "2026-10-02T10:00:00Z",
		team.KindGotcha, "lock/nonblock", "Non-blocking team read sentinel", "## Gotcha\nReads must not wait for index.db.lock.", team.StatusVerified, nil, nil)
	if _, err := team.AppendEvent(context.Background(), &entry, ev2, team.WriteOptions{Direct: true}); err != nil {
		t.Fatalf("append ev2: %v", err)
	}

	unlock, err := lockDir(idxDir)
	if err != nil {
		t.Fatalf("lockDir: %v", err)
	}
	defer unlock()
	if unlockCheck, ok, err := tryLockDir(idxDir); err != nil || ok {
		if unlockCheck != nil {
			unlockCheck()
		}
		t.Fatalf("expected index.db.lock to be held; ok=%v err=%v", ok, err)
	}

	done := make(chan error, 1)
	go func() {
		start := time.Now()
		if nErr := EnsureTeamIndexNoWait(idxDir, true); nErr != nil {
			done <- nErr
			return
		}
		res, qErr := QueryTeamCards(context.Background(), idxDir, TeamQueryOptions{
			Query:             "sentinel",
			IncludeUnverified: true,
		})
		if qErr != nil {
			done <- qErr
			return
		}
		if len(res.Hits) == 0 || !strings.Contains(res.Hits[0].Summary, "sentinel") {
			done <- context.DeadlineExceeded
			return
		}
		card, lErr := LookupTeamCard(context.Background(), idxDir, ev2.ID[:8], "", "")
		if lErr != nil {
			done <- lErr
			return
		}
		if card == nil || card.ID != ev2.ID {
			done <- context.DeadlineExceeded
			return
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Errorf("EnsureTeamIndexNoWait + QueryTeamCards + LookupTeamCard took %v while lock held, want < 500ms", elapsed)
		}
		done <- nil
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("non-blocking team reads failed: %v", err)
		}
	case <-time.After(1 * time.Second):
		unlock()
		if drainErr := <-done; drainErr != nil {
			t.Errorf("non-blocking team reads failed after unlock: %v", drainErr)
		}
		t.Fatal("EnsureTeamIndexNoWait, QueryTeamCards, or LookupTeamCard blocked on index.db.lock for >1s")
	}
}
