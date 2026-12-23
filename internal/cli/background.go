package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/arasovic/pi-worker/internal/background"
	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/worktree"
)

// backgroundPiExecutable is the Pi program every worker drives, named here
// because a worker runs in a process that resolves nothing for itself. It is a
// seam only so a test can point one run at a stand-in Pi.
var backgroundPiExecutable = "pi"

// backgroundRoleExecutable names the program a supervisor is spawned from.
// Empty — always, in production — means this program. A test binary, which
// dispatches no role token, names the built one here.
var backgroundRoleExecutable = ""

// newBackgroundManager is the seam the background run command constructs its
// Manager through. The Manager's root is the records directory runlogDir
// resolves, so a run's own directory — its snapshot, record, debug log and
// owner lock — sits where every records reader looks, and a test that moves
// runlogDir moves the supervisor's writes with it. The legacy root is where
// older versions kept their snapshots, read and never written. Tests replace
// the seam to make the Manager itself fail.
var newBackgroundManager = func(admissionRoot string, maxModelWorkers int) (*background.Manager, error) {
	recordsDir, err := runlogDir()
	if err != nil {
		return nil, fmt.Errorf("determine records directory: %w", err)
	}
	legacyRoot, err := backgroundRoot()
	if err != nil {
		return nil, fmt.Errorf("determine the older background directory: %w", err)
	}
	return background.NewManager(recordsDir, legacyRoot, admissionRoot, maxModelWorkers)
}

// acceptedTask hides the prompt the caller has just sent; every other task
// field is the stored projection's own. The shadowing field wins over the
// embedded one because it sits at the shallower depth, so the marshalled
// document carries no prompt and no promptTruncated key.
type acceptedTask struct {
	run.TaskProjection
	Prompt          *struct{} `json:"prompt,omitempty"`
	PromptTruncated *struct{} `json:"promptTruncated,omitempty"`
}

// acceptedWorker is one worker in the acceptance document: the stored worker
// with its task projected through acceptedTask.
type acceptedWorker struct {
	snapshot.Worker
	Task acceptedTask `json:"task"`
}

// acceptedSnapshot is the acceptance document: the stored snapshot with every
// worker's task prompt left out.
type acceptedSnapshot struct {
	snapshot.Snapshot
	Workers []acceptedWorker `json:"workers"`
}

// acceptSnapshot projects s into the document `run --background --json` prints.
func acceptSnapshot(s snapshot.Snapshot) acceptedSnapshot {
	accepted := acceptedSnapshot{
		Snapshot: s,
		Workers:  make([]acceptedWorker, 0, len(s.Workers)),
	}
	for _, worker := range s.Workers {
		accepted.Workers = append(accepted.Workers, acceptedWorker{
			Worker: worker,
			Task:   acceptedTask{TaskProjection: worker.Task},
		})
	}
	return accepted
}

// backgroundRunAcceptedProbe is the private test seam invoked by
// backgroundRunCommand once the run was accepted and immediately before it
// checks whether the context was cancelled during the start. Production
// leaves it nil; a test uses it to cancel the context at exactly that
// point, deterministically landing a cancel after acceptance. It runs
// synchronously on the command goroutine, so it races nothing.
var backgroundRunAcceptedProbe func()

// backgroundRunCommand starts one run in the background and returns as soon as
// it is accepted, while the run keeps going in a process of its own. Every
// option a waited run takes keeps its meaning here: --background changes who
// waits, not what runs.
//
// The accepted run's identity is what the caller needs afterwards — it is the
// argument every later question about the run takes — so it is printed on
// stdout, and with --json the accepted snapshot is printed there instead, with
// each task's prompt left out because the caller has just sent it.
func backgroundRunCommand(ctx context.Context, opts runOptions, tasks []run.Task, stdout, stderr io.Writer) int {
	manager, started, code := startSupervisedRun(ctx, opts, tasks, stderr)
	if code != 0 {
		return code
	}
	if opts.debug {
		fmt.Fprintf(stderr, "pi-worker: debug log %s\n", manager.DebugLogPath(started.RunID))
	}

	if backgroundRunAcceptedProbe != nil {
		backgroundRunAcceptedProbe()
	}

	// A cancel that lands after the supervisor accepted the run is not a
	// refused start: the run exists and is going, so it is cancelled the
	// way `runs cancel` cancels it, waited for, and reported exactly as the
	// waiting `run` reports a finished run. Without this the caller would
	// be told the start succeeded while the run it started was left going.
	if ctx.Err() != nil {
		// This command is the supervisor's parent and now waits for it, so
		// reap it as the waiting `run` does; otherwise a supervisor that
		// died without finishing would stay a zombie.
		background.ReapSupervisor(started.Snapshot.Supervisor.PID)
		snap, err := cancelAcceptedRun(manager, started.RunID, stderr)
		if err != nil {
			return reportRunWaitError(started.RunID, err, stderr)
		}
		return printFinishedRun(snap, opts.json, stdout, stderr)
	}

	if opts.json {
		data, err := json.Marshal(acceptSnapshot(started.Snapshot))
		if err != nil {
			fmt.Fprintf(stderr, "pi-worker: encode accepted run: %v\n", err)
			return contracts.ExitCode(contracts.RunFailed, &contracts.RunError{Kind: contracts.ErrorInternal, Message: err.Error()})
		}
		fmt.Fprintln(stdout, string(data))
		return 0
	}

	fmt.Fprintf(stdout, "run %s accepted with %d worker(s); it continues in the background\n",
		started.RunID, len(started.Snapshot.Workers))
	return 0
}

// startSupervisedRun is the one way a run starts, waited for or not: the
// pre-run warnings, the hand-over to a supervisor of its own, and the
// worktree line once the run is accepted. A start that was not accepted has
// printed its reason and returns a non-zero exit code.
func startSupervisedRun(ctx context.Context, opts runOptions, tasks []run.Task, stderr io.Writer) (*background.Manager, background.StartedRun, int) {
	workspace, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(stderr, "pi-worker: determine workspace: %v\n", err)
		return nil, background.StartedRun{}, contracts.ExitCode(contracts.RunFailed, &contracts.RunError{Kind: contracts.ErrorInternal, Message: err.Error()})
	}

	manager, err := newBackgroundManager(opts.admissionRoot, opts.maxModelWorkers)
	if err != nil {
		fmt.Fprintf(stderr, "pi-worker: %v\n", err)
		return nil, background.StartedRun{}, contracts.ExitCode(contracts.RunFailed, &contracts.RunError{Kind: contracts.ErrorInternal, Message: err.Error()})
	}

	// The earlier-run scans read the records directory the Manager above
	// was built from: the supervisor writes this run's directory there. It
	// already resolved once for the Manager, so in production it cannot
	// fail here.
	preflightPiVersion(ctx, stderr)
	warnSharedWorkspace(tasks, stderr)
	if recordsDir, err := runlogDir(); err == nil {
		warnEarlierRuns(recordsDir, stderr)
	}

	started, err := manager.Start(ctx, background.StartOptions{
		Tasks:            tasks,
		Workspace:        workspace,
		Verify:           opts.verify,
		ExecutionTimeout: opts.timeout,
		PiExecutable:     backgroundPiExecutable,
		WorktreeName:     opts.worktree,
		RoleExecutable:   backgroundRoleExecutable,
		Debug:            opts.debug,
		NoTranscript:     opts.noTranscript,
	})
	if err != nil {
		fmt.Fprintf(stderr, "pi-worker: %v\n", err)
		return nil, background.StartedRun{}, backgroundStartExitCode(err)
	}

	if worktreeOf := started.Snapshot.Worktree; worktreeOf != nil {
		fmt.Fprintf(stderr, "pi-worker: worktree %s on branch %s\n", worktreeOf.Path, worktreeOf.Branch)
	}
	return manager, started, 0
}

// backgroundStartExitCode maps a start failure onto its exit code: a refusal
// the caller can correct is a usage error, an expired or cancelled wait keeps
// its own code, and anything else is internal.
func backgroundStartExitCode(err error) int {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return contracts.ExitCode(contracts.RunTimedOut, &contracts.RunError{Kind: contracts.ErrorTimeout})
	case errors.Is(err, context.Canceled):
		return contracts.ExitCode(contracts.RunCancelled, &contracts.RunError{Kind: contracts.ErrorCancellation})
	case errors.Is(err, background.ErrStartRequestTooLarge):
		return contracts.ExitCode(contracts.RunFailed, &contracts.RunError{Kind: contracts.ErrorUsage, Message: err.Error()})
	case worktree.IsRefusal(err):
		return contracts.ExitCode(contracts.RunFailed, &contracts.RunError{Kind: contracts.ErrorUsage, Message: err.Error()})
	default:
		return contracts.ExitCode(contracts.RunFailed, &contracts.RunError{Kind: contracts.ErrorInternal, Message: err.Error()})
	}
}
