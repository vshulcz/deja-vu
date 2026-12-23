package sources

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPiSessionFilesMatchesJSONLCaseInsensitively(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	piRoot := filepath.Join(root, "pi-sessions")
	t.Setenv("DEJA_PI_ROOT", piRoot)
	proj := filepath.Join(piRoot, "--Users-max-app--")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.jsonl", "b.JSONL", "c.JsonL", "d.json", "e.txt"} {
		if err := os.WriteFile(filepath.Join(proj, name), []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files := PiSessionFiles()
	got := make([]string, 0, len(files))
	for _, p := range files {
		got = append(got, filepath.Base(p))
	}
	slices.Sort(got)
	want := []string{"a.jsonl", "b.JSONL", "c.JsonL"}
	if !slices.Equal(got, want) {
		t.Fatalf("PiSessionFiles() = %v, want %v", got, want)
	}
}

func TestGooseJSONLFilesMatchesJSONLCaseInsensitively(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	gooseRoot := filepath.Join(root, "goose")
	t.Setenv("DEJA_GOOSE_ROOT", gooseRoot)
	dir := filepath.Join(gooseRoot, "sessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.jsonl", "b.JSONL", "c.JsonL", "d.json", "sessions.db"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	files := GooseJSONLFiles()
	got := make([]string, 0, len(files))
	for _, p := range files {
		got = append(got, filepath.Base(p))
	}
	slices.Sort(got)
	want := []string{"a.jsonl", "b.JSONL", "c.JsonL"}
	if !slices.Equal(got, want) {
		t.Fatalf("GooseJSONLFiles() = %v, want %v", got, want)
	}
}
