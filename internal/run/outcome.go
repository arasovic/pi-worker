package run

import (
	"context"
	"errors"

	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/pi"
)

// RunFailure is the one place that names why a run failed, from the fields of
// its result. The CLI and the background supervisor both derive their outcome
// from it, so they cannot disagree. The worker outcomes come first. Only a
// completed run is then judged by its write check and last by verification,
// because breaking the write contract matters more than failing tests. A
// skipped write check is no violation. The status still describes only the
// workers.
func RunFailure(result Result) (contracts.RunStatus, *contracts.RunError) {
	var kind contracts.ErrorKind
	switch {
	case result.Status == contracts.RunTimedOut:
		kind = contracts.ErrorTimeout
	case result.Status == contracts.RunCancelled:
		kind = contracts.ErrorCancellation
	case result.Status != contracts.RunCompleted:
		kind = workerFailureKind(result.Workers)
	case result.Writes != nil && result.Writes.Skipped == "" && result.Writes.UndeclaredCount > 0:
		kind = contracts.ErrorPolicy
	case result.Verification != nil && result.Verification.ExitCode != 0:
		kind = contracts.ErrorVerification
	default:
		return result.Status, nil
	}
	return result.Status, &contracts.RunError{Kind: kind}
}

// workerFailureKind is readiness when no worker could start, internal when none
// succeeded and one broke, and task otherwise.
func workerFailureKind(workers []pi.WorkerResult) contracts.ErrorKind {
	count := make(map[pi.Status]int)
	for _, worker := range workers {
		count[worker.Status]++
	}
	switch {
	case count[pi.StatusUnavailable] == len(workers):
		return contracts.ErrorReadiness
	case count[pi.StatusCompleted] == 0 && count[pi.StatusError] > 0:
		return contracts.ErrorInternal
	default:
		return contracts.ErrorTask
	}
}

// aggregateStatus is the status of a run whose workers all returned. The end of
// the run's context outranks what the workers reported.
func aggregateStatus(ctx context.Context, workers []pi.WorkerResult) contracts.RunStatus {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return contracts.RunTimedOut
	case errors.Is(ctx.Err(), context.Canceled):
		return contracts.RunCancelled
	}
	completed := 0
	allTimedOut := true
	for _, worker := range workers {
		if worker.Status == pi.StatusCompleted {
			completed++
		}
		if worker.Status != pi.StatusTimedOut {
			allTimedOut = false
		}
	}
	switch {
	case completed == len(workers):
		return contracts.RunCompleted
	case completed > 0:
		return contracts.RunPartial
	case len(workers) > 0 && allTimedOut:
		return contracts.RunTimedOut
	default:
		return contracts.RunFailed
	}
}
