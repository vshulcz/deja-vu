package sources

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestCodexRolloutNamesIgnoreExtensionCase(t *testing.T) {
	for _, tc := range []struct {
		name       string
		wanted     bool
		compressed bool
		id         string
	}{
		{"rollout-a.jsonl", true, false, "a"},
		{"rollout-a.JSONL", true, false, "a"},
		{"rollout-a.jsonl.zst", true, true, "a"},
		{"rollout-a.JSONL.ZST", true, true, "a"},
		{"rollout-a.json", false, false, "a.json"},
		{"a.JSONL", false, false, "a"},
	} {
		if got := codexRolloutWanted(tc.name); got != tc.wanted {
			t.Errorf("codexRolloutWanted(%q) = %v, want %v", tc.name, got, tc.wanted)
		}
		if got := codexCompressed(tc.name); got != tc.compressed {
			t.Errorf("codexCompressed(%q) = %v, want %v", tc.name, got, tc.compressed)
		}
		if got := codexSessionID(tc.name); got != tc.id {
			t.Errorf("codexSessionID(%q) = %q, want %q", tc.name, got, tc.id)
		}
	}
}

// Codex can hold the plain and the compressed name of one session at once. Both
// are listed, and they still count as one session, with the plain file kept.
func TestCodexFilesListsUppercaseRollouts(t *testing.T) {
	root := filepath.Join(hermeticEnv(t), "codex")
	t.Setenv("DEJA_CODEX_ROOT", root)
	t.Setenv("DEJA_XCODE_CODEX_ROOT", "")
	dir := filepath.Join(root, "sessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(dir, "rollout-a.JSONL")
	packed := filepath.Join(dir, "rollout-a.JSONL.ZST")
	for _, path := range []string{plain, packed} {
		if err := os.WriteFile(path, []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files := CodexFiles()
	if want := []string{plain, packed}; !slices.Equal(files, want) {
		t.Fatalf("CodexFiles() = %v, want %v", files, want)
	}
	if got := codexOnePerSession(files); !slices.Equal(got, []string{plain}) {
		t.Fatalf("codexOnePerSession() = %v, want [%s]", got, plain)
	}
}
