package admission

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
)

var (
	// errQueueTicketCancelled is why Wait gives up when Cancel wins.
	errQueueTicketCancelled = errors.New("ticket cancelled")
	// errQueueTicketMissing is why Wait gives up when something else took the
	// ticket out of the state file.
	errQueueTicketMissing = errors.New("ticket is no longer in the queue")
)

// QueueTicket is an enqueued request that has no lease yet.
type QueueTicket struct {
	gate     *Gate
	ticketID string
	// beforeTryGrant runs before each attempt of Wait. A test stops Wait there.
	beforeTryGrant func()

	// mu guards the fields below.
	mu              sync.Mutex
	waited          bool
	cancelRequested bool
	cancelled       bool   // the ticket is out of the queue, which needs a request
	releasePending  *Lease // granted after a cancel, and not released yet
}

// Wait blocks until the ticket is granted. When ctx ends, Cancel is called or a
// step fails, Wait cancels the ticket and returns the cause joined with any
// error of the cancel. A ticket can be waited for once.
func (t *QueueTicket) Wait(ctx context.Context) (*Lease, error) {
	t.mu.Lock()
	if t.waited {
		t.mu.Unlock()
		return nil, errors.New("admission wait: already waited")
	}
	if t.cancelRequested {
		t.mu.Unlock()
		return nil, t.abandon(errQueueTicketCancelled)
	}
	t.waited = true
	t.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, t.abandon(err)
	}
	for {
		if t.cancelIntended() {
			return nil, t.abandon(errQueueTicketCancelled)
		}
		if t.beforeTryGrant != nil {
			t.beforeTryGrant()
		}
		lease, err := t.gate.tryGrant(ctx, t.ticketID)
		if err != nil {
			// A ticket that a concurrent Cancel removed is not a failure.
			if t.cancelIntended() && errors.Is(err, errQueueTicketMissing) {
				return nil, t.abandon(errQueueTicketCancelled)
			}
			return nil, t.abandon(err)
		}
		if lease != nil {
			return t.deliver(ctx, lease)
		}
		select {
		case <-ctx.Done():
			return nil, t.abandon(ctx.Err())
		case <-time.After(t.gate.pollEvery):
		}
	}
}

// deliver returns a granted lease. When ctx ended or a cancel arrived during the
// grant, it releases the lease instead. This check decides which of the two won.
func (t *QueueTicket) deliver(ctx context.Context, lease *Lease) (*Lease, error) {
	t.mu.Lock()
	done := ctx.Err() != nil
	if !done && !t.cancelRequested {
		t.mu.Unlock()
		return lease, nil
	}
	t.cancelRequested = true
	t.releasePending = lease
	t.mu.Unlock()
	cause := errQueueTicketCancelled
	if done {
		cause = ctx.Err()
	}
	return nil, t.abandon(cause)
}

func (t *QueueTicket) cancelIntended() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cancelRequested
}

// abandon cancels the ticket and returns the error of Wait. The prefix is added
// only here, so a cause has none.
func (t *QueueTicket) abandon(cause error) error {
	return fmt.Errorf("admission wait: %w", errors.Join(cause, t.Cancel()))
}

// Cancel takes the ticket out of the queue and releases a lease that Wait could
// not deliver. It may be called before or during Wait. After success it does
// nothing, and after an error it may be called again.
func (t *QueueTicket) Cancel() error {
	t.mu.Lock()
	defer t.mu.Unlock()

	t.cancelRequested = true
	if t.releasePending != nil {
		if err := t.releasePending.Release(); err != nil {
			return err
		}
		t.releasePending = nil
	}
	if t.cancelled {
		return nil
	}
	if err := t.gate.removeQueuedTicket(t.ticketID); err != nil {
		return err
	}
	t.cancelled = true
	return nil
}

// removeQueuedTicket removes the ticket if it is still queued. A leased ticket
// stays, because only its Lease may remove it.
func (g *Gate) removeQueuedTicket(ticketID string) error {
	err := g.updateState(func(st *state) (bool, error) {
		i := st.find(ticketID)
		if i < 0 || st.Tickets[i].State != ticketQueued {
			return false, nil
		}
		st.Tickets = slices.Delete(st.Tickets, i, i+1)
		return true, nil
	})
	if err != nil {
		return fmt.Errorf("admission cleanup: %w", err)
	}
	return nil
}
