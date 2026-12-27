package supervisor

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/background/workerhost"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// runAccepted runs an accepted run with each worker in a worker host started
// from executable.
func (s *server) runAccepted(ctx context.Context, executable string, result startResult) error {
	req := result.request
	runDir := filepath.Join(req.BackgroundRoot, req.RunID)
	config := workerhost.Config{RoleExecutable: executable, PiExecutable: req.PiExecutable}
	if req.Debug {
		config.DebugLog = filepath.Join(runDir, runlog.DebugLogFileName)
		config.DebugStart = req.AcceptedAt
	}
	if !req.NoTranscript {
		config.RunDir = runDir
	}
	return s.runWith(ctx, workerhost.NewAdapter(config), result)
}

// runWith runs the accepted tasks on worker and writes the terminal snapshot on
// every path, because nobody else can finish this run. A nil error means the
// outcome is stored. The tickets pass to the run controller, so nothing here
// cancels them.
func (s *server) runWith(ctx context.Context, worker pi.Worker, result startResult) error {
	req, prep := result.request, result.preparation
	live := newLiveRun(prep.store, prep.snapshot)
	record := startRunRecord(req)
	outcome, runErr := runTasks(ctx, worker, result, live, record)

	// A launch that the running snapshot lacks costs the outcome nothing, so it
	// is only reported.
	for _, err := range live.launchErrors() {
		fmt.Fprintf(s.stderr, "pi-worker: run accepted run (%s): %v\n", req.RunID, err)
	}
	end := snapshot.Ending{Result: outcome, Err: runErr, Launches: live.launches(), At: live.clock.now()}
	settleErr := live.settle(end, record)
	if runErr != nil {
		runErr = fmt.Errorf("run accepted run (%s): controller: %w", req.RunID, runErr)
	}
	return joinErrors(runErr, settleErr)
}

// runTasks runs the tasks with the tickets taken at acceptance.
func runTasks(ctx context.Context, worker pi.Worker, accepted startResult, live *liveRun, record *runlog.Recorder) (run.Result, error) {
	req := accepted.request
	admitted := run.Admission{
		RunID:            req.RunID,
		AcceptedAt:       req.AcceptedAt,
		ExecutionTimeout: req.ExecutionTimeout,
		Tickets:          accepted.preparation.tickets,
	}
	return run.New(worker, admitted).Run(ctx, run.Request{
		Tasks:     req.Tasks,
		Workspace: req.Workspace,
		Verify:    req.Verify,
		OnProcessStart: func(workerID, pid int) {
			live.processStarted(workerID, pid)
			record.WorkerProcess(time.Now(), workerID, pid)
		},
		OnActivity: live.activity,
	})
}

// startRunRecord writes the first line of the run's record beside its snapshot.
// A record that cannot be written is nil, which every Recorder method accepts:
// it never fails a run, and nobody reads a supervisor's stderr for a warning.
func startRunRecord(req Request) *runlog.Recorder {
	record, err := runlog.Start(filepath.Join(req.BackgroundRoot, req.RunID), req.RunID, req.AcceptedAt, req.Workspace, req.Tasks)
	if err != nil {
		return nil
	}
	return record
}
