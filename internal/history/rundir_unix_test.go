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
	runDir := writeRunDir(t, h.Records, runID)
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
	if len(results) != 1 || results[0].Fate != Spared || !slices.Equal(plan.Outcome.KeptRunning, []string{runID}) || len(plan.Outcome.Deleted) != 0 {
		t.Fatalf("Delete reported %+v with outcome %+v, want the run kept as running", results, plan.Outcome)
	}
	requirePresent(t, filepath.Join(runDir, "snapshot.json"), lockPath)
}
