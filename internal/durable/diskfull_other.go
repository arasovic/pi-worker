//go:build !darwin && !linux

package durable

// IsDiskFull is not supported on this platform.
func IsDiskFull(error) bool { return false }
