package background

import (
	"fmt"
	"io"

	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/background/supervisor"
	"github.com/arasovic/pi-worker/internal/background/workerhost"
)

// DispatchRole runs a private role child when name is a role token, and reports
// whether it was one and the exit code to use. The binary calls it before its
// command dispatch, because a role child gets the token as its only argument.
func DispatchRole(name string, stderr io.Writer) (handled bool, code int) {
	role := roleproc.Role(name)
	var serve func(io.Writer) int
	switch role {
	case roleproc.Supervisor:
		serve = supervisor.Serve
	case roleproc.WorkerHost:
		serve = workerhost.Serve
	default:
		return false, roleproc.ExitSucceeded
	}
	if !roleproc.Supported {
		fmt.Fprintf(stderr, "pi-worker: %s role: %v\\n", role, roleproc.ErrUnsupported)
		return true, roleproc.ExitUnsupportedPlatform
	}
	return true, serve(stderr)
}
