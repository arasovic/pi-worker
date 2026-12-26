//go:build !darwin && !linux

package skillinstall

func becomeOwnerOf(string) error { return nil }
