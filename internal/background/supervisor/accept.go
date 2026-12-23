package supervisor

import (
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/background/snapshot"
)

// startResult is the outcome of the child's side of the handshake. accepted
// means the whole accepted reply is on the wire. Read it before the error: an
// accepted run can come with a failed cleanup step. A preparation on a result
// that is not accepted still has to be rolled back by the caller.
type startResult struct {
	request     Request
	preparation *preparation
	accepted    bool
}

type prepareFunc func(Request) (*preparation, error)

// receiveStart reads one request, prepares the run and sends one reply. It reads
// nothing after the request and closes the pipes.
func receiveStart(pipes *roleproc.Child) (startResult, error) {
	return receiveStartWith(pipes, prepare)
}

func receiveStartWith(pipes *roleproc.Child, prepare prepareFunc) (result startResult, err error) {
	defer func() { err = joinErrors(err, pipes.Close()) }()
	if pipes == nil {
		return startResult{}, fmt.Errorf("receive supervisor start: pipes must not be nil")
	}
	payload, err := roleproc.ReadFrame(pipes.Request, roleproc.FrameLimit)
	if err != nil {
		// A transport failure is reported even when the rejection gets through.
		cause := fmt.Errorf("receive supervisor start: read request frame: %w", err)
		return startResult{}, joinErrors(cause, reject(pipes.Response, cause))
	}
	req, err := decodeRequest(payload)
	if err != nil {
		return startResult{}, rejectOnly(pipes.Response, err)
	}
	prep, err := prepare(req)
	switch {
	case err != nil && prep == nil:
		return startResult{}, rejectOnly(pipes.Response, err)
	case err != nil:
		return rejectPrepared(pipes.Response, prep, err)
	case prep == nil:
		cause := fmt.Errorf("receive supervisor start: prepare returned no preparation")
		return startResult{}, joinErrors(cause, reject(pipes.Response, cause))
	}
	if begun, err := writeAccepted(pipes.Response, prep.snapshot); err != nil {
		return failAccepted(pipes.Response, prep, err, begun)
	}
	return startResult{request: req, preparation: prep, accepted: true}, nil
}

// rejectOnly rejects with cause. The starter then has the cause, so it is
// returned here only when the rejection cannot be sent.
func rejectOnly(w io.Writer, cause error) error {
	if err := reject(w, cause); err != nil {
		return joinErrors(cause, err)
	}
	return nil
}

// rejectPrepared rolls back, once, a preparation that came with an error, and
// rejects the start. A preparation that cannot be rolled back stays on the
// result.
func rejectPrepared(w io.Writer, prep *preparation, cause error) (startResult, error) {
	var result startResult
	if err := prep.rollback(); err != nil {
		cause = joinErrors(cause, err)
		result.preparation = prep
	}
	if err := reject(w, cause); err != nil {
		return result, joinErrors(cause, err)
	}
	if result.preparation == nil {
		return result, nil
	}
	return result, cause
}

// writeAccepted sends the accepted reply. begun reports whether any byte of it
// reached the pipe.
func writeAccepted(w io.Writer, snap snapshot.Snapshot) (begun bool, err error) {
	payload, err := encodeAccepted(snap)
	if err != nil {
		return false, fmt.Errorf("receive supervisor start: encode accepted reply frame: %w", err)
	}
	counter := &byteCounter{w: w}
	if err := roleproc.WriteFrame(counter, payload, roleproc.FrameLimit); err != nil {
		return counter.n > 0, fmt.Errorf("receive supervisor start: write accepted reply frame: %w", err)
	}
	return true, nil
}

// failAccepted rolls back a run whose accepted reply did not get through.
func failAccepted(w io.Writer, prep *preparation, cause error, begun bool) (startResult, error) {
	var result startResult
	errs := []error{cause}
	if err := prep.rollback(); err != nil {
		errs = append(errs, err)
		result.preparation = prep
	}
	// A rejection after part of the accepted frame would be read as its rest.
	if !begun {
		if err := reject(w, joinErrors(errs...)); err != nil {
			errs = append(errs, err)
		}
	}
	return result, joinErrors(errs...)
}

// reject sends a rejection that carries the text of cause.
func reject(w io.Writer, cause error) error {
	payload, err := encodeRejected(rejectionReason(cause))
	if err != nil {
		return fmt.Errorf("receive supervisor start: encode rejection frame: %w", err)
	}
	if err := roleproc.WriteFrame(w, payload, roleproc.FrameLimit); err != nil {
		return fmt.Errorf("receive supervisor start: write rejection frame: %w", err)
	}
	return nil
}

// rejectionReason is the text of cause, or a fixed text when that text cannot be
// sent as a reason.
func rejectionReason(cause error) string {
	if cause != nil {
		if text := cause.Error(); utf8.ValidString(text) && strings.TrimSpace(text) != "" {
			return text
		}
	}
	return "supervisor start rejected"
}

// byteCounter counts the bytes the writer under it accepted.
type byteCounter struct {
	w io.Writer
	n int64
}

func (c *byteCounter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}
