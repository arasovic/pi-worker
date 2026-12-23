//go:build darwin || linux

package workerhost

import "golang.org/x/sys/unix"

const debugOpenFlags = unix.O_NOFOLLOW | unix.O_NONBLOCK

// ownerLost blocks until the owner is gone or stopped closes, and reports which.
// The ownership pipe carries no bytes, so anything readable means the owner is
// gone, and so does a failed poll. It polls in slices because closing a blocking
// descriptor does not wake a read.
func ownerLost(fd int, stopped <-chan struct{}) bool {
	fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
	for {
		n, err := unix.Poll(fds, 100)
		if err == unix.EINTR {
			continue
		}
		select {
		case <-stopped:
			return false
		default:
		}
		if n > 0 {
			_, _ = unix.Read(fd, make([]byte, 1))
			return true
		}
		if n < 0 && err != nil {
			return true
		}
	}
}
