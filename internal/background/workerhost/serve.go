package workerhost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/shirou/gopsutil/v4/process"

	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/pi"
)

// defaultWriteGrace bounds each response write of a host, so a parent that stops
// reading cannot keep it alive.
const defaultWriteGrace = 10 * time.Second

// Serve runs one worker-host role child over the pipes it inherited and returns
// its exit code. It writes only failures to stderr.
func Serve(stderr io.Writer) int {
	// On Linux the creation time of a process contains the boot time, which moves
	// when the clock is set. With one boot time for all its readings this process
	// still finds what pi has started. The supervisor cannot do the same, because
	// it also compares its readings with those of other processes.
	process.EnableBootTimeCache(true)
	pipes, err := roleproc.OpenChild(roleproc.WorkerHost)
	if err != nil {
		fmt.Fprintf(stderr, "pi-worker: open %s role pipes: %v\n", roleproc.WorkerHost, err)
		return roleproc.ExitPipesUnavailable
	}
	if err := newServer(pipes).serve(); err != nil {
		fmt.Fprintf(stderr, "pi-worker: receive %s: %v\n", roleproc.WorkerHost, err)
		return roleproc.ExitExchangeFailed
	}
	return roleproc.ExitSucceeded
}

// server is the child's side of one exchange.
type server struct {
	pipes      *roleproc.Child
	writeGrace time.Duration
}

func newServer(pipes *roleproc.Child) *server {
	return &server{pipes: pipes, writeGrace: defaultWriteGrace}
}

// serve reads one request, runs it, sends one result and closes the pipes. The
// end of the ownership pipe cancels the run. The end of the request pipe does
// not.
func (s *server) serve() (err error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopWatching := watchOwner(s.pipes, cancel)
	// The watch ends before the pipes it uses are closed.
	defer func() { err = errors.Join(err, stopWatching(), s.pipes.Close()) }()

	payload, err := roleproc.ReadFrame(s.pipes.Request)
	if err != nil {
		status, reason := pi.StatusFailed, fmt.Sprintf("read request frame: %v", err)
		if ctx.Err() != nil {
			status, reason = pi.StatusCancelled, "ownership lost before the request completed: "+reason
		}
		return s.refuse(status, reason, fmt.Errorf("receive worker host: %w", err))
	}
	req, err := decodeRequest(payload)
	if err != nil {
		return s.refuse(pi.StatusFailed, err.Error(), err)
	}
	result, err := s.run(ctx, req)
	if err != nil {
		// The pipe may end in half a frame, so no result can follow.
		return err
	}
	return s.sendResult(result)
}

// refuse answers a request that cannot run. cause is returned only when the
// answer cannot be sent.
func (s *server) refuse(status pi.Status, message string, cause error) error {
	if err := s.sendResult(pi.WorkerResult{Status: status, Error: "worker host: " + message}); err != nil {
		return errors.Join(cause, err)
	}
	return nil
}

// run runs the task and reports its progress. The error is the first report that
// could not be sent, which also cancels the task.
func (s *server) run(ctx context.Context, req request) (pi.WorkerResult, error) {
	ctx, cancel := context.WithTimeout(ctx, req.executionTimeout)
	defer cancel()
	reports := &progress{write: s.write, cancel: cancel}
	debug, closeDebug, debugErr := openDebug(req)
	defer closeDebug()
	transcriptDir, transcriptErr := makeTranscriptDir(req)

	result := pi.New(req.piExecutable).Run(ctx, pi.WorkerRequest{
		Debug:          debug,
		TranscriptDir:  transcriptDir,
		Model:          req.model,
		ThinkingLevel:  req.thinkingLevel,
		Prompt:         req.prompt,
		Workspace:      req.workspace,
		WorkerID:       req.workerID,
		OnProcessStart: reports.processStart,
		OnActivity:     reports.activity,
	})
	if debugErr != nil {
		addWarning(&result, "debug log unavailable: "+debugErr.Error())
	}
	if transcriptErr != nil {
		addWarning(&result, "transcript unavailable: "+transcriptErr.Error())
	}
	return result, reports.err
}

func addWarning(result *pi.WorkerResult, warning string) {
	if result.Warning != "" {
		warning = result.Warning + "; " + warning
	}
	result.Warning = warning
}

func (s *server) sendResult(result pi.WorkerResult) error {
	frame, err := encodeResult(result)
	if err != nil {
		return err
	}
	if err := s.write(frame); err != nil {
		return fmt.Errorf("receive worker host: write terminal result frame: %w", err)
	}
	return nil
}

// write sends one frame within the write grace. It never writes without a
// deadline.
func (s *server) write(frame []byte) error {
	if err := s.pipes.Response.SetWriteDeadline(time.Now().Add(s.writeGrace)); err != nil {
		return fmt.Errorf("set write deadline: %w", err)
	}
	return roleproc.WriteFrame(s.pipes.Response, frame)
}

// progress sends the frames that precede the result. After the first failure the
// pipe may hold half a frame, so it writes nothing more and cancels the run.
type progress struct {
	write  func([]byte) error
	cancel context.CancelFunc
	err    error
}

func (p *progress) processStart(workerID, pid int) {
	frame, err := encodeProcessStart(workerID, pid)
	p.send(frameProcessStart, frame, err)
}

func (p *progress) activity(workerID int, activity pi.Activity) {
	frame, err := encodeActivity(workerID, activity)
	p.send(frameActivity, frame, err)
}

func (p *progress) send(kind frameKind, frame []byte, err error) {
	if p.err != nil {
		return
	}
	if err == nil {
		if err = p.write(frame); err != nil {
			err = fmt.Errorf("write %s notification: %w", kind, err)
		}
	}
	if err != nil {
		p.err = err
		p.cancel()
	}
}

// watchOwner cancels the run when the owner is gone, and expires a pending
// request read so that it returns. stop ends the watch and returns why that read
// could not be expired.
func watchOwner(pipes *roleproc.Child, cancel context.CancelFunc) (stop func() error) {
	var expireErr error
	stopped, done := make(chan struct{}), make(chan struct{})
	fd := int(pipes.Ownership.Fd())
	go func() {
		defer close(done)
		if !ownerLost(fd, stopped) {
			return
		}
		cancel()
		if err := pipes.Request.SetReadDeadline(time.Now()); err != nil {
			expireErr = fmt.Errorf("expire request read deadline after ownership loss: %w", err)
		}
	}()
	return func() error {
		close(stopped)
		<-done
		return expireErr
	}
}
