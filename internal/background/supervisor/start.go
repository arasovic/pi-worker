package supervisor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sync"
	"time"

	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/pi"
)

// maxRejectionReason caps how much of a child's rejection goes into an error.
const maxRejectionReason = 4096

// interruptWait is how long this process may need to see a Ctrl-C that has
// already ended its child.
const interruptWait = time.Second

// Start starts a supervisor from executable with the environment env and hands
// it req. A non-nil snapshot means the supervisor accepted the run and owns it,
// even when an error comes with it. Otherwise the child is gone and nothing of
// the run is left. Cancelling ctx stops the handshake, not an accepted run.
func Start(ctx context.Context, executable string, env []string, req Request) (accepted *snapshot.Snapshot, err error) {
	return newStarter(env).run(ctx, executable, req)
}

// child is the part of a role process the handshake drives.
type child interface {
	PID() int
	Send(payload []byte) error
	CloseRequest() error
	Receive() ([]byte, error)
	Close() error
	Detach() error
}

type startFunc func(executable string, r roleproc.Role) (child, error)

// starter is the parent's side of the start handshake.
type starter struct {
	start startFunc
	// replyReceived is a test hook that runs when a whole reply is in hand.
	replyReceived func()
}

// newStarter returns a starter whose child gets the environment env.
func newStarter(env []string) starter {
	return starter{start: func(executable string, r roleproc.Role) (child, error) {
		p, err := roleproc.Start(executable, r, env)
		if err != nil {
			return nil, err // never a nil *Process inside a non-nil interface
		}
		return p, nil
	}}
}

func (s starter) run(ctx context.Context, executable string, req Request) (*snapshot.Snapshot, error) {
	payload, err := requestFrame(req)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("start supervisor handoff: %w", err)
	}
	proc, err := s.start(executable, roleproc.Supervisor)
	if err != nil {
		return nil, fmt.Errorf("start supervisor handoff: start role process: %w", err)
	}
	h := &handshake{child: proc, pid: proc.PID(), req: req}

	if err := h.send(ctx, payload); err != nil {
		return nil, joinErrors(handoffError(ctx, err), h.kill())
	}
	frame, err := h.receive(ctx)
	if err != nil {
		return nil, h.abandon(handoffError(ctx, err))
	}
	// A whole reply decides the start. The caller applies a later cancellation
	// to the accepted run.
	if s.replyReceived != nil {
		s.replyReceived()
	}
	answer, err := decodeReply(frame)
	if err != nil {
		return nil, h.abandon(fmt.Errorf("start supervisor handoff: decode reply frame: %w", err))
	}
	if !answer.accepted() {
		// The child rolled back before it answered, so there is no snapshot
		// to discard.
		err := fmt.Errorf("start supervisor handoff: supervisor rejected the start request: %s",
			pi.TruncateUTF8(answer.reason, maxRejectionReason))
		return nil, joinErrors(err, h.kill(), h.requestDiag)
	}
	if err := h.bind(payload, answer.snapshot); err != nil {
		return nil, h.abandon(err)
	}
	return &answer.snapshot, h.detach()
}

// handoffError returns why the exchange with the child failed. A Ctrl-C also
// ends a child that has not left the session of the terminal yet, and its broken
// pipe can show before ctx is over.
func handoffError(ctx context.Context, err error) error {
	select {
	case <-ctx.Done():
		err = ctx.Err()
	case <-time.After(interruptWait):
	}
	return fmt.Errorf("start supervisor handoff: %w", err)
}

// requestFrame encodes req. One above requestLimit is refused here, before any
// process exists.
func requestFrame(req Request) ([]byte, error) {
	payload, err := encodeRequest(req)
	if err != nil {
		return nil, fmt.Errorf("start supervisor handoff: encode request: %w", err)
	}
	if len(payload) > requestLimit {
		return nil, fmt.Errorf(
			"%w: the run's prompts and --data files encode to %d bytes, above the limit of %d MiB; shrink the input or split it across runs",
			ErrRequestTooLarge, len(payload), requestLimit>>20)
	}
	return payload, nil
}

// handshake is one start in progress. Its own goroutine is the only one that
// ends the child. Each blocking Send or Receive runs on another, which closing
// the child releases.
type handshake struct {
	child child
	pid   int
	req   Request
	calls sync.WaitGroup // Send and Receive calls in flight
	// requestDiag is a failed close of the request pipe. It decides nothing and
	// joins whatever error is returned.
	requestDiag error
}

// send writes the request and closes the request pipe.
func (h *handshake) send(ctx context.Context, payload []byte) error {
	sent := make(chan error, 1)
	h.calls.Go(func() { sent <- h.child.Send(payload) })
	select {
	case err := <-sent:
		if err != nil {
			return fmt.Errorf("send request frame: %w", err)
		}
	case <-ctx.Done():
		return ctx.Err()
	}
	// The child answers without waiting for the end of the request pipe.
	if err := h.child.CloseRequest(); err != nil {
		h.requestDiag = fmt.Errorf("start supervisor handoff: close request writer: %w", err)
	}
	return nil
}

type received struct {
	frame []byte
	err   error
}

// receive returns the one reply frame.
func (h *handshake) receive(ctx context.Context) ([]byte, error) {
	done := make(chan received, 1)
	h.calls.Go(func() {
		frame, err := h.child.Receive()
		done <- received{frame, err}
	})
	frame, err := awaitReply(ctx, done)
	if err != nil {
		return nil, fmt.Errorf("read reply frame: %w", err)
	}
	return frame, nil
}

// awaitReply waits for the reply or the end of ctx. A reply that is already
// there wins, because the run it accepts is already stored.
//
// Known limit: a cancellation between the child's write and the end of Receive
// still reads as a refused start. Closing that window takes an acknowledgement
// from this side before the child schedules work.
func awaitReply(ctx context.Context, done <-chan received) ([]byte, error) {
	select {
	case got := <-done:
		return got.frame, got.err
	case <-ctx.Done():
		// Both may have been ready.
		select {
		case got := <-done:
			return got.frame, got.err
		default:
			return nil, ctx.Err()
		}
	}
}

// kill ends the child and waits for the calls its pipes were blocking.
func (h *handshake) kill() error {
	err := h.child.Close()
	h.calls.Wait()
	return err
}

// abandon ends a start that got no usable answer. The child may have stored the
// run before it answered, so the snapshot is removed once the child is gone. The
// admission gate reaps the tickets of a dead owner.
func (h *handshake) abandon(cause error) error {
	closeErr := h.kill()
	return joinErrors(cause, closeErr, h.requestDiag, discardSnapshot(h.req))
}

// bind requires snap to answer the request that was sent.
func (h *handshake) bind(payload []byte, snap snapshot.Snapshot) error {
	sent, err := decodeRequest(payload)
	if err != nil {
		return fmt.Errorf("start supervisor handoff: rebind request: %w", err)
	}
	if err := bindAccepted(sent, snap, h.pid); err != nil {
		return fmt.Errorf("start supervisor handoff: bind accepted reply: %w", err)
	}
	return nil
}

// detach lets the accepted supervisor run on. A failure here is only reported.
func (h *handshake) detach() error {
	h.calls.Wait() // Detach allows no Send or Receive in flight
	err := h.child.Detach()
	if err != nil {
		err = fmt.Errorf("start supervisor handoff: detach accepted supervisor: %w", err)
	}
	return joinErrors(h.requestDiag, err)
}

func discardSnapshot(req Request) error {
	store, err := snapshot.NewStore(req.BackgroundRoot)
	if err == nil {
		err = store.Remove(req.RunID)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
	}
	if err != nil {
		return fmt.Errorf("start supervisor handoff: roll back unaccepted snapshot: %w", err)
	}
	return nil
}
