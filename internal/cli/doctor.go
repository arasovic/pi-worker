package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/arasovic/pi-worker/internal/doctor"
	"github.com/arasovic/pi-worker/internal/pi"
)

func (a *app) parseDoctor(args []string) (action, error) {
	opts, err := parseInspectArgs(args)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) int { return a.inspectMachine(ctx, opts) }, nil
}

func (a *app) inspectMachine(ctx context.Context, opts inspectOptions) int {
	ctx, cancel := context.WithTimeout(ctx, opts.timeout)
	defer cancel()
	var debug *pi.DebugSink
	if opts.debug {
		debug = pi.NewDebugSink(a.stderr)
	}
	result, err := doctor.Run(ctx, a.env.doctorDependencies(debug))
	code := a.doctorExitCode(ctx, result, err)
	// An aborted inspection has no result to show: a partial one could claim a
	// readiness that the remaining checks never established.
	if err != nil {
		return code
	}
	if opts.format == jsonOutput {
		if failed := a.printJSON("doctor result", result); failed != exitOK {
			return failed
		}
		return code
	}
	for _, check := range result.Checks {
		fmt.Fprintf(a.stdout, "%s: %s - %s\n", check.Name, check.Status, check.Message)
	}
	ready := "no"
	if result.Ready {
		ready = "yes"
	}
	fmt.Fprintf(a.stdout, "ready: %s\n", ready)
	return code
}

// doctorExitCode reports an aborted inspection and returns the exit code. The
// underlying error is never printed: it may carry text that is not safe to show.
func (a *app) doctorExitCode(ctx context.Context, result doctor.Result, err error) int {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return a.doctorStopped("timed out", exitTimeout)
	case errors.Is(ctx.Err(), context.Canceled):
		return a.doctorStopped("cancelled", exitCancelled)
	case err == nil && result.Ready:
		return exitOK
	case err == nil:
		return exitNotReady
	case doctor.FailureKindOf(err) == doctor.FailureTimeout:
		return a.doctorStopped("timed out", exitTimeout)
	case doctor.FailureKindOf(err) == doctor.FailureCancellation:
		return a.doctorStopped("cancelled", exitCancelled)
	case doctor.IsModelCatalogFailure(err):
		return a.fail("the model catalog could not be inspected; run `pi-worker models` for the detailed error")
	default:
		return a.fail("doctor could not complete its inspection")
	}
}

func (a *app) doctorStopped(how string, code int) int {
	fmt.Fprintf(a.stderr, "pi-worker: doctor %s\n", how)
	return code
}
