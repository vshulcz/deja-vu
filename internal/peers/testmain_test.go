package peers

import (
	"os"
	"testing"

	"github.com/vshulcz/deja-vu/internal/testenv"
)

// TestMain isolates peers tests from ambient agent stores and home paths.
func TestMain(m *testing.M) {
	os.Exit(testenv.Main(m))
}
