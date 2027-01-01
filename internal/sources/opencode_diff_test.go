package sources

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestOpencodeDiffFilesAcceptsUppercaseJSON(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DEJA_OPENCODE_DIFFS", dir)

	for _, name := range []string{"ses_abc.json", "ses_def.JSON", "ses_ghi.txt", "other.JSON", "other.json"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("[]"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "ses_dir.json"), 0o700); err != nil {
		t.Fatal(err)
	}

	got := OpencodeDiffFiles()
	want := []string{filepath.Join(dir, "ses_abc.json"), filepath.Join(dir, "ses_def.JSON")}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("OpencodeDiffFiles() = %v, want %v", got, want)
	}
}
