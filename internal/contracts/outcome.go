package contracts

// Outcome is the exit code of a run in one word. It also tells a partial run
// from a failed one, which share a code.
type Outcome string

const (
	OutcomeCompleted Outcome = "completed"
	// OutcomeUsage is never in a result document, because a usage error ends
	// the command before there is a run.
	OutcomeUsage              Outcome = "usage"
	OutcomeWorkersUnavailable Outcome = "workers-unavailable"
	OutcomeUndeclaredWrites   Outcome = "undeclared-writes"
	OutcomeTaskFailed         Outcome = "task-failed"
	OutcomePartial            Outcome = "partial"
	OutcomeVerificationFailed Outcome = "verification-failed"
	OutcomeTimeout            Outcome = "timeout"
	OutcomeCancelled          Outcome = "cancelled"
	OutcomeInternalError      Outcome = "internal-error"
)

// RunOutcome names how a run ended. An error decides it, and the status only
// when there is none.
func RunOutcome(status RunStatus, runError *RunError) Outcome {
	if runError != nil {
		return errorOutcome(status, runError.Kind)
	}
	switch status {
	case RunCompleted:
		return OutcomeCompleted
	case RunPartial:
		return OutcomePartial
	case RunFailed:
		return OutcomeTaskFailed
	case RunTimedOut:
		return OutcomeTimeout
	case RunCancelled:
		return OutcomeCancelled
	default:
		return OutcomeInternalError
	}
}

func errorOutcome(status RunStatus, kind ErrorKind) Outcome {
	switch kind {
	case ErrorUsage:
		return OutcomeUsage
	case ErrorReadiness:
		return OutcomeWorkersUnavailable
	case ErrorPolicy:
		return OutcomeUndeclaredWrites
	case ErrorTask:
		if status == RunPartial {
			return OutcomePartial
		}
		return OutcomeTaskFailed
	case ErrorVerification:
		return OutcomeVerificationFailed
	case ErrorTimeout:
		return OutcomeTimeout
	case ErrorCancellation:
		return OutcomeCancelled
	default:
		return OutcomeInternalError
	}
}

// ExitCode is the process exit code of a run that ended this way.
func ExitCode(status RunStatus, runError *RunError) int {
	return OutcomeExitCode(RunOutcome(status, runError))
}

// OutcomeExitCode is the exit code an outcome stands for. A reader that has only
// a stored outcome exits with it as the run itself did.
func OutcomeExitCode(outcome Outcome) int {
	switch outcome {
	case OutcomeCompleted:
		return 0
	case OutcomeUsage:
		return 2
	case OutcomeWorkersUnavailable:
		return 3
	case OutcomeUndeclaredWrites:
		return 4
	case OutcomeTaskFailed, OutcomePartial:
		return 5
	case OutcomeVerificationFailed:
		return 6
	case OutcomeTimeout:
		return 7
	case OutcomeCancelled:
		return 8
	default:
		return 9
	}
}
