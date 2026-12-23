// Package roleproc runs this binary again in a private role, with private
// pipes to it, and exchanges length-prefixed frames over them.
package roleproc

import "errors"

var ErrUnsupported = errors.New("process role communication unsupported")

// Role identifies one side in the supervisor–worker process relationship.
type Role string

const (
	Supervisor Role = "__pi-worker-background-supervisor"
	WorkerHost Role = "__pi-worker-background-worker-host"
)

// validRole reports whether r is one of the defined role constants.
func validRole(r Role) bool {
	return r == Supervisor || r == WorkerHost
}

// Role-child exit codes. A role child's observable result is its exit
// code plus the diagnostics on its stderr, so each way a child can fail
// gets its own code and no code is reused for a different failure. They
// stay below 128: a signal death is reported as 128+signal, and a role
// code must never be mistaken for one.
const (
	// roleExitSucceeded is the code of a child that completed its
	// exchange and put its terminal result on the wire.
	ExitSucceeded = 0
	// roleExitPipesUnavailable reports that the inherited role transport
	// descriptors could not be opened, so no exchange was ever possible.
	ExitPipesUnavailable = 94
	// roleExitExchangeFailed reports that the child opened its transport
	// and then failed the exchange itself.
	ExitExchangeFailed = 71
	// roleExitExecutableUnavailable reports a child that accepted its
	// exchange and then could not resolve its own program path, so it
	// has no role executable to spawn its own children with.
	ExitExecutableUnavailable = 79
	// roleExitRunFailed reports a supervisor child whose accepted run did
	// not reach a durable terminal snapshot.
	ExitRunFailed = 83
	// roleExitUnsupportedPlatform reports a private role token on a
	// platform where no role process can start at all. It is outside
	// every code any role child or CLI path already uses, so a parent
	// can tell "this platform can never host a role" from a child that
	// failed its own exchange.
	ExitUnsupportedPlatform = 78
)
