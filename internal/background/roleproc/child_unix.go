//go:build darwin || linux

package roleproc

import (
	"errors"
	"fmt"
	"os"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	childRoleRequestFD   = 3
	childRoleResponseFD  = 4
	childRoleOwnershipFD = 5
)

// childRolePipes owns the file handles wrapping the fixed descriptors
// used by a spawned child to exchange role information.
// The ownershipReader end is only present when r is roleWorkerHost.
type Child struct {
	Request   *os.File // fd 3
	Response  *os.File // fd 4
	Ownership *os.File // fd 5 (only for worker-host)
	closed    bool
	mu        sync.Mutex
	closeErr  error // set after first Close attempt
}

// openChildRolePipes wraps fd 3 as a read-only request reader and
// fd 4 as a write-only response writer.  Each descriptor is verified
// via Stat.  For worker-host roles an additional ownership fd 5 is
// opened, Stat'd, and included in the returned pipes.
//
// For worker-host roles fd 3 and fd 4 are switched to non-blocking mode
// before any os.File wrapper exists, so os.NewFile registers them as
// pollable files whose reads and writes the runtime bounds with real
// deadlines; the ownership descriptor and every supervisor descriptor
// stay exactly as inherited. Close failures are joined with the primary
// error so that callers can inspect individual causes.
func OpenChild(r Role) (*Child, error) {
	// Worker-host request/response transports must carry real bounded
	// read and write deadlines, and the runtime poller only manages
	// descriptors that are already non-blocking when os.NewFile wraps
	// them (os.NewFile never changes the blocking mode of a descriptor
	// it did not put into non-blocking mode itself, and File.Fd() only
	// clears O_NONBLOCK on files Go created). Put fd 3 and fd 4 into
	// non-blocking mode here, before any wrapper exists — one wrapper
	// per descriptor, so there is never a second owner of the same fd —
	// and leave the ownership descriptor blocking: the watcher polls it
	// raw and nothing deadlines it. Supervisor role transports are left
	// exactly as inherited, blocking.
	if r == WorkerHost {
		for _, fd := range []int{childRoleRequestFD, childRoleResponseFD} {
			if err := unix.SetNonblock(fd, true); err != nil {
				return nil, fmt.Errorf("set non-blocking mode on child fd %d: %w", fd, err)
			}
		}
	}
	req := os.NewFile(childRoleRequestFD, "/dev/fd/3")
	if req == nil {
		return nil, fmt.Errorf("open child request fd %d: NewFile returned nil", childRoleRequestFD)
	}
	if _, err := req.Stat(); err != nil {
		closeErrs := []error{fmt.Errorf("stat child request fd %d: %w", childRoleRequestFD, err)}
		if cErr := req.Close(); cErr != nil {
			closeErrs = append(closeErrs, fmt.Errorf("close request fd: %w", cErr))
		}
		if len(closeErrs) == 1 {
			return nil, closeErrs[0]
		}
		return nil, errors.Join(closeErrs...)
	}
	// Ensure future execs (and their children) never inherit role transport ends,
	// which would mask EOF and break process teardown.
	syscall.CloseOnExec(int(req.Fd()))

	resp := os.NewFile(childRoleResponseFD, "/dev/fd/4")
	if resp == nil {
		errMsg := fmt.Errorf("open child response fd %d: NewFile returned nil", childRoleResponseFD)
		if cErr := req.Close(); cErr != nil {
			return nil, errors.Join(errMsg, fmt.Errorf("close request fd: %w", cErr))
		}
		return nil, errMsg
	}
	if _, err := resp.Stat(); err != nil {
		closeErrs := []error{fmt.Errorf("stat child response fd %d: %w", childRoleResponseFD, err)}
		if cErr := resp.Close(); cErr != nil {
			closeErrs = append(closeErrs, fmt.Errorf("close response fd: %w", cErr))
		}
		if cErr := req.Close(); cErr != nil {
			closeErrs = append(closeErrs, fmt.Errorf("close request fd: %w", cErr))
		}
		if len(closeErrs) == 1 {
			return nil, closeErrs[0]
		}
		return nil, errors.Join(closeErrs...)
	}
	syscall.CloseOnExec(int(resp.Fd()))

	var owner *os.File
	if r == WorkerHost {
		owner = os.NewFile(childRoleOwnershipFD, "/dev/fd/5")
		if owner == nil {
			errMsg := fmt.Errorf("open child ownership fd %d: NewFile returned nil", childRoleOwnershipFD)
			var closeErrs []error
			if cErr := resp.Close(); cErr != nil {
				closeErrs = append(closeErrs, fmt.Errorf("close response fd: %w", cErr))
			}
			if cErr := req.Close(); cErr != nil {
				closeErrs = append(closeErrs, fmt.Errorf("close request fd: %w", cErr))
			}
			if len(closeErrs) == 0 {
				return nil, errMsg
			}
			return nil, errors.Join(errMsg, errors.Join(closeErrs...))
		}
		if _, err := owner.Stat(); err != nil {
			var closeErrs []error
			closeErrs = append(closeErrs, fmt.Errorf("stat child ownership fd %d: %w", childRoleOwnershipFD, err))
			if cErr := owner.Close(); cErr != nil {
				closeErrs = append(closeErrs, fmt.Errorf("close ownership fd: %w", cErr))
			}
			if cErr := resp.Close(); cErr != nil {
				closeErrs = append(closeErrs, fmt.Errorf("close response fd: %w", cErr))
			}
			if cErr := req.Close(); cErr != nil {
				closeErrs = append(closeErrs, fmt.Errorf("close request fd: %w", cErr))
			}
			return nil, errors.Join(closeErrs...)
		}
		syscall.CloseOnExec(int(owner.Fd()))
	}

	return &Child{
		Request:   req,
		Response:  resp,
		Ownership: owner,
	}, nil
}

// Close releases the request, response, and ownership (when present)
// descriptors, exactly once. It is nil-safe and idempotent.
func (p *Child) Close() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return p.closeErr
	}
	p.closed = true

	var closeErrs []error

	if p.Request != nil {
		if err := p.Request.Close(); err != nil {
			closeErrs = append(closeErrs, fmt.Errorf("close request fd: %w", err))
		}
		p.Request = nil
	}

	if p.Response != nil {
		if err := p.Response.Close(); err != nil {
			closeErrs = append(closeErrs, fmt.Errorf("close response fd: %w", err))
		}
		p.Response = nil
	}

	if p.Ownership != nil {
		if err := p.Ownership.Close(); err != nil {
			closeErrs = append(closeErrs, fmt.Errorf("close ownership fd: %w", err))
		}
		p.Ownership = nil
	}

	if len(closeErrs) > 0 {
		p.closeErr = errors.Join(closeErrs...)
		return p.closeErr
	}
	return nil
}
