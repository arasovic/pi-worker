package admission

import "context"

// Lease is one occupied slot of the Gate.
type Lease struct {
	gate     *Gate
	ticketID string
}

// tryGrant leases the ticket when it is the oldest queued one and a slot is
// free. It returns no lease and no error when the ticket has to wait. ctx is
// checked under the lock, so an ended context never takes a slot.
func (g *Gate) tryGrant(ctx context.Context, ticketID string) (*Lease, error) {
	var lease *Lease
	err := g.updateState(func(st *state) (bool, error) {
		i := st.find(ticketID)
		if i < 0 {
			return false, errQueueTicketMissing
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

// Release frees the slot, at once or as soon as the state can be saved.
func (l *Lease) Release() { _ = l.gate.drop(l.ticketID) }
