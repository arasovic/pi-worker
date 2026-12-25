package roleproc

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
)

// Start runs executable again in role r. The child reads requests on fd 3 and
// writes responses on fd 4. A worker host also gets an ownership pipe on fd 5,
// which reads EOF when this side closes it or dies. The environment of the child
// is env, or that of this process when env is nil. Its standard streams are the
// null device.
func Start(executable string, r Role, env []string) (*Process, error) {
	if executable == "" {
		return nil, fmt.Errorf("executable must not be empty")
	}
	if !r.valid() {
		return nil, fmt.Errorf("invalid role %q", r)
	}
	p, err := openPipes(r)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(executable, string(r))
	cmd.Env = env
	cmd.ExtraFiles = []*os.File{p.requestReader, p.responseWriter}
	if r == WorkerHost {
		cmd.ExtraFiles = append(cmd.ExtraFiles, p.ownershipReader)
	} else {
		// A supervisor outlives the command that starts it, so a Ctrl-C or
		// hangup in that terminal must not reach it. Its own children stay in
		// its session.
		newSession(cmd)
	}
	if err := cmd.Start(); err != nil {
		return nil, p.discard(fmt.Errorf("start role process: %w", err))
	}
	// The child holds its own copies now. Without ours the pipes report EOF
	// when it exits.
	if errs := closeFiles("close child", p.childEnds()...); len(errs) > 0 {
		return nil, abandon(cmd, p, errs)
	}
	return newProcess(cmd, r, p), nil
}

// abandon takes down a child whose pipes could not be set up. A surviving
// child would keep them open forever.
func abandon(cmd *exec.Cmd, p *pipes, errs []error) error {
	errs = append(errs, closeFiles("close", p.parentEnds()...)...)
	if err := cmd.Process.Kill(); err != nil {
		errs = append(errs, fmt.Errorf("kill role process: %w", err))
	}
	if err := cmd.Wait(); err != nil {
		errs = append(errs, fmt.Errorf("wait role process: %w", err))
	}
	return errors.Join(errs...)
}

// pipes are both ends of every pipe to one child.
type pipes struct {
	requestReader, requestWriter     *os.File
	responseReader, responseWriter   *os.File
	ownershipReader, ownershipWriter *os.File // worker host only
}

func openPipes(r Role) (*pipes, error) {
	p := &pipes{}
	var err error
	if p.requestReader, p.requestWriter, err = os.Pipe(); err != nil {
		return nil, fmt.Errorf("create request pipe: %w", err)
	}
	if p.responseReader, p.responseWriter, err = os.Pipe(); err != nil {
		return nil, p.discard(fmt.Errorf("create response pipe: %w", err))
	}
	if r == WorkerHost {
		if p.ownershipReader, p.ownershipWriter, err = os.Pipe(); err != nil {
			return nil, p.discard(fmt.Errorf("create ownership pipe: %w", err))
		}
	}
	return p, nil
}

type namedFile struct {
	name string
	file *os.File // nil for a pipe that was not opened
}

func (p *pipes) childEnds() []namedFile {
	return []namedFile{{"request reader", p.requestReader}, {"response writer", p.responseWriter}, {"ownership reader", p.ownershipReader}}
}

func (p *pipes) parentEnds() []namedFile {
	return []namedFile{{"request writer", p.requestWriter}, {"response reader", p.responseReader}, {"ownership writer", p.ownershipWriter}}
}

// discard closes everything and returns cause joined with the close failures.
func (p *pipes) discard(cause error) error {
	all := []namedFile{
		{"request reader", p.requestReader}, {"request writer", p.requestWriter},
		{"response reader", p.responseReader}, {"response writer", p.responseWriter},
		{"ownership reader", p.ownershipReader}, {"ownership writer", p.ownershipWriter},
	}
	return errors.Join(append([]error{cause}, closeFiles("close", all...)...)...)
}

func closeFiles(verb string, files ...namedFile) []error {
	var errs []error
	for _, f := range files {
		if f.file == nil {
			continue
		}
		if err := f.file.Close(); err != nil {
			errs = append(errs, fmt.Errorf("%s %s: %w", verb, f.name, err))
		}
	}
	return errs
}
