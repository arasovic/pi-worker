package workerhost

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/pi"
)

// execute starts one host, hands it payload and returns its result.
func (a *Adapter) execute(ctx context.Context, req pi.WorkerRequest, payload []byte) pi.WorkerResult {
	host, err := a.start(a.config.RoleExecutable, roleproc.WorkerHost, nil)
	if err != nil {
		return failed(req.Model, pi.StatusUnavailable, "start worker host: %v", err)
	}
	// Every path below waits for the host first, so this does not kill one
	// that is still cleaning up its Pi.
	defer func() { _ = host.Close() }()
	c := &conversation{host: host, req: req, bound: a.cleanupBound}
	if !c.send(ctx, payload) {
		return c.noResult(c.reap())
	}
	return c.receive(ctx)
}

// conversation is the parent's side of the exchange with one host. It is
// draining once it expects the host to end without doing more work.
type conversation struct {
	host  *roleproc.Process
	req   pi.WorkerRequest
	bound time.Duration

	why        reason           // why the host is draining
	deadline   <-chan time.Time // non-nil once draining
	distrusted bool             // a malformed frame arrived, so no result counts
}

// send delivers the request. When it cannot, it tells the host that its owner is
// gone, records why and reports false.
func (c *conversation) send(ctx context.Context, payload []byte) bool {
	sent := make(chan error, 1)
	go func() { sent <- c.host.Send(payload) }()
	select {
	case <-ctx.Done():
		// Closing ownership lets the host clean up. Close would kill it first.
		_ = c.host.CloseOwnership()
		c.why = endedByContext(ctx)
		select {
		case <-sent: //nolint:errcheck // the context has already decided the outcome
		case <-time.After(c.bound):
		}
		return false
	case err := <-sent:
		if err != nil {
			_ = c.host.CloseOwnership()
			c.why = hostFailure(fmt.Errorf("send worker host request frame: %w", err))
			return false
		}
	}
	// The host reads one request. Closing the pipe cancels nothing.
	_ = c.host.CloseRequest()
	return true
}

type received struct {
	data []byte
	err  error
}

// receive reads frames until the host's one result. Exactly one Receive is in
// flight at each turn of the loop, and every return has waited for it.
func (c *conversation) receive(ctx context.Context) pi.WorkerResult {
	frames := make(chan received, 1)
	next := func() {
		go func() {
			data, err := c.host.Receive()
			frames <- received{data, err}
		}()
	}
	next()
	ctxDone := ctx.Done()
	for {
		select {
		case <-ctxDone:
			ctxDone = nil
			c.interrupt(ctx)
		case <-c.deadline:
			return c.noResult(c.kill(frames))
		case in := <-frames:
			if result, done := c.handle(in); done {
				return result
			}
			next()
		}
	}
}

// interrupt drains the host because ctx ended. On a deadline the host times out
// by itself and reports it, so only a cancellation has to be passed on.
func (c *conversation) interrupt(ctx context.Context) {
	if errors.Is(ctx.Err(), context.Canceled) {
		_ = c.host.CloseOwnership()
	}
	c.drain(endedByContext(ctx))
}

// handle takes what one Receive returned. done reports that result ends the
// exchange.
func (c *conversation) handle(in received) (result pi.WorkerResult, done bool) {
	if in.err != nil {
		// The stream ended before a result, so none will come.
		if !c.draining() {
			_ = c.host.CloseOwnership()
			c.why = hostFailure(fmt.Errorf("read worker host response: %w", in.err))
		}
		return c.noResult(c.reap()), true
	}
	frame, err := decodeResponse(in.data)
	switch {
	case err != nil && c.draining():
		// A bad frame from a draining host ends the wait for a result.
		return c.noResult(c.reap()), true
	case err != nil:
		// The host may still be running Pi, so it gets the bound to clean up.
		c.distrusted = true
		_ = c.host.CloseOwnership()
		c.drain(hostFailure(fmt.Errorf("decode worker host response frame: %w", err)))
	case frame.kind == frameResult && !c.distrusted:
		// The host sends its result after its own cleanup. Killing one that
		// then lingers changes nothing.
		_ = c.reap()
		return frame.result, true
	default:
		c.observe(frame)
	}
	return pi.WorkerResult{}, false
}

// observe passes a progress frame on to the caller. A result that arrives here
// is from a distrusted host and is dropped.
func (c *conversation) observe(frame response) {
	switch {
	case frame.kind == frameProcessStart && c.req.OnProcessStart != nil:
		c.req.OnProcessStart(frame.workerID, frame.pid)
	case frame.kind == frameActivity && c.req.OnActivity != nil:
		c.req.OnActivity(frame.workerID, frame.activity)
	}
}

func (c *conversation) draining() bool { return c.deadline != nil }

// drain gives the host the bound, from now, to end. The result reports the
// first reason.
func (c *conversation) drain(why reason) {
	if !c.draining() {
		c.why = why
	}
	c.deadline = time.After(c.bound)
}
