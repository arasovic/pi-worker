// Package snapshot owns the document that describes one background run: its
// fields, the rules it must satisfy, how a run moves it forward and the store
// that keeps it on disk.
package snapshot

import (
	"fmt"
	"slices"
	"time"

	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/runlog"
	"github.com/arasovic/pi-worker/internal/worktree"
)

// schemaVersion is the current snapshot format version.
const schemaVersion = 1

// RunState labels one phase of a run.
type RunState string

// The run states. All but the first two are terminal.
const (
	RunAccepted  RunState = "accepted"
	RunRunning   RunState = "running"
	RunCompleted RunState = "completed"
	RunPartial   RunState = "partial"
	RunFailed    RunState = "failed"
	RunTimedOut  RunState = "timed-out"
	RunCancelled RunState = "cancelled"
)

// WorkerState describes one worker during the run.
type WorkerState string

// The worker states. All but the first two are terminal.
const (
	WorkerQueued      WorkerState = "queued"
	WorkerRunning     WorkerState = "running"
	WorkerCompleted   WorkerState = "completed"
	WorkerFailed      WorkerState = "failed"
	WorkerTimedOut    WorkerState = "timed-out"
	WorkerCancelled   WorkerState = "cancelled"
	WorkerUnavailable WorkerState = "unavailable"
	WorkerError       WorkerState = "error"
)

// Terminal reports whether ws is one of the states a finished worker can have.
func (ws WorkerState) Terminal() bool {
	switch ws {
	case WorkerCompleted, WorkerFailed, WorkerTimedOut,
		WorkerCancelled, WorkerUnavailable, WorkerError:
		return true
	}
	return false
}

// Snapshot is the persisted lifecycle state of one background run.
type Snapshot struct {
	SchemaVersion int                  `json:"schemaVersion"`
	RunID         string               `json:"runId"`
	State         RunState             `json:"state"`
	Terminal      bool                 `json:"terminal"`
	AcceptedAt    time.Time            `json:"acceptedAt"`
	UpdatedAt     time.Time            `json:"updatedAt"`
	Workspace     string               `json:"workspace"`
	Worktree      *worktree.Prepared   `json:"worktree,omitempty"`
	Supervisor    ProcessIdentity      `json:"supervisor"`
	Workers       []Worker             `json:"workers"`
	Status        *contracts.RunStatus `json:"status,omitempty"`
	Outcome       *contracts.Outcome   `json:"outcome,omitempty"`
	Result        *run.Result          `json:"result,omitempty"`
	// Error is the run-level error, the text a foreground run prints after
	// "pi-worker: ". Only a terminal snapshot carries it.
	Error string `json:"error,omitempty"`
}

// Worker is one worker inside a snapshot.
type Worker struct {
	WorkerID         int                `json:"workerId"`
	State            WorkerState        `json:"state"`
	AcceptedAt       time.Time          `json:"acceptedAt"`
	QueueDeadline    time.Time          `json:"queueDeadline"`
	StartedAt        *time.Time         `json:"startedAt,omitempty"`
	FinishedAt       *time.Time         `json:"finishedAt,omitempty"`
	ExecutionTimeout string             `json:"executionTimeout"`
	Task             run.TaskProjection `json:"task"`
	Process          *ProcessIdentity   `json:"process,omitempty"`
	// Activity is the last liveness report of a started worker. A terminal
	// snapshot keeps it.
	Activity *pi.Activity     `json:"activity,omitempty"`
	Result   *pi.WorkerResult `json:"result,omitempty"`
}

// Acceptance is what is known about a run at the moment it is accepted.
type Acceptance struct {
	RunID            string
	AcceptedAt       time.Time
	Workspace        string
	Worktree         *worktree.Prepared // nil without a prepared worktree
	Supervisor       ProcessIdentity
	Tasks            []run.Task
	ExecutionTimeout time.Duration
}

// New returns the accepted snapshot of a run, with every worker queued.
func New(a Acceptance) (Snapshot, error) {
	if err := a.check(); err != nil {
		return Snapshot{}, err
	}
	// Whole seconds, the precision a run id carries.
	acceptedAt := a.AcceptedAt.UTC().Truncate(time.Second)
	s := Snapshot{
		SchemaVersion: schemaVersion,
		RunID:         a.RunID,
		State:         RunAccepted,
		AcceptedAt:    acceptedAt,
		UpdatedAt:     acceptedAt,
		Workspace:     a.Workspace,
		Supervisor:    a.Supervisor,
		Workers:       queuedWorkers(a.Tasks, acceptedAt, a.ExecutionTimeout),
	}
	if a.Worktree != nil {
		prepared := *a.Worktree
		s.Worktree = &prepared
	}
	if err := s.Validate(); err != nil {
		return Snapshot{}, fmt.Errorf("validate snapshot after construction: %w", err)
	}
	return s, nil
}

func (a Acceptance) check() error {
	if a.AcceptedAt.IsZero() {
		return fmt.Errorf("acceptedAt must not be zero")
	}
	if err := runlog.ValidateRunID(a.RunID, a.AcceptedAt); err != nil {
		return fmt.Errorf("validate runId: %w", err)
	}
	switch {
	case a.Workspace == "":
		return fmt.Errorf("workspace is required")
	case a.Supervisor.PID <= 0:
		return fmt.Errorf("supervisor: pid must be positive")
	case a.Supervisor.CreateTime <= 0:
		return fmt.Errorf("supervisor: createTime must be positive")
	case len(a.Tasks) == 0:
		return fmt.Errorf("at least one task required, got %d", len(a.Tasks))
	case len(a.Tasks) > run.MaxTasks:
		return fmt.Errorf("at most %d tasks supported, got %d", run.MaxTasks, len(a.Tasks))
	case a.ExecutionTimeout <= 0:
		return fmt.Errorf("executionTimeout must be positive")
	}
	return nil
}

func queuedWorkers(tasks []run.Task, acceptedAt time.Time, executionTimeout time.Duration) []Worker {
	projected := run.ProjectTasks(tasks)
	workers := make([]Worker, len(projected))
	for i, task := range projected {
		workers[i] = Worker{
			WorkerID:         i + 1,
			State:            WorkerQueued,
			AcceptedAt:       acceptedAt,
			QueueDeadline:    acceptedAt.Add(run.QueueBudget),
			ExecutionTimeout: executionTimeout.String(),
			Task:             task,
		}
	}
	return workers
}

// clone returns a copy whose worker list can change without touching s.
func (s Snapshot) clone() Snapshot {
	s.Workers = slices.Clone(s.Workers)
	return s
}

// worker returns the worker with the given id, or nil. The pointer aliases
// s.Workers.
func (s Snapshot) worker(id int) *Worker {
	for i := range s.Workers {
		if s.Workers[i].WorkerID == id {
			return &s.Workers[i]
		}
	}
	return nil
}
