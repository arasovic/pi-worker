// Package run runs up to MaxTasks workers concurrently in one shared
// workspace and reports their outcomes as one result.
package run

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/gitchange"
	"github.com/arasovic/pi-worker/internal/pi"
)

// Controller runs the tasks of one accepted run.
type Controller struct {
	worker    pi.Worker
	admission Admission
	// runCheck runs the check command. Tests replace it.
	runCheck func(ctx context.Context, dir string, argv []string) (Verification, error)
}

// New returns a controller for one run. accepted carries the queue tickets the
// caller prepared for the tasks.
func New(worker pi.Worker, accepted Admission) *Controller {
	return &Controller{worker: worker, admission: accepted, runCheck: runCheck}
}

// Run validates the request, runs every task concurrently as its turn comes,
// measures what the run did to the workspace and verifies a completed run. It
// returns after every started worker has returned, also when ctx ends.
//
// An error does not always empty the Result. When verification cannot run, or
// only queue cleanup failed, the Result describes the finished run.
func (c *Controller) Run(ctx context.Context, req Request) (Result, error) {
	if err := validate(req); err != nil {
		return Result{}, err
	}
	if err := c.admission.check(len(req.Tasks)); err != nil {
		return Result{}, err
	}
	// Every process the run starts inherits the marker, which is how the
	// leftover scan recognizes it. The children's cmd.Env stays nil.
	if err := os.Setenv(runMarkerEnv, c.admission.RunID); err != nil {
		return Result{}, err
	}
	baseline := gitchange.Capture(ctx, req.Workspace, declaredWrites(req.Tasks))
	token, err := newFrameToken()
	if err != nil {
		return Result{}, fmt.Errorf("generate material frame token: %v", err)
	}

	tasks := c.runTasks(ctx, req, token, baseline)
	if tasks.settleErr != nil {
		return Result{}, errors.Join(fmt.Errorf("controller: %w", tasks.settleErr), tasks.admissionErr)
	}
	compared, err := baseline.Compare()
	if err != nil {
		return Result{}, fmt.Errorf("controller: %w", err)
	}

	report := compared.Report()
	result := Result{
		SchemaVersion: contracts.SchemaVersion,
		// Read after the measurement, which goes on when ctx ends, so that a
		// run cancelled meanwhile does not look completed.
		Status:  aggregateStatus(ctx, tasks.workers),
		Workers: tasks.workers,
		Git:     report.Git,
		Changes: report.Changes,
		Writes:  report.Writes,
	}
	checkErr := c.verify(ctx, req, &result)
	// After every check. One that did not finish could not stop what it started.
	result.LeftoverProcesses = findRunProcesses(c.admission.RunID, c.admission.AcceptedAt, defaultProcessEnviron)
	return result, errors.Join(checkErr, tasks.admissionErr)
}

// verify runs the check command once. It runs only for a completed run, because
// any other leaves the workspace half written.
func (c *Controller) verify(ctx context.Context, req Request, result *Result) error {
	if len(req.Verify) == 0 || result.Status != contracts.RunCompleted {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, c.admission.ExecutionTimeout)
	defer cancel()
	verification, err := c.runCheck(ctx, req.Workspace, req.Verify)
	if err != nil {
		return fmt.Errorf("verification: %w", err)
	}
	result.Verification = &verification
	return nil
}
