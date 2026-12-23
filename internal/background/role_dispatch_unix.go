//go:build darwin || linux

package background

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/arasovic/pi-worker/internal/background/roleproc"
)

// dispatchWorkerHostRole runs one private worker-host child over the
// fixed descriptors the adapter handed it and reports the role exit code
// for how far it got. The child transport ends belong to the role from
// here on: openChildRolePipes wraps fds 3, 4 and 5, and receiveWorkerHost
// closes all three on every return, including its own failures, so no
// path below leaves a descriptor open. Nothing is written to stdout: a
// role child has no CLI output, and its parent reads the response
// descriptor and the exit code.
func dispatchWorkerHostRole(stderr io.Writer) (bool, int) {
	pipes, err := roleproc.OpenChild(roleproc.WorkerHost)
	if err != nil {
		fmt.Fprintf(stderr, "pi-worker: open %s role pipes: %v\n", roleproc.WorkerHost, err)
		return true, roleproc.ExitPipesUnavailable
	}
	if _, err := receiveWorkerHost(pipes); err != nil {
		fmt.Fprintf(stderr, "pi-worker: receive %s: %v\n", roleproc.WorkerHost, err)
		return true, roleproc.ExitExchangeFailed
	}
	return true, roleproc.ExitSucceeded
}

// receiveSupervisorStartFunc is the child-side supervisor start exchange
// dispatchSupervisorRole runs. Production always leaves it as
// receiveSupervisorStart; the seam exists only so a test can drive the
// child path with an exchange result no concrete transport can produce.
var receiveSupervisorStartFunc = receiveSupervisorStart

// dispatchSupervisorRole runs one private supervisor child over the fixed
// descriptors the starter handed it and reports the role exit code for how
// far it got. receiveSupervisorStart closes both supervisor transport ends
// on every return, including its own failures, so no path below leaves one
// of them open. Nothing is written to stdout: a role child has no CLI
// output, and its parent reads the response descriptor and the exit code.
func dispatchSupervisorRole(stderr io.Writer) (bool, int) {
	pipes, err := roleproc.OpenChild(roleproc.Supervisor)
	if err != nil {
		fmt.Fprintf(stderr, "pi-worker: open %s role pipes: %v\n", roleproc.Supervisor, err)
		return true, roleproc.ExitPipesUnavailable
	}
	// The interception is installed before the exchange because a SIGTERM
	// that arrives before or during the exchange must not take the default
	// action and kill the child: an accepted start then hands runAcceptedRun
	// the already-cancelled context and ends the run the normal cancelled
	// way, and a rejected start still runs the rejection path below
	// unchanged.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	// Keep interception installed through runAcceptedRun's terminal snapshot
	// write: a second SIGTERM must not restore the default disposition and
	// kill the supervisor while that write is in flight.
	defer stop()
	result, err := receiveSupervisorStartFunc(pipes)
	if err != nil {
		// An accepted result may still carry a pipe-close diagnostic: the run
		// it describes is sound regardless, so the diagnostic is reported and
		// the accepted path continues below.
		fmt.Fprintf(stderr, "pi-worker: receive %s: %v\n", roleproc.Supervisor, err)
	}
	if !result.accepted {
		// A rejection that still carries a preparation is one whose own
		// rollback stayed incomplete; this caller owns it and finishes the
		// rollback exactly once before failing.
		if result.preparation != nil {
			if rollbackErr := result.preparation.rollback(); rollbackErr != nil {
				fmt.Fprintf(stderr, "pi-worker: roll back %s preparation: %v\n", roleproc.Supervisor, rollbackErr)
			}
		}
		return true, roleproc.ExitExchangeFailed
	}
	// The owner lock is held for as long as this supervisor owns the run
	// and released only after runAcceptedRun wrote the terminal snapshot
	// and the finish line, or on an earlier return that ends the run.
	defer result.preparation.releaseOwnerLock()
	executable, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "pi-worker: resolve own executable for %s: %v\n", roleproc.Supervisor, err)
		return true, roleproc.ExitExecutableUnavailable
	}
	// No deadline here: the queue deadline is the accepted one, and the
	// execution timeout is applied per worker inside the run controller.
	if err := runAcceptedRun(ctx, executable, result); err != nil {
		fmt.Fprintf(stderr, "pi-worker: run accepted %s run: %v\n", roleproc.Supervisor, err)
		return true, roleproc.ExitRunFailed
	}
	return true, roleproc.ExitSucceeded
}
