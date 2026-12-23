// Package workerhost runs one Pi worker in a child process of its own. Adapter
// is the parent's side and Serve is the child's.
//
// The host reads one request, reports the Pi processes it starts and what Pi is
// doing, and answers with one result. It cleans up its own Pi, so the parent
// stops it by closing the ownership pipe, and kills it only when it does not
// exit within a bound.
package workerhost

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// defaultCleanupBound is how long the parent waits for a host to exit.
const defaultCleanupBound = 30 * time.Second

// Config says which binaries the worker hosts run, and where a run keeps the
// debug output and transcripts of its workers.
type Config struct {
	RoleExecutable string // serves the worker-host role
	PiExecutable   string
	DebugLog       string // empty: debug is off
	DebugStart     time.Time
	RunDir         string // empty: no transcript is kept
}

// Adapter is a pi.Worker that runs each task in a worker host.
type Adapter struct {
	config       Config
	cleanupBound time.Duration
	start        func(executable string, r roleproc.Role) (*roleproc.Process, error)
}

// NewAdapter returns an Adapter for config.
func NewAdapter(config Config) *Adapter {
	return &Adapter{config: config, cleanupBound: defaultCleanupBound, start: roleproc.Start}
}

// Run runs req in a new worker host and returns the host's result. The deadline
// of ctx becomes the execution timeout, so ctx must have one. A request the
// worker could never run is refused without starting a host, and so are
// controls, which a host does not support.
func (a *Adapter) Run(ctx context.Context, req pi.WorkerRequest) pi.WorkerResult {
	if ctx == nil {
		ctx = context.Background()
	}
	// Checked first: where no host can run, a fault in the request is beside
	// the point.
	if !roleproc.Supported {
		return failed(req.Model, pi.StatusUnavailable, "start worker host: %v", roleproc.ErrUnsupported)
	}
	if err := checkRequest(req); err != nil {
		return failed(req.Model, pi.StatusFailed, "%v", err)
	}
	timeout, status, err := timeLeft(ctx)
	if err != nil {
		return failed(req.Model, status, "%v", err)
	}
	payload, err := a.payload(req, timeout)
	if err != nil {
		return failed(req.Model, pi.StatusFailed, "%v", err)
	}
	return a.execute(ctx, req, payload)
}

// checkRequest repeats the checks pi.Worker makes before it launches Pi, with
// the same messages.
func checkRequest(req pi.WorkerRequest) error {
	if req.Model == "" {
		return errors.New("model is required")
	}
	if req.ThinkingLevel != "" {
		if parsed, ok := pi.ParseThinkingLevel(string(req.ThinkingLevel)); !ok || parsed != req.ThinkingLevel {
			return fmt.Errorf("invalid thinking level %q", req.ThinkingLevel)
		}
	}
	if req.Prompt == "" {
		return errors.New("prompt is required")
	}
	if req.Workspace == "" {
		return errors.New("workspace is required")
	}
	if _, _, ok := pi.SplitModelSelector(req.Model); !ok {
		return fmt.Errorf("invalid model selector %q: expected provider/model", req.Model)
	}
	if req.Controls != nil {
		return errors.New("worker host: controls are not supported")
	}
	return nil
}

// timeLeft turns the deadline of ctx into the execution timeout of a host. When
// no host should start, it also returns the worker status for the refusal.
func timeLeft(ctx context.Context) (time.Duration, pi.Status, error) {
	if ctx.Err() != nil {
		why := endedByContext(ctx)
		return 0, why.status, fmt.Errorf("%s: %w", why.head, why.cause)
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return 0, pi.StatusFailed, errors.New("worker host: an execution deadline is required")
	}
	left := time.Until(deadline)
	if left <= 0 {
		return 0, pi.StatusTimedOut, errors.New("timed out: execution deadline expired before the worker host started")
	}
	return left, "", nil
}

// payload encodes req as the frame the host reads. One that is too large is
// refused here, before a host exists.
func (a *Adapter) payload(req pi.WorkerRequest, timeout time.Duration) ([]byte, error) {
	// A direct caller leaves WorkerID zero, which is worker 1 as in pi.Worker.
	workerID := max(req.WorkerID, 1)
	wire := request{
		workerID:         workerID,
		workspace:        req.Workspace,
		model:            req.Model,
		thinkingLevel:    req.ThinkingLevel,
		prompt:           req.Prompt,
		piExecutable:     a.config.PiExecutable,
		executionTimeout: timeout,
		debugLog:         a.config.DebugLog,
		debugStart:       a.config.DebugStart,
	}
	if a.config.RunDir != "" {
		wire.transcriptDir = filepath.Join(a.config.RunDir, runlog.WorkerDirName(workerID))
	}
	payload, err := encodeRequest(wire)
	if err != nil {
		return nil, fmt.Errorf("encode worker host request: %w", err)
	}
	if len(payload) > roleproc.FrameLimit {
		return nil, fmt.Errorf("encode worker host request: request payload is %d bytes, exceeding the private frame limit of %d bytes",
			len(payload), roleproc.FrameLimit)
	}
	return payload, nil
}

// failed is a result the parent writes itself.
func failed(model string, status pi.Status, format string, args ...any) pi.WorkerResult {
	return pi.WorkerResult{Model: model, Status: status, Error: fmt.Sprintf(format, args...)}
}
