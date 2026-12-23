package roleproc

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sync"
)

var errRequestClosed = errors.New("role process request channel closed")

// Process is a started role child and this side's ends of its pipes. Send and
// Receive may run concurrently with each other and with the closing methods.
type Process struct {
	role       Role
	cmd        *exec.Cmd
	frameLimit int

	requests  pipeEnd
	responses pipeEnd
	ownership pipeEnd // empty for a supervisor

	sendMu, receiveMu sync.Mutex

	waitOnce  sync.Once
	waitErr   error
	closeOnce sync.Once // Close and Detach share it
	closeErr  error

	// KillSignal signals the child. A test replaces it to make the kill fail.
	KillSignal func() error
}

func newProcess(cmd *exec.Cmd, r Role, p *pipes) *Process {
	return &Process{
		role:       r,
		cmd:        cmd,
		frameLimit: FrameLimit,
		requests:   pipeEnd{name: "request writer", file: p.requestWriter},
		responses:  pipeEnd{name: "response reader", file: p.responseReader},
		ownership:  pipeEnd{name: "ownership writer", file: p.ownershipWriter},
		KillSignal: cmd.Process.Kill,
	}
}

// PID returns the child's process id, or -1 after Detach.
func (p *Process) PID() int { return p.cmd.Process.Pid }

// Send writes one request frame.
func (p *Process) Send(payload []byte) error {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	if closed, err := p.requests.state(); closed {
		return errors.Join(errRequestClosed, err)
	}
	return WriteFrame(p.requests.file, payload, p.frameLimit)
}

// Receive reads one response frame.
func (p *Process) Receive() ([]byte, error) {
	p.receiveMu.Lock()
	defer p.receiveMu.Unlock()
	return ReadFrame(p.responses.file, p.frameLimit)
}

// CloseRequest closes the request pipe, so the child reads EOF.
func (p *Process) CloseRequest() error {
	p.sendMu.Lock()
	defer p.sendMu.Unlock()
	return p.requests.close()
}

// CloseOwnership tells a worker host that its owner is gone. It does nothing
// for a supervisor.
func (p *Process) CloseOwnership() error { return p.ownership.close() }

// AbortReceive closes the response pipe without waiting for a blocked Receive,
// which then returns.
func (p *Process) AbortReceive() error { return p.responses.close() }

func (p *Process) closeResponses() error {
	p.receiveMu.Lock()
	defer p.receiveMu.Unlock()
	return p.responses.close()
}

// Wait waits for the child to exit. Every caller gets the same result.
func (p *Process) Wait() error {
	p.waitOnce.Do(func() { p.waitErr = p.cmd.Wait() })
	return p.waitErr
}

// Kill kills the child and reaps it. A child that already exited is not a
// failure. When the signal cannot be sent Kill does not wait, because the
// child may still be running. A detached child cannot be killed.
func (p *Process) Kill() error {
	if err := p.KillSignal(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("kill role process: %w", err)
	}
	_ = p.Wait() // a non-zero exit is the child's outcome, not a failed cleanup
	return nil
}

// Close kills and reaps the child, then closes the pipes. Only the first call
// of Close or Detach acts, and later calls return its result.
//
// When the kill fails the child is not reaped. The pipes are still closed,
// without waiting for a blocked Send or Receive, so that those calls return.
func (p *Process) Close() error {
	p.closeOnce.Do(func() {
		// The kill comes first: a Send blocked on a child that does not read
		// holds sendMu until the child is gone.
		if err := p.Kill(); err != nil {
			p.closeErr = fmt.Errorf("role process close: cleanup incomplete: %w",
				errors.Join(err, p.requests.close(), p.ownership.close(), p.responses.close()))
			return
		}
		if err := errors.Join(p.CloseRequest(), p.CloseOwnership(), p.closeResponses()); err != nil {
			p.closeErr = fmt.Errorf("role process close: %w", err)
		}
	})
	return p.closeErr
}

// Detach lets an accepted supervisor run on: it closes the request and response
// pipes and releases the process handle, without signalling or waiting. A
// caller that stays alive reaps the child itself. No Send or Receive may be in
// flight.
func (p *Process) Detach() error {
	if p.role != Supervisor {
		return fmt.Errorf("role process detach: only %q may detach, process role is %q", Supervisor, p.role)
	}
	p.closeOnce.Do(func() {
		err := errors.Join(p.CloseRequest(), p.closeResponses())
		if releaseErr := p.cmd.Process.Release(); releaseErr != nil {
			err = errors.Join(err, fmt.Errorf("release role process: %w", releaseErr))
		}
		if err != nil {
			p.closeErr = fmt.Errorf("role process detach: %w", err)
		}
	})
	return p.closeErr
}

// pipeEnd closes one end once and remembers how that went.
type pipeEnd struct {
	name string
	file *os.File

	mu     sync.Mutex
	closed bool
	err    error
}

func (e *pipeEnd) close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.closed && e.file != nil {
		if err := e.file.Close(); err != nil {
			e.err = fmt.Errorf("close role process %s: %w", e.name, err)
		}
	}
	e.closed = true
	return e.err
}

func (e *pipeEnd) state() (closed bool, err error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.closed, e.err
}
