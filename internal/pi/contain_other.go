//go:build !darwin && !linux

package pi

import (
	"fmt"
	"os"
	"os/exec"
)

// childContainment does nothing where descendants cannot be tracked. terminate
// fails, so only the direct child is killed.
type childContainment struct{}

func newChildContainment() (*childContainment, error) {
	return &childContainment{}, nil
}

func (c *childContainment) preStart(cmd *exec.Cmd) error {
	return nil
}

func (c *childContainment) assign(*os.Process) error { return nil }

func (c *childContainment) terminate(_ *os.Process) error {
	return fmt.Errorf("process-tree containment unsupported on this platform")
}

func (c *childContainment) snapshotDescendants(_ int) any { return nil }

func (c *childContainment) terminateDescendants(_ any) {}

func (c *childContainment) close() error { return nil }
