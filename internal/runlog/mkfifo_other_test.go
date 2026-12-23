//go:build !darwin && !linux && !freebsd && !openbsd && !netbsd

package runlog

import "errors"

// mkfifo fails here, so the named-pipe tests skip themselves.
func mkfifo(string) error {
	return errors.New("named pipes are not supported on this platform")
}
