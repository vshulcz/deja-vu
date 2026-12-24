//go:build !windows

package sources

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestSourcesSkipFIFONonRegularFiles(t *testing.T) {
	wsRoot := t.TempDir()
	wsDir := filepath.Join(wsRoot, "cascade")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wsFIFO := filepath.Join(wsDir, "fifo.pb")
	if err := syscall.Mkfifo(wsFIFO, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_WINDSURF_ROOT", wsRoot)

	if got := WindsurfSessionFiles(); len(got) != 0 {
		t.Fatalf("WindsurfSessionFiles = %v, want empty", got)
	}
	if n := WindsurfAuthFailures(); n != 0 {
		t.Fatalf("WindsurfAuthFailures = %d, want 0", n)
	}

	jbRoot := t.TempDir()
	jbDir := filepath.Join(jbRoot, "IdeaIC2026.1", "workspace")
	if err := os.MkdirAll(jbDir, 0o755); err != nil {
		t.Fatal(err)
	}
	jbFIFO := filepath.Join(jbDir, "fifo.xml")
	if err := syscall.Mkfifo(jbFIFO, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_JETBRAINS_ROOT", jbRoot)

	if got := JetBrainsSessionFiles(); len(got) != 0 {
		t.Fatalf("JetBrainsSessionFiles = %v, want empty", got)
	}

	notesFIFO := filepath.Join(t.TempDir(), "notes.jsonl")
	if err := syscall.Mkfifo(notesFIFO, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEJA_NOTES_FILE", notesFIFO)

	if got := NotesFiles(); len(got) != 0 {
		t.Fatalf("NotesFiles = %v, want empty", got)
	}
	if _, err := ParseNotesFileFromOffset(notesFIFO, 0); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ParseNotesFileFromOffset(FIFO) err = %v, want non-ErrNotExist error", err)
	}

	missing := filepath.Join(t.TempDir(), "absent.jsonl")
	if _, err := ParseNotesFileFromOffset(missing, 0); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("ParseNotesFileFromOffset(missing) err = %v, want fs.ErrNotExist", err)
	}
}
