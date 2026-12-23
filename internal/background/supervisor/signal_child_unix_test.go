//go:build darwin || linux

package supervisor

import (
	"fmt"
	"os"
	"syscall"
	"time"

	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"golang.org/x/sys/unix"
)

// runSupervisorDispatchSignalChild is the TestMain mode behind
// supervisorDispatchSignalChildEnv. It runs before TestMain wraps the role
// descriptors, because Serve opens them itself. It does not return.
func runSupervisorDispatchSignalChild() {
	server := newServer(os.Stderr)
	server.receive = func(*roleproc.Child) (startResult, error) {
		if err := unix.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
			fmt.Fprintf(os.Stderr, "signal own process: %v\n", err)
			os.Exit(84)
		}
		time.Sleep(200 * time.Millisecond)
		return startResult{}, nil
	}
	os.Exit(server.serve())
}
