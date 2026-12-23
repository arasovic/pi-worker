//go:build darwin || linux

package admission

import "testing"

func TestOnlyTheOldestQueuedTicketGetsAFreeSlot(t *testing.T) {
	root := t.TempDir()
	g := openTestGate(t, root, 2)
	tickets := prepare(t, g, 1, 2, 3)

	third := startWait(t, tickets[2])
	third.mustStayBlocked(t) // two free slots, but older tickets are queued
	first := mustWait(t, tickets[0])
	third.mustStayBlocked(t) // one older ticket is still queued
	mustWait(t, tickets[1])
	third.mustStayBlocked(t) // both slots are taken
	if got, want := queue(t, root), "t1:leased t2:leased t3:queued"; got != want {
		t.Fatalf("queue = %q, want %q", got, want)
	}

	if err := first.Release(); err != nil {
		t.Fatal(err)
	}
	third.mustBeGranted(t)
	if got, want := queue(t, root), "t2:leased t3:leased"; got != want {
		t.Errorf("queue = %q, want %q", got, want)
	}
}
