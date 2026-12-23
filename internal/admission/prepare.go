package admission

import (
	"errors"
	"fmt"
	"math"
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
	if g == nil {
		return nil, errors.New("admission prepare: gate must not be nil")
	}
	if len(requests) == 0 {
		return nil, errors.New("admission prepare: requests must not be empty")
	}
	if err := validateBatch(requests); err != nil {
		return nil, fmt.Errorf("admission prepare: %w", err)
	}
	// The ids are generated before the lock is taken.
	drafts, err := g.draftTickets(requests)
	if err != nil {
		return nil, fmt.Errorf("admission prepare: %w", err)
	}
	err = g.updateState(func(st *state) (bool, error) {
		if err := st.enqueue(drafts); err != nil {
			return false, err
		}
		return true, nil
	})
	if err != nil {
		return nil, fmt.Errorf("admission prepare: %w", err)
	}

	tickets := make([]*QueueTicket, len(drafts))
	for i, draft := range drafts {
		tickets[i] = &QueueTicket{gate: g, ticketID: draft.ID}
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

// draftTickets returns the queued tickets of the requests, without sequences.
func (g *Gate) draftTickets(requests []Request) ([]ticket, error) {
	drafts := make([]ticket, len(requests))
	for i, r := range requests {
		id, err := g.newTicketID()
		if err != nil {
			return nil, fmt.Errorf("request %d: %w", i+1, err)
		}
		drafts[i] = ticket{
			ID:              id,
			RunID:           r.RunID,
			WorkerID:        r.WorkerID,
			OwnerPID:        g.owner.PID,
			OwnerCreateTime: g.owner.CreateTime,
			State:           ticketQueued,
		}
	}
	seen := make(map[string]bool, len(drafts))
	for i, draft := range drafts {
		if seen[draft.ID] {
			return nil, fmt.Errorf("request %d: duplicate generated ticket id %q", i+1, draft.ID)
		}
		seen[draft.ID] = true
	}
	return drafts, nil
}

// enqueue appends the drafts to the queue with the next sequences.
func (s *state) enqueue(drafts []ticket) error {
	for i, draft := range drafts {
		if s.find(draft.ID) >= 0 {
			return fmt.Errorf("request %d: duplicate generated ticket id %q collides with existing ticket", i+1, draft.ID)
		}
	}
	if s.NextSequence > math.MaxInt-len(drafts) {
		return errors.New("sequence overflow")
	}
	for _, draft := range drafts {
		draft.Sequence = s.NextSequence
		s.NextSequence++
		s.Tickets = append(s.Tickets, draft)
	}
	return nil
}
