package background

import (
	"os"
	"testing"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
)

func TestMain(m *testing.M) {
	code := m.Run()
	bgtest.RemoveBuilds()
	os.Exit(code)
}
