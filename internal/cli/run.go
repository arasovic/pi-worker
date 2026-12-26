package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/arasovic/pi-worker/internal/background"
	"github.com/arasovic/pi-worker/internal/background/snapshot"
)

func (a *app) parseRun(args []string) (action, error) {
	request, err := a.readRunRequest(args)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context) int {
		if request.opts.background {
			return a.runDetached(ctx, request)
		}
		return a.runAndWait(ctx, request)
	}, nil
}

// startedRun is a run a supervisor of its own has taken over.
type startedRun struct {
	background.StartedRun
	manager *background.Manager
}

// startRun hands request to a supervisor of its own, waited for or not. It
// returns a non-zero exit code, the reason reported, when the run was not
// accepted.
func (a *app) startRun(ctx context.Context, request runRequest) (*startedRun, int) {
	workspace, err := os.Getwd()
	if err != nil {
		return nil, a.fail("determine workspace: %v", err)
	}
	manager, err := a.openManager(request.settings)
	if err != nil {
		return nil, a.fail("%v", err)
	}
	a.warnBeforeStart(ctx, request.tasks)

	accepted, err := manager.Start(ctx, background.StartOptions{
		Tasks:            request.tasks,
		Workspace:        workspace,
		Verify:           request.opts.verify,
		ExecutionTimeout: request.opts.timeout,
		PiExecutable:     a.env.piExecutable,
		WorktreeName:     request.opts.worktree,
		RoleExecutable:   a.env.roleExecutable,
		Detached:         request.opts.background,
		Debug:            request.opts.debug,
		NoTranscript:     request.opts.noTranscript,
	})
	if err != nil {
		fmt.Fprintf(a.stderr, "pi-worker: %v\n", err)
		return nil, startExitCode(err)
	}
	// The run needs no terminal. Closing it from now on ends only this process.
	signal.Reset(syscall.SIGHUP)
	if checkout := accepted.Snapshot.Worktree; checkout != nil {
		fmt.Fprintf(a.stderr, "pi-worker: worktree %s on branch %s\n", checkout.Path, checkout.Branch)
	}
	return &startedRun{StartedRun: accepted, manager: manager}, exitOK
}

// startExitCode is the exit code of a start that was not accepted.
func startExitCode(err error) int {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return exitTimeout
	case errors.Is(err, context.Canceled):
		return exitCancelled
	case background.IsRefusal(err):
		return exitUsage
	default:
		return exitInternal
	}
}

// runAndWait starts the run, waits for it and prints its result. A cancel asks
// the supervisor to stop, as "runs cancel" does, and the wait goes on until the
// run says how it ended. If this process is killed, the run goes on, bounded by
// its --timeout.
func (a *app) runAndWait(ctx context.Context, request runRequest) int {
	if !a.env.supportsRuns() {
		return a.fail("run is not supported on this platform")
	}
	started, code := a.startRun(ctx, request)
	if code != exitOK {
		return code
	}
	fmt.Fprintf(a.stderr, "pi-worker: run %s\n", started.RunID)
	// This process is the supervisor's parent. Without reaping, a supervisor
	// that died unfinished stays a zombie and looks alive for ever.
	background.ReapSupervisor(started.Snapshot.Supervisor.PID)

	stopDebug := a.streamDebugLog(request.opts.debug, started.manager, started.RunID)
	snap, err := started.manager.Wait(ctx, started.RunID, 0)
	if err != nil && errors.Is(err, ctx.Err()) {
		snap, err = a.cancelAndWait(started)
	}
	// The follower must be done before the result is printed.
	stopDebug()
	if err != nil {
		return a.reportWaitError(started.RunID, err)
	}
	return a.printFinished(snap, request.opts.format)
}

// runDetached starts the run and returns once it is accepted. The run's id goes
// to stdout, because every later question about the run takes it.
func (a *app) runDetached(ctx context.Context, request runRequest) int {
	started, code := a.startRun(ctx, request)
	if code != exitOK {
		return code
	}
	if request.opts.debug {
		fmt.Fprintf(a.stderr, "pi-worker: debug log %s\n", started.manager.DebugLogPath(started.RunID))
	}
	if a.env.accepted != nil {
		a.env.accepted()
	}
	// A cancel that came after acceptance is not a refused start: the run
	// exists. Cancel it, wait and report it, or the caller would believe the
	// start succeeded while the run went on.
	if ctx.Err() != nil {
		background.ReapSupervisor(started.Snapshot.Supervisor.PID)
		snap, err := a.cancelAndWait(started)
		if err != nil {
			return a.reportWaitError(started.RunID, err)
		}
		return a.printFinished(snap, request.opts.format)
	}
	if request.opts.format == jsonOutput {
		return a.printJSON("accepted run", newAcceptedDocument(started.Snapshot))
	}
	fmt.Fprintf(a.stdout, "run %s accepted with %d worker(s); it continues in the background\n", started.RunID, len(started.Snapshot.Workers))
	return exitOK
}

// cancelAndWait cancels the run and returns its final snapshot. The wait needs
// a fresh context: the caller's one has already ended.
func (a *app) cancelAndWait(started *startedRun) (snapshot.Snapshot, error) {
	if _, err := started.manager.Cancel(started.RunID); err != nil {
		fmt.Fprintf(a.stderr, "pi-worker: cancel run %s: %v\n", started.RunID, err)
	}
	return started.manager.Wait(context.Background(), started.RunID, 0)
}

// reportWaitError says why an accepted run could not be followed to its end.
func (a *app) reportWaitError(runID string, err error) int {
	var unavailable *background.SupervisorUnavailableError
	if errors.As(err, &unavailable) {
		return a.fail("run %s: supervisor is no longer there; the run was interrupted and will not finish", runID)
	}
	return a.fail("read run %s: %v", runID, err)
}
