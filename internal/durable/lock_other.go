//go:build !darwin && !linux

package durable

import "errors"

// Lock is not supported on this platform.
func Lock(string) (func(), error) { return nil, errors.ErrUnsupported }

// TryLock is not supported on this platform.
func TryLock(string) (func(), error) { return nil, errors.ErrUnsupported }
