//go:build !darwin && !linux

package durable

func isUnsupportedDirectorySync(error) bool { return false }
