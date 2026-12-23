package supervisor

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/arasovic/pi-worker/internal/admission"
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
	if !result.accepted || result.preparation == nil {
		return fmt.Errorf("run accepted run (%s): start result is not accepted", result.request.RunID)
	}
	req, prep := result.request, result.preparation
	live := newLiveRun(prep.store, prep.snapshot)
	live.identify = s.identify
	record := startRunRecord(req)
	outcome, runErr := runTasks(ctx, worker, req, prep.tickets, live, record)

	var errs []error
	if runErr != nil {
		errs = append(errs, fmt.Errorf("run accepted run (%s): controller: %w", req.RunID, runErr))
	}
	// A process that could not be identified can never appear in the terminal
	// snapshot, so it fails the run.
	unidentified := forRun(req.RunID, live.identityFailures())
	if len(unidentified) > 0 {
		errs = append(errs, unidentified...)
		runErr = joinErrors(append([]error{runErr}, unidentified...)...)
	}
	// A running snapshot that was not stored costs the outcome nothing, so it
	// is only reported.
	for _, err := range forRun(req.RunID, live.persistFailures()) {
		fmt.Fprintf(s.stderr, "pi-worker: %v\n", err)
	}
	end := snapshot.Ending{Result: outcome, Err: runErr, Launches: live.launches(), At: time.Now().UTC()}
	return joinErrors(append(errs, live.settle(end, record))...)
}

// runTasks runs the tasks as a foreground run does, except that admission uses
// the tickets taken at acceptance. Debug stays off here, since each worker host
// writes its own.
func runTasks(ctx context.Context, worker pi.Worker, req Request, tickets []*admission.QueueTicket, live *liveRun, record *runlog.Recorder) (run.Result, error) {
	options := []run.Option{run.WithGitInspector(run.NewDefaultGitInspector())}
	if len(req.Verify) > 0 {
		options = append(options, run.WithVerifier(run.NewDefaultVerifier()))
	}
	options = append(options, run.WithPreparedAdmission(req.RunID, req.AcceptedAt, req.ExecutionTimeout, tickets))
	return run.New(worker, options...).Run(ctx, run.Request{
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
	record, err := runlog.StartAt(filepath.Join(req.BackgroundRoot, req.RunID), req.RunID, req.AcceptedAt, req.Workspace, req.Tasks)
	if err != nil {
		return nil
	}
	return record
}

func forRun(runID string, errs []error) []error {
	out := make([]error, len(errs))
	for i, err := range errs {
		out[i] = fmt.Errorf("run accepted run (%s): %w", runID, err)
	}
	return out
}
