package run

import (
	"testing"

	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/gitchange"
	"github.com/arasovic/pi-worker/internal/pi"
)

// TestRunFailurePrecedence pins which failure names a run that has several.
func TestRunFailurePrecedence(t *testing.T) {
	violation := &gitchange.WriteCheck{Undeclared: []string{"stray"}, UndeclaredCount: 1}
	failedCheck := &Verification{ExitCode: 3}
	workers := func(statuses ...pi.Status) (result []pi.WorkerResult) {
		for _, status := range statuses {
			result = append(result, pi.WorkerResult{Status: status})
		}
		return result
	}
	for _, test := range []struct {
		status  contracts.RunStatus
		workers []pi.WorkerResult
		writes  *gitchange.WriteCheck
		verify  *Verification
		code    int
		outcome contracts.Outcome
	}{
		{status: contracts.RunCompleted, writes: &gitchange.WriteCheck{}, verify: &Verification{}, code: 0, outcome: contracts.OutcomeCompleted},
		{status: contracts.RunCompleted, writes: &gitchange.WriteCheck{Skipped: "unknown", UndeclaredCount: 1}, code: 0, outcome: contracts.OutcomeCompleted},
		{status: contracts.RunCompleted, writes: violation, verify: failedCheck, code: 4, outcome: contracts.OutcomeUndeclaredWrites},
		{status: contracts.RunCompleted, verify: failedCheck, code: 6, outcome: contracts.OutcomeVerificationFailed},
		{status: contracts.RunTimedOut, writes: violation, verify: failedCheck, code: 7, outcome: contracts.OutcomeTimeout},
		{status: contracts.RunCancelled, writes: violation, verify: failedCheck, code: 8, outcome: contracts.OutcomeCancelled},
		{status: contracts.RunPartial, workers: workers(pi.StatusCompleted, pi.StatusError), writes: violation, code: 5, outcome: contracts.OutcomePartial},
		{status: contracts.RunFailed, workers: workers(pi.StatusFailed, pi.StatusUnavailable), writes: violation, code: 5, outcome: contracts.OutcomeTaskFailed},
		{status: contracts.RunFailed, workers: workers(pi.StatusUnavailable, pi.StatusUnavailable), verify: failedCheck, code: 3, outcome: contracts.OutcomeWorkersUnavailable},
		{status: contracts.RunFailed, workers: workers(pi.StatusUnavailable, pi.StatusError), code: 9, outcome: contracts.OutcomeInternalError},
	} {
		status, runError := RunFailure(Result{Status: test.status, Workers: test.workers, Writes: test.writes, Verification: test.verify})
		if outcome, code := contracts.RunOutcome(status, runError), contracts.ExitCode(status, runError); outcome != test.outcome || code != test.code {
			t.Errorf("%s, %v, %+v, %+v: outcome, code = %s, %d, want %s, %d", test.status, test.workers, test.writes, test.verify, outcome, code, test.outcome, test.code)
		}
	}
}
