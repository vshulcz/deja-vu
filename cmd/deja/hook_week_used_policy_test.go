package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/usage"
)

func TestWeekUsedHonorsExcludedProjectsAndClientScope(t *testing.T) {
	t.Run("credited sessions", func(t *testing.T) {
		hermeticEnv(t)
		idxDir := os.Getenv("DEJA_INDEX_DIR")
		claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
		now := time.Now().UTC()
		oldTS := now.Add(-48 * time.Hour).Format(time.RFC3339)
		recentTS := now.Add(-1 * time.Hour).Format(time.RFC3339)

		writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-public", "pubtarget1.jsonl"), "pubtarget1", []string{
			fixtureRow("pubtarget1", "user", oldTS, "/work/public", "public prior work"),
			fixtureRow("pubtarget1", "assistant", oldTS, "/work/public", "public answer"),
		})
		writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-private", "privtarget1.jsonl"), "privtarget1", []string{
			fixtureRow("privtarget1", "user", oldTS, "/work/private", "private prior work"),
			fixtureRow("privtarget1", "assistant", oldTS, "/work/private", "private answer"),
		})
		writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-public", "pubspeaker1.jsonl"), "pubspeaker1", []string{
			fixtureRow("pubspeaker1", "user", recentTS, "/work/public", "follow up"),
			fixtureRow("pubspeaker1", "assistant", recentTS, "/work/public", "déjà vu: recalled (deja:privtarget1)"),
		})
		writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-private", "privspeaker1.jsonl"), "privspeaker1", []string{
			fixtureRow("privspeaker1", "user", recentTS, "/work/private", "private follow up"),
			fixtureRow("privspeaker1", "assistant", recentTS, "/work/private", "déjà vu: recalled (deja:pubtarget1)"),
		})
		if err := index.Ensure(idxDir, "", false, nil); err != nil {
			t.Fatal(err)
		}

		ids := func(got []weekUsedSession) map[string]bool {
			m := map[string]bool{}
			for _, u := range got {
				m[u.meta.ID] = true
			}
			return m
		}

		t.Run("precondition allowed", func(t *testing.T) {
			t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
			t.Setenv("DEJA_CLIENT", "")
			p := filepath.Join(t.TempDir(), "policy.json")
			if err := os.WriteFile(p, []byte(`{}`), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("DEJA_POLICY_FILE", p)
			got, credited := weekUsed(idxDir, now)
			if !credited {
				t.Fatalf("precondition: expected credited=true, got %+v", got)
			}
			seen := ids(got)
			if !seen["privtarget1"] || !seen["pubtarget1"] {
				t.Fatalf("precondition: expected both targets, got %v", seen)
			}
		})

		t.Run("DEJA_EXCLUDE_PROJECTS hides excluded target and excluded speaker", func(t *testing.T) {
			t.Setenv("DEJA_EXCLUDE_PROJECTS", "work/private")
			t.Setenv("DEJA_CLIENT", "")
			p := filepath.Join(t.TempDir(), "policy.json")
			if err := os.WriteFile(p, []byte(`{}`), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("DEJA_POLICY_FILE", p)
			got, _ := weekUsed(idxDir, now)
			if len(got) != 0 {
				t.Errorf("weekUsed leaked excluded target or excluded speaker credit: %v", ids(got))
			}
		})

		t.Run("client project scope hides out-of-scope speaker credit", func(t *testing.T) {
			t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
			t.Setenv("DEJA_CLIENT", "pub-bot")
			p := filepath.Join(t.TempDir(), "policy.json")
			if err := os.WriteFile(p, []byte(`{"clients":{"pub-bot":{"read":true,"write":false,"projects":["work/public"]}}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Setenv("DEJA_POLICY_FILE", p)
			got, _ := weekUsed(idxDir, now)
			if len(got) != 0 {
				t.Errorf("weekUsed leaked out-of-scope client speaker credit: %v", ids(got))
			}
		})
	})

	t.Run("worn fallback honors DEJA_EXCLUDE_PROJECTS", func(t *testing.T) {
		hermeticEnv(t)
		idxDir := os.Getenv("DEJA_INDEX_DIR")
		claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
		now := time.Now().UTC()
		oldTS := now.Add(-48 * time.Hour).Format(time.RFC3339)

		writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-private", "privworn1.jsonl"), "privworn1", []string{
			fixtureRow("privworn1", "user", oldTS, "/work/private", "private worn session"),
			fixtureRow("privworn1", "assistant", oldTS, "/work/private", "private worn reply"),
		})
		if err := index.Ensure(idxDir, "", false, nil); err != nil {
			t.Fatal(err)
		}
		for range reusedMinTimes {
			usage.RecordServedSessions(idxDir, usage.KindRecall, 100, 1, false, 100, []string{"privworn1"})
		}

		t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
		t.Setenv("DEJA_CLIENT", "")
		p := filepath.Join(t.TempDir(), "policy.json")
		if err := os.WriteFile(p, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEJA_POLICY_FILE", p)
		got, credited := weekUsed(idxDir, now)
		if credited || len(got) != 1 || got[0].meta.ID != "privworn1" {
			t.Fatalf("precondition: expected worn fallback with privworn1, got credited=%v %+v", credited, got)
		}

		t.Setenv("DEJA_EXCLUDE_PROJECTS", "work/private")
		got, _ = weekUsed(idxDir, now)
		if len(got) != 0 {
			t.Errorf("weekUsed worn fallback leaked excluded session: %+v", got)
		}
	})
}
