package index

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestPrefixHarnessesAllowedFiltersIgnoredExcludedAndDisallowed(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	m := Manifest{
		Version: version,
		Sessions: map[string]SessionMeta{
			"claude:shared-id": {
				ID:      "shared-id",
				Harness: "claude",
				Project: "work/public",
				Path:    filepath.Join(dir, "public", "shared-id.jsonl"),
				Updated: now,
			},
			"codex:shared-id": {
				ID:      "shared-id",
				Harness: "codex",
				Project: "work/private",
				Path:    filepath.Join(dir, "private", "shared-id.jsonl"),
				Updated: now,
			},
		},
	}
	if err := writeManifest(dir, m); err != nil {
		t.Fatal(err)
	}

	t.Run("policy ignore hides ignored harness from PrefixHarnesses", func(t *testing.T) {
		polPath := filepath.Join(t.TempDir(), "policy.json")
		if err := os.WriteFile(polPath, []byte(`{"ignore":["*work/private*"]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("DEJA_POLICY_FILE", polPath)
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "")

		got := PrefixHarnesses(dir, "shared-id")
		if !slices.Equal(got, []string{"claude"}) {
			t.Errorf("PrefixHarnesses(ignore) = %v, want [claude]", got)
		}
	})

	t.Run("DEJA_EXCLUDE_PROJECTS hides excluded harness from PrefixHarnesses", func(t *testing.T) {
		t.Setenv("DEJA_POLICY_FILE", filepath.Join(t.TempDir(), "empty.json"))
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "work/private")

		got := PrefixHarnesses(dir, "shared-id")
		if !slices.Equal(got, []string{"claude"}) {
			t.Errorf("PrefixHarnesses(exclude) = %v, want [claude]", got)
		}
	})

	t.Run("allow predicate hides disallowed projects in PrefixHarnessesAllowed", func(t *testing.T) {
		t.Setenv("DEJA_POLICY_FILE", filepath.Join(t.TempDir(), "empty.json"))
		t.Setenv("DEJA_EXCLUDE_PROJECTS", "")

		got := PrefixHarnessesAllowed(dir, "shared-id", func(project string) bool {
			return project == "work/public"
		})
		if !slices.Equal(got, []string{"claude"}) {
			t.Errorf("PrefixHarnessesAllowed = %v, want [claude]", got)
		}
	})
}
