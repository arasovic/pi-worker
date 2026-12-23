//go:build !darwin && !linux

package background

import (
	"fmt"
	"io"

	"github.com/arasovic/pi-worker/internal/background/roleproc"
)

// dispatchSupervisorRole rejects the supervisor role token where no role
// process can start: the start transport descriptors no starter could
// have inherited here, so the handshake can never run and the process
// says so and fails.
func dispatchSupervisorRole(stderr io.Writer) (bool, int) {
	fmt.Fprintf(stderr, "pi-worker: %s role: %v\n", roleproc.Supervisor, roleproc.ErrUnsupported)
	return true, roleproc.ExitUnsupportedPlatform
}
