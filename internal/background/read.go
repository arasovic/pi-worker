package background

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// waitPollInterval is how often Wait reads the snapshot.
const waitPollInterval = 50 * time.Millisecond

// Status returns the snapshot a run has stored now. A run that is not terminal
// and has lost its supervisor comes with a *SupervisorUnavailableError: it was
// interrupted and will not finish.
func (m *Manager) Status(runID string) (snapshot.Snapshot, error) {
	found, err := m.locate("status", runID)
	if err != nil {
		return snapshot.Snapshot{}, err
	}
	return m.observe(found)
}

// Wait returns a run's terminal snapshot once it is stored. It only reads.
//
// When ctx ends or a positive timeout passes first, Wait returns the latest
// snapshot with the context error: that run is still going. An interrupted run
// is reported at once, as by Status. A run that cannot be read comes with the
// zero Snapshot, so it is never taken for one that is still going.
func (m *Manager) Wait(ctx context.Context, runID string, timeout time.Duration) (snapshot.Snapshot, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	if m == nil {
		return snapshot.Snapshot{}, fmt.Errorf("wait (%s): nil manager", runID)
	}
	found, err := m.locate("wait", runID)
	if err != nil {
		return snapshot.Snapshot{}, err
	}
	if _, err := runlog.ParseRunID(runID); err != nil {
		return snapshot.Snapshot{}, fmt.Errorf("wait (%s): %w", runID, err)
	}
	for {
		// The read comes before any look at ctx: a stored outcome, or a run
		// nobody can read, is the answer however the wait ends.
		snap, err := m.observe(found)
		if err != nil || snap.Terminal {
			return snap, err
		}
		if err := pause(ctx, waitPollInterval); err != nil {
			return snap, err
		}
	}
}

// storedRun is one run where a Manager found it.
type storedRun struct {
	operation string // names the caller in errors
	id        string
	dir       string
	store     *snapshot.Store
}

func (m *Manager) locate(operation, runID string) (storedRun, error) {
	root := m.rootOf(runID)
	store, err := snapshot.NewStore(root)
	if err != nil {
		return storedRun{}, fmt.Errorf("%s (%s): construct store: %w", operation, runID, err)
	}
	return storedRun{operation: operation, id: runID, dir: filepath.Join(root, runID), store: store}, nil
}

// load returns the zero Snapshot with any error.
func (r storedRun) load() (snapshot.Snapshot, error) {
	snap, err := r.store.Load(r.id)
	if err != nil {
		return snapshot.Snapshot{}, fmt.Errorf("%s (%s): %w", r.operation, r.id, err)
	}
	return snap, nil
}

// observe loads a run's snapshot and checks that a run not yet terminal still
// has its supervisor. If it does not, observe loads once more, because the
// supervisor may have finished and exited between the two.
func (m *Manager) observe(found storedRun) (snapshot.Snapshot, error) {
	snap, err := found.load()
	if err != nil || snap.Terminal || m.ownerAlive(found.dir, snap.Supervisor.PID, snap.Supervisor.CreateTime) {
		return snap, err
	}
	snap, err = found.load()
	if err != nil || snap.Terminal {
		return snap, err
	}
	return snap, &SupervisorUnavailableError{PID: snap.Supervisor.PID, Reason: errors.New("recorded supervisor process is gone")}
}

// pause sleeps for interval. It returns the context error when ctx ends first,
// and at once when its deadline has passed.
func pause(ctx context.Context, interval time.Duration) error {
	if deadline, ok := ctx.Deadline(); ok {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return context.DeadlineExceeded
		}
		interval = min(interval, remaining)
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
