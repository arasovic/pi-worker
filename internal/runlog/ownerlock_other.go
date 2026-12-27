//go:build !darwin && !linux

package runlog

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// AcquireOwnerLock is not supported on this platform.
func AcquireOwnerLock(string) (*os.File, error) {
	return nil, errors.ErrUnsupported
}

// ProbeOwnerLock cannot test the lock on this platform, so a lock file that
// exists reads as unknown.
func ProbeOwnerLock(runDir string) LockState {
	_, err := os.Lstat(filepath.Join(runDir, OwnerLockName))
	if errors.Is(err, fs.ErrNotExist) {
		return LockAbsent
	}
	return LockUnknown
}

// HoldsOwnerLock cannot tell on this platform.
func HoldsOwnerLock(string, int) bool { return false }

// TryLockOwner is not supported on this platform.
func TryLockOwner(*os.File) (bool, error) {
	return false, errors.ErrUnsupported
}
