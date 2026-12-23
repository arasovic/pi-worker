//go:build !darwin && !linux && !freebsd && !openbsd && !netbsd

package runlog

// openNonBlock is zero where syscall has no such flag, and on Windows, which has
// no named pipes in the file system. Elsewhere a planted pipe would block a
// reader.
const openNonBlock = 0
