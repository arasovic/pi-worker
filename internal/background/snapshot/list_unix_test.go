//go:build darwin || linux

package snapshot

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
)

// TestListRunsNonTerminalDeadSupervisorIsInterrupted requires that a
// non-terminal snapshot whose supervisor is provably dead lists as
// interrupted, by the same liveness answer runlog.List uses.
func TestListRunsNonTerminalDeadSupervisorIsInterrupted(t *testing.T) {
	root := t.TempDir()
	pid, createTime := startAndStopProcess(t)
	acceptedAt := time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)
	snap, err := New(Acceptance{
		RunID:            "20260901T120000Z-2",
		AcceptedAt:       acceptedAt,
		Workspace:        "/test-workspace",
		Supervisor:       ProcessIdentity{PID: pid, CreateTime: createTime},
		Tasks:            []run.Task{{Prompt: "task", Model: "acme/a", ThinkingLevel: pi.ThinkingLow}},
		ExecutionTimeout: time.Minute,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	store, err := NewStore(root)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if err := createUnlockedSnapshot(store, snap); err != nil {
		t.Fatalf("Create: %v", err)
	}

	runs, err := ListRuns(root)
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("runs = %+v, want one entry", runs)
	}
	if runs[0].Outcome != "interrupted" {
		t.Fatalf("outcome = %q, want interrupted", runs[0].Outcome)
	}
}

// TestListRunsHeldOwnerLockIsRunningEvenWithDeadPid requires that a held
// owner lock lists the run as running although its recorded supervisor pid
// is gone, and that the entry's path is the run directory.
func TestListRunsHeldOwnerLockIsRunningEvenWithDeadPid(t *testing.T) {
	root := t.TempDir()
	pid, createTime := startAndStopProcess(t)
	runID := storeLiveSnapshot(t, root, ProcessIdentity{PID: pid, CreateTime: createTime})
	runDir := filepath.Join(root, runID)
	holdOwnerLock(t, runDir)

	runs, err := ListRuns(root)
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 1 || runs[0].Outcome != "running" {
		t.Fatalf("runs = %+v, want one running entry", runs)
	}
	if runs[0].Path != runDir {
		t.Fatalf("path = %q, want the run directory %q", runs[0].Path, runDir)
	}
}

// TestListRunsFreeOwnerLockIsInterruptedEvenWithLivePid requires that a free
// owner lock lists the run as interrupted although its recorded supervisor
// pid is alive.
func TestListRunsFreeOwnerLockIsInterruptedEvenWithLivePid(t *testing.T) {
	root := t.TempDir()
	runID := storeLiveSnapshot(t, root, liveIdentity(t))
	leaveOwnerLockFree(t, filepath.Join(root, runID))

	runs, err := ListRuns(root)
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 1 || runs[0].Outcome != "interrupted" {
		t.Fatalf("runs = %+v, want one interrupted entry", runs)
	}
}
