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

// Config says which binaries the worker hosts run, and where a run keeps the
// debug output and transcripts of its workers.
type Config struct {
	RoleExecutable string // serves the worker-host role
	PiExecutable   string
	DebugLog       string // empty: debug is off
	DebugStart     time.Time
	RunDir         string // empty: no transcript is kept
}

// workerHostAdapter is one concrete private pi.Worker: it executes one
// pi.WorkerRequest through exactly one private same-binary worker-host child.
type Adapter struct{ config Config }

// NewAdapter returns a pi.Worker that runs each task in its own worker host.
func NewAdapter(config Config) *Adapter {
	return &Adapter{config: config}
}

// Run executes one task through one private worker-host child. On
// platforms that cannot start role processes it answers with the
// existing errRoleProcessUnsupported result before any request
// validation. Otherwise the pre-launch guards mirror the executed
// pi.Worker's own validation with the same statuses and messages, so a
// request the worker could never run fails here without spawning a
// child; the context's deadline is the execution timeout carried to the
// child host, and cancellation closes ownership first so the host can
// finish its own Pi containment cleanup before it is reaped. Only the
// bounded fallback ever kills the host, and a force-killed host is
// reported with explicit cleanup uncertainty. Non-nil Controls are
// rejected explicitly: steering is not supported by the private worker
// host.
func (a *Adapter) Run(ctx context.Context, req pi.WorkerRequest) (result pi.WorkerResult) {
	if ctx == nil {
		ctx = context.Background()
	}
	// Unsupported platforms can start no role process, so no request
	// could ever run there: answer with the existing unsupported
	// role-process result before any request validation, so an invalid
	// request can never masquerade as a validation failure where no
	// host exists. The guard is a build-tagged constant; the check is
	// free on platforms that support role processes.
	if !workerHostPlatformSupported {
		return pi.WorkerResult{Model: req.Model, Status: pi.StatusUnavailable, Error: fmt.Sprintf("start worker host: %v", roleproc.ErrUnsupported)}
	}
	if req.Model == "" {
		return pi.WorkerResult{Status: pi.StatusFailed, Error: "model is required"}
	}
	if req.ThinkingLevel != "" {
		if parsed, ok := pi.ParseThinkingLevel(string(req.ThinkingLevel)); !ok || parsed != req.ThinkingLevel {
			return pi.WorkerResult{Model: req.Model, Status: pi.StatusFailed, Error: fmt.Sprintf("invalid thinking level %q", req.ThinkingLevel)}
		}
	}
	if req.Prompt == "" {
		return pi.WorkerResult{Model: req.Model, Status: pi.StatusFailed, Error: "prompt is required"}
	}
	if req.Workspace == "" {
		return pi.WorkerResult{Model: req.Model, Status: pi.StatusFailed, Error: "workspace is required"}
	}
	if _, _, ok := pi.SplitModelSelector(req.Model); !ok {
		return pi.WorkerResult{Model: req.Model, Status: pi.StatusFailed, Error: fmt.Sprintf("invalid model selector %q: expected provider/model", req.Model)}
	}
	if req.Controls != nil {
		// Controls/steering are deferred for the private worker host:
		// a non-nil control channel is rejected explicitly rather than
		// silently ignored.
		return pi.WorkerResult{Model: req.Model, Status: pi.StatusFailed, Error: "worker host: controls are not supported"}
	}
	if err := ctx.Err(); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return pi.WorkerResult{Model: req.Model, Status: pi.StatusTimedOut, Error: fmt.Sprintf("timed out: %v", err)}
		}
		return pi.WorkerResult{Model: req.Model, Status: pi.StatusCancelled, Error: fmt.Sprintf("cancelled: %v", err)}
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return pi.WorkerResult{Model: req.Model, Status: pi.StatusFailed, Error: "worker host: an execution deadline is required"}
	}
	executionTimeout := time.Until(deadline)
	if executionTimeout <= 0 {
		return pi.WorkerResult{Model: req.Model, Status: pi.StatusTimedOut, Error: "timed out: execution deadline expired before the worker host started"}
	}

	workerID := wireWorkerID(req.WorkerID)
	transcriptDir := ""
	if a.config.RunDir != "" {
		transcriptDir = filepath.Join(a.config.RunDir, runlog.WorkerDirName(workerID))
	}
	wireReq := request{
		// The wire carries the positive identity the debug-label mapping
		// would assign: the zero value of a direct caller defaults to
		// worker 1, matching the worker's own workerID normalization.
		workerID:         workerID,
		workspace:        req.Workspace,
		model:            req.Model,
		thinkingLevel:    req.ThinkingLevel,
		prompt:           req.Prompt,
		piExecutable:     a.config.PiExecutable,
		executionTimeout: executionTimeout,
		debugLog:         a.config.DebugLog,
		debugStart:       a.config.DebugStart,
		transcriptDir:    transcriptDir,
	}
	payload, err := encodeRequest(wireReq)
	if err != nil {
		return pi.WorkerResult{Model: req.Model, Status: pi.StatusFailed, Error: fmt.Sprintf("encode worker host request: %v", err)}
	}
	// The encoded payload is exactly the frame the child host would
	// receive, so a request larger than the private frame limit is
	// rejected here, before any child exists. No host may be spawned for
	// a request the frame protocol could never deliver.
	if len(payload) > roleproc.FrameLimit {
		return pi.WorkerResult{Model: req.Model, Status: pi.StatusFailed, Error: fmt.Sprintf(
			"encode worker host request: request payload is %d bytes, exceeding the private frame limit of %d bytes",
			len(payload), roleproc.FrameLimit)}
	}
	return a.execute(ctx, req, payload)
}

// workerHostWorkerID maps an unset or invalid worker identity onto
// worker 1, mirroring the worker's own label normalization: direct
// callers leave WorkerID zero and the supervisor passes 1..N.
func wireWorkerID(id int) int {
	if id <= 0 {
		return 1
	}
	return id
}
