package admission

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"
)

// ErrUnsupported is returned on a platform without POSIX advisory file locks.
var ErrUnsupported = errors.New("admission lock: not supported on this platform")

const defaultPollInterval = 50 * time.Millisecond

// Gate admits prompt requests against one shared state file.
type Gate struct {
	root    string
	maxLive int
	owner   OwnerIdentity // this process, sampled by Open

	// Set before the first use and then only read.
	procs       processes
	file        stateFile
	save        func(state) error
	newTicketID func() (string, error)
	pollEvery   time.Duration
}

// Open returns the Gate of the state directory root, which admits at most
// maxLive leases at once. It fails on a state file that is corrupt or is a
// symbolic link, and returns ErrUnsupported where files cannot be locked.
func Open(root string, maxLive int) (*Gate, error) {
	if root == "" {
		return nil, errors.New("admission: root must not be empty")
	}
	if maxLive <= 0 {
		return nil, fmt.Errorf("admission: maxLive must be positive, got %d", maxLive)
	}
	g := newGate(root, maxLive)
	if err := g.open(); err != nil {
		return nil, err
	}
	return g, nil
}

func newGate(root string, maxLive int) *Gate {
	file := newStateFile(root)
	return &Gate{
		root:        root,
		maxLive:     maxLive,
		procs:       systemProcesses(),
		file:        file,
		save:        file.save,
		newTicketID: randomTicketID,
		pollEvery:   defaultPollInterval,
	}
}

// open checks that the state can be locked and read, and samples the owner.
func (g *Gate) open() error {
	unlock, err := lockState(g.root)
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
// A nil Gate has the zero identity.
func (g *Gate) OwnerIdentity() OwnerIdentity {
	if g == nil {
		return OwnerIdentity{}
	}
	return g.owner
}

// Reconcile removes the tickets of owners that are gone.
func (g *Gate) Reconcile() error {
	err := g.updateState(func(*state) (bool, error) { return false, nil })
	if err != nil {
		return fmt.Errorf("admission reconcile: %w", err)
	}
	return nil
}

// updateState runs one transition under the lock. It loads the state, removes
// the tickets of owners that are gone, applies update, and saves if either step
// changed the state. The removal is saved even when update fails, and a failed
// save then wins over the error of update.
func (g *Gate) updateState(update func(*state) (changed bool, err error)) error {
	unlock, err := lockState(g.root)
	if err != nil {
		return fmt.Errorf("lock: %w", err)
	}
	defer unlock()

	st, err := g.file.load()
	if err != nil {
		return fmt.Errorf("load: %w", err)
	}
	reaped := g.reapStale(&st)
	changed, actionErr := update(&st)
	if reaped || changed {
		if err := g.save(st); err != nil {
			return fmt.Errorf("save: %w", err)
		}
	}
	return actionErr
}

// reapStale removes the tickets whose owner is gone and reports whether it
// removed any. A ticket whose owner cannot be checked stays.
func (g *Gate) reapStale(st *state) bool {
	before := len(st.Tickets)
	st.Tickets = slices.DeleteFunc(st.Tickets, func(t ticket) bool {
		return g.procs.status(OwnerIdentity{PID: t.OwnerPID, CreateTime: t.OwnerCreateTime}) == ownerStale
	})
	return len(st.Tickets) != before
}

func randomTicketID() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate ticket id: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}
