//go:build darwin || linux

package background

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/background/workerhost"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// supervisorRunObserver is the run controller's process observer and the one
// writer of every non-terminal snapshot of one run. It holds the last
// snapshot this run made durable, the launches it observed, and every failure
// it could not return — split by whether the launch's identity was sampled —
// all under mu: the controller calls the observer from worker goroutines, so a
// launch is recorded and promoted in one serialized step.
//
// The in-memory snapshot is never a hypothesis about the run. It changes only
// after a Replace succeeded, so it always mirrors the durable file, and no
// snapshot it hands out shares its worker slice with a value it keeps: the
// only writes to a promoted snapshot happen on a copy made under mu before
// that copy becomes durable.
type supervisorRunObserver struct {
	mu       sync.Mutex
	store    *snapshot.Store
	durable  snapshot.Snapshot
	launched map[int]snapshot.Launch
	// identityFailures are launches whose process identity could not be
	// sampled: each is a fact the terminal snapshot can never carry, so each
	// fails its run. persistFailures are running snapshots that could not be
	// replaced: the launch itself is already recorded, so they are reported
	// without failing the run. The two stay apart at the source so neither the
	// run's failure nor its stderr line has to be inferred from an error's
	// text.
	identityRecorded []error
	persistRecorded  []error
}

// newSupervisorRunObserver returns the observer for one accepted run. The
// durable Snapshot it starts from is the one acceptance persisted; store may
// be nil for an observer that records launches without persisting anything.
func newSupervisorRunObserver(store *snapshot.Store, accepted snapshot.Snapshot) *supervisorRunObserver {
	return &supervisorRunObserver{store: store, durable: accepted, launched: make(map[int]snapshot.Launch)}
}

// observer returns the pi.ProcessObserver handed to every worker. The pid it
// is given names a process that is alive right now, which is the only moment
// its creation time can be sampled truthfully.
func (o *supervisorRunObserver) observer() pi.ProcessObserver {
	return func(workerID, pid int) {
		// Sampled before mu is taken: the identity exists only while the
		// process lives, and another launch must not delay the sample.
		startedAt := time.Now().UTC()
		created, err := supervisorPidCreateTime(pid)

		o.mu.Lock()
		defer o.mu.Unlock()
		if err != nil {
			// The worker stays queued in the durable snapshot, and the run fails.
			o.noteIdentityFailure(fmt.Errorf("observe worker %d launch: %w", workerID, err))
			return
		}
		launch := snapshot.Launch{Process: snapshot.ProcessIdentity{PID: pid, CreateTime: created}, StartedAt: startedAt}
		o.launched[workerID] = launch
		if o.store == nil {
			return
		}
		pending := o.durable.WorkerStarted(workerID, launch)
		if err := o.store.Replace(pending); err != nil {
			o.notePersistFailure(fmt.Errorf("persist running snapshot for worker %d: %w", workerID, err))
			return
		}
		o.durable = pending
	}
}

// activity returns the pi.ActivityObserver handed to every worker. It is
// best effort: a report for a worker that is not durably running is
// dropped, and a failed Replace is dropped silently — it never enters the
// identity or persist failures, so the next report retries over the same
// durable base. A worker that has finished keeps the last activity it
// reported, which the terminal snapshot copies forward.
func (o *supervisorRunObserver) activity() pi.ActivityObserver {
	return func(workerID int, activity pi.Activity) {
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.store == nil {
			return
		}
		pending, running := o.durable.WorkerReported(workerID, activity, time.Now().UTC())
		// Best effort: a lost liveness report must not fail the run, and the
		// next report retries over the same durable base.
		if running && o.store.Replace(pending) == nil {
			o.durable = pending
		}
	}
}

// current returns the last snapshot this run made durable, or the accepted
// snapshot it started from when nothing was persisted since.
func (o *supervisorRunObserver) current() snapshot.Snapshot {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.durable
}

// launches returns the observed launches by worker id.
func (o *supervisorRunObserver) launches() map[int]snapshot.Launch {
	o.mu.Lock()
	defer o.mu.Unlock()
	return maps.Clone(o.launched)
}

// identityFailures returns the launches whose process identity could not be
// sampled. Each is a fact the terminal snapshot can never carry, so each
// fails its run.
func (o *supervisorRunObserver) identityFailures() []error {
	o.mu.Lock()
	defer o.mu.Unlock()
	errs := make([]error, len(o.identityRecorded))
	copy(errs, o.identityRecorded)
	return errs
}

// persistFailures returns the running snapshots the observer could not
// replace. The launch itself was recorded before the Replace, so the terminal
// snapshot is complete without it; these never fail the run.
func (o *supervisorRunObserver) persistFailures() []error {
	o.mu.Lock()
	defer o.mu.Unlock()
	errs := make([]error, len(o.persistRecorded))
	copy(errs, o.persistRecorded)
	return errs
}

// noteIdentityFailure records a launch whose identity could not be sampled.
// o.mu must be held.
func (o *supervisorRunObserver) noteIdentityFailure(err error) {
	o.identityRecorded = append(o.identityRecorded, err)
}

// notePersistFailure records a running snapshot that could not be replaced.
// o.mu must be held.
func (o *supervisorRunObserver) notePersistFailure(err error) {
	o.persistRecorded = append(o.persistRecorded, err)
}

// supervisorPidCreateTime samples a process's creation time. Tests replace it
// to control whether an identity can be recorded, the way ownerAlive is
// replaced in manager.go.
var supervisorPidCreateTime = func(pid int) (int64, error) {
	identity, err := snapshot.IdentifyProcess(pid)
	return identity.CreateTime, err
}

// supervisorStderr is where the supervisor writes the failures it must not
// return as run errors. Production leaves it as os.Stderr; tests replace it to
// read the line.
var supervisorStderr io.Writer = os.Stderr

// runAcceptedRun drives an accepted supervisor start result to its terminal
// snapshot through the production private worker host. executable names the
// same-binary role executable that spawns worker-host children.
func runAcceptedRun(ctx context.Context, executable string, result supervisorStartResult) error {
	config := workerhost.Config{RoleExecutable: executable, PiExecutable: result.request.piExecutable}
	if result.request.debug {
		config.DebugLog = filepath.Join(result.request.backgroundRoot, result.request.runID, runlog.DebugLogFileName)
		config.DebugStart = result.request.acceptedAt
	}
	if !result.request.noTranscript {
		config.RunDir = filepath.Join(result.request.backgroundRoot, result.request.runID)
	}
	return runAcceptedRunWith(ctx, workerhost.NewAdapter(config), result)
}

// runAcceptedRunWith drives an accepted supervisor start result through
// worker in two persisted phases: whatever the process observer writes while
// the run is in flight — one Replace per observed launch, promoting the run
// from accepted to running — and then the terminal Snapshot.
//
// The caller must hand over an accepted result: scheduling a preparation
// nobody accepted would release leases it never owned. The prepared tickets
// belong to the controller from phase one on — this function never cancels
// them.
//
// The terminal snapshot is written on every path of an accepted result —
// including the ones where no launch could be persisted and where
// controller.Run returned an error — because a supervisor that exits without
// one leaves a run nobody can ever finish. Only what failed is reported: a
// nil return means the terminal snapshot is durable.
func runAcceptedRunWith(ctx context.Context, worker pi.Worker, result supervisorStartResult) error {
	if !result.accepted || result.preparation == nil {
		return fmt.Errorf("run accepted run (%s): start result is not accepted", result.request.runID)
	}
	req, prep, store := result.request, result.preparation, result.preparation.store
	var errs []error

	// Step 1 — the controller runs the accepted tasks exactly the way a
	// foreground run does, except that admission uses the prepared tickets
	// instead of enqueuing a second set, and each launch is persisted by the
	// observer while its process is alive. The run stays accepted until a
	// worker process exists to make it running. req.workspace already names
	// the private checkout when one was prepared. Debug stays nil here:
	// with req.debug each worker host writes its own debug lines to the
	// run's debug file (runAcceptedRun).
	observer := newSupervisorRunObserver(store, prep.snapshot)
	recorder := startRunRecord(req)
	observe := observer.observer()
	options := []run.Option{run.WithGitInspector(run.NewDefaultGitInspector())}
	if len(req.verify) > 0 {
		options = append(options, run.WithVerifier(run.NewDefaultVerifier()))
	}
	options = append(options, run.WithPreparedAdmission(req.runID, req.acceptedAt, req.executionTimeout, prep.tickets))
	runResult, runErr := run.New(worker, options...).Run(ctx, run.Request{
		Tasks:     req.tasks,
		Workspace: req.workspace,
		Verify:    req.verify,
		OnProcessStart: func(workerID, pid int) {
			observe(workerID, pid)
			recorder.WorkerProcess(time.Now(), workerID, pid)
		},
		OnActivity: observer.activity(),
	})
	if runErr != nil {
		errs = append(errs, fmt.Errorf("run accepted run (%s): controller: %w", req.runID, runErr))
	}
	// A launch whose process identity could not be sampled is a fact the
	// terminal snapshot can never carry, so it fails the run: the snapshot is
	// built with an error that joins it to the controller error, and the
	// returned error carries the same text the stored outcome names. A running
	// snapshot that could not be persisted is not a run failure: the launch was
	// recorded before the Replace, so the terminal snapshot is complete once
	// its own write succeeds, and the supervisor's return value must agree with
	// the stored outcome. Persist failures are reported on the supervisor's
	// stderr instead.
	identityFailures := observerFailures(req.runID, observer.identityFailures())
	errs = append(errs, identityFailures...)
	if len(identityFailures) > 0 {
		runErr = joinSupervisorStartErrors(append([]error{runErr}, identityFailures...)...)
	}
	for _, err := range observerFailures(req.runID, observer.persistFailures()) {
		fmt.Fprintf(supervisorStderr, "pi-worker: %v\n", err)
	}

	// Step 2 — the terminal Snapshot. Whatever the observer made durable is
	// its base; when the observer persisted nothing, the accepted snapshot is.
	base := observer.current()
	terminal, terminalErr := base.Finished(snapshot.Ending{Result: runResult, Err: runErr, Launches: observer.launches(), At: time.Now().UTC()})
	if terminalErr != nil {
		err := fmt.Errorf("run accepted run (%s): build terminal snapshot: %w", req.runID, terminalErr)
		errs = append(errs, err)
		cause := joinSupervisorStartErrors(runErr, err)
		if writeErr := writeFailedTerminalSnapshot(observer, cause); writeErr != nil {
			errs = append(errs, writeErr)
		}
		_ = recorder.Finish(time.Now(), nil, cause)
		return joinSupervisorStartErrors(errs...)
	}
	stored := terminal
	if err := store.Replace(terminal); err != nil {
		var tooLarge *snapshot.TooLargeError
		if !errors.As(err, &tooLarge) {
			errs = append(errs, fmt.Errorf("run accepted run (%s): replace terminal snapshot: %w", req.runID, err))
		} else {
			// The terminal snapshot cannot be stored at its full size. The run
			// stays readable: the reduced snapshot drops only the worker answer
			// texts and records why.
			reduced := terminal.WithoutAnswers(tooLarge)
			if reducedErr := store.Replace(reduced); reducedErr != nil {
				errs = append(errs, fmt.Errorf("run accepted run (%s): replace terminal snapshot: %w", req.runID, reducedErr))
				cause := error(tooLarge)
				if writeErr := writeFailedTerminalSnapshot(observer, cause); writeErr != nil {
					errs = append(errs, writeErr)
				}
				_ = recorder.Finish(time.Now(), nil, cause)
				return joinSupervisorStartErrors(errs...)
			}
			stored = reduced
		}
	}
	// The finish line follows the terminal snapshot and carries the same
	// result document, so the record never reports a run settled before
	// its snapshot does.
	_ = recorder.Finish(time.Now(), stored.Result, nil)
	return joinSupervisorStartErrors(errs...)
}

// startRunRecord writes the start line of the run's record into the run's
// own directory, beside its snapshot, and returns its recorder: the start
// line's pid and creation time are this supervisor's. A record that cannot
// be started returns nil, on which every recorder method is a no-op. Record
// failures are dropped here and at Finish, never joined into the run's
// errors: a record problem must not fail the run, and a supervisor's stderr
// reaches nobody, so there is no one to warn.
func startRunRecord(req supervisorStartRequest) *runlog.Recorder {
	recorder, err := runlog.StartAt(filepath.Join(req.backgroundRoot, req.runID), req.runID, req.acceptedAt, req.workspace, req.tasks)
	if err != nil {
		return nil
	}
	return recorder
}

// observerFailures words the observer's recorded failures for the run that
// produced them, without losing the causes the observer already named.
func observerFailures(runID string, errs []error) []error {
	out := make([]error, 0, len(errs))
	for _, err := range errs {
		out = append(out, fmt.Errorf("run accepted run (%s): %w", runID, err))
	}
	return out
}

// writeFailedTerminalSnapshot persists a terminal Snapshot for a run whose
// result could not be carried into one — the controller returned nothing
// usable, or what it returned cannot name a snapshot. Every worker is
// reported as an error carrying the cause, under the status that cause
// derives. The observer whose run failed supplies the base snapshot and the
// launches already recorded, so nothing already durable is rewritten.
func writeFailedTerminalSnapshot(observer *supervisorRunObserver, cause error) error {
	running := observer.current()
	store := observer.store
	if store == nil {
		return fmt.Errorf("run accepted run (%s): replace failed terminal snapshot: no store", running.RunID)
	}
	terminal, err := running.Abandoned(cause, observer.launches(), time.Now().UTC())
	if err != nil {
		return fmt.Errorf("run accepted run (%s): build failed terminal snapshot: %w", running.RunID, err)
	}
	if err := store.Replace(terminal); err != nil {
		return fmt.Errorf("run accepted run (%s): replace failed terminal snapshot: %w", running.RunID, err)
	}
	return nil
}
