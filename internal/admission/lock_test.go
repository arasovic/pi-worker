//go:build darwin || linux

package admission

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLockedStateDirectoryIsForTheOwnerOnly(t *testing.T) {
	for name, existing := range map[string]bool{"new directory": false, "existing wider mode": true} {
		root := filepath.Join(t.TempDir(), "missing", "root")
		if existing {
			if err := os.MkdirAll(root, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		unlock, err := lockState(root)
		if err != nil {
			t.Fatalf("%s: lockState: %v", name, err)
		}
		unlock()
		assertMode(t, root, 0o700)
	}
}
