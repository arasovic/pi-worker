package run

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/arasovic/pi-worker/internal/admission"
	"github.com/arasovic/pi-worker/internal/gitchange"
	"github.com/arasovic/pi-worker/internal/pi"
)

// QueueBudget is how long after acceptance a task may wait for its queue
// ticket.
const QueueBudget = 15 * time.Minute

// Admission is an accepted run's place in the model-worker queue.
type Admission struct {
	RunID      string
	AcceptedAt time.Time
	// ExecutionTimeout limits each worker from the moment it gets its turn,
	// and verification from the moment it starts.
	ExecutionTimeout time.Duration
	// Tickets holds one prepared ticket per task, in task order.
	Tickets []*admission.QueueTicket
}

func (a Admission) check(tasks int) error {
	if len(a.Tickets) != tasks {
		return fmt.Errorf("admission: %d prepared tickets for %d tasks", len(a.Tickets), tasks)
	}
	for i, ticket := range a.Tickets {
		if ticket == nil {
			return fmt.Errorf("admission: prepared ticket %d is nil", i+1)
		}
	}
	switch {
	case a.RunID == "":
		return fmt.Errorf("admission: runId must not be empty")
	case a.AcceptedAt.IsZero():
		return fmt.Errorf("admission: acceptedAt must be set")
	case a.ExecutionTimeout <= 0:
		return fmt.Errorf("admission: executionTimeout must be positive")
	}
	return nil
}

// taskRuns is what running every task produced.
type taskRuns struct {
	workers      []pi.WorkerResult // in task order
	settleErr    error             // the first task whose work could not be stamped
	admissionErr error             // queue and lease cleanup failures
}

// taskRun is what running one task produced.
type taskRun struct {
	worker       pi.WorkerResult
	settleErr    error
	admissionErr error
}

func (c *Controller) runTasks(ctx context.Context, req Request, token string, baseline *gitchange.Baseline) taskRuns {
	each := make([]taskRun, len(req.Tasks))
	var wg sync.WaitGroup
	for i := range req.Tasks {
		wg.Go(func() { each[i] = c.runTask(ctx, req, i, token, baseline) })
	}
	wg.Wait()

	all := taskRuns{workers: make([]pi.WorkerResult, len(each))}
	for i, task := range each {
		all.workers[i] = task.worker
		if all.settleErr == nil {
			all.settleErr = task.settleErr
		}
		all.admissionErr = errors.Join(all.admissionErr, task.admissionErr)
	}
	return all
}

// runTask waits for the task's turn, runs its worker and gives the turn back.
func (c *Controller) runTask(ctx context.Context, req Request, index int, token string, baseline *gitchange.Baseline) (run taskRun) {
	queueCtx, cancelQueue := context.WithDeadline(ctx, c.admission.AcceptedAt.Add(QueueBudget))
	defer cancelQueue()
	lease, err := c.admission.Tickets[index].Wait(queueCtx)
	if err != nil {
		return c.notStarted(req.Tasks[index], index, err)
	}
	defer func() {
		if err := lease.Release(); err != nil {
			run.admissionErr = fmt.Errorf("admission release task %d: %w", index+1, err)
		}
	}()

	startedAt := time.Now().UTC()
	executionCtx, cancel := context.WithTimeout(ctx, c.admission.ExecutionTimeout)
	defer cancel()
	request, dataFiles := workerRequest(req, index, token)
	run.worker = c.worker.Run(executionCtx, request)
	// The worker never sees the files, only the prompt composed from them.
	run.worker.DataFiles = dataFiles
	// Stamp before the lease is released, so a queued task cannot write first.
	run.settleErr = baseline.Settle(index)
	finishedAt := time.Now().UTC()
	run.worker.StartedAt, run.worker.FinishedAt = &startedAt, &finishedAt
	c.stampAccepted(&run.worker)
	return run
}

// notStarted reports a task that never got its turn.
func (c *Controller) notStarted(task Task, index int, waitErr error) taskRun {
	var run taskRun
	if err := c.admission.Tickets[index].Cancel(); err != nil {
		run.admissionErr = fmt.Errorf("admission cancel retry task %d: %w", index+1, err)
	}
	status := pi.StatusError
	switch {
	case errors.Is(waitErr, context.DeadlineExceeded):
		status = pi.StatusTimedOut
	case errors.Is(waitErr, context.Canceled):
		status = pi.StatusCancelled
	default:
		run.admissionErr = errors.Join(run.admissionErr, fmt.Errorf("admission wait task %d: %w", index+1, waitErr))
	}
	finishedAt := time.Now().UTC()
	run.worker = pi.WorkerResult{
		Model:                  task.Model,
		RequestedThinkingLevel: task.ThinkingLevel,
		Status:                 status,
		Error:                  fmt.Sprintf("admission wait: %v", waitErr),
		FinishedAt:             &finishedAt,
	}
	c.stampAccepted(&run.worker)
	return run
}

// stampAccepted records what every task of the run shares.
func (c *Controller) stampAccepted(result *pi.WorkerResult) {
	acceptedAt := c.admission.AcceptedAt.UTC()
	result.AcceptedAt = &acceptedAt
	result.ExecutionTimeout = c.admission.ExecutionTimeout.String()
}
