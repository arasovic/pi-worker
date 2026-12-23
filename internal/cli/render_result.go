package cli

import (
	"fmt"

	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
)

// runOutcome is the word and the exit code of a result, from one decision.
func runOutcome(result run.Result) (contracts.Outcome, int) {
	status, runError := run.RunFailure(result)
	return contracts.RunOutcome(status, runError), contracts.ExitCode(status, runError)
}

// finishedExitCode is the code of a terminal snapshot. The stored outcome is
// the supervisor's decision and may rest on an error the result does not show,
// so it is not derived again from the result.
func finishedExitCode(snap snapshot.Snapshot) int {
	switch {
	case snap.Outcome != nil:
		return contracts.OutcomeExitCode(*snap.Outcome)
	case snap.Result != nil:
		_, code := runOutcome(*snap.Result)
		return code
	case snap.Status != nil:
		return contracts.ExitCode(*snap.Status, nil)
	default:
		return exitInternal
	}
}

// printFinished prints a finished run as the waiting "run" does and returns the
// run's exit code.
func (a *app) printFinished(snap snapshot.Snapshot, format outputFormat) int {
	a.printRunError(snap)
	if snap.Result != nil {
		if code := a.printResult(*snap.Result, format); code != exitOK {
			return code
		}
	}
	return finishedExitCode(snap)
}

// printRunError prints the run-level error of a finished run.
func (a *app) printRunError(snap snapshot.Snapshot) {
	if snap.Error != "" {
		fmt.Fprintf(a.stderr, "pi-worker: %s\n", snap.Error)
	}
}

// printResult prints a result whose outcome is set: the document, with one
// stderr line per failing worker, or else the human summary. The worker
// warnings come first in both. It returns non-zero only if the document could
// not be encoded.
func (a *app) printResult(result run.Result, format outputFormat) int {
	if format == humanOutput {
		a.printSummary(result)
		return exitOK
	}
	a.printWorkerWarnings(result)
	if code := a.printJSON("result", result); code != exitOK {
		return code
	}
	if _, code := runOutcome(result); code != exitOK {
		for i, worker := range result.Workers {
			if worker.Status != pi.StatusCompleted && worker.Error != "" {
				fmt.Fprintf(a.stderr, "pi-worker: worker %d: %s\n", i+1, worker.Error)
			}
		}
	}
	return exitOK
}

// printSummary prints the human summary of a finished run: the worker warnings,
// one line per worker, the run-level checks and the outcome.
func (a *app) printSummary(result run.Result) {
	a.printWorkerWarnings(result)
	for i, worker := range result.Workers {
		a.printWorker(i+1, worker)
	}
	a.printChecks(result)
	fmt.Fprintf(a.stdout, "outcome=%s\n", result.Outcome)
}

func (a *app) printWorkerWarnings(result run.Result) {
	for i, worker := range result.Workers {
		if worker.Warning != "" {
			fmt.Fprintf(a.stderr, "pi-worker: worker %d: %s\n", i+1, worker.Warning)
		}
	}
}

// printWorker prints the answer of a completed worker on stdout, and else the
// reason on stderr. Text produced before an early end goes to stdout in full,
// marked (incomplete) so that it does not read as a finished answer.
func (a *app) printWorker(number int, worker pi.WorkerResult) {
	label := fmt.Sprintf("worker %d", number)
	if worker.ThinkingLevel != "" {
		label = fmt.Sprintf("worker %d [model=%s thinking=%s]", number, worker.Model, worker.ThinkingLevel)
	}
	if worker.Status == pi.StatusCompleted {
		fmt.Fprintf(a.stdout, "%s: %s\n", label, worker.Explanation)
		return
	}
	message := worker.Error
	if message == "" {
		message = worker.Explanation
	}
	if message == "" {
		message = fmt.Sprintf("status %q", worker.Status)
	}
	fmt.Fprintf(a.stderr, "pi-worker: %s: %s\n", label, message)
	if worker.PartialExplanation != "" {
		fmt.Fprintf(a.stdout, "%s (incomplete): %s\n", label, worker.PartialExplanation)
	}
}

// printChecks prints the run-level lines of a result: verification, git state,
// changes, write check and leftover processes. Verdicts go to stdout, what
// failed or needs attention to stderr.
func (a *app) printChecks(result run.Result) {
	if result.Verification != nil {
		printVerification(result.Verification, a.stdout, a.stderr)
	}
	if result.Git != nil {
		printGitChange(result.Git, a.stderr)
	}
	if result.Changes != nil {
		printChanges(result.Changes, a.stdout)
	}
	if writes := result.Writes; writes != nil {
		if writes.Skipped == "" && writes.UndeclaredCount > 0 {
			printWrites(writes, a.stderr)
		} else {
			printWrites(writes, a.stdout)
		}
	}
	printRunLeftovers(result.LeftoverProcesses, a.stderr)
}
