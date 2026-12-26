package admission

import (
	"context"
	"errors"
	"fmt"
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
	delivered       bool // Wait returned a lease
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
// grant, it gives the slot back instead. This check decides which of the two won.
func (t *QueueTicket) deliver(ctx context.Context, lease *Lease) (*Lease, error) {
	t.mu.Lock()
	cause := ctx.Err()
	if cause == nil && t.cancelRequested {
		cause = errQueueTicketCancelled
	}
	t.delivered = cause == nil
	t.mu.Unlock()
	if cause != nil {
		return nil, t.abandon(cause)
	}
	return lease, nil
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

// Cancel takes the ticket out of the queue. It may be called before or during
// Wait, and more than once. It does nothing after Wait returned a lease, which
// frees its slot itself. An error only says that the ticket leaves later.
func (t *QueueTicket) Cancel() error {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.delivered {
		return nil
	}
	t.cancelRequested = true
	if err := t.gate.drop(t.ticketID); err != nil {
		return fmt.Errorf("admission cleanup: %w", err)
	}
	return nil
}
