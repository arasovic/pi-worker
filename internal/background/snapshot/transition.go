package snapshot

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/gitchange"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
)

// The methods in this file are the only ways a run moves a snapshot forward.
// Each returns a new value and leaves its receiver alone, so State, Terminal,
// Status, Outcome and Result change together or not at all.

// Launch is what was observed when a worker process started.
type Launch struct {
	Process   ProcessIdentity
	StartedAt time.Time
}

// WorkerStarted returns the running snapshot in which worker id is running.
func (s Snapshot) WorkerStarted(id int, launch Launch) Snapshot {
	next := s.clone()
	next.State, next.Terminal, next.UpdatedAt = RunRunning, false, launch.StartedAt
	if w := next.worker(id); w != nil {
		w.State, w.StartedAt, w.Process = WorkerRunning, &launch.StartedAt, &launch.Process
		w.FinishedAt, w.Result = nil, nil
	}
	return next
}

// WorkerReported records a liveness report. It is false, and nothing changes,
// when worker id is not running.
func (s Snapshot) WorkerReported(id int, activity pi.Activity, at time.Time) (Snapshot, bool) {
	next := s.clone()
	w := next.worker(id)
	if w == nil || w.State != WorkerRunning {
		return s, false
	}
	w.Activity = &activity
	next.UpdatedAt = at
	return next, true
}

// Ending is what a controller run leaves behind.
type Ending struct {
	Result run.Result
	// Err is the error the controller returned. It decides the status and
	// outcome on its own, the way the CLI maps it to an exit code.
	Err error
	// Launches holds the observed launches by worker id. A worker without one
	// gets no start time and no process.
	Launches map[int]Launch
	At       time.Time
}

// Finished returns the terminal snapshot for one ending.
func (s Snapshot) Finished(end Ending) (Snapshot, error) {
	status, runError := end.status()
	if len(end.Result.Workers) != len(s.Workers) {
		return Snapshot{}, fmt.Errorf("controller returned %d worker results for %d workers", len(end.Result.Workers), len(s.Workers))
	}
	state, err := terminalRunState(status)
	if err != nil {
		return Snapshot{}, err
	}
	outcome := contracts.RunOutcome(status, runError)

	result := end.Result
	result.Status, result.Outcome = status, outcome
	// The controller leaves the worktree empty. A foreground run adds it
	// afterwards, so the stored result carries it too.
	if s.Worktree != nil {
		result.Worktree = &run.Worktree{Path: s.Worktree.Path, Branch: s.Worktree.Branch}
	}

	next := s.clone()
	next.State, next.Terminal, next.UpdatedAt = state, true, end.At
	next.Status, next.Outcome, next.Result = &status, &outcome, &result
	if end.Err != nil {
		next.Error = end.Err.Error()
	}
	for i := range next.Workers {
		if err := next.Workers[i].finish(&end.Result.Workers[i], end.Launches, end.At); err != nil {
			return Snapshot{}, fmt.Errorf("worker %d: %w", i+1, err)
		}
	}
	return next, nil
}

// finish records result on w. Start time and process come from the observed
// launch only; nothing is invented for a worker nobody saw start.
func (w *Worker) finish(result *pi.WorkerResult, launches map[int]Launch, at time.Time) error {
	state := WorkerState(result.Status)
	if !state.Terminal() {
		return fmt.Errorf("unexpected worker status %q", result.Status)
	}
	w.State, w.Result, w.FinishedAt = state, result, &at
	w.StartedAt, w.Process = nil, nil
	if launch, seen := launches[w.WorkerID]; seen {
		w.StartedAt, w.Process = &launch.StartedAt, &launch.Process
	}
	return nil
}

func (e Ending) status() (contracts.RunStatus, *contracts.RunError) {
	if e.Err == nil {
		return run.RunFailure(e.Result)
	}
	status := failedStatus(e.Err)
	kind := contracts.ErrorInternal
	switch status {
	case contracts.RunTimedOut:
		kind = contracts.ErrorTimeout
	case contracts.RunCancelled:
		kind = contracts.ErrorCancellation
	}
	return status, &contracts.RunError{Kind: kind, Message: e.Err.Error()}
}

// failedStatus is the run status the CLI reports for a controller error.
func failedStatus(err error) contracts.RunStatus {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return contracts.RunTimedOut
	case errors.Is(err, context.Canceled):
		return contracts.RunCancelled
	default:
		return contracts.RunFailed
	}
}

// terminalRunState refuses a status that would make an unreadable snapshot.
func terminalRunState(status contracts.RunStatus) (RunState, error) {
	switch state := RunState(status); state {
	case RunCompleted, RunPartial, RunFailed, RunTimedOut, RunCancelled:
		return state, nil
	default:
		return "", fmt.Errorf("unexpected run status %q", string(status))
	}
}

// Abandoned returns the terminal snapshot of a run that has no usable
// controller result. Every worker is an error carrying cause.
func (s Snapshot) Abandoned(cause error, launches map[int]Launch, at time.Time) (Snapshot, error) {
	message := "run ended without a controller result"
	if cause != nil {
		message = cause.Error()
	}
	// The result contract always carries changes, and writes when the request
	// declared them. git and leftoverProcesses need a measurement.
	result := run.Result{
		SchemaVersion: contracts.SchemaVersion,
		Status:        failedStatus(cause),
		Changes:       gitchange.OmittedMeasurementFailed(errors.New(message)),
		Workers:       make([]pi.WorkerResult, len(s.Workers)),
	}
	for i, w := range s.Workers {
		result.Workers[i] = pi.WorkerResult{Model: w.Task.Model, Status: pi.StatusError, Error: message}
		if w.Task.WritesDeclared {
			result.Writes = gitchange.SkippedManifestUnavailable()
		}
	}
	return s.Finished(Ending{Result: result, Err: cause, Launches: launches, At: at})
}

// WithoutAnswers returns a terminal snapshot small enough to store: the worker
// answer texts are dropped and Error says so. A completed run becomes an
// internal error. Any earlier problem keeps its status and outcome.
func (s Snapshot) WithoutAnswers(size *TooLargeError) Snapshot {
	next := s.clone()
	next.Error = fmt.Sprintf("result too large to store (%d bytes exceeds %d bytes); worker answer texts were dropped", size.Size, maxBytes)
	if s.Error != "" {
		next.Error = s.Error + "; " + next.Error
	}
	// The result pointees are shared with the controller's result, so each is
	// copied before its texts are cleared.
	for i := range next.Workers {
		if result := next.Workers[i].Result; result != nil {
			stripped := withoutAnswer(*result)
			next.Workers[i].Result = &stripped
		}
	}
	completed := s.Outcome != nil && *s.Outcome == contracts.OutcomeCompleted
	if s.Result != nil {
		result := *s.Result
		result.Workers = slices.Clone(result.Workers)
		for i := range result.Workers {
			result.Workers[i] = withoutAnswer(result.Workers[i])
		}
		if completed {
			result.Status, result.Outcome = contracts.RunFailed, contracts.OutcomeInternalError
		}
		next.Result = &result
	}
	if completed {
		status, outcome := contracts.RunFailed, contracts.OutcomeInternalError
		next.State, next.Status, next.Outcome = RunFailed, &status, &outcome
	}
	return next
}

func withoutAnswer(result pi.WorkerResult) pi.WorkerResult {
	result.Explanation, result.PartialExplanation = "", ""
	return result
}
