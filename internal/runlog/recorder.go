package runlog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
)

// Recorder appends the lines of one run's record. It is safe for concurrent use,
// and its methods do nothing on a nil Recorder, so a caller need not care whether
// the record could be started.
//
// While the run is alive a sweeper goroutine records the descendants of the
// workers. Finish stops it first, so no line can follow the finish line.
type Recorder struct {
	// Set before the first use and then only read.
	procs      processTable
	sweepEvery time.Duration

	file  *os.File
	runID string

	// mu guards the fields below and orders the lines against Finish.
	mu       sync.Mutex
	writeErr error // the first line that could not be written
	watched  []watched
	recorded map[pi.ProcessIdentity]bool
	stop     chan struct{} // nil until the sweeper starts
	done     chan struct{}
	stopped  bool
}

func newRecorder() *Recorder {
	return &Recorder{
		procs: newSystemProcesses(),
		// Known limit: a process started and orphaned between two sweeps is missed.
		// Shorten the interval or hook process creation if that matters.
		sweepEvery: time.Second,
		recorded:   make(map[pi.ProcessIdentity]bool),
	}
}

// Start creates record.jsonl in runDir, the directory of one run, and writes its
// start line, which names this process as the writer. runID must fit startedAt
// (see ValidateRunID). Start does not create runDir, and it refuses any entry
// that already has the record's name.
func Start(runDir, runID string, startedAt time.Time, workspace string, tasks []run.Task) (*Recorder, error) {
	r := newRecorder()
	if err := r.start(runDir, runID, startedAt, workspace, tasks); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Recorder) start(runDir, runID string, startedAt time.Time, workspace string, tasks []run.Task) error {
	if err := ValidateRunID(runID, startedAt); err != nil {
		return err
	}
	// Everything that can fail or block happens before the file exists, so the
	// file is empty only until the one write below. Readers take an empty record
	// as not written yet.
	line, err := marshalLine(startLine{
		SchemaVersion: schemaVersion,
		Event:         eventStart,
		RunID:         runID,
		StartedAt:     startedAt.UTC().Format(time.RFC3339),
		Workspace:     workspace,
		PID:           os.Getpid(),
		Tasks:         run.ProjectTasks(tasks),
		CreateTime:    r.createTimeOf(os.Getpid()),
	})
	if err != nil {
		return err
	}
	file, err := os.OpenFile(filepath.Join(runDir, RecordFileName), os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(line); err != nil {
		file.Close()
		return err
	}
	r.file, r.runID = file, runID
	return nil
}

// createTimeOf returns zero, which a line omits, when the process table cannot
// tell when pid was created.
func (r *Recorder) createTimeOf(pid int) int64 {
	created, err := r.procs.CreateTime(pid)
	if err != nil {
		return 0
	}
	return created
}

// WorkerProcess records the process that worker workerID started. A failed write
// is reported by Finish, because warnings printed by concurrent workers would
// interleave with the output of the run.
func (r *Recorder) WorkerProcess(at time.Time, workerID, pid int) {
	if r == nil {
		return
	}
	// The process table is read before the lock because it is slow. A child that
	// exits and loses its pid to another process before this read is recorded
	// with the wrong creation time. That costs one wrong warning line at worst.
	process := pi.ProcessIdentity{PID: pid, CreateTime: r.createTimeOf(pid)}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.writeProcessLocked(eventWorker, at, workerID, process)
	// The sweeper gets a worker only after its line is written, so no descendant
	// line precedes it. Without a creation time there is nothing to sweep.
	if process.CreateTime > 0 && !r.stopped {
		r.watchLocked(process, workerID)
	}
}

// writeProcessLocked appends a worker or descendant line. r.mu is held.
func (r *Recorder) writeProcessLocked(event string, at time.Time, workerID int, process pi.ProcessIdentity) {
	line, err := marshalLine(processLine{
		SchemaVersion: schemaVersion,
		Event:         event,
		RunID:         r.runID,
		At:            at.UTC().Format(time.RFC3339),
		WorkerID:      workerID,
		PID:           process.PID,
		CreateTime:    process.CreateTime,
	})
	if err == nil {
		_, err = r.file.Write(line)
	}
	if r.writeErr == nil {
		r.writeErr = err
	}
}

// Finish writes the finish line and closes the record. The line carries result,
// or the text of runErr when the run returned an error instead. Finish returns
// its own failure, or else the first line that could not be written earlier.
func (r *Recorder) Finish(finishedAt time.Time, result *run.Result, runErr error) error {
	if r == nil {
		return nil
	}
	r.stopSweeper()

	finish := finishLine{
		SchemaVersion: schemaVersion,
		Event:         eventFinish,
		RunID:         r.runID,
		FinishedAt:    finishedAt.UTC().Format(time.RFC3339),
	}
	if runErr != nil {
		finish.Error = runErr.Error()
	} else {
		finish.Result = result
	}
	line, err := marshalLine(finish)
	if err != nil {
		return err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err := r.file.Write(line); err != nil {
		return err
	}
	if err := r.file.Close(); err != nil {
		return err
	}
	return r.writeErr
}

// marshalLine encodes one record line with its newline, for a single write.
func marshalLine(line any) ([]byte, error) {
	data, err := json.Marshal(line)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}
