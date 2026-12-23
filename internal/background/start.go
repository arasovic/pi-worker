package background

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/background/supervisor"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/runlog"
	"github.com/arasovic/pi-worker/internal/worktree"
)

const (
	// defaultStartWait bounds the wait for the supervisor to accept a run.
	// Running out of it never touches a run that was accepted.
	defaultStartWait = 2 * time.Minute
	// worktreeCleanupWait bounds the removal of the worktree of a start that
	// was not accepted.
	worktreeCleanupWait = 30 * time.Second
)

// ErrStartRequestTooLarge is supervisor.ErrRequestTooLarge.
var ErrStartRequestTooLarge = supervisor.ErrRequestTooLarge

// StartOptions describes the run to start.
type StartOptions struct {
	Tasks     []run.Task
	Workspace string
	Verify    []string
	// ExecutionTimeout bounds each worker, as --timeout does for a foreground
	// run. It must be positive.
	ExecutionTimeout time.Duration
	// PiExecutable is the Pi the workers drive.
	PiExecutable string
	// WorktreeName, when set, makes the run work in a new managed checkout,
	// <root>/.pi-worker/worktrees on branch run/<name>.
	WorktreeName string
	// RoleExecutable is the program started as the supervisor. Empty means
	// this program. A test binary, which runs no roles, names a built one.
	RoleExecutable string
	// QueueWait bounds the wait for acceptance. Zero or less means the default.
	QueueWait time.Duration
	Debug     bool
	// NoTranscript keeps no Pi session transcript in the run's directory.
	NoTranscript bool
}

// StartedRun is a run that a supervisor accepted.
type StartedRun struct {
	RunID string
	// Snapshot is what the supervisor stored on accepting. The run goes on.
	Snapshot snapshot.Snapshot
}

// Start hands a new run to a detached supervisor and returns while the run is
// going. From acceptance on the supervisor owns the run, and ctx no longer
// affects it. A start that is not accepted leaves nothing behind: the
// supervisor rolls back what it stored, and Start removes the worktree it made
// unless something has touched it, or reports that it could not.
func (m *Manager) Start(ctx context.Context, opts StartOptions) (StartedRun, error) {
	if !roleproc.Supported {
		return StartedRun{}, fmt.Errorf("start: %w", roleproc.ErrUnsupported)
	}
	executable, err := roleExecutable(opts.RoleExecutable)
	if err != nil {
		return StartedRun{}, fmt.Errorf("start: %w", err)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := m.validateStartOptions(opts); err != nil {
		return StartedRun{}, err
	}
	// A spent deadline must not create a worktree on the way to failing.
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= 0 {
		return StartedRun{}, fmt.Errorf("start: %w", context.DeadlineExceeded)
	}

	req := m.newRequest(opts)
	giveBack := func() error { return nil }
	if opts.WorktreeName != "" {
		prepared, err := worktree.Prepare(ctx, opts.Workspace, opts.WorktreeName)
		if err != nil {
			return StartedRun{}, fmt.Errorf("start: prepare worktree %q: %w", opts.WorktreeName, err)
		}
		req.Worktree, req.Workspace = &prepared, prepared.Path
		giveBack = func() error { return m.giveBackWorktree(ctx, opts.Workspace, prepared) }
	}

	wait := opts.QueueWait
	if wait <= 0 {
		wait = defaultStartWait
	}
	handoffCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	accepted, err := m.handoff(handoffCtx, executable, req)
	// Acceptance decides, whatever error comes with it: the run and its
	// worktree now belong to the supervisor.
	if accepted != nil {
		return StartedRun{RunID: req.RunID, Snapshot: *accepted}, nil
	}
	if cleanupErr := giveBack(); cleanupErr != nil {
		err = errors.Join(err, cleanupErr)
	}
	return StartedRun{}, err
}

// roleExecutable returns configured, or else the path of this program.
func roleExecutable(configured string) (string, error) {
	if configured != "" {
		return configured, nil
	}
	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("resolve own executable: %w", err)
	}
	return executable, nil
}

// validateStartOptions checks what the request cannot: the Manager itself, and
// what preparing a worktree needs. The request validates everything else before
// any process starts.
func (m *Manager) validateStartOptions(opts StartOptions) error {
	if m == nil {
		return errors.New("start: nil manager")
	}
	if m.root == "" || m.admissionRoot == "" || m.maxModelWorkers <= 0 {
		return errors.New("start: manager carries no roots or no positive worker limit")
	}
	if opts.Workspace == "" {
		return errors.New("start: workspace is required")
	}
	if opts.WorktreeName != "" && !worktree.ValidName(opts.WorktreeName) {
		return fmt.Errorf("start: invalid worktree name %q: use 1 to 64 characters of lowercase letters, digits and hyphens, starting and ending with a letter or digit", opts.WorktreeName)
	}
	return nil
}

// newRequest names the run after the second it is accepted in.
func (m *Manager) newRequest(opts StartOptions) supervisor.Request {
	acceptedAt := time.Now().UTC().Truncate(time.Second)
	return supervisor.Request{
		RunID:            runlog.RunID(acceptedAt),
		AcceptedAt:       acceptedAt,
		Workspace:        opts.Workspace,
		Tasks:            opts.Tasks,
		Verify:           opts.Verify,
		ExecutionTimeout: opts.ExecutionTimeout,
		BackgroundRoot:   m.root,
		AdmissionRoot:    m.admissionRoot,
		MaxModelWorkers:  m.maxModelWorkers,
		PiExecutable:     opts.PiExecutable,
		Debug:            opts.Debug,
		NoTranscript:     opts.NoTranscript,
	}
}

// giveBackWorktree removes the worktree of a start that was not accepted. It
// runs although ctx may be over, which can be why the start failed.
func (m *Manager) giveBackWorktree(ctx context.Context, cwd string, prepared worktree.Prepared) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), worktreeCleanupWait)
	defer cancel()
	if err := m.removeWorktree(ctx, cwd, prepared); err != nil {
		return fmt.Errorf("start: remove the worktree %q prepared for a start that was not accepted: %w", prepared.Path, err)
	}
	return nil
}
