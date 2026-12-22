package doctor

import (
	"os"
	"testing"

	"github.com/vshulcz/deja-vu/internal/testenv"
)

// TestMain isolates doctor report tests from ambient agent stores and home paths.
func TestMain(m *testing.M) {
	os.Exit(testenv.Main(m))
}
