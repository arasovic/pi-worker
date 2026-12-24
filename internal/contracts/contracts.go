// Package contracts holds the words and numbers a caller of pi-worker relies
// on: the schema version, the run status, the outcome and the exit code.
package contracts

// SchemaVersion versions the result document of a run.
const SchemaVersion = 1

// RunStatus says how the workers of a run ended, taken together.
type RunStatus string

const (
	RunCompleted RunStatus = "completed"
	RunPartial   RunStatus = "partial" // some workers completed, others did not
	RunFailed    RunStatus = "failed"
	RunTimedOut  RunStatus = "timed-out"
	RunCancelled RunStatus = "cancelled"
)

// ErrorKind says what made a run fail.
type ErrorKind string

const (
	ErrorUsage        ErrorKind = "usage"
	ErrorReadiness    ErrorKind = "readiness"
	ErrorPolicy       ErrorKind = "policy" // the run broke its write declaration
	ErrorTask         ErrorKind = "task"
	ErrorVerification ErrorKind = "verification"
	ErrorTimeout      ErrorKind = "timeout"
	ErrorCancellation ErrorKind = "cancellation"
	ErrorInternal     ErrorKind = "internal"
)

// RunError is the failure of a run. A run that has one did not succeed,
// whatever its status says.
type RunError struct {
	Kind    ErrorKind `json:"kind"`
	Message string    `json:"message"`
}
