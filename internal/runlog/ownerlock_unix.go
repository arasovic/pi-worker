//go:build darwin || linux

package runlog

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/arasovic/pi-worker/internal/durable"
)

// AcquireOwnerLock creates owner.lock in runDir and takes an exclusive lock on
// it. It refuses any entry that already has the name, so the lock is always one
// that this process created. It blocks only while a probe holds a shared lock.
// The lock lasts until the caller closes the returned file or exits. A failure
// leaves no lock file of this process.
func AcquireOwnerLock(runDir string) (*os.File, error) {
	return acquireOwnerLock(runDir, syscall.Flock)
}

func acquireOwnerLock(runDir string, flock func(fd, how int) error) (*os.File, error) {
	path := filepath.Join(runDir, OwnerLockName)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, fmt.Errorf("owner lock: create %s: %w", path, err)
	}
	err = flock(int(f.Fd()), syscall.LOCK_EX)
	if err == nil && ProbeOwnerLock(runDir) == LockFree {
		// Every reader would take this run for interrupted while it works.
		err = errors.New("the file system does not keep file locks")
	}
	if err != nil {
		f.Close()
		os.Remove(path)
		return nil, fmt.Errorf("owner lock: flock %s: %w", path, err)
	}
	return f, nil
}

// ProbeOwnerLock reports the state of the owner lock in runDir and never creates
// the file. It takes a shared lock, so two probes never see each other as the
// owner.
func ProbeOwnerLock(runDir string) LockState {
	f, err := durable.OpenNoFollow(filepath.Join(runDir, OwnerLockName))
	if errors.Is(err, fs.ErrNotExist) {
		return LockAbsent
	}
	if err != nil {
		return LockUnknown
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return LockHeld
	}
	if err != nil {
		return LockUnknown
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return LockFree
}

// HoldsOwnerLock reports whether the kernel names pid as the process that took
// the owner lock in runDir. Only Linux tells, so on macOS the answer is false.
func HoldsOwnerLock(runDir string, pid int) bool {
	info, err := os.Lstat(filepath.Join(runDir, OwnerLockName))
	if err != nil {
		return false
	}
	locks, err := os.ReadFile("/proc/locks")
	if err != nil {
		return false
	}
	// The device is not compared, because an overlay reports another one to stat.
	inode := strconv.FormatUint(info.Sys().(*syscall.Stat_t).Ino, 10)
	for line := range strings.Lines(string(locks)) {
		// 1: FLOCK  ADVISORY  WRITE 4242 00:2f:3310 0 EOF
		fields := strings.Fields(line)
		if len(fields) > 5 && fields[1] == "FLOCK" && fields[3] == "WRITE" &&
			fields[4] == strconv.Itoa(pid) && strings.HasSuffix(fields[5], ":"+inode) {
			return true
		}
	}
	return false
}

// TryLockOwner takes an exclusive lock on an open owner lock file without
// waiting. It returns false and no error when another process holds the lock.
func TryLockOwner(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("owner lock: flock %s: %w", f.Name(), err)
	}
	return true, nil
}
