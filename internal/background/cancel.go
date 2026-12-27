package background

import (
	"errors"
	"fmt"

	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// Cancel asks the supervisor of a run that is not terminal to stop and returns
// the snapshot it read. It writes nothing and does not wait for the run to end.
func (m *Manager) Cancel(runID string) (snapshot.Snapshot, error) {
	if !roleproc.Supported {
		return snapshot.Snapshot{}, fmt.Errorf("cancel (%s): background runs are not supported on this platform", runID)
	}
	found, err := m.locate(runID)
	if err != nil {
		return snapshot.Snapshot{}, err
	}
	snap, err := found.load()
	if err != nil || snap.Terminal {
		return snap, err
	}
	return snap, m.terminate(found.dir, snap.Supervisor)
}

// terminate sends SIGTERM to the owner of a run, but only when the run's owner
// lock does not say it is gone and the recorded pid still names that process.
func (m *Manager) terminate(runDir string, owner snapshot.ProcessIdentity) error {
	unavailable := func(reason error) error {
		return &SupervisorUnavailableError{PID: owner.PID, Reason: reason}
	}
	// Known limit: an owner that exits after these checks can leave its pid to be
	// reused before the signal. Closing that needs a signal that names the
	// process rather than its number.
	switch runlog.ProbeOwnerLock(runDir) {
	case runlog.LockFree:
		return unavailable(errors.New("owner lock is free"))
	case runlog.LockUnknown:
		return unavailable(errors.New("owner lock cannot be probed"))
	}
	identity, err := m.identify(owner.PID)
	if err != nil {
		return unavailable(err)
	}
	// On Linux the creation time contains the boot time, which moves when the
	// clock is set. The kernel still names the process that took the lock.
	if identity.CreateTime != owner.CreateTime && !runlog.HoldsOwnerLock(runDir, owner.PID) {
		return unavailable(fmt.Errorf("creation time %d does not match recorded %d", identity.CreateTime, owner.CreateTime))
	}
	switch err := m.signal(owner.PID); {
	case err == nil:
		return nil
	case isNoSuchProcess(err):
		return unavailable(err)
	default:
		return &SupervisorSignalError{PID: owner.PID, Err: err}
	}
}
