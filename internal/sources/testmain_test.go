package sources

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vshulcz/deja-vu/internal/testenv"
)

// TestMain gives the package a home of its own before any test runs.
func TestMain(m *testing.M) {
	os.Exit(testenv.Main(m))
}

// TestPackageNotesStayUnderTheTempDir verifies a note saved by a test that moves nothing lands under the package's home.
func TestPackageNotesStayUnderTheTempDir(t *testing.T) {
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	notes, err := filepath.EvalSymlinks(filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(NotesFile())))))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(notes, tmp) {
		t.Errorf("NotesFile = %s, want it under %s whatever the shell exports", NotesFile(), tmp)
	}
}
