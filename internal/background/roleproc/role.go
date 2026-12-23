// Package roleproc runs this binary again in a private role, with private pipes
// to it, and exchanges length-prefixed frames over them.
package roleproc

import "errors"

// Role is the private argument that makes the binary run as a role child.
type Role string

// The roles this binary can be started in.
const (
	Supervisor Role = "__pi-worker-background-supervisor"
	WorkerHost Role = "__pi-worker-background-worker-host"
)

func (r Role) valid() bool { return r == Supervisor || r == WorkerHost }

// ErrUnsupported reports a platform where no role process can start.
var ErrUnsupported = errors.New("process role communication unsupported")

// Exit codes of a role child. Each failure has its own code, and all stay
// below 128, where the codes for a death by signal start.
const (
	// ExitSucceeded means the child put its terminal result on the wire.
	ExitSucceeded = 0
	// ExitExchangeFailed means the child opened its pipes and then failed the
	// exchange.
	ExitExchangeFailed = 71
	// ExitUnsupportedPlatform means this platform can never host a role.
	ExitUnsupportedPlatform = 78
	// ExitExecutableUnavailable means the child could not resolve its own
	// program path to start children of its own.
	ExitExecutableUnavailable = 79
	// ExitRunFailed means an accepted run did not reach a durable terminal
	// snapshot.
	ExitRunFailed = 83
	// ExitPipesUnavailable means the inherited pipes could not be opened.
	ExitPipesUnavailable = 94
)
