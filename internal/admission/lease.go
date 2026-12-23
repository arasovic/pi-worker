package admission

import (
	"context"
	"fmt"
	"slices"
	"sync"
)

// Lease is one occupied slot of the Gate.
type Lease struct {
	gate     *Gate
	ticketID string

	mu       sync.Mutex // makes Release idempotent
	released bool
}

// tryGrant leases the ticket when it is the oldest queued one and a slot is
// free. It returns no lease and no error when the ticket has to wait. ctx is
// checked under the lock, so an ended context never takes a slot.
func (g *Gate) tryGrant(ctx context.Context, ticketID string) (*Lease, error) {
	var lease *Lease
	err := g.updateState(func(st *state) (bool, error) {
		i := st.find(ticketID)
		if i < 0 {
			return false, fmt.Errorf("ticket %q not found: reaped while waiting: %w", ticketID, errQueueTicketMissing)
		}
		if !st.grantable(i, g.maxLive) {
			return false, nil
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		st.Tickets[i].State = ticketLeased
		lease = &Lease{gate: g, ticketID: ticketID}
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	return lease, nil
}

// grantable reports whether the ticket at i may be leased now.
func (s *state) grantable(i, maxLive int) bool {
	candidate := s.Tickets[i]
	if candidate.State != ticketQueued {
		return false
	}
	leased := 0
	for _, other := range s.Tickets {
		switch {
		case other.State == ticketLeased:
			leased++
		case other.State == ticketQueued && other.Sequence < candidate.Sequence:
			return false
		}
	}
	return leased < maxLive
}

// Release frees the slot. Calls after the first success do nothing.
func (l *Lease) Release() error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.released {
		return nil
	}
	err := l.gate.updateState(func(st *state) (bool, error) {
		i := st.find(l.ticketID)
		if i < 0 {
			return false, fmt.Errorf("ticket %q not found", l.ticketID)
		}
		if held := st.Tickets[i]; held.State != ticketLeased {
			return false, fmt.Errorf("ticket %q is not leased (state=%s)", l.ticketID, held.State)
		} else if held.OwnerPID != l.gate.owner.PID || held.OwnerCreateTime != l.gate.owner.CreateTime {
			return false, fmt.Errorf("ticket %q owner mismatch", l.ticketID)
		}
		st.Tickets = slices.Delete(st.Tickets, i, i+1)
		return true, nil
	})
	if err != nil {
		return fmt.Errorf("admission release: %w", err)
	}
	l.released = true
	return nil
}
