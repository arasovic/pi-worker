package supervisor

import (
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/run"
)

// bindAccepted checks every field of an accepted snapshot that the request and
// the child's pid determine, and reports all that differ.
func bindAccepted(req Request, snap snapshot.Snapshot, pid int) error {
	var errs []error
	if snap.RunID != req.RunID {
		errs = append(errs, fmt.Errorf("runId %q does not match request runId %q", snap.RunID, req.RunID))
	}
	// snapshot.New keeps whole seconds in UTC and stamps both times with it.
	acceptedAt := req.AcceptedAt.UTC().Truncate(time.Second)
	if !snap.AcceptedAt.Equal(acceptedAt) {
		errs = append(errs, fmt.Errorf("acceptedAt %s does not match request acceptedAt %s",
			snap.AcceptedAt.Format(time.RFC3339), acceptedAt.Format(time.RFC3339)))
	}
	if !snap.UpdatedAt.Equal(acceptedAt) {
		errs = append(errs, fmt.Errorf("updatedAt %s does not match the initial accepted time %s",
			snap.UpdatedAt.Format(time.RFC3339), acceptedAt.Format(time.RFC3339)))
	}
	if snap.Workspace != req.Workspace {
		errs = append(errs, fmt.Errorf("workspace %q does not match request workspace %q", snap.Workspace, req.Workspace))
	}
	if !reflect.DeepEqual(req.Worktree, snap.Worktree) {
		errs = append(errs, errors.New("worktree does not match the request worktree"))
	}
	errs = append(errs, bindWorkers(req, snap.Workers)...)
	if snap.Supervisor.PID != pid {
		errs = append(errs, fmt.Errorf("snapshot supervisor pid %d does not match the spawned supervisor pid %d",
			snap.Supervisor.PID, pid))
	}
	return errors.Join(errs...)
}

func bindWorkers(req Request, workers []snapshot.Worker) []error {
	if len(workers) != len(req.Tasks) {
		return []error{fmt.Errorf("snapshot carries %d workers for %d tasks", len(workers), len(req.Tasks))}
	}
	var errs []error
	timeout := req.ExecutionTimeout.String()
	for i, want := range run.ProjectTasks(req.Tasks) {
		if !reflect.DeepEqual(normalizeProjectionEmpties(workers[i].Task), normalizeProjectionEmpties(want)) {
			errs = append(errs, fmt.Errorf("worker %d task projection does not match task %d", i+1, i+1))
		}
		if workers[i].ExecutionTimeout != timeout {
			errs = append(errs, fmt.Errorf("worker %d executionTimeout %q does not match request executionTimeout %q",
				i+1, workers[i].ExecutionTimeout, timeout))
		}
	}
	return errs
}

// normalizeProjectionEmpties makes empty slices nil, which is how they come back
// from the wire.
func normalizeProjectionEmpties(t run.TaskProjection) run.TaskProjection {
	if len(t.Writes) == 0 {
		t.Writes = nil
	}
	if len(t.Data) == 0 {
		t.Data = nil
	}
	return t
}
