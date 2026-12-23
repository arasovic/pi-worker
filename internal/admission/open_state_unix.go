//go:build darwin || linux

package admission

import (
	"fmt"
	"os"
	"syscall"
)

// openState opens path for reading. It follows no link at the last element and
// does not block on a named pipe, so a swapped name cannot hang or redirect the
// load. The caller checks what was opened.
func openState(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open state: %w", err)
	}
	return f, nil
}
