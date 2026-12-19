package team

import (
	"os"
	"testing"

	"github.com/vshulcz/deja-vu/internal/testenv"
)

func TestMain(m *testing.M) {
	os.Exit(testenv.Main(m))
}
