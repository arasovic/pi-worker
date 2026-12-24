//go:build !darwin && !linux

package pi

import (
	"os"
	"os/exec"
)

// childTree is the pi child alone where descendants cannot be tracked.
type childTree struct {
	child *os.Process
}

func isolateChild(*exec.Cmd) {}

func newChildTree(child *os.Process) (*childTree, error) {
	return &childTree{child: child}, nil
}

func (t *childTree) liveDescendants() []ProcessIdentity { return nil }

func (t *childTree) kill() error { return t.child.Kill() }

func killIdentified([]ProcessIdentity) {}
