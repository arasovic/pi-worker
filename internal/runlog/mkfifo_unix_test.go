//go:build darwin || linux || freebsd || openbsd || netbsd

package runlog

import "syscall"

// mkfifo creates a named pipe at path.
func mkfifo(path string) error {
	return syscall.Mkfifo(path, 0o600)
}
