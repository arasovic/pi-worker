//go:build darwin || linux

package gitexec

import (
	"os/exec"
	"syscall"
)

// leaveTerminalGroup gives cmd a process group of its own. A Ctrl-C goes to the
// group of the command that the user started.
func leaveTerminalGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
