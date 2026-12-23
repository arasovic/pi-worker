package supervisor

import (
	"errors"
	"fmt"
	"os"

	"github.com/arasovic/pi-worker/internal/admission"
	"github.com/arasovic/pi-worker/internal/background/snapshot"
)

// preparation is a run that is stored but not yet confirmed: its accepted
// snapshot, the owner lock and one admission ticket per task, in task order. An
// accepted reply confirms it, and from then on the tickets belong to the run.
// Before that, rollback undoes it.
type preparation struct {
	snapshot snapshot.Snapshot
	stored   bool // the snapshot is in the store
	store    *snapshot.Store
	tickets  []*admission.QueueTicket
	// ownerLock is held while the snapshot is in the store. This reference also
	// keeps the garbage collector from closing it.
	ownerLock *os.File
}

// prepare takes one ticket per task and stores the accepted snapshot, with this
// process as the supervisor. It returns a preparation together with an error
// only when the store failed and the tickets could not be cancelled, so that the
// caller can retry.
func prepare(req Request) (*preparation, error) {
	fail := func(step string, err error) error {
		return fmt.Errorf("prepare supervisor start (run %s): %s: %w", req.RunID, step, err)
	}
	if err := validateRequest(req); err != nil {
		return nil, fail("validate request", err)
	}
	store, err := snapshot.NewStore(req.BackgroundRoot)
	if err != nil {
		return nil, fail("construct store", err)
	}
	gate, err := admission.Open(req.AdmissionRoot, req.MaxModelWorkers)
	if err != nil {
		return nil, fail("open admission gate", err)
	}
	owner := gate.OwnerIdentity()
	accepted, err := snapshot.New(snapshot.Acceptance{
		RunID:            req.RunID,
		AcceptedAt:       req.AcceptedAt,
		Workspace:        req.Workspace,
		Supervisor:       snapshot.ProcessIdentity{PID: owner.PID, CreateTime: owner.CreateTime},
		Tasks:            req.Tasks,
		ExecutionTimeout: req.ExecutionTimeout,
		Worktree:         req.Worktree,
	})
	if err != nil {
		return nil, fail("build accepted snapshot", err)
	}
	workers := make([]admission.Request, len(req.Tasks))
	for i := range workers {
		workers[i] = admission.Request{RunID: req.RunID, WorkerID: i + 1}
	}
	// Tickets come first: the gate reaps the ticket of a dead owner, so dying
	// before the snapshot exists leaves nothing behind.
	tickets, err := gate.Prepare(workers)
	if err != nil {
		return nil, fail("prepare admission tickets", err)
	}
	lock, err := store.Create(accepted)
	if err != nil {
		err = fail("create snapshot", err)
		if cancelErr := cancelTickets(req.RunID, tickets); cancelErr != nil {
			return &preparation{snapshot: accepted, store: store, tickets: tickets}, errors.Join(err, cancelErr)
		}
		return nil, err
	}
	return &preparation{snapshot: accepted, stored: true, store: store, tickets: tickets, ownerLock: lock}, nil
}

// rollback undoes an unconfirmed preparation. After an error it can be called
// again and does what is left. A nil preparation has nothing to undo.
func (p *preparation) rollback() error {
	if p == nil {
		return nil
	}
	var errs []error
	// The lock goes after the snapshot, so a run directory never shows a free
	// lock beside a snapshot.
	if p.stored {
		if err := p.store.Remove(p.snapshot.RunID); err != nil {
			errs = append(errs, fmt.Errorf("rollback supervisor preparation (run %s): remove accepted snapshot: %w", p.snapshot.RunID, err))
		} else {
			p.stored = false
			p.releaseOwnerLock()
		}
	}
	if err := cancelTickets(p.snapshot.RunID, p.tickets); err != nil {
		errs = append(errs, err)
	} else {
		p.tickets = nil
	}
	return errors.Join(errs...)
}

// releaseOwnerLock tells every reader that the owner is gone.
func (p *preparation) releaseOwnerLock() {
	if p == nil || p.ownerLock == nil {
		return
	}
	p.ownerLock.Close()
	p.ownerLock = nil
}

// cancelTickets tries to cancel every ticket. Cancelling twice is safe.
func cancelTickets(runID string, tickets []*admission.QueueTicket) error {
	var errs []error
	for i, ticket := range tickets {
		if ticket == nil {
			continue
		}
		if err := ticket.Cancel(); err != nil {
			errs = append(errs, fmt.Errorf("cancel prepared ticket %d (run %s): %w", i+1, runID, err))
		}
	}
	return errors.Join(errs...)
}
