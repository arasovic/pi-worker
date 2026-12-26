//go:build darwin || linux

package durable

import (
	"errors"
	"syscall"
)

// IsDiskFull reports whether err says that the disk, or the user's share of it,
// is full.
func IsDiskFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}
