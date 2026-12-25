package background

import (
	"os"
	"testing"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
	"github.com/arasovic/pi-worker/internal/testutil/gitenv"
)

func TestMain(m *testing.M) {
	gitenv.UnsetRepository()
	code := m.Run()
	bgtest.RemoveBuilds()
	os.Exit(code)
}
