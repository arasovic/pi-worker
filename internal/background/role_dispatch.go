package background

import (
	"io"

	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/background/workerhost"
)

// DispatchRole runs a private role child when name is a private role
// token, reporting whether it handled the argument and the exit code the
// process must use. The main binary consults it before any command
// dispatch: a role child is started with the role token as its only
// argument, so recognising that token here is what lets the production
// binary run as a child of its own adapter. An argument that is not a
// role token is reported as unhandled with code 0 and runs nothing, so
// the caller continues with its normal command dispatch.
func DispatchRole(name string, stderr io.Writer) (handled bool, code int) {
	switch r := roleproc.Role(name); r {
	case roleproc.Supervisor:
		return dispatchSupervisorRole(stderr)
	case roleproc.WorkerHost:
		return true, workerhost.Serve(stderr)
	default:
		return false, roleproc.ExitSucceeded
	}
}
