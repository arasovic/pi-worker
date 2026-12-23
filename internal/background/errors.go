package background

import "fmt"

// SupervisorUnavailableError reports a run that is not terminal and whose
// supervisor cannot be shown to be there. No signal was sent.
type SupervisorUnavailableError struct {
	PID    int
	Reason error
}

func (e *SupervisorUnavailableError) Error() string {
	if e == nil {
		return "background supervisor is no longer there"
	}
	return fmt.Sprintf("background supervisor is no longer there (pid %d: %v)", e.PID, e.Reason)
}

// SupervisorSignalError reports a SIGTERM that could not be delivered to the
// supervisor.
type SupervisorSignalError struct {
	PID int
	Err error
}

func (e *SupervisorSignalError) Error() string {
	if e == nil {
		return "background supervisor signal failed"
	}
	return fmt.Sprintf("background supervisor signal failed to pid %d: %v", e.PID, e.Err)
}

func (e *SupervisorSignalError) Unwrap() error { return e.Err }
