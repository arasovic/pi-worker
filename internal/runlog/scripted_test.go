package runlog

import (
	"path/filepath"
	"time"

	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
)

// scriptedMachine is the test adapter of processTable. A question without a
// script goes to the real process table. It also carries the other things a
// test scripts: the clock and the sweep interval.
type scriptedMachine struct {
	systemProcesses
	onExists      func(pid int) (bool, error)
	onCreateTime  func(pid int) (int64, error)
	onSnapshot    func() ([]liveProcess, error)
	onDescendants func(roots []pi.ProcessIdentity) [][]pi.ProcessIdentity
	now           func() time.Time
	sweepEvery    time.Duration
}

func newScriptedMachine() *scriptedMachine {
	return &scriptedMachine{systemProcesses: newSystemProcesses()}
}

func (m *scriptedMachine) Exists(pid int) (bool, error) {
	if m.onExists != nil {
		return m.onExists(pid)
	}
	return m.systemProcesses.Exists(pid)
}

func (m *scriptedMachine) CreateTime(pid int) (int64, error) {
	if m.onCreateTime != nil {
		return m.onCreateTime(pid)
	}
	return m.systemProcesses.CreateTime(pid)
}

func (m *scriptedMachine) Snapshot() ([]liveProcess, error) {
	if m.onSnapshot != nil {
		return m.onSnapshot()
	}
	return m.systemProcesses.Snapshot()
}

func (m *scriptedMachine) Descendants(roots []pi.ProcessIdentity) [][]pi.ProcessIdentity {
	if m.onDescendants != nil {
		return m.onDescendants(roots)
	}
	return m.systemProcesses.Descendants(roots)
}

// rows scripts the snapshot and returns a counter of how often it was read.
func (m *scriptedMachine) rows(table []liveProcess, err error) *int {
	calls := 0
	m.onSnapshot = func() ([]liveProcess, error) {
		calls++
		return table, err
	}
	return &calls
}

func (m *scriptedMachine) pinClock(now time.Time) {
	m.now = func() time.Time { return now }
}

func (m *scriptedMachine) reader(dir string) Reader {
	r := NewReader(dir)
	r.procs = m
	if m.now != nil {
		r.now = m.now
	}
	return r
}

func (m *scriptedMachine) start(runDir, runID string, startedAt time.Time, workspace string, tasks []run.Task) (*Recorder, error) {
	r := newRecorder()
	r.procs = m
	if m.sweepEvery != 0 {
		r.sweepEvery = m.sweepEvery
	}
	if err := r.start(runDir, runID, startedAt, workspace, tasks); err != nil {
		return nil, err
	}
	return r, nil
}

// startIn starts the record of a run that began at startedAt, with dir as its
// run directory.
func (m *scriptedMachine) startIn(dir string, startedAt time.Time, workspace string, tasks []run.Task) (*Recorder, error) {
	return m.start(dir, RunID(startedAt), startedAt, workspace, tasks)
}

// loadRecord reads and parses the record file at path.
func loadRecord(path string) (record, error) {
	return NewReader(filepath.Dir(path)).readRecord(path)
}
