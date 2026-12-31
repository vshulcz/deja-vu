package sources

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestKimiSidecarFilesCaseInsensitive(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("USERPROFILE", filepath.Join(root, "home"))
	t.Setenv("KIMI_CODE_HOME", "")
	kimiRoot := filepath.Join(root, "kimi")
	t.Setenv("DEJA_KIMI_ROOT", kimiRoot)

	session := filepath.Join(kimiRoot, "sessions", "wd_proj", "session_1")
	sidecars := []string{
		filepath.Join(session, "STATE.JSON"),
		filepath.Join(session, "Upcoming-Goals.JSON"),
		filepath.Join(session, "tasks", "TASK-1.JSON"),
		filepath.Join(session, "agents", "sub-1", "tasks", "task-2.Json"),
	}
	ignored := []string{
		filepath.Join(session, "tasks", "note.txt"),
		filepath.Join(session, "agents", "main", "wire.jsonl"),
		filepath.Join(session, "other.json"),
	}
	for _, p := range append(slices.Clone(sidecars), ignored...) {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got := KimiSidecarFiles()
	slices.Sort(got)
	want := slices.Clone(sidecars)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("KimiSidecarFiles() = %v, want %v", got, want)
	}
}

func TestKimiSubagentFileCaseInsensitive(t *testing.T) {
	cases := []struct {
		name string
		path string
		want bool
	}{
		{name: "lower", path: filepath.Join("s", "agents", "sub-1", "wire.jsonl"), want: true},
		{name: "upper", path: filepath.Join("s", "agents", "sub-1", "WIRE.JSONL"), want: true},
		{name: "mixed", path: filepath.Join("s", "agents", "sub-1", "Wire.Jsonl"), want: true},
		{name: "main_upper", path: filepath.Join("s", "agents", "main", "WIRE.JSONL"), want: false},
		{name: "wrong_parent", path: filepath.Join("s", "other", "sub-1", "WIRE.JSONL"), want: false},
		{name: "wrong_name", path: filepath.Join("s", "agents", "sub-1", "notes.jsonl"), want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := KimiSubagentFile(tc.path); got != tc.want {
				t.Fatalf("KimiSubagentFile(%q) = %v, want %v", tc.path, got, tc.want)
			}
		})
	}
}
