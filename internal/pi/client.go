package pi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"time"
)

const eventAgentSettled = "agent_settled"

// eventHandler receives every non-response frame. A handler error is a protocol
// violation and fails the client.
type eventHandler interface {
	OnEvent(rpcEvent) error
}

// eventHandlers passes each event to several handlers in order.
type eventHandlers []eventHandler

func (h eventHandlers) OnEvent(event rpcEvent) error {
	for _, handler := range h {
		if err := handler.OnEvent(event); err != nil {
			return err
		}
	}
	return nil
}

// rpcClient speaks Pi's JSONL RPC. It is single-flight. One goroutine sends one
// request at a time, and events arrive between a request and its response.
type rpcClient struct {
	in      *frameReader
	out     *frameWriter
	handler eventHandler
	debug   *WorkerScope
	trace   eventTrace
	nextID  int

	// awaitingSettled is set by Prompt and says an agent_settled event is due,
	// and settled says it came. The first stays set when a wait ends with its
	// context, so that a wait after an abort still sees the turn settle.
	awaitingSettled bool
	settled         bool

	frameResults chan frameReadResult
	stop         chan struct{}
	done         chan struct{}
	reader       io.ReadCloser
	closeOnce    sync.Once
	closeErr     error
}

// frameReadResult is one read of the RPC stream, passed from the pump goroutine
// to the driving one.
type frameReadResult struct {
	frame []byte
	err   error
}

// newRPCClient starts reading stdout. Close stops it.
func newRPCClient(stdin io.Writer, stdout io.ReadCloser, handler eventHandler, debug *WorkerScope) *rpcClient {
	client := &rpcClient{
		in:           newFrameReader(stdout, maxFrameBytes),
		out:          newFrameWriter(stdin),
		handler:      handler,
		debug:        debug,
		trace:        eventTrace{debug: debug},
		frameResults: make(chan frameReadResult, 1),
		stop:         make(chan struct{}),
		done:         make(chan struct{}),
		reader:       stdout,
	}
	go client.pumpFrames()
	return client
}

// Close stops the frame pump and closes the reader, so that the pump can exit.
func (c *rpcClient) Close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		close(c.stop)
		c.closeErr = c.reader.Close()
		<-c.done
	})
	return c.closeErr
}

func (c *rpcClient) pumpFrames() {
	defer close(c.done)
	for {
		frame, err := c.in.ReadFrame()
		select {
		case <-c.stop:
			return
		case c.frameResults <- frameReadResult{frame: frame, err: err}:
		}
		if err != nil {
			return
		}
	}
}

// nextFrame returns the next frame, the stream's error, or ctx's.
func (c *rpcClient) nextFrame(ctx context.Context) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case <-c.stop:
		return nil, io.ErrClosedPipe
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-c.frameResults:
		return result.frame, result.err
	}
}

// handleFrame returns a response frame. Any other frame is an event, which is
// handled here and returns a nil response.
func (c *rpcClient) handleFrame(frame []byte) (*wireResponse, error) {
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(frame, &head); err != nil {
		return nil, newProtocolError("malformed frame: %v", err)
	}
	switch head.Type {
	case "":
		return nil, newProtocolError("frame missing type")
	case "response":
		var response wireResponse
		if err := json.Unmarshal(frame, &response); err != nil {
			return nil, newProtocolError("malformed response frame: %v", err)
		}
		if response.Success == nil {
			return nil, newProtocolError("response missing success field")
		}
		return &response, nil
	default:
		return nil, c.handleEvent(head.Type, frame)
	}
}

func (c *rpcClient) handleEvent(eventType string, frame []byte) error {
	// A settlement that no prompt is waiting for is passed on but changes nothing.
	switch {
	case eventType != eventAgentSettled:
		c.trace.event(eventType, frame)
	case c.awaitingSettled && !c.settled:
		c.settled = true
		c.trace.event(eventType, frame)
	}
	if c.handler == nil {
		return nil
	}
	if err := c.handler.OnEvent(rpcEvent{Type: eventType, Raw: append(json.RawMessage(nil), frame...)}); err != nil {
		return newProtocolError("event handler rejected %q event: %v", eventType, err)
	}
	return nil
}

// sentRequest is a request on the wire whose response has not arrived.
type sentRequest struct {
	id, kind string
	started  time.Duration
}

// send writes one request. Only the documented types can leave the process.
func (c *rpcClient) send(req request) (sentRequest, error) {
	if !allowedRequestTypes[req.Type] {
		return sentRequest{}, fmt.Errorf("disallowed rpc request type %q", req.Type)
	}
	c.nextID++
	req.ID = "r" + strconv.Itoa(c.nextID)
	sent := sentRequest{id: req.ID, kind: req.Type, started: c.debug.Elapsed()}
	c.debug.Log("rpc="+sent.kind, debugStarted)
	if err := c.out.WriteFrame(req); err != nil {
		return sentRequest{}, c.failRPC(sent, newTransportError(err))
	}
	return sent, nil
}

// answer checks that response answers sent and logs how the call went. Request
// ids are only for correlation and are never logged.
func (c *rpcClient) answer(sent sentRequest, response *wireResponse) error {
	if response.ID != sent.id {
		return newProtocolError("response for unknown request id %q (expected %q)", response.ID, sent.id)
	}
	if response.Command != sent.kind {
		return newProtocolError("response command %q does not match request type %q", response.Command, sent.kind)
	}
	outcome := debugCompleted
	if !*response.Success {
		outcome = debugFailed
	}
	c.logRPC(sent, outcome)
	return nil
}

// roundTrip sends one request and returns its response, handling the events
// that arrive first. A rejection is a response, not an error.
func (c *rpcClient) roundTrip(ctx context.Context, req request) (*wireResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sent, err := c.send(req)
	if err != nil {
		return nil, err
	}
	for {
		frame, err := c.nextFrame(ctx)
		if err != nil {
			if !isContextError(err) {
				err = frameError(err)
			}
			return nil, c.failRPC(sent, err)
		}
		response, err := c.handleFrame(frame)
		if err != nil {
			return nil, c.failRPC(sent, err)
		}
		if response == nil {
			continue
		}
		if err := c.answer(sent, response); err != nil {
			return nil, c.failRPC(sent, err)
		}
		return response, nil
	}
}

func (c *rpcClient) logRPC(sent sentRequest, outcome string) {
	c.debug.Log("rpc="+sent.kind, outcome, "duration="+(c.debug.Elapsed()-sent.started).Round(time.Millisecond).String())
}

func (c *rpcClient) failRPC(sent sentRequest, err error) error {
	c.logRPC(sent, debugFailed)
	return err
}

func isContextError(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// frameError maps a failed stream read onto a protocol or transport error.
func frameError(err error) error {
	switch {
	case errors.Is(err, errEmptyFrame):
		return newProtocolError("empty frame")
	case errors.Is(err, errFrameTooLarge):
		return newProtocolError("oversized rpc frame (limit %d bytes)", maxFrameBytes)
	default:
		return newTransportError(err)
	}
}
