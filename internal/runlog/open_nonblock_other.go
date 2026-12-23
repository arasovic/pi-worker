//go:build !darwin && !linux && !freebsd && !openbsd && !netbsd

package runlog

// openNonBlock is zero on the platforms this fallback file builds
// for: those whose syscall package does not carry the flag, and windows — which has the flag but no named
// pipes reachable through a filesystem path — so the record open
// stays blocking there: the one ceiling readRecordFile's comment
// names.
const openNonBlock = 0
