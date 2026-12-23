package admission

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// testOwner is the process behind the Gates that openTestGate returns.
var testOwner = OwnerIdentity{PID: 5000, CreateTime: 5000000}

// fakeProcesses is a process table seen by testOwner. running maps a pid to its
// creation time, and zero stands for a time that cannot be read.
func fakeProcesses(running map[int]int64) processes {
	table := map[int]int64{testOwner.PID: testOwner.CreateTime}
	maps.Copy(table, running)
	return processes{
		self: func() int { return testOwner.PID },
		exists: func(pid int) (bool, error) {
			_, ok := table[pid]
			return ok, nil
		},
		createTime: func(pid int) (int64, error) { return table[pid], nil },
	}
}

// openTestGate returns a Gate with a fake process table, a short poll and the
// ticket ids t1, t2 and so on.
func openTestGate(t *testing.T, root string, maxLive int) *Gate {
	t.Helper()
	g := newGate(root, maxLive)
	g.procs = fakeProcesses(nil)
	g.pollEvery = time.Millisecond
	var ids atomic.Int32
	g.newTicketID = func() (string, error) { return fmt.Sprintf("t%d", ids.Add(1)), nil }
	if err := g.open(); err != nil {
		t.Fatalf("open: %v", err)
	}
	return g
}

// prepare enqueues one batch with a ticket for each worker.
func prepare(t *testing.T, g *Gate, workers ...int) []*QueueTicket {
	t.Helper()
	requests := make([]Request, len(workers))
	for i, worker := range workers {
		requests[i] = Request{RunID: "run", WorkerID: worker}
	}
	tickets, err := g.Prepare(requests)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	return tickets
}

func mustWait(t *testing.T, ticket *QueueTicket) *Lease {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	lease, err := ticket.Wait(ctx)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	return lease
}

func readState(t *testing.T, root string) state {
	t.Helper()
	unlock, err := lockState(root)
	if err != nil {
		t.Fatalf("lock state: %v", err)
	}
	defer unlock()
	st, err := newStateFile(root).load()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// queue describes the tickets in the state file, oldest first.
func queue(t *testing.T, root string) string {
	t.Helper()
	var tickets []string
	for _, ticket := range readState(t, root).Tickets {
		tickets = append(tickets, ticket.ID+":"+ticket.State)
	}
	return strings.Join(tickets, " ")
}

func saveState(t *testing.T, root string, nextSequence int, tickets ...ticket) {
	t.Helper()
	st := state{SchemaVersion: schemaVersion, NextSequence: nextSequence, Tickets: tickets}
	if err := newStateFile(root).save(st); err != nil {
		t.Fatal(err)
	}
}

func queuedTicket(id string, sequence int, owner OwnerIdentity) ticket {
	return ticket{ID: id, Sequence: sequence, RunID: "run", WorkerID: 1,
		OwnerPID: owner.PID, OwnerCreateTime: owner.CreateTime, State: ticketQueued}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeStateFile(t *testing.T, root, content string) string {
	t.Helper()
	path := filepath.Join(root, "state.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
