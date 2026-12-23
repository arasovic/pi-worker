//go:build !darwin && !linux

package background

import "github.com/arasovic/pi-worker/internal/background/roleproc"

// No supervisor can start on this platform, so there is none to signal or reap.

func terminateProcess(int) error { return roleproc.ErrUnsupported }

func isNoSuchProcess(error) bool { return false }

// ReapSupervisor does nothing on this platform.
func ReapSupervisor(int) {}
