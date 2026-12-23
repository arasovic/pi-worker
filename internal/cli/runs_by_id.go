package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"

	"github.com/arasovic/pi-worker/internal/background"
	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// showStatus reads one run's latest durable snapshot and returns at once. A run
// still going exits 0; a finished one with the code of its result.
func (a *app) showStatus(_ context.Context, opts runsOptions) int {
	if !a.env.supportsRuns() {
		return a.fail(noBackgroundRuns)
	}
	if _, err := runlog.ParseRunID(opts.runID); err != nil {
		return a.unknownRun(opts.runID)
	}
	manager, code := a.runsManager()
	if code != exitOK {
		return code
	}
	snap, err := manager.Status(opts.runID)
	var unavailable *background.SupervisorUnavailableError
	switch {
	case errors.As(err, &unavailable):
		return a.printInterrupted(opts, snap)
	case err != nil:
		return a.reportReadError(opts.runID, err)
	}
	if code := a.printSnapshot(opts.format, snap, ""); code != exitOK || !snap.Terminal {
		return code
	}
	return finishedExitCode(snap)
}

// waitForRun waits for one run to end and prints its result. It only reads: it
// never cancels or kills. When its own bound arrives first it prints the latest
// state and exits with the timeout code, and the run goes on.
func (a *app) waitForRun(ctx context.Context, opts runsOptions) int {
	if !a.env.supportsRuns() {
		return a.fail(noBackgroundRuns)
	}
	// Unlike status and cancel, wait reports a broken configuration before an
	// unknown id.
	manager, code := a.runsManager()
	if code != exitOK {
		return code
	}
	if _, err := runlog.ParseRunID(opts.runID); err != nil {
		return a.unknownRun(opts.runID)
	}
	stopDebug := a.streamDebugLog(opts.debug, manager, opts.runID)
	snap, err := manager.Wait(ctx, opts.runID, opts.timeout)
	stopDebug()

	var unavailable *background.SupervisorUnavailableError
	switch {
	case err == nil:
		return a.printWaited(opts, snap)
	case errors.Is(err, context.DeadlineExceeded):
		return a.printStillRunning(opts, snap)
	case errors.Is(err, context.Canceled):
		fmt.Fprintf(a.stderr, "pi-worker: runs wait %s cancelled\n", opts.runID)
		return exitCancelled
	case errors.As(err, &unavailable):
		return a.printInterrupted(opts, snap)
	default:
		return a.reportReadError(opts.runID, err)
	}
}

// printWaited prints a run that finished within the wait. With a result
// document it prints what the foreground run prints.
func (a *app) printWaited(opts runsOptions, snap snapshot.Snapshot) int {
	if opts.format == humanOutput && snap.Terminal && snap.Result != nil {
		a.printRunError(snap)
		a.printSummary(*snap.Result)
		return finishedExitCode(snap)
	}
	if code := a.printSnapshot(opts.format, snap, ""); code != exitOK {
		return code
	}
	return finishedExitCode(snap)
}

// printStillRunning prints the state a wait that ran out last saw.
func (a *app) printStillRunning(opts runsOptions, snap snapshot.Snapshot) int {
	note := fmt.Sprintf("pi-worker: runs wait %s ran out after %s; the run is still going and was not cancelled or touched", opts.runID, opts.timeout)
	if code := a.printSnapshot(opts.format, snap, note); code != exitOK {
		return code
	}
	return exitTimeout
}

// printInterrupted prints the last state of a run whose supervisor is gone.
func (a *app) printInterrupted(opts runsOptions, snap snapshot.Snapshot) int {
	note := fmt.Sprintf("pi-worker: runs %s %s: supervisor is no longer there; the run was interrupted and will not finish", opts.command.name, opts.runID)
	if code := a.printSnapshot(opts.format, snap, note); code != exitOK {
		return code
	}
	return exitInternal
}

// cancelRun asks a run to stop and does not wait for it. Manager.Cancel signals
// only a process whose creation time matches the recorded one.
func (a *app) cancelRun(_ context.Context, opts runsOptions) int {
	if !a.env.supportsRuns() {
		return a.fail(noBackgroundRuns)
	}
	if _, err := runlog.ParseRunID(opts.runID); err != nil {
		return a.unknownRun(opts.runID)
	}
	manager, code := a.runsManager()
	if code != exitOK {
		return code
	}
	snap, err := manager.Cancel(opts.runID)
	var unavailable *background.SupervisorUnavailableError
	var signalFailure *background.SupervisorSignalError
	switch {
	case errors.As(err, &unavailable):
		return a.fail("runs cancel %s: supervisor is no longer there; the record cannot be finished from here", opts.runID)
	case errors.As(err, &signalFailure):
		return a.fail("runs cancel %s: could not request stop: %v", opts.runID, signalFailure)
	case err != nil:
		return a.reportReadError(opts.runID, err)
	}
	note := ""
	if !snap.Terminal {
		note = fmt.Sprintf("pi-worker: runs cancel %s stop requested; the run reports cancelled once it has finished stopping — runs wait follows it", opts.runID)
	}
	if code := a.printSnapshot(opts.format, snap, note); code != exitOK || !snap.Terminal {
		return code
	}
	return finishedExitCode(snap)
}

// noBackgroundRuns refuses status, wait and cancel where no run can have run.
const noBackgroundRuns = "background runs are not supported on this platform"

// runsManager returns the Manager over the roots a run wrote its state to,
// resolved from the configuration the run started with.
func (a *app) runsManager() (*background.Manager, int) {
	settings, err := a.runSettings()
	if err != nil {
		return nil, a.fail("%v", err)
	}
	manager, err := a.openManager(settings)
	if err != nil {
		return nil, a.fail("%v", err)
	}
	return manager, exitOK
}

// unknownRun is a usage error: the id the caller gave names no run.
func (a *app) unknownRun(runID string) int {
	fmt.Fprintf(a.stderr, "pi-worker: unknown run %q: no background run is recorded under that identity\n", runID)
	return exitUsage
}

// reportReadError reports a failed read of a run. A missing run is an unknown
// id; anything else is internal.
func (a *app) reportReadError(runID string, err error) int {
	if errors.Is(err, fs.ErrNotExist) {
		return a.unknownRun(runID)
	}
	return a.fail("read background run %s: %v", runID, err)
}
