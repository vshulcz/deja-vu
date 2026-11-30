package digest

import (
	"os"
	"testing"

	"github.com/vshulcz/deja-vu/internal/testenv"
)

// TestMain gives the package a home of its own before any test runs.
// ProjectNameCandidates reads the project alias file under the config home, so
// a contributor's own ~/.config/deja/projects could rename the temp directories
// these tests stand in.
func TestMain(m *testing.M) {
	os.Exit(testenv.Main(m))
}
