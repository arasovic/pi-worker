//go:build darwin || linux

package snapshot

import (
	"fmt"
	"os"
	"syscall"
)

// openSnapshot opens path read-only. It does not follow a symbolic link put
// there after the caller looked, and does not block on a named pipe.
func openSnapshot(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open snapshot %s: %w", path, err)
	}
	return f, nil
}
