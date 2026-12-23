package pi

import (
	"context"
	"fmt"
	"io"
)

// Steering a turn that is in flight. No production caller uses it yet: the
// supervisor never sets WorkerRequest.Controls, and the worker host refuses a
// request that does.

// WorkerControlKind is the wire command of a control.
type WorkerControlKind string

const (
	WorkerControlSteer WorkerControlKind = "steer"
	WorkerControlAbort WorkerControlKind = "abort"
)

// WorkerControl asks for one control to be sent during a turn. Message is the
// steering text. Result must be an empty buffered channel and receives the one
// outcome of this control.
type WorkerControl struct {
	Kind    WorkerControlKind
	Message string
	Result  chan<- error
}

// Steer sends a message into the running turn.
func (c *rpcClient) Steer(ctx context.Context, message string) error {
	if message == "" {
		return errEmptySteer()
	}
	_, err := c.command(ctx, request{Type: requestSteer, Message: message})
	return err
}

// WaitSettledControlled is WaitSettled that also serves controls, one at a
// time: a request is written and answered before the next control is read. A
// turn that settles with a control pending still waits for its response. A
// closed channel only ends further controls. A pending control receives the
// error that ends the wait.
func (c *rpcClient) WaitSettledControlled(ctx context.Context, controls <-chan WorkerControl) error {
	wait := controlledWait{client: c, controls: controls}
	for !wait.finished() {
		if err := wait.step(ctx); err != nil {
			return err
		}
	}
	return c.endTurn(nil)
}

type controlledWait struct {
	client   *rpcClient
	controls <-chan WorkerControl
	pending  *pendingControl
}

type pendingControl struct {
	sent   sentRequest
	result chan<- error
}

func (w *controlledWait) finished() bool {
	return w.client.settled && w.pending == nil
}

// step takes in one frame or one control, or ends the wait with an error.
func (w *controlledWait) step(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return w.interrupted(err)
	}
	controls := w.controls
	if w.pending != nil {
		controls = nil
	} else if err := w.takeBuffered(); err != nil || w.finished() {
		// A frame already read comes before the next control.
		return err
	}
	select {
	case <-w.client.stop:
		return w.fail(frameError(io.ErrClosedPipe))
	case <-ctx.Done():
		return w.interrupted(ctx.Err())
	case read := <-w.client.frameResults:
		return w.take(read)
	case control, open := <-controls:
		if !open {
			w.controls = nil
			return nil
		}
		return w.start(control)
	}
}

// take handles one read of the RPC stream.
func (w *controlledWait) take(read frameReadResult) error {
	if read.err != nil {
		return w.fail(frameError(read.err))
	}
	response, err := w.client.handleFrame(read.frame)
	if err == nil && response != nil {
		err = w.resolve(response)
	}
	if err != nil {
		return w.fail(err)
	}
	return nil
}

func (w *controlledWait) takeBuffered() error {
	select {
	case read := <-w.client.frameResults:
		return w.take(read)
	default:
		return nil
	}
}

// start writes one control's request, unless a frame that became ready together
// with the control ends the turn first.
func (w *controlledWait) start(control WorkerControl) error {
	if err := w.takeBuffered(); err != nil || w.finished() {
		return err
	}
	if err := validateResult(control.Result); err != nil {
		return w.client.endTurn(err)
	}
	sent, err := w.client.sendControl(control)
	if err != nil {
		// Nothing is pending, so the wait goes on.
		control.Result <- err
		return nil
	}
	w.pending = &pendingControl{sent: sent, result: control.Result}
	return nil
}

// resolve gives the pending control the outcome in response.
func (w *controlledWait) resolve(response *wireResponse) error {
	if w.pending == nil {
		return errUnexpectedResponse()
	}
	if err := w.client.answer(w.pending.sent, response); err != nil {
		return err
	}
	var outcome error
	if !*response.Success {
		outcome = typedRequestRejection(w.pending.sent.kind, response)
	}
	w.settlePending(outcome)
	return nil
}

// fail ends the wait and the turn with err.
func (w *controlledWait) fail(err error) error {
	w.settlePending(err)
	return w.client.endTurn(err)
}

// interrupted is the caller ending the wait while the turn still runs.
func (w *controlledWait) interrupted(err error) error {
	w.settlePending(err)
	return err
}

func (w *controlledWait) settlePending(outcome error) {
	if w.pending == nil {
		return
	}
	w.pending.result <- outcome
	w.pending = nil
}

// sendControl writes the request for one control. Nothing is written for a
// control that is not valid.
func (c *rpcClient) sendControl(control WorkerControl) (sentRequest, error) {
	switch control.Kind {
	case WorkerControlSteer:
		if control.Message == "" {
			return sentRequest{}, errEmptySteer()
		}
		return c.send(request{Type: requestSteer, Message: control.Message})
	case WorkerControlAbort:
		return c.send(request{Type: requestAbort})
	default:
		return sentRequest{}, &TaskError{Message: fmt.Sprintf("unknown worker control kind %q", control.Kind)}
	}
}

func errEmptySteer() error {
	return &TaskError{Message: "steer message must be non-empty"}
}

// validateResult refuses a result channel that a send could block on.
func validateResult(result chan<- error) error {
	switch {
	case result == nil:
		return &TaskError{Message: "WorkerControl.Result channel is nil"}
	case cap(result) == 0:
		return &TaskError{Message: "WorkerControl.Result channel is not buffered"}
	case len(result) != 0:
		return &TaskError{Message: "WorkerControl.Result channel is not empty"}
	}
	return nil
}
