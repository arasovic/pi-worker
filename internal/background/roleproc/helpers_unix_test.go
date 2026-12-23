//go:build darwin || linux

package roleproc

import (
	"errors"
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

// testExe resolves the running binary path for process-spawning tests.
func testExe(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	return exe
}

// assertRoleChildAlive requires that the exact child PID still exists.
func assertRoleChildAlive(t *testing.T, pid int) {
	t.Helper()
	if err := unix.Kill(pid, 0); err != nil {
		t.Fatalf("role process %d is not alive: %v", pid, err)
	}
}

// assertRoleChildGone requires that the exact child PID no longer
// exists.
func assertRoleChildGone(t *testing.T, pid int) {
	t.Helper()
	if err := unix.Kill(pid, 0); !errors.Is(err, unix.ESRCH) {
		t.Fatalf("role process %d still exists: %v", pid, err)
	}
}

// assertRoleProcessReleased verifies that the os.Process handle was
// released: on Unix Release marks the Process released and resets its
// Pid to -1.
func assertRoleProcessReleased(t *testing.T, p *Process) {
	t.Helper()
	if p.PID() != -1 {
		t.Fatalf("Process.Pid = %d, want -1 after Release", p.PID())
	}
}

// assertRoleFileClosed requires that the parent-side pipe end is closed.
func assertRoleFileClosed(t *testing.T, f *os.File, what string) {
	t.Helper()
	if _, err := f.Stat(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("%s: got %v, want os.ErrClosed", what, err)
	}
}
