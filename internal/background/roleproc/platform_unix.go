//go:build darwin || linux

package roleproc

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

// Supported reports whether role processes can start on this platform.
const Supported = true

func newSession(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// OpenChild wraps the descriptors a role child inherited.
func OpenChild(r Role) (*Child, error) {
	// A worker host needs deadlines on its request and response pipes. Go
	// gives a file deadlines only when its descriptor is already non-blocking
	// as os.NewFile wraps it. The ownership pipe stays blocking: it is polled
	// directly.
	if r == WorkerHost {
		for _, fd := range []int{requestFD, responseFD} {
			if err := unix.SetNonblock(fd, true); err != nil {
				return nil, fmt.Errorf("set non-blocking mode on child fd %d: %w", fd, err)
			}
		}
	}
	request, err := openInherited(requestFD, "request")
	if err != nil {
		return nil, err
	}
	response, err := openInherited(responseFD, "response")
	if err != nil {
		return nil, closeAfter(err, namedFile{"request fd", request})
	}
	child := &Child{Request: request, Response: response}
	if r == WorkerHost {
		if child.Ownership, err = openInherited(ownershipFD, "ownership"); err != nil {
			return nil, closeAfter(err, namedFile{"response fd", response}, namedFile{"request fd", request})
		}
	}
	return child, nil
}

const (
	requestFD   = 3
	responseFD  = 4
	ownershipFD = 5
)

func openInherited(fd int, name string) (*os.File, error) {
	f := os.NewFile(uintptr(fd), fmt.Sprintf("/dev/fd/%d", fd))
	if f == nil {
		return nil, fmt.Errorf("open child %s fd %d: NewFile returned nil", name, fd)
	}
	if _, err := f.Stat(); err != nil {
		return nil, closeAfter(fmt.Errorf("stat child %s fd %d: %w", name, fd, err), namedFile{name + " fd", f})
	}
	// A process this child starts must not inherit a pipe end: that would
	// keep the pipe from reporting EOF.
	syscall.CloseOnExec(int(f.Fd()))
	return f, nil
}

func closeAfter(cause error, files ...namedFile) error {
	return errors.Join(append([]error{cause}, closeFiles("close", files...)...)...)
}
