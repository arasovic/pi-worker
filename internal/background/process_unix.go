//go:build darwin || linux

package background

import (
	"errors"

	"golang.org/x/sys/unix"
)

func terminateProcess(pid int) error { return unix.Kill(pid, unix.SIGTERM) }

func isNoSuchProcess(err error) bool { return errors.Is(err, unix.ESRCH) }

// ReapSupervisor collects, in the background, the exit status of a supervisor
// this process started. A caller that waits for its own run needs it: an exited
// child nobody waits for stays a zombie, which the liveness check counts as
// alive. A starter that returns at once leaves its supervisor to be reparented.
func ReapSupervisor(pid int) {
	go func() {
		var status unix.WaitStatus
		for {
			if _, err := unix.Wait4(pid, &status, 0, nil); !errors.Is(err, unix.EINTR) {
				return
			}
		}
	}()
}
