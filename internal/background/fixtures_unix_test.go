//go:build darwin || linux

package background

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/runlog"
	"golang.org/x/sys/unix"
)

// fixtureTime is a fixed wall-clock used by every test so that
// ValidateRunID never fights real clock drift.
var fixtureTime = time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)

// fixtureTask produces a minimal task carrying one data file.
func fixtureTask() run.Task {
	return run.Task{
		Prompt:        "do the thing",
		Model:         "fake/model",
		ThinkingLevel: pi.ThinkingLow,
		Writes:        run.WriteDeclaration{Declared: true, Paths: []string{"a.txt"}},
		Data: []run.DataFile{
			{Path: "readme.md", Content: []byte("hello world")},
		},
	}
}

// makeRunID returns a valid run ID whose timestamp prefix matches t.
func makeRunID(t time.Time) string { return runlog.RunID(t) }

func ptrRunStatus(s contracts.RunStatus) *contracts.RunStatus {
	return &s
}

// createUnlockedSnapshot stores snap in the shape a version before the owner
// lock wrote: Create, then release and remove the lock file, so the recorded
// supervisor process alone decides the run's liveness.
func createUnlockedSnapshot(store *snapshot.Store, root string, snap snapshot.Snapshot) error {
	lock, err := store.Create(snap)
	if err != nil {
		return err
	}
	lock.Close()
	return os.Remove(filepath.Join(root, snap.RunID, runlog.OwnerLockName))
}

// completedSnapshot turns an accepted-state snapshot into the valid terminal
// completed form tests store, so a test that already holds a snapshot can
// persist the same run as finished through the store.
func completedSnapshot(t *testing.T, snap snapshot.Snapshot) snapshot.Snapshot {
	t.Helper()
	finishedAt := snap.AcceptedAt.Add(time.Second)
	snap.State = snapshot.RunCompleted
	snap.Terminal = true
	snap.UpdatedAt = finishedAt
	snap.Status = ptrRunStatus(contracts.RunCompleted)
	outcome := contracts.OutcomeCompleted
	snap.Outcome = &outcome
	for i := range snap.Workers {
		snap.Workers[i].State = snapshot.WorkerCompleted
		snap.Workers[i].FinishedAt = &finishedAt
	}
	if err := snap.Validate(); err != nil {
		t.Fatalf("validate terminal snapshot: %v", err)
	}
	return snap
}

// startAndStopProcess starts a short-lived process, records its creation
// time while it is alive, then stops and reaps it, so the pid is provably
// dead by the time ListRuns asks. The recorded pair is exactly what a
// snapshot would carry for a supervisor that has since exited.
func startAndStopProcess(t *testing.T) (int, int64) {
	t.Helper()
	sleepPath, err := exec.LookPath("sleep")
	if err != nil {
		t.Skipf("sleep not available: %v", err)
	}
	cmd := exec.Command(sleepPath, "30")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start sleep: %v", err)
	}
	pid := cmd.Process.Pid
	identity, err := snapshot.IdentifyProcess(pid)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("read creation time of %d: %v", pid, err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill %d: %v", pid, err)
	}
	// Kill makes Wait report the signal on some platforms; the process
	// being gone is the point, so the reap error is not a failure.
	_ = cmd.Wait()
	return pid, identity.CreateTime
}

// storeLiveSnapshot stores one non-terminal snapshot under root whose
// supervisor is the given identity and returns its run id.
func storeLiveSnapshot(t *testing.T, root string, supervisor snapshot.ProcessIdentity) string {
	t.Helper()
	snap, err := snapshot.New(snapshot.Acceptance{
		RunID:            makeRunID(fixtureTime),
		AcceptedAt:       fixtureTime,
		Workspace:        "/test-workspace",
		Supervisor:       supervisor,
		Tasks:            []run.Task{fixtureTask()},
		ExecutionTimeout: time.Minute,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	store, err := snapshot.NewStore(root)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := createUnlockedSnapshot(store, root, snap); err != nil {
		t.Fatalf("Create: %v", err)
	}
	return snap.RunID
}

// liveIdentity returns this test process's identity: a supervisor the pid
// rule reads as alive.
func liveIdentity(t *testing.T) snapshot.ProcessIdentity {
	t.Helper()
	identity, err := snapshot.IdentifyProcess(os.Getpid())
	if err != nil {
		t.Fatalf("observe test process: %v", err)
	}
	return identity
}

// holdOwnerLock takes runDir's owner lock for the rest of the test.
func holdOwnerLock(t *testing.T, runDir string) {
	t.Helper()
	f, err := runlog.AcquireOwnerLock(runDir)
	if err != nil {
		t.Fatalf("AcquireOwnerLock: %v", err)
	}
	t.Cleanup(func() { f.Close() })
}

// leaveOwnerLockFree creates runDir's owner lock file and holds nothing on
// it: the owner is gone.
func leaveOwnerLockFree(t *testing.T, runDir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(runDir, runlog.OwnerLockName), nil, 0o600); err != nil {
		t.Fatalf("write owner lock: %v", err)
	}
}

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
