package workerhost

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/arasovic/pi-worker/internal/pi"
)

// reason is why a host is expected to end without a result. It gives the status
// and the start of the error of the result that stands in for the missing one.
type reason struct {
	status pi.Status
	head   string
	cause  error
}

func hostFailure(cause error) reason {
	return reason{status: pi.StatusError, head: "worker failure", cause: cause}
}

// endedByContext classifies an ended context the way pi.Worker does.
func endedByContext(ctx context.Context) reason {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return reason{status: pi.StatusTimedOut, head: "timed out", cause: ctx.Err()}
	}
	return reason{status: pi.StatusCancelled, head: "cancelled", cause: ctx.Err()}
}

// hostEnd is how a host that sent no result ended. Only after exitedCleanly is
// its Pi known to be cleaned up.
type hostEnd int

const (
	exitedCleanly hostEnd = iota
	exitedAbnormally
	killed
	unkillable // the kill failed, so the host may still be running
)

// reap waits for the host to exit, and kills it when it does not within the
// bound.
func (c *conversation) reap() hostEnd {
	waited := make(chan error, 1)
	go func() { waited <- c.host.Wait() }()
	select {
	case err := <-waited:
		if err != nil {
			return exitedAbnormally
		}
		return exitedCleanly
	case <-time.After(c.bound):
		if c.host.Kill() != nil {
			// Wait returns only when the child exits, so it is not waited for.
			// Known limit: one goroutine stays parked per unkillable host until it exits.
			return unkillable
		}
		<-waited //nolint:errcheck // a killed host always reports an error
		return killed
	}
}

// kill ends a draining host that outlived the bound, and waits for the pending
// Receive.
func (c *conversation) kill(frames <-chan received) hostEnd {
	end := killed
	if c.host.Kill() != nil {
		// The host lives on and may never write again. Only closing our end
		// of the pipe releases the Receive.
		_ = c.host.AbortReceive()
		end = unkillable
	}
	<-frames
	return end
}

// noResult is the result for a host that ended without sending one. It is never
// a success.
func (c *conversation) noResult(end hostEnd) pi.WorkerResult {
	msg := fmt.Sprintf("%s: %v", c.why.head, c.why.cause)
	switch end {
	case killed:
		msg += fmt.Sprintf("; worker host was force-killed after %s before reporting a terminal result; its Pi cleanup outcome is uncertain", c.bound)
	case unkillable:
		msg += fmt.Sprintf("; worker host could not be killed after %s and may still be running; its Pi cleanup outcome is uncertain", c.bound)
	case exitedAbnormally:
		msg += "; worker host exited abnormally before reporting a terminal result; its Pi cleanup outcome is uncertain"
	default:
		msg += "; worker host exited before reporting a terminal result"
	}
	return pi.WorkerResult{Model: c.req.Model, Status: c.why.status, Error: msg}
}
