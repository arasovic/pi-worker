//go:build darwin || linux

package admission

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/arasovic/pi-worker/internal/durable"
)

// lockState takes the exclusive lock of the state directory root and returns its
// unlock function, which may be called more than once. It creates root for the
// owner only.
func lockState(root string) (func(), error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("lock state: create root %s: %w", root, err)
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return nil, fmt.Errorf("lock state: set root permissions: %w", err)
	}
	unlock, err := durable.Lock(filepath.Join(root, "queue.lock"))
	if err != nil {
		return nil, fmt.Errorf("lock state: %w", err)
	}
	return unlock, nil
}
