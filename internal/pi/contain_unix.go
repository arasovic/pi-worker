//go:build darwin || linux

package pi

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"github.com/shirou/gopsutil/v4/process"
)

// childContainment runs the pi root in its own process group and remembers its
// creation time. The group is never signalled, because after the reap its id can
// be reused. Teardown kills the root through os.Process and then every
// descendant whose creation time still matches. See piProcess for what escapes.
type childContainment struct {
	root descendantTarget
	// inspect lists the live descendants of the root. Tests replace it.
	inspect func(descendantTarget) []descendantTarget
}

func newChildContainment() (*childContainment, error) {
	return &childContainment{inspect: inspectDescendantTargets}, nil
}

func (c *childContainment) preStart(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return nil
}

// assign records the root identity. Without it no descendant can be attributed
// safely, so startup fails.
func (c *childContainment) assign(proc *os.Process) error {
	if proc == nil || proc.Pid <= 1 {
		return fmt.Errorf("invalid child pid")
	}
	root, err := process.NewProcess(int32(proc.Pid))
	if err != nil {
		return fmt.Errorf("inspect child %d: %w", proc.Pid, err)
	}
	created, err := root.CreateTime()
	if err != nil {
		return fmt.Errorf("inspect child %d creation time: %w", proc.Pid, err)
	}
	c.root = descendantTarget{pid: int32(proc.Pid), createTime: created}
	return nil
}

// terminate kills the root and its descendants. After a concurrent Wait,
// os.Process.Kill returns ErrProcessDone and signals nothing.
func (c *childContainment) terminate(proc *os.Process) error {
	if proc == nil || proc.Pid <= 1 || c.root.pid != int32(proc.Pid) {
		return fmt.Errorf("refusing to terminate invalid child identity")
	}
	targets := c.inspect(c.root)
	err := proc.Kill()
	killDescendantTargets(targets)
	return err
}

// snapshotDescendants records the descendants while the root is still alive.
func (c *childContainment) snapshotDescendants(pid int) any {
	if pid <= 1 || c.root.pid != int32(pid) {
		return nil
	}
	return c.inspect(c.root)
}

func (c *childContainment) terminateDescendants(targets any) {
	targetList, ok := targets.([]descendantTarget)
	if !ok {
		return
	}
	killDescendantTargets(targetList)
}

func (c *childContainment) close() error { return nil }
