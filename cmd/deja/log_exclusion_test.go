package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/usage"
)

func TestLogLastHidesExcludedProjectSnapshots(t *testing.T) {
	hermeticEnv(t)
	idxDir := os.Getenv("DEJA_INDEX_DIR")
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	now := time.Now().UTC()

	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-public", "pub-log.jsonl"), "pub-log", []string{
		fixtureRow("pub-log", "user", now.Add(-2*time.Hour).Format(time.RFC3339), "/work/public", "public work"),
	})
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-private", "priv-log.jsonl"), "priv-log", []string{
		fixtureRow("priv-log", "user", now.Add(-1*time.Hour).Format(time.RFC3339), "/work/private", "private work"),
	})
	if err := index.Ensure(idxDir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	usage.RecordDigestPolicySessionsFrom(idxDir, usage.KindHook, "public digest payload", "pub-log", 1, 10, "", []string{"claude:pub-log"}, []string{"work/public"})
	usage.RecordDigestPolicySessionsFrom(idxDir, usage.KindHook, "private digest payload", "priv-log", 1, 10, "", []string{"claude:priv-log"}, []string{"work/private"})

	t.Run("structured snapshot projects withhold excluded project and fall back to allowed", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "work/private")

		var out bytes.Buffer
		if err := runLogTo(&out, idxDir, []string{"--last"}); err != nil {
			t.Fatalf("runLogTo --last: %v", err)
		}
		text := out.String()
		if strings.Contains(text, "private digest payload") {
			t.Errorf("deja log --last leaked excluded project digest:\n%s", text)
		}
		if !strings.Contains(text, "public digest payload") {
			t.Errorf("deja log --last failed to fall back to allowed project digest:\n%s", text)
		}
	})

	t.Run("legacy snapshot without Projects list hides excluded project name from manifest", func(t *testing.T) {
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "work/private")

		snaps := []usage.Snapshot{
			{Time: now, Kind: usage.KindHook, Digest: "legacy recall mentioning work/private details"},
			{Time: now.Add(-time.Minute), Kind: usage.KindHook, Digest: "legacy recall mentioning work/public details"},
		}
		got := visibleLogSnapshots(idxDir, snaps)
		if len(got) != 1 || !strings.Contains(got[0].Digest, "work/public") {
			t.Errorf("visibleLogSnapshots(legacy) = %+v, want only work/public snapshot", got)
		}
	})
}
