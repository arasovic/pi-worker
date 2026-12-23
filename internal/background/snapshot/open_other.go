//go:build !darwin && !linux

package snapshot

import (
	"fmt"
	"os"
)

// openSnapshot opens path read-only and refuses a symbolic link there.
func openSnapshot(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("snapshot %s: refusing to read through a symbolic link", path)
	}
	return os.Open(path)
}
