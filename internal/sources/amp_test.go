package sources

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestAmpThreadFilesCaseInsensitive(t *testing.T) {
	root := t.TempDir()
	t.Setenv("DEJA_AMP_ROOT", root)

	want := []string{
		filepath.Join(root, "T-1.json"),
		filepath.Join(root, "T-2.JSON"),
		filepath.Join(root, "nested", "T-3.Json"),
	}
	ignored := []string{
		filepath.Join(root, "notes.txt"),
		filepath.Join(root, "T-4.jsonl"),
	}
	for _, p := range append(slices.Clone(want), ignored...) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got := AmpThreadFiles()
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("AmpThreadFiles() = %v, want %v", got, want)
	}
}

func TestAmpThreadsServerSideSeesUppercaseJSON(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("DEJA_AMP_ROOT", "")

	dataDir := filepath.Join(home, ".local", "share", "amp")
	threadDir := filepath.Join(dataDir, "threads")
	if err := os.MkdirAll(threadDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if !AmpThreadsServerSide() {
		t.Fatal("AmpThreadsServerSide() = false for empty amp data dir, want true")
	}
	if err := os.WriteFile(filepath.Join(threadDir, "T-1.JSON"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if AmpThreadsServerSide() {
		t.Fatal("AmpThreadsServerSide() = true with T-1.JSON present, want false")
	}
}
