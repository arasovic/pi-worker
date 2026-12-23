//go:build darwin || linux

package durable

import (
	"errors"
	"syscall"
)

func isUnsupportedDirectorySync(err error) bool {
	return errors.Is(err, syscall.EINVAL) || errors.Is(err, syscall.ENOTSUP)
}
