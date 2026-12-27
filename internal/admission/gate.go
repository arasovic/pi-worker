package admission

import (
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"time"
)

// ErrUnsupported is returned on a platform without POSIX advisory file locks.
var ErrUnsupported = errors.New("admission lock: not supported on this platform")

const defaultPollInterval = 50 * time.Millisecond

// OwnerAlive reports whether the owner of a ticket of run runID is still there.
// Doubt has to count as alive, so that a live owner never loses its ticket.
type OwnerAlive func(runID string, owner OwnerIdentity) bool

// Gate admits prompt requests against one shared state file.
type Gate struct {
	maxLive    int
	ownerAlive OwnerAlive
	owner      OwnerIdentity // this process, sampled by Open

	// Set before the first use and then only read.
	procs       processes
	file        stateFile
	save        func(state) error
	newTicketID func() string
	pollEvery   time.Duration
}

// Open returns the Gate of the state directory root, which admits at most
// maxLive leases at once. It fails on a state file that is corrupt or is a
// symbolic link, and returns ErrUnsupported where files cannot be locked.
func Open(root string, maxLive int, ownerAlive OwnerAlive) (*Gate, error) {
	if root == "" {
		return nil, errors.New("admission: root must not be empty")
	}
	if maxLive <= 0 {
		return nil, fmt.Errorf("admission: maxLive must be positive, got %d", maxLive)
	}
	g := newGate(root, maxLive, ownerAlive)
	if err := g.open(); err != nil {
		return nil, err
	}
	return g, nil
}

func newGate(root string, maxLive int, ownerAlive OwnerAlive) *Gate {
	file := newStateFile(root)
	return &Gate{
		maxLive:     maxLive,
		ownerAlive:  ownerAlive,
		procs:       systemProcesses(),
		file:        file,
		save:        file.save,
		newTicketID: rand.Text,
		pollEvery:   defaultPollInterval,
	}
}

// open checks that the state can be locked and read, and samples the owner.
func (g *Gate) open() error {
	unlock, err := lockState(g.file.root)
	if errors.Is(err, ErrUnsupported) {
		return err
	}
	if err != nil {
		return fmt.Errorf("admission open: %w", err)
	}
	defer unlock()

	if _, err := g.file.load(); err != nil {
		return fmt.Errorf("admission open: %w", err)
	}
	if g.owner, err = g.procs.current(); err != nil {
		return fmt.Errorf("admission open: %w", err)
	}
	return nil
}

// OwnerIdentity returns the process identity under which the Gate holds tickets.
func (g *Gate) OwnerIdentity() OwnerIdentity { return g.owner }

// updateState runs one transition under the lock. It loads the state, removes
// the tickets of owners that are gone, applies update, and saves if either step
// changed the state. The removal is saved even when update fails, and a failed
// save then wins over the error of update.
func (g *Gate) updateState(update func(*state) (changed bool, err error)) error {
	unlock, err := lockState(g.file.root)
	if err != nil {
		return err
	}
	defer unlock()

	st, err := g.file.load()
	if err != nil {
		return err
	}
	reaped := g.reapStale(&st)
	changed, actionErr := update(&st)
	if reaped || changed {
		if err := g.save(st); err != nil {
			return err
		}
	}
	return actionErr
}

// drop takes a ticket out of the queue. The tickets behind it wait for that, so a
// drop that fails, for example on a full disk, is repeated until it succeeds or
// this process ends. Its error only says that the ticket leaves later.
func (g *Gate) drop(ticketID string) error {
	err := g.updateState(func(st *state) (bool, error) {
		i := st.find(ticketID)
		if i < 0 {
			return false, nil
		}
		st.Tickets = slices.Delete(st.Tickets, i, i+1)
		return true, nil
	})
	if err != nil {
		time.AfterFunc(g.pollEvery, func() { _ = g.drop(ticketID) })
	}
	return err
}

// reapStale removes the tickets whose owner is gone and reports whether it
// removed any.
func (g *Gate) reapStale(st *state) bool {
	before := len(st.Tickets)
	st.Tickets = slices.DeleteFunc(st.Tickets, func(t ticket) bool {
		return !g.ownerAlive(t.RunID, OwnerIdentity{PID: t.OwnerPID, CreateTime: t.OwnerCreateTime})
	})
	return len(st.Tickets) != before
}
