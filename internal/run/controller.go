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
	verifier  Verifier
}

// Option configures a Controller.
type Option func(*Controller)

// WithVerifier sets the command runner that checks a completed run.
func WithVerifier(v Verifier) Option {
	return func(c *Controller) { c.verifier = v }
}

// New returns a controller for one run. accepted carries the queue tickets the
// caller prepared for the tasks.
func New(worker pi.Worker, accepted Admission, opts ...Option) *Controller {
	c := &Controller{worker: worker, admission: accepted}
	for _, opt := range opts {
		opt(c)
	}
	return c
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

	// The status is read before the measurement below, so a context that
	// ends during it does not change how the workers are reported.
	result := Result{
		SchemaVersion: contracts.SchemaVersion,
		Status:        aggregateStatus(ctx, tasks.workers),
		Workers:       tasks.workers,
	}
	report := compared.Report()
	result.Git, result.Changes, result.Writes = report.Git, report.Changes, report.Writes
	if err := c.verify(ctx, req, &result); err != nil {
		return result, fmt.Errorf("verification: %w", err)
	}
	result.LeftoverProcesses = findRunProcesses(c.admission.RunID, c.admission.AcceptedAt, defaultProcessEnviron)
	return result, tasks.admissionErr
}

// verify runs the check command once. It runs only for a completed run with a
// live context, because a partial run leaves the workspace half written.
func (c *Controller) verify(ctx context.Context, req Request, result *Result) error {
	if c.verifier == nil || len(req.Verify) == 0 || result.Status != contracts.RunCompleted || ctx.Err() != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, c.admission.ExecutionTimeout)
	defer cancel()
	verification, err := c.verifier.Verify(ctx, req.Workspace, req.Verify)
	if err != nil {
		return err
	}
	result.Verification = &verification
	return nil
}
