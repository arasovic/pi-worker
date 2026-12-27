//go:build darwin || linux

package admission

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenRejects(t *testing.T) {
	open := func(root string, maxLive int) func() error {
		return func() error {
			_, err := Open(root, maxLive, nil)
			return err
		}
	}
	for name, tc := range map[string]struct {
		open func() error
		want string
	}{
		"empty root":        {open("", 1), "root must not be empty"},
		"zero capacity":     {open(t.TempDir(), 0), "maxLive must be positive, got 0"},
		"negative capacity": {open(t.TempDir(), -1), "maxLive must be positive, got -1"},
		"unknown own identity": {func() error {
			g := newGate(t.TempDir(), 1, nil)
			g.procs.createTime = func(int) (int64, error) { return 0, errors.New("denied") }
			return g.open()
		}, "admission open: current owner"},
	} {
		if err := tc.open(); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: error = %v, want %q", name, err, tc.want)
		}
	}
}

func TestOwnerIdentityIsSampledByOpen(t *testing.T) {
	g := openTestGate(t, t.TempDir(), 1)
	g.procs.self = func() int { return 9090 }
	if got := g.OwnerIdentity(); got != testOwner {
		t.Errorf("OwnerIdentity() = %+v, want %+v", got, testOwner)
	}
}

func TestDamagedStateStopsEveryOperationUntilItIsRepaired(t *testing.T) {
	root := t.TempDir()
	g := openTestGate(t, root, 1)
	tickets := prepare(t, g, 1, 2, 3)
	lease := mustWait(t, tickets[0])
	path := filepath.Join(root, "state.json")
	good := readFile(t, path)
	const damaged = `{bad json`
	writeStateFile(t, root, damaged)

	refused := func(prefix string, err error) {
		t.Helper()
		if err == nil || !strings.HasPrefix(err.Error(), prefix) {
			t.Errorf("error = %v, want the prefix %q", err, prefix)
		}
	}
	_, err := Open(root, 1, nil)
	refused("admission open: load admission state ", err)
	_, err = g.Prepare([]Request{{RunID: "run", WorkerID: 4}})
	refused("admission prepare: load admission state ", err)
	lease.Release()
	refused("admission cleanup: load admission state ", tickets[1].Cancel())
	_, err = tickets[2].Wait(t.Context())
	refused("admission wait: load admission state ", err)
	if got := readFile(t, path); got != damaged {
		t.Fatalf("state.json = %q, want it unchanged", got)
	}

	// The three tickets still leave the queue, which others wait for.
	writeStateFile(t, root, good)
	waitForRuns(t, root, "")
}

func TestUpdateRemovesOnlyTicketsOfGoneOwners(t *testing.T) {
	root := t.TempDir()
	gone := OwnerIdentity{PID: 9999, CreateTime: 1}
	live := queuedTicket("live", 1, testOwner)
	live.State = ticketLeased
	leftSlot := queuedTicket("left a slot", 3, gone)
	leftSlot.State = ticketLeased
	otherRun := queuedTicket("other run", 4, gone)
	otherRun.RunID = "alive all the same"
	saveState(t, root, 6, live, queuedTicket("left", 2, gone), leftSlot, otherRun, queuedTicket("waiting", 5, testOwner))
	g := openTestGate(t, root, 1)
	g.ownerAlive = func(runID string, owner OwnerIdentity) bool {
		return owner == testOwner || runID == otherRun.RunID
	}
	noChange := func(*state) (bool, error) { return false, nil }

	if err := g.updateState(noChange); err != nil {
		t.Fatal(err)
	}
	if got, want := queue(t, root), "live:leased other run:queued waiting:queued"; got != want {
		t.Errorf("queue = %q, want %q", got, want)
	}
	if got := readState(t, root).NextSequence; got != 6 {
		t.Errorf("nextSequence = %d, want 6", got)
	}

	// With nothing to remove the file is not rewritten.
	path := filepath.Join(root, "state.json")
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.updateState(noChange); err != nil {
		t.Fatal(err)
	}
	if after, err := os.Stat(path); err != nil || !os.SameFile(before, after) {
		t.Errorf("state.json was replaced: %v", err)
	}
}
