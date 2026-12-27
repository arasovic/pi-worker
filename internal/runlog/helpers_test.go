package runlog

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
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
	onEnded       func(pid int) bool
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

// Ended does not ask about the pids of a scripted snapshot. They are made up, and
// any process of this machine can hold one.
func (m *scriptedMachine) Ended(pid int) bool {
	if m.onEnded != nil {
		return m.onEnded(pid)
	}
	return m.onSnapshot == nil && m.systemProcesses.Ended(pid)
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

// Record lines written by hand, with only the fields the readers use. A zero
// creation time writes none, as records older than the field do.

func startOf(pid int, createTime int64) string {
	return fmt.Sprintf(`{"event":"start","pid":%d%s}`, pid, createTimeField(createTime))
}

func workerOf(pid int, createTime int64) string {
	return fmt.Sprintf(`{"event":"worker","pid":%d%s}`, pid, createTimeField(createTime))
}

func descendantOf(pid int, createTime int64) string {
	return fmt.Sprintf(`{"event":"descendant","pid":%d%s}`, pid, createTimeField(createTime))
}

func createTimeField(createTime int64) string {
	if createTime == 0 {
		return ""
	}
	return fmt.Sprintf(`,"createTime":%d`, createTime)
}

func finishOf(finishedAt string) string {
	return fmt.Sprintf(`{"event":"finish","finishedAt":%q}`, finishedAt)
}

// writeRecord writes the lines as the flat record dir/runID.jsonl.
func writeRecord(t *testing.T, dir, runID string, lines ...string) string {
	t.Helper()
	path := filepath.Join(dir, runID+".jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// recordLines returns the lines of record.jsonl, which must be the only entry of
// dir.
func recordLines(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries = %v, %v, want only the record", entries, err)
	}
	content, err := os.ReadFile(filepath.Join(dir, "record.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(content), "\n") {
		t.Fatalf("record does not end in a newline: %q", content)
	}
	return strings.Split(strings.TrimSuffix(string(content), "\n"), "\n")
}

// assertJSON compares two JSON documents, ignoring the order of keys.
func assertJSON(t *testing.T, got, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatalf("not one JSON document: %v: %q", err, got)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("expected document: %v: %q", err, want)
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("line = %s\nwant   %s", got, want)
	}
}

// filesUnder returns the content of every file under dir.
func filesUnder(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		files[path], err = os.ReadFile(path)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func snapshotOf(pid int, terminal bool) string {
	return fmt.Sprintf(`{"schemaVersion":1,"terminal":%t,"supervisor":{"pid":%d}}`, terminal, pid)
}

// writeRunDir creates the run directory dir/runID with the files given.
func writeRunDir(t *testing.T, dir, runID string, files map[string]string) string {
	t.Helper()
	runDir := filepath.Join(dir, runID)
	if err := os.Mkdir(runDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(runDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return runDir
}
