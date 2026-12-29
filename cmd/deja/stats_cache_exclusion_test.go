package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
)

func TestLoadStatsCachedHidesExcludedProjects(t *testing.T) {
	hermeticEnv(t)
	idxDir := os.Getenv("DEJA_INDEX_DIR")
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	now := time.Now().UTC().Format(time.RFC3339)

	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-public", "pub-stat.jsonl"), "pub-stat", []string{
		fixtureRow("pub-stat", "user", now, "/work/public", "public stats session"),
		fixtureToolUse("pub-stat", now, "/work/public", "pub-edit", "echo ok"),
		fixtureToolResult("pub-stat", now, "/work/public", "pub-edit", "ok", false),
	})
	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-private", "priv-stat.jsonl"), "priv-stat", []string{
		fixtureRow("priv-stat", "user", now, "/work/private", "private stats session"),
		fixtureToolUse("priv-stat", now, "/work/private", "priv-edit", "echo private"),
		fixtureToolResult("priv-stat", now, "/work/private", "priv-edit", "private", false),
	})
	if err := index.Ensure(idxDir, "", true, nil); err != nil {
		t.Fatal(err)
	}

	// Warm the stats cache while nothing is excluded.
	t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
	warm, _, err := loadStatsCached(idxDir)
	if err != nil {
		t.Fatalf("warm loadStatsCached: %v", err)
	}
	if len(warm) != 2 {
		t.Fatalf("precondition: expected 2 cached summaries, got %d", len(warm))
	}

	// Dynamically exclude work/private: cached summary must not leak it.
	t.Setenv("DEJA_EXCLUDE_PROJECTS", "work/private")
	filtered, _, err := loadStatsCached(idxDir)
	if err != nil {
		t.Fatalf("filtered loadStatsCached: %v", err)
	}
	if len(filtered) != 1 || filtered[0].ID != "pub-stat" {
		t.Fatalf("loadStatsCached leaked excluded project: got %+v, want only pub-stat", filtered)
	}
}
