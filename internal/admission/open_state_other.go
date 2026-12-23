//go:build !darwin && !linux

package admission

import "os"

// openState is never reached here, because lockState fails first.
func openState(path string) (*os.File, error) {
	return os.Open(path)
}
