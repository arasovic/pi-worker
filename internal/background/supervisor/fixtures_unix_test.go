//go:build darwin || linux

package supervisor

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/arasovic/pi-worker/internal/background/roleproc"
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
func assertRoleProcessReleased(t *testing.T, p *roleproc.Process) {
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

// writeRoleProcessSleepScript writes an executable that ignores its role
// argument and execs a bounded sleep, so the child has no descendant.
func writeRoleProcessSleepScript(t *testing.T) string {
	t.Helper()
	sleepPath, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatalf("exec.LookPath(sleep): %v", err)
	}
	script := filepath.Join(t.TempDir(), "role-process-sleep.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec "+sleepPath+" 120\n"), 0o755); err != nil {
		t.Fatalf("write role process sleep script: %v", err)
	}
	return script
}
