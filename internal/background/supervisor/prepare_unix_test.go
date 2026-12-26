//go:build darwin || linux

package supervisor

import (
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// A failed preparation stores no snapshot and leaves no ticket.
func TestPrepareFailureLeavesNothing(t *testing.T) {
	writeState := func(t *testing.T, req Request, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(req.AdmissionRoot, "state.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name  string
		plant func(t *testing.T, req *Request)
		want  []string
		taken bool // the failure comes after the tickets were prepared
	}{
		{name: "invalid request", want: []string{"(run bogus): validate request: runId: too short"},
			plant: func(_ *testing.T, req *Request) { req.RunID = "bogus" }},
		{name: "corrupt admission state", want: []string{"): admission open: load admission state "},
			plant: func(t *testing.T, req *Request) { writeState(t, *req, []byte(`{"schemaVersion":`)) }},
		{name: "ticket sequence overflow", want: []string{"): admission prepare: save admission state ", "nextSequence must be positive"},
			plant: func(t *testing.T, req *Request) {
				writeState(t, *req, mustMarshalJSON(t, bgtest.AdmissionState{
					SchemaVersion: 1, NextSequence: math.MaxInt, Tickets: []bgtest.AdmissionTicket{},
				}))
			}},
		{name: "run directory taken", want: []string{"): create snapshot (", "already exists"}, taken: true,
			plant: func(t *testing.T, req *Request) {
				if err := os.WriteFile(filepath.Join(req.BackgroundRoot, req.RunID), []byte("taken"), 0o600); err != nil {
					t.Fatal(err)
				}
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := tempRootsRequest(t)
			runID := req.RunID
			tc.plant(t, &req)
			state := filepath.Join(req.AdmissionRoot, "state.json")
			before, _ := os.ReadFile(state)

			prep, err := prepare(req)
			if err == nil || prep != nil {
				t.Fatalf("prepare = %v, %v, want a failure with nothing to undo", prep, err)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want %q", err, want)
				}
			}
			var planted []string
			if tc.taken {
				planted = []string{runID}
				requireNoTickets(t, req.AdmissionRoot)
			} else if after, _ := os.ReadFile(state); string(after) != string(before) {
				t.Errorf("admission state = %q, want %q", after, before)
			}
			if got := dirNames(t, req.BackgroundRoot); !slices.Equal(got, planted) {
				t.Errorf("background root = %v, want %v", got, planted)
			}
		})
	}
}

func TestRollbackRemovesTheSnapshotAndTickets(t *testing.T) {
	req := tempRootsRequest(t)
	prep, err := prepare(req)
	if err != nil {
		t.Fatal(err)
	}
	for _, attempt := range []string{"first", "second"} {
		if err := prep.rollback(); err != nil {
			t.Fatalf("%s rollback: %v", attempt, err)
		}
		requireDirEmpty(t, req.BackgroundRoot)
		requireNoTickets(t, req.AdmissionRoot)
		if prep.ownerLock != nil {
			t.Errorf("%s rollback kept the owner lock open", attempt)
		}
	}
}

// The garbage collector closes an unreferenced file, and a lock closed that way
// would tell every reader the supervisor is gone.
func TestPreparationKeepsTheOwnerLockHeld(t *testing.T) {
	req := tempRootsRequest(t)
	prep, err := prepare(req)
	if err != nil {
		t.Fatal(err)
	}
	// Finalizers run on their own goroutine, so probe over a short window.
	for i := range 10 {
		runtime.GC()
		if got := runlog.ProbeOwnerLock(filepath.Join(req.BackgroundRoot, req.RunID)); got != runlog.LockHeld {
			t.Fatalf("owner lock after collection %d = %v, want held", i+1, got)
		}
		time.Sleep(10 * time.Millisecond)
	}
	runtime.KeepAlive(prep)
}
