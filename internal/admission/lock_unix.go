//go:build darwin || linux

package admission

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

// lockState takes the exclusive lock of the state directory root and returns its
// unlock function, which may be called more than once. It creates root and the
// lock file for the owner only, and refuses a lock file that is a symbolic link.
func lockState(root string) (func(), error) {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("lock state: create root %s: %w", root, err)
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return nil, fmt.Errorf("lock state: set root permissions: %w", err)
	}

	path := filepath.Join(root, "queue.lock")
	info, err := os.Lstat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("lock state: inspect %s: %w", path, err)
	}
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("lock state: %s is a symbolic link", path)
	}

	// O_NOFOLLOW refuses a link that appeared after the check above.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if errors.Is(err, syscall.ELOOP) {
		return nil, fmt.Errorf("lock state: %s is a symbolic link", path)
	}
	if err != nil {
		return nil, fmt.Errorf("lock state: open %s: %w", path, err)
	}
	// An existing lock file may have wider permissions.
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return nil, fmt.Errorf("lock state: set lock permissions: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, fmt.Errorf("lock state: flock %s: %w", path, err)
	}

	var once sync.Once
	return func() {
		once.Do(func() {
			_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
			f.Close()
		})
	}, nil
}
