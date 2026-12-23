//go:build unix

package history

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/arasovic/pi-worker/internal/runlog"
)

// The lock is free when the run is listed and held when it is deleted, as when
// another prune or a run takes it in between.
func TestDeleteSparesARunDirectoryLockedAfterThePlan(t *testing.T) {
	h := newHistory(t)
	const runID = "20260830T101500Z-1"
	runDir := writeRunDir(t, h.records, runID)
	lockPath := filepath.Join(runDir, runlog.OwnerLockName)
	writeFile(t, lockPath, "")
	plan := planAndPin(t, h, 0)

	// A second open of the file is a separate lock holder, also in this process.
	f, err := os.Open(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if held, err := runlog.TryLockOwner(f); !held || err != nil {
		t.Fatalf("take owner lock = (%t, %v)", held, err)
	}

	results := deleteAll(plan)
	if len(results) != 1 || results[0].Fate != Spared || !slices.Equal(plan.Outcome().KeptRunning, []string{runID}) || len(plan.Outcome().Deleted) != 0 {
		t.Fatalf("Delete reported %+v with outcome %+v, want the run kept as running", results, plan.Outcome())
	}
	requirePresent(t, filepath.Join(runDir, "snapshot.json"), lockPath)
}

// The owner lock goes last: a delete that fails part way leaves it, and with it
// the claim on the directory.
func TestDeleteKeepsTheOwnerLockWhenARemovalFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes files from a read-only directory")
	}
	h := newHistory(t)
	runDir := writeRunDir(t, h.records, "20260830T101500Z-1")
	writeTranscript(t, runDir, "worker-1", "a.jsonl")
	worker := filepath.Join(runDir, "worker-1")
	if err := os.Chmod(worker, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(worker, 0o700) })

	_, results := prune(t, h, 0)
	if len(results) != 1 || results[0].Fate != Failed {
		t.Fatalf("Delete reported %+v, want the run failed", results)
	}
	requirePresent(t, filepath.Join(runDir, runlog.OwnerLockName), filepath.Join(worker, "a.jsonl"))
}
