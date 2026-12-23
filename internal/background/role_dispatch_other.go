//go:build !darwin && !linux

package background

import (
	"fmt"
	"io"

	"github.com/arasovic/pi-worker/internal/background/roleproc"
)

// dispatchWorkerHostRole rejects the worker-host role token where no role
// process can start: the child transport descriptors no adapter could
// have inherited here, so no exchange can run and the process says so and
// fails.
func dispatchWorkerHostRole(stderr io.Writer) (bool, int) {
	fmt.Fprintf(stderr, "pi-worker: %s role: %v\n", roleproc.WorkerHost, roleproc.ErrUnsupported)
	return true, roleproc.ExitUnsupportedPlatform
}

// dispatchSupervisorRole rejects the supervisor role token where no role
// process can start: the start transport descriptors no starter could
// have inherited here, so the handshake can never run and the process
// says so and fails.
func dispatchSupervisorRole(stderr io.Writer) (bool, int) {
	fmt.Fprintf(stderr, "pi-worker: %s role: %v\n", roleproc.Supervisor, roleproc.ErrUnsupported)
	return true, roleproc.ExitUnsupportedPlatform
}
