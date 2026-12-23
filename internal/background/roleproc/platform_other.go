//go:build !darwin && !linux

package roleproc

import "os/exec"

// Supported reports whether role processes can start on this platform.
const Supported = false

func newSession(*exec.Cmd) {}

// OpenChild fails: no parent could have handed this process any pipes.
func OpenChild(Role) (*Child, error) { return nil, ErrUnsupported }
