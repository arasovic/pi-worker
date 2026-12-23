package contracts

import "testing"

// The outcome words are spelled out here because records and JSON carry them.
func TestAnEndOfRunGivesAnExitCodeAndAnOutcomeWord(t *testing.T) {
	for _, tc := range []struct {
		status  RunStatus
		kind    ErrorKind
		code    int
		outcome Outcome
	}{
		{RunCompleted, "", 0, "completed"},
		{RunPartial, "", 5, "partial"},
		{RunFailed, "", 5, "task-failed"},
		{RunTimedOut, "", 7, "timeout"},
		{RunCancelled, "", 8, "cancelled"},
		{"other", "", 9, "internal-error"},
		// An error decides, whatever the status says.
		{RunCompleted, ErrorUsage, 2, "usage"},
		{RunFailed, ErrorReadiness, 3, "workers-unavailable"},
		{RunCompleted, ErrorPolicy, 4, "undeclared-writes"},
		{RunFailed, ErrorTask, 5, "task-failed"},
		{RunPartial, ErrorTask, 5, "partial"},
		{RunCompleted, ErrorVerification, 6, "verification-failed"},
		{RunFailed, ErrorTimeout, 7, "timeout"},
		{RunFailed, ErrorCancellation, 8, "cancelled"},
		{RunCompleted, ErrorInternal, 9, "internal-error"},
		{RunFailed, "other", 9, "internal-error"},
	} {
		var runError *RunError
		if tc.kind != "" {
			runError = &RunError{Kind: tc.kind}
		}
		code, outcome := ExitCode(tc.status, runError), RunOutcome(tc.status, runError)
		if code != tc.code || outcome != tc.outcome {
			t.Errorf("status %q, error %q: exit %d, outcome %q, want %d, %q", tc.status, tc.kind, code, outcome, tc.code, tc.outcome)
		}
	}
}
