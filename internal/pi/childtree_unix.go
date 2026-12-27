//go:build darwin || linux

package pi

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"syscall"
)

// childTree is the running pi child and the descendants whose lineage can be
// verified. See piProcess for what escapes.
type childTree struct {
	child *os.Process
	root  ProcessIdentity
	// own are the descendants that belong to pi itself. The child can be a launcher
	// that runs pi as its own child, as the shim of Volta does.
	own []ProcessIdentity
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

// claimOwn counts the descendants that are there now as part of pi.
func (t *childTree) claimOwn() {
	t.own = t.inspect(t.root)
}

// commands lists the live descendants that are not part of pi. It can only
// answer while the child is alive.
func (t *childTree) commands() []ProcessIdentity {
	return slices.DeleteFunc(t.inspect(t.root), func(p ProcessIdentity) bool {
		return slices.Contains(t.own, p)
	})
}

// kill kills pi, so that it starts nothing more, and then ends its commands. The
// child comes after its own descendants, because its end closes the stdin of pi,
// and pi kills its commands on that. After a concurrent Wait, os.Process.Kill
// returns ErrProcessDone and signals nothing.
func (t *childTree) kill() error {
	commands := t.commands()
	signalIdentified(t.own, syscall.SIGKILL)
	err := t.child.Kill()
	endIdentified(commands)
	return err
}

// EndTree ends a child that nobody has waited for yet, and its descendants. The
// child comes first, so that a shell does not go on to its next command.
func EndTree(child *os.Process) error {
	tree, err := newChildTree(child)
	if err != nil {
		return child.Kill()
	}
	endIdentified(append([]ProcessIdentity{tree.root}, tree.commands()...))
	return nil
}
