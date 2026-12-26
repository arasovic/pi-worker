//go:build darwin || linux

package pi

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

// childTree is the running pi child and the descendants whose lineage can be
// verified. See piProcess for what escapes.
type childTree struct {
	child *os.Process
	root  ProcessIdentity
	// inspect lists the live descendants of the root. Tests replace it.
	inspect func(root ProcessIdentity) []ProcessIdentity
}

// isolateChild gives the child its own process group, so that a signal to the
// caller's group does not reach it. The group itself is never signalled,
// because its id can be reused after the reap.
func isolateChild(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// newChildTree records the identity of a running child. Without it no
// descendant can be attributed safely, so startup fails.
func newChildTree(child *os.Process) (*childTree, error) {
	if child.Pid <= 1 {
		return nil, fmt.Errorf("invalid child pid %d", child.Pid)
	}
	created, err := createTimeOf(child.Pid)
	if err != nil {
		return nil, fmt.Errorf("inspect child %d: %w", child.Pid, err)
	}
	return &childTree{
		child:   child,
		root:    ProcessIdentity{PID: child.Pid, CreateTime: created},
		inspect: descendantsOf,
	}, nil
}

// liveDescendants can only answer while the child is alive.
func (t *childTree) liveDescendants() []ProcessIdentity {
	return t.inspect(t.root)
}

// kill kills the child, so that it starts nothing more, and then ends its
// descendants. After a concurrent Wait, os.Process.Kill returns ErrProcessDone
// and signals nothing.
func (t *childTree) kill() error {
	descendants := t.liveDescendants()
	err := t.child.Kill()
	endIdentified(descendants)
	return err
}

// EndTree ends a child that nobody has waited for yet, and its descendants. The
// child comes first, so that a shell does not go on to its next command.
func EndTree(child *os.Process) error {
	tree, err := newChildTree(child)
	if err != nil {
		return child.Kill()
	}
	endIdentified(append([]ProcessIdentity{tree.root}, tree.liveDescendants()...))
	return nil
}
