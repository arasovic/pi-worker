//go:build darwin || linux

package admission

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func TestPrepareEnqueuesABatchInOneWrite(t *testing.T) {
	root := t.TempDir()
	g := openTestGate(t, root, 1)
	saves := 0
	save := g.save
	g.save = func(s state) error { saves++; return save(s) }

	tickets := prepare(t, g, 2, 1, 3)

	want := state{SchemaVersion: 1, NextSequence: 4}
	for i, worker := range []int{2, 1, 3} {
		queued := queuedTicket(fmt.Sprintf("t%d", i+1), i+1, testOwner)
		queued.WorkerID = worker
		want.Tickets = append(want.Tickets, queued)
	}
	if got := readState(t, root); !reflect.DeepEqual(got, want) {
		t.Errorf("state = %+v, want %+v", got, want)
	}
	for i, ticket := range tickets {
		if ticket.ticketID != want.Tickets[i].ID {
			t.Errorf("ticket %d = %q, want %q", i, ticket.ticketID, want.Tickets[i].ID)
		}
	}
	if saves != 1 {
		t.Errorf("saves = %d, want 1", saves)
	}
}

func TestPrepareRejectsAndLeavesTheQueue(t *testing.T) {
	one := []Request{{RunID: "run", WorkerID: 1}}
	two := []Request{{RunID: "run", WorkerID: 1}, {RunID: "run", WorkerID: 2}}
	ids := func(id string) func(*Gate) {
		return func(g *Gate) { g.newTicketID = func() string { return id } }
	}
	for name, tc := range map[string]struct {
		requests     []Request
		rig          func(*Gate)
		nextSequence int
		want         string
	}{
		"no requests":             {want: "requests must not be empty"},
		"empty runId":             {requests: []Request{{WorkerID: 1}}, want: "request 1: runId must not be empty"},
		"zero workerId":           {requests: []Request{{RunID: "run"}}, want: "request 1: workerId must be positive, got 0"},
		"negative workerId":       {requests: []Request{{RunID: "run", WorkerID: -3}}, want: "workerId must be positive, got -3"},
		"two runs":                {requests: []Request{{RunID: "a", WorkerID: 1}, {RunID: "b", WorkerID: 2}}, want: `request 2: runId "b" must match first runId "a"`},
		"repeated worker":         {requests: []Request{one[0], one[0]}, want: "request 2: duplicate workerId 1"},
		"one id twice in a batch": {requests: two, rig: ids("new"), want: `state.json: duplicate ticket id "new"`},
		"id of a queued ticket":   {requests: one, rig: ids("held"), want: `state.json: duplicate ticket id "held"`},
		"sequences used up":       {requests: two, nextSequence: math.MaxInt - 1, want: "state.json: nextSequence must be positive"},
		"failed save": {requests: one, want: "admission prepare: disk full", rig: func(g *Gate) {
			g.save = func(state) error { return errors.New("disk full") }
		}},
		// A file is no place for the lock.
		"failed lock": {requests: one, want: "admission prepare: lock state: ", rig: func(g *Gate) { g.file.root = g.file.path() }},
	} {
		root := t.TempDir()
		nextSequence := max(tc.nextSequence, 2)
		saveState(t, root, nextSequence, queuedTicket("held", 1, testOwner))
		g := openTestGate(t, root, 1)
		if tc.rig != nil {
			tc.rig(g)
		}
		path := filepath.Join(root, "state.json")
		before := readFile(t, path)

		tickets, err := g.Prepare(tc.requests)

		if tickets != nil || err == nil || !strings.HasPrefix(err.Error(), "admission prepare: ") || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Prepare = %v, %v, want no tickets and %q", name, tickets, err, tc.want)
		}
		if after := readFile(t, path); after != before {
			t.Errorf("%s: state.json = %s, want %s", name, after, before)
		}
	}
}

func TestAFailedUpdateStillRemovesGoneOwners(t *testing.T) {
	root := t.TempDir()
	gone := queuedTicket("gone", 1, OwnerIdentity{PID: 9999, CreateTime: 1})
	saveState(t, root, 3, gone, queuedTicket("held", 2, testOwner))
	g := openTestGate(t, root, 1)

	if _, err := g.tryGrant(context.Background(), "missing"); !errors.Is(err, errQueueTicketMissing) {
		t.Fatalf("tryGrant of a missing ticket = %v", err)
	}
	if got := queue(t, root); got != "held:queued" {
		t.Errorf("queue = %q, want only the held ticket", got)
	}
}

func TestConcurrentPreparesKeepEveryBatchWhole(t *testing.T) {
	root := t.TempDir()
	const runs = 8
	var wg sync.WaitGroup
	for i := range runs {
		// Each Gate opens the lock file itself, as another process would.
		g := openTestGate(t, root, 1)
		g.newTicketID = rand.Text
		run := fmt.Sprintf("run%d", i)
		wg.Go(func() {
			if _, err := g.Prepare([]Request{{run, 1}, {run, 2}, {run, 3}}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()

	tickets := readState(t, root).Tickets
	if len(tickets) != 3*runs {
		t.Fatalf("tickets = %d, want %d: an enqueue was lost", len(tickets), 3*runs)
	}
	for i, got := range tickets {
		if got.Sequence != i+1 || got.WorkerID != i%3+1 || got.RunID != tickets[i-i%3].RunID {
			t.Errorf("ticket %d = %+v, want the batches whole and in sequence", i, got)
		}
	}
}
