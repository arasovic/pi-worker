//go:build darwin || linux

package admission

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestWaitGivesUpAndLeavesTheQueue(t *testing.T) {
	cancelTwice := func(t *testing.T, ticket *QueueTicket) {
		for range 2 {
			if err := ticket.Cancel(); err != nil {
				t.Errorf("Cancel: %v", err)
			}
		}
	}
	// A hook runs on the goroutine of Wait, between its check for a cancel and
	// the attempt, so no row depends on timing.
	for name, tc := range map[string]struct {
		slots   int
		arrange func(t *testing.T, ticket *QueueTicket, end context.CancelFunc)
		want    error
		text    string
	}{
		"context already ended": {1, func(_ *testing.T, _ *QueueTicket, end context.CancelFunc) { end() },
			context.Canceled, "admission wait: context canceled"},
		"context ends while queued": {1, func(_ *testing.T, ticket *QueueTicket, end context.CancelFunc) { ticket.beforeTryGrant = end },
			context.Canceled, "context canceled"},
		"context ends as a slot is free": {2, func(_ *testing.T, ticket *QueueTicket, end context.CancelFunc) { ticket.beforeTryGrant = end },
			context.Canceled, "admission wait: context canceled"},
		"cancelled before Wait": {1, func(t *testing.T, ticket *QueueTicket, _ context.CancelFunc) { cancelTwice(t, ticket) },
			errQueueTicketCancelled, "admission wait: ticket cancelled"},
		"cancelled while queued": {1, func(t *testing.T, ticket *QueueTicket, _ context.CancelFunc) {
			ticket.beforeTryGrant = func() { cancelTwice(t, ticket) }
		}, errQueueTicketCancelled, "admission wait: ticket cancelled"},
		"removed by someone else": {1, func(t *testing.T, ticket *QueueTicket, _ context.CancelFunc) {
			ticket.beforeTryGrant = func() {
				if err := ticket.gate.removeQueuedTicket(ticket.ticketID); err != nil {
					t.Error(err)
				}
			}
		}, errQueueTicketMissing, "reaped while waiting"},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			g := openTestGate(t, root, tc.slots)
			tickets := prepare(t, g, 1, 2)
			mustWait(t, tickets[0])
			// No attempt may take a slot, not even for a moment.
			save := g.save
			g.save = func(s state) error {
				if i := s.find("t2"); i >= 0 && s.Tickets[i].State == ticketLeased {
					t.Error("the ticket was saved as leased")
				}
				return save(s)
			}
			ctx, end := context.WithTimeout(t.Context(), 5*time.Second)
			defer end()
			tc.arrange(t, tickets[1], end)

			lease, err := tickets[1].Wait(ctx)

			if lease != nil || !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.text) {
				t.Fatalf("Wait = %v, %v, want no lease and %q", lease, err, tc.text)
			}
			if tc.want != errQueueTicketMissing && errors.Is(err, errQueueTicketMissing) {
				t.Errorf("Wait = %v, want no missing ticket in it", err)
			}
			if got := queue(t, root); got != "t1:leased" {
				t.Errorf("queue = %q, want t1:leased", got)
			}
		})
	}
}

func TestAGrantedTicketKeepsItsLease(t *testing.T) {
	root := t.TempDir()
	g := openTestGate(t, root, 2)
	ticket := prepare(t, g, 1)[0]
	mustWait(t, ticket)

	if lease, err := ticket.Wait(t.Context()); lease != nil || err == nil {
		t.Errorf("second Wait = %v, %v, want an error", lease, err)
	}
	if err := ticket.Cancel(); err != nil {
		t.Errorf("Cancel: %v", err)
	}
	if got := queue(t, root); got != "t1:leased" {
		t.Errorf("queue = %q, want t1:leased", got)
	}
}

func TestWaitReleasesALeaseItCannotDeliver(t *testing.T) {
	for name, tc := range map[string]struct {
		// during runs while the grant is saved, with the state still locked.
		during func(t *testing.T, ticket *QueueTicket, end context.CancelFunc)
		want   error
	}{
		"context ends during the grant": {func(_ *testing.T, _ *QueueTicket, end context.CancelFunc) { end() }, context.Canceled},
		"Cancel during the grant": {func(t *testing.T, ticket *QueueTicket, _ context.CancelFunc) {
			go func() {
				if err := ticket.Cancel(); err != nil {
					t.Error(err)
				}
			}()
			// Cancel holds the mutex until it has removed what it can, which
			// needs the lock that the grant still holds.
			for ticket.mu.TryLock() {
				ticket.mu.Unlock()
				time.Sleep(time.Millisecond)
			}
		}, errQueueTicketCancelled},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			g := openTestGate(t, root, 1)
			ticket := prepare(t, g, 1)[0]
			ctx, end := context.WithCancel(t.Context())
			defer end()
			save, saves := g.save, 0
			g.save = func(s state) error {
				err := save(s)
				if saves++; saves == 1 {
					tc.during(t, ticket, end)
				}
				return err
			}

			lease, err := ticket.Wait(ctx)

			if lease != nil || !errors.Is(err, tc.want) {
				t.Fatalf("Wait = %v, %v, want no lease and %v", lease, err, tc.want)
			}
			if got := queue(t, root); got != "" {
				t.Errorf("queue = %q, want the slot free", got)
			}
		})
	}
}

func TestCancelRetriesTheReleaseThatWaitCouldNotDo(t *testing.T) {
	root := t.TempDir()
	g := openTestGate(t, root, 1)
	ticket := prepare(t, g, 1)[0]
	ctx, end := context.WithCancel(t.Context())
	defer end()
	save, saves := g.save, 0
	g.save = func(s state) error {
		switch saves++; saves {
		case 1: // the grant
			end()
		case 2: // the release
			return errors.New("disk full")
		}
		return save(s)
	}

	lease, err := ticket.Wait(ctx)

	if lease != nil || !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("Wait = %v, %v, want no lease, the cancel and the failed release", lease, err)
	}
	if got := queue(t, root); got != "t1:leased" {
		t.Fatalf("queue = %q, want the lease still recorded", got)
	}
	if err := ticket.Cancel(); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if got := queue(t, root); got != "" {
		t.Errorf("queue = %q, want the slot free", got)
	}
}

// waiter is a Wait in the background that stops before every attempt until the
// test lets it go on.
type waiter struct {
	attempts chan struct{}
	lease    *Lease
	err      error
	done     chan struct{}
}

func startWait(t *testing.T, ticket *QueueTicket) *waiter {
	w := &waiter{attempts: make(chan struct{}), done: make(chan struct{})}
	ticket.beforeTryGrant = func() {
		select {
		case w.attempts <- struct{}{}:
		case <-t.Context().Done():
		}
	}
	go func() {
		defer close(w.done)
		w.lease, w.err = ticket.Wait(t.Context())
	}()
	// t.Context ends before cleanups run, and Wait then leaves the directory.
	t.Cleanup(func() { <-w.done })
	return w
}

// mustStayBlocked runs one whole attempt that starts after the call. The second
// receive proves that the first attempt did not end Wait.
func (w *waiter) mustStayBlocked(t *testing.T) {
	t.Helper()
	for range 2 {
		select {
		case <-w.attempts:
		case <-w.done:
			t.Fatalf("Wait = %v, %v, want it to block", w.lease, w.err)
		case <-time.After(5 * time.Second):
			t.Fatal("Wait stopped polling")
		}
	}
}

func (w *waiter) mustBeGranted(t *testing.T) {
	t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case <-w.attempts:
		case <-w.done:
			if w.err != nil {
				t.Fatalf("Wait: %v", w.err)
			}
			return
		case <-timeout:
			t.Fatal("Wait did not return")
		}
	}
}
