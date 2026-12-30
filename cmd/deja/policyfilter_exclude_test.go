package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vshulcz/deja-vu/internal/index"
	"github.com/vshulcz/deja-vu/internal/policy"
)

func TestMetaVisibleHonorsExcludedProjects(t *testing.T) {
	hermeticEnv(t)
	pol := policy.Policy{}

	secretMeta := index.SessionMeta{ID: "s-priv", Harness: "claude", Project: "work/private", Path: "/work/private/s-priv.jsonl"}
	publicMeta := index.SessionMeta{ID: "s-pub", Harness: "claude", Project: "work/public", Path: "/work/public/s-pub.jsonl"}

	t.Setenv("DEJA_EXCLUDE_PROJECTS", "work/private")
	if metaVisible(pol, policy.ActivationSearch, secretMeta) {
		t.Error("metaVisible allowed project excluded by DEJA_EXCLUDE_PROJECTS")
	}
	if !metaVisible(pol, policy.ActivationSearch, publicMeta) {
		t.Error("metaVisible rejected non-excluded project")
	}
	if metaVisibleAllow(pol, nil, secretMeta) {
		t.Error("metaVisibleAllow(nil) allowed project excluded by DEJA_EXCLUDE_PROJECTS")
	}
	if metaVisibleAllow(pol, func(string) bool { return true }, secretMeta) {
		t.Error("metaVisibleAllow(allow=true) allowed project excluded by DEJA_EXCLUDE_PROJECTS")
	}
	if !metaVisibleAllow(pol, func(string) bool { return true }, publicMeta) {
		t.Error("metaVisibleAllow rejected non-excluded project")
	}

	// Wildcard exclusion pattern via DEJA_EXCLUDE_PROJECTS.
	t.Setenv("DEJA_EXCLUDE_PROJECTS", "work/priv*")
	if metaVisible(pol, policy.ActivationSearch, secretMeta) {
		t.Error("metaVisible allowed project matching wildcard DEJA_EXCLUDE_PROJECTS")
	}
	if metaVisibleAllow(pol, nil, secretMeta) {
		t.Error("metaVisibleAllow allowed project matching wildcard DEJA_EXCLUDE_PROJECTS")
	}
}

func TestFindRestoreSpansHonorsExcludedProjects(t *testing.T) {
	hermeticEnv(t)
	idxDir := os.Getenv("DEJA_INDEX_DIR")
	claudeRoot := os.Getenv("DEJA_CLAUDE_ROOT")
	ts := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)

	writeClaudeFixture(t, filepath.Join(claudeRoot, "-work-private", "rest-priv.jsonl"), "rest-priv", []string{
		fixtureRow("rest-priv", "user", ts, "/work/private", "edit private file"),
		fixtureRow("rest-priv", "assistant", ts, "/work/private", []any{map[string]any{
			"type": "tool_use",
			"id":   "ed-1",
			"name": "Edit",
			"input": map[string]any{
				"file_path":  "/work/private/internal/vault.go",
				"old_string": "const vaultMarker = \"old\"",
				"new_string": "const vaultMarker = \"new\"",
			},
		}}),
	})
	if err := index.Ensure(idxDir, "", false, nil); err != nil {
		t.Fatal(err)
	}

	t.Setenv("DEJA_EXCLUDE_PROJECTS", "")
	spans, err := findRestoreSpans(idxDir, "vault.go")
	if err != nil {
		t.Fatal(err)
	}
	if len(spans) != 1 {
		t.Fatalf("precondition: expected 1 restore span, got %d", len(spans))
	}

	t.Setenv("DEJA_EXCLUDE_PROJECTS", "work/private")
	spans, err = findRestoreSpans(idxDir, "vault.go")
	if err != nil {
		t.Fatal(err)
	}
	if len(spans) != 0 {
		t.Errorf("findRestoreSpans leaked excluded project edit span: %+v", spans)
	}
}
