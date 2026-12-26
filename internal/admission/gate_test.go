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
			_, err := Open(root, maxLive)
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
			g := newGate(t.TempDir(), 1)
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
	_, err := Open(root, 1)
	refused("admission open: load admission state ", err)
	_, err = g.Prepare([]Request{{RunID: "run", WorkerID: 4}})
	refused("admission prepare: load admission state ", err)
	refused("admission release: load admission state ", lease.Release())
	refused("admission cleanup: load admission state ", tickets[1].Cancel())
	_, err = tickets[2].Wait(t.Context())
	refused("admission wait: load admission state ", err)
	if got := readFile(t, path); got != damaged {
		t.Fatalf("state.json = %q, want it unchanged", got)
	}

	// What failed can be tried again, and after success it does nothing.
	writeStateFile(t, root, good)
	retry := func(when string) {
		t.Helper()
		for operation, err := range map[string]error{
			"Release":           lease.Release(),
			"Cancel":            tickets[1].Cancel(),
			"Cancel after Wait": tickets[2].Cancel(),
		} {
			if err != nil {
				t.Errorf("%s %s = %v, want nil", operation, when, err)
			}
		}
	}
	retry("after the repair")
	if got := queue(t, root); got != "" {
		t.Errorf("queue = %q, want it empty", got)
	}
	writeStateFile(t, root, damaged)
	retry("after success")

	g.file.root = path // a file, so there is no lock in it
	_, err = g.Prepare([]Request{{RunID: "run", WorkerID: 4}})
	refused("admission prepare: lock state: ", err)
}

func TestUpdateRemovesOnlyTicketsOfGoneOwners(t *testing.T) {
	root := t.TempDir()
	live := queuedTicket("live", 1, testOwner)
	live.State = ticketLeased
	gone := queuedTicket("gone", 2, OwnerIdentity{PID: 9999, CreateTime: 1})
	reused := queuedTicket("reused", 3, OwnerIdentity{PID: 8000, CreateTime: 1})
	reused.State = ticketLeased
	saveState(t, root, 6, live, gone, reused,
		queuedTicket("unreadable", 4, OwnerIdentity{PID: 7000, CreateTime: 1}),
		queuedTicket("waiting", 5, testOwner))
	g := openTestGate(t, root, 1)
	g.procs = fakeProcesses(map[int]int64{7000: 0, 8000: 2})
	noChange := func(*state) (bool, error) { return false, nil }

	if err := g.updateState(noChange); err != nil {
		t.Fatal(err)
	}
	if got, want := queue(t, root), "live:leased unreadable:queued waiting:queued"; got != want {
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
