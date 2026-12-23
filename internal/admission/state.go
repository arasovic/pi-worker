package admission

import (
	"errors"
	"fmt"
	"slices"
)

// schemaVersion is the only supported version of the state document.
const schemaVersion = 1

// The values of ticket.State.
const (
	ticketQueued = "queued"
	ticketLeased = "leased"
)

// state is the document in state.json. Its tickets are in ascending sequence
// order, and every sequence is below NextSequence.
type state struct {
	SchemaVersion int      `json:"schemaVersion"`
	NextSequence  int      `json:"nextSequence"`
	Tickets       []ticket `json:"tickets"`
}

// ticket is one request that waits for a slot or holds one.
type ticket struct {
	ID              string `json:"id"`
	Sequence        int    `json:"sequence"`
	RunID           string `json:"runId"`
	WorkerID        int    `json:"workerId"`
	OwnerPID        int    `json:"ownerPid"`
	OwnerCreateTime int64  `json:"ownerCreateTime"`
	State           string `json:"state"`
}

func emptyState() state {
	return state{SchemaVersion: schemaVersion, NextSequence: 1, Tickets: []ticket{}}
}

// find returns the index of the ticket with id, or -1.
func (s *state) find(id string) int {
	return slices.IndexFunc(s.Tickets, func(t ticket) bool { return t.ID == id })
}

// validate reports whether s is well formed.
func (s *state) validate() error {
	if s.SchemaVersion != schemaVersion {
		return fmt.Errorf("unsupported schemaVersion %d: want %d", s.SchemaVersion, schemaVersion)
	}
	if s.NextSequence <= 0 {
		return fmt.Errorf("nextSequence must be positive, got %d", s.NextSequence)
	}
	if s.Tickets == nil {
		return errors.New("tickets must not be nil")
	}
	seen := make(map[string]bool, len(s.Tickets))
	last := 0
	for i, t := range s.Tickets {
		if t.ID == "" {
			return fmt.Errorf("ticket %d: id must be non-empty", i)
		}
		if seen[t.ID] {
			return fmt.Errorf("duplicate ticket id %q", t.ID)
		}
		seen[t.ID] = true
		if err := t.validate(last); err != nil {
			return fmt.Errorf("ticket %d (%s): %w", i, t.ID, err)
		}
		last = t.Sequence
	}
	if last >= s.NextSequence {
		return fmt.Errorf("nextSequence %d must be greater than the largest existing sequence %d", s.NextSequence, last)
	}
	return nil
}

// validate checks the fields of a ticket that follows the sequence previous.
func (t ticket) validate(previous int) error {
	switch {
	case t.Sequence <= 0:
		return fmt.Errorf("sequence must be positive, got %d", t.Sequence)
	case t.Sequence <= previous:
		return fmt.Errorf("sequence %d must be greater than previous %d", t.Sequence, previous)
	case t.RunID == "":
		return errors.New("runId must be non-empty")
	case t.WorkerID <= 0:
		return fmt.Errorf("workerId must be positive, got %d", t.WorkerID)
	case t.OwnerPID <= 0:
		return fmt.Errorf("ownerPid must be positive, got %d", t.OwnerPID)
	case t.OwnerCreateTime <= 0:
		return fmt.Errorf("ownerCreateTime must be positive, got %d", t.OwnerCreateTime)
	case t.State != ticketQueued && t.State != ticketLeased:
		return fmt.Errorf("unknown state %q: want %q or %q", t.State, ticketQueued, ticketLeased)
	}
	return nil
}
