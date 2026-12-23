package admission

import (
	"errors"
	"fmt"
)

// Request describes one admission request.
type Request struct {
	RunID    string
	WorkerID int
}

// Prepare enqueues all requests of one run in one step, so their tickets are
// consecutive in the queue. It returns one QueueTicket per request, in input
// order. On error it enqueues nothing.
func (g *Gate) Prepare(requests []Request) ([]*QueueTicket, error) {
	if len(requests) == 0 {
		return nil, errors.New("admission prepare: requests must not be empty")
	}
	if err := validateBatch(requests); err != nil {
		return nil, fmt.Errorf("admission prepare: %w", err)
	}
	tickets := make([]*QueueTicket, len(requests))
	for i := range tickets {
		tickets[i] = &QueueTicket{gate: g, ticketID: g.newTicketID()}
	}
	err := g.updateState(func(st *state) (bool, error) {
		for i, r := range requests {
			st.enqueue(ticket{
				ID:              tickets[i].ticketID,
				RunID:           r.RunID,
				WorkerID:        r.WorkerID,
				OwnerPID:        g.owner.PID,
				OwnerCreateTime: g.owner.CreateTime,
				State:           ticketQueued,
			})
		}
		return true, nil
	})
	if err != nil {
		return nil, fmt.Errorf("admission prepare: %w", err)
	}
	return tickets, nil
}

// validateBatch checks that the requests name one run and distinct workers.
func validateBatch(requests []Request) error {
	runID := ""
	workers := make(map[int]bool, len(requests))
	for i, r := range requests {
		n := i + 1
		if r.RunID == "" {
			return fmt.Errorf("request %d: runId must not be empty", n)
		}
		if r.WorkerID <= 0 {
			return fmt.Errorf("request %d: workerId must be positive, got %d", n, r.WorkerID)
		}
		if runID == "" {
			runID = r.RunID
		} else if r.RunID != runID {
			return fmt.Errorf("request %d: runId %q must match first runId %q", n, r.RunID, runID)
		}
		if workers[r.WorkerID] {
			return fmt.Errorf("request %d: duplicate workerId %d", n, r.WorkerID)
		}
		workers[r.WorkerID] = true
	}
	return nil
}

// enqueue appends t with the next sequence. A repeated id or a sequence that
// overflows makes the state invalid, which refuses the save.
func (s *state) enqueue(t ticket) {
	t.Sequence = s.NextSequence
	s.NextSequence++
	s.Tickets = append(s.Tickets, t)
}
