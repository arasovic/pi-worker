//go:build darwin || linux || freebsd || openbsd || netbsd

package runlog

import "syscall"

// openNonBlock keeps the open of a named pipe with no writer from blocking.
const openNonBlock = syscall.O_NONBLOCK
