//go:build darwin || linux

package bgtest

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// ProcessAlive reports whether a process with this pid exists.
func ProcessAlive(pid int) bool {
	err := unix.Kill(pid, 0)
	return err == nil || err == unix.EPERM
}

// WaitProcessGone waits until no process has this pid. It tolerates the short
// time an orphan stays a zombie before init reaps it.
func WaitProcessGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for ProcessAlive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("process %d survived cleanup (/proc stat: %s)", pid, procStat(pid))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// ReadPIDFile waits until path holds a pid and returns it.
func ReadPIDFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		data, err := os.ReadFile(path)
		if err == nil {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(data))); convErr == nil && pid > 0 {
				return pid
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("pid file %s never became readable: %v", path, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// CountFDs returns the number of open descriptors, or 0 when /dev/fd cannot be
// read.
func CountFDs() int {
	entries, err := os.ReadDir("/dev/fd")
	if err != nil {
		return 0
	}
	return len(entries)
}

// LeakCheck returns a check that no goroutine or descriptor was left behind.
func LeakCheck(t *testing.T) func() {
	t.Helper()
	fds, goroutines := CountFDs(), runtime.NumGoroutine()
	return func() {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for runtime.NumGoroutine() > goroutines && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if got := runtime.NumGoroutine(); got > goroutines {
			t.Errorf("goroutines = %d, want at most %d", got, goroutines)
		}
		if got := CountFDs(); fds > 0 && got > fds {
			t.Errorf("open fds = %d, want at most %d", got, fds)
		}
	}
}

// CheckCloexec fails when one of the files would be inherited across exec. Nil
// files are skipped.
func CheckCloexec(files ...*os.File) error {
	for _, f := range files {
		if f == nil {
			continue
		}
		flags, err := unix.FcntlInt(f.Fd(), unix.F_GETFD, 0)
		if err != nil {
			return fmt.Errorf("%s: FcntlInt(F_GETFD): %w", f.Name(), err)
		}
		if flags&unix.FD_CLOEXEC == 0 {
			return fmt.Errorf("%s: FD_CLOEXEC not set", f.Name())
		}
	}
	return nil
}

// procStat tells a zombie from a live process or a reused pid on Linux.
func procStat(pid int) string {
	if runtime.GOOS != "linux" {
		return "stat unavailable"
	}
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return err.Error()
	}
	stat := strings.TrimSpace(string(raw))
	return stat[:min(len(stat), 300)]
}
