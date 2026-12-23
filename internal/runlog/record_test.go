package runlog

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
)

var (
	recordStart = time.Date(2026, 8, 30, 4, 15, 30, 0, time.UTC)
	oneTask     = []run.Task{{Prompt: "p", Model: "acme/m-1"}}
)

// The four lines are the disk format. The run id carries another pid than this
// process, which the start line must not copy.
func TestRecordLinesOfOneRun(t *testing.T) {
	const canary = "material-canary-9f3a"
	const canaryHash = "de559d151efc76bb53731bfd773ad94f024a258a71f799ad3a5c9920159f1705"
	runID := "20260830T041530Z-" + strconv.Itoa(os.Getpid()+1)
	machine := newScriptedMachine()
	var looked []int
	machine.onCreateTime = func(pid int) (int64, error) {
		looked = append(looked, pid)
		return 1724998530123, nil
	}
	machine.onDescendants = func([]pi.ProcessIdentity) [][]pi.ProcessIdentity { return nil }
	dir := t.TempDir()
	// The cap of 4096 bytes falls inside a character of this prompt, and the
	// content of the data file must never enter the record.
	recorder, err := machine.start(dir, runID, recordStart.In(time.FixedZone("UTC+3", 3*60*60)), "/workspace", []run.Task{
		{Prompt: "a" + strings.Repeat("\U0001D11E", 1250), Model: "acme/m-1", ThinkingLevel: pi.ThinkingMedium,
			Data: []run.DataFile{{Path: "x.md", Content: []byte(canary)}}},
		{Prompt: "p", Model: "acme/m-2", Writes: run.WriteDeclaration{Declared: true}},
		{Prompt: "p", Model: "acme/m-3", Writes: run.WriteDeclaration{Declared: true, Paths: []string{"out.txt"}}},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, RecordFileName))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("record mode = %v, %v, want -rw-------", info.Mode(), err)
	}
	inFlight := recordLines(t, dir)
	if len(inFlight) != 1 {
		t.Fatalf("lines of a run in flight = %d, want 1", len(inFlight))
	}

	recorder.WorkerProcess(recordStart.Add(5*time.Second), 2, 4832)
	recorder.recordDescendant(recordStart.Add(6*time.Second), 2, pi.ProcessIdentity{PID: 4321, CreateTime: 1700000000123})
	result := run.Result{SchemaVersion: 1, Status: "completed", Outcome: "completed"}
	if err := recorder.Finish(recordStart.Add(10*time.Second), &result, nil); err != nil {
		t.Fatalf("Finish: %v", err)
	}

	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	lines := recordLines(t, dir)
	if len(lines) != 4 {
		t.Fatalf("lines = %d, want 4", len(lines))
	}
	id := `"schemaVersion":1,"runId":"` + runID + `",`
	assertJSON(t, lines[0], `{`+id+`"event":"start","startedAt":"2026-08-30T04:15:30Z","workspace":"/workspace",
		"pid":`+strconv.Itoa(os.Getpid())+`,"createTime":1724998530123,"tasks":[
		{"model":"acme/m-1","thinkingLevel":"medium","prompt":"a`+strings.Repeat("\U0001D11E", 1023)+`","promptTruncated":true,
		 "writesDeclared":false,"data":[{"path":"x.md","byteCount":20,"sha256":"`+canaryHash+`"}]},
		{"model":"acme/m-2","thinkingLevel":"","prompt":"p","promptTruncated":false,"writesDeclared":true},
		{"model":"acme/m-3","thinkingLevel":"","prompt":"p","promptTruncated":false,"writesDeclared":true,"writes":["out.txt"]}]}`)
	assertJSON(t, lines[1], `{`+id+`"event":"worker","at":"2026-08-30T04:15:35Z","workerId":2,"pid":4832,"createTime":1724998530123}`)
	assertJSON(t, lines[2], `{`+id+`"event":"descendant","at":"2026-08-30T04:15:36Z","workerId":2,"pid":4321,"createTime":1700000000123}`)
	assertJSON(t, lines[3], `{`+id+`"event":"finish","finishedAt":"2026-08-30T04:15:40Z","result":`+string(encoded)+`}`)
	if want := []int{os.Getpid(), 4832}; !slices.Equal(looked, want) {
		t.Errorf("creation times looked up of %v, want %v", looked, want)
	}
}

func TestFinishLineCarriesTheRunError(t *testing.T) {
	dir := t.TempDir()
	recorder, err := Start(dir, RunID(recordStart), recordStart, "/workspace", oneTask)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := recorder.Finish(recordStart, nil, errors.New("worker exploded")); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	lines := recordLines(t, dir)
	assertJSON(t, lines[len(lines)-1], `{"schemaVersion":1,"event":"finish","runId":"`+RunID(recordStart)+`",
		"finishedAt":"2026-08-30T04:15:30Z","error":"worker exploded"}`)
}

// A lookup may return a value with its error. A worker without a creation time
// has nothing to sweep.
func TestFailedCreateTimeLookupLeavesTheFieldOut(t *testing.T) {
	machine := newScriptedMachine()
	machine.onCreateTime = func(int) (int64, error) { return 1724998530123, errors.New("no process table entry") }
	dir := t.TempDir()
	recorder, err := machine.startIn(dir, recordStart, "/workspace", oneTask)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	recorder.WorkerProcess(recordStart, 2, 4832)
	if recorder.stop != nil {
		t.Error("a sweeper started for a worker without a creation time")
	}
	if err := recorder.Finish(recordStart, &run.Result{}, nil); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	lines := recordLines(t, dir)
	if len(lines) != 3 {
		t.Fatalf("lines = %d, want 3", len(lines))
	}
	for _, line := range lines[:2] {
		if strings.Contains(line, "createTime") {
			t.Errorf("line carries createTime after a failed lookup: %s", line)
		}
	}
}

// Readers take an empty record as not written yet, so nothing slow may run
// between the creation of the file and the write of its start line.
func TestStartLooksUpTheCreateTimeBeforeTheFileExists(t *testing.T) {
	dir := t.TempDir()
	machine := newScriptedMachine()
	machine.onCreateTime = func(int) (int64, error) {
		if _, err := os.Stat(filepath.Join(dir, RecordFileName)); !os.IsNotExist(err) {
			t.Errorf("record file during the lookup: %v", err)
		}
		return 1724998530123, nil
	}
	if _, err := machine.startIn(dir, recordStart, "/workspace", oneTask); err != nil {
		t.Fatalf("Start: %v", err)
	}
}

func TestStartRefusesAnInvalidRunID(t *testing.T) {
	dir := t.TempDir()
	for _, id := range []string{"", "bad-id", "20260830T041530Z-0", "20260830T041530Z-0123"} {
		if _, err := Start(dir, id, recordStart, "/ws", oneTask); err == nil {
			t.Errorf("Start(%q) succeeded", id)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("entries = %v, %v, want none", entries, err)
	}
}

// The run directory belongs to the owner of the run.
func TestStartDoesNotCreateTheRunDirectory(t *testing.T) {
	runDir := filepath.Join(t.TempDir(), "run")
	if _, err := Start(runDir, RunID(recordStart), recordStart, "/ws", oneTask); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Start = %v, want fs.ErrNotExist", err)
	}
	if _, err := os.Stat(runDir); !os.IsNotExist(err) {
		t.Fatalf("run directory after a refused start: %v", err)
	}
}

func TestStartLeavesAnExistingEntryAlone(t *testing.T) {
	for _, tt := range []struct {
		name  string
		plant func(path string) error
	}{
		{"file", func(path string) error { return os.WriteFile(path, []byte("existing content"), 0o644) }},
		{"directory", func(path string) error { return os.Mkdir(path, 0o700) }},
		{"dangling symlink", func(path string) error { return os.Symlink(filepath.Join(filepath.Dir(path), "target"), path) }},
		{"named pipe", mkfifo},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, RecordFileName)
			if err := tt.plant(path); err != nil {
				t.Skipf("cannot plant the entry: %v", err)
			}
			before, err := os.Lstat(path)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Start(dir, RunID(recordStart), recordStart, "/ws", oneTask); err == nil {
				t.Fatal("Start succeeded")
			}
			after, err := os.Lstat(path)
			if err != nil || after.Mode() != before.Mode() || after.Size() != before.Size() {
				t.Fatalf("entry changed: %v %v, was %v (%v)", after.Mode(), after.Size(), before.Mode(), err)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
				t.Fatalf("entries = %v, %v, want only the planted one", entries, err)
			}
		})
	}
}

// A line written while the run is alive has nowhere to report its failure.
func TestFinishReportsAnEarlierFailedLine(t *testing.T) {
	machine := newScriptedMachine()
	machine.onCreateTime = func(int) (int64, error) { return 0, errors.New("no sweeper") }
	dir := t.TempDir()
	recorder, err := machine.startIn(dir, recordStart, "/workspace", oneTask)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	writable := recorder.file
	readOnly, err := os.Open(writable.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer readOnly.Close()
	recorder.file = readOnly
	recorder.WorkerProcess(recordStart, 1, 42)
	recorder.file = writable

	if err := recorder.Finish(recordStart, &run.Result{}, nil); err == nil {
		t.Error("Finish = nil, want the error of the worker line")
	}
	if lines := recordLines(t, dir); len(lines) != 2 {
		t.Errorf("lines = %d, want the start and the finish", len(lines))
	}
}

func TestNilRecorderDoesNothing(t *testing.T) {
	var recorder *Recorder
	recorder.WorkerProcess(recordStart, 1, 4832)
	if err := recorder.Finish(recordStart, nil, errors.New("boom")); err != nil {
		t.Fatalf("Finish = %v, want nil", err)
	}
}

func TestConcurrentWorkerLinesStayWhole(t *testing.T) {
	const workers = 50
	dir := t.TempDir()
	recorder, err := Start(dir, RunID(recordStart), recordStart, "/workspace", oneTask)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	var wg sync.WaitGroup
	for id := range workers {
		wg.Go(func() { recorder.WorkerProcess(recordStart, id, 1000+id) })
	}
	wg.Wait()
	if err := recorder.Finish(recordStart, &run.Result{}, nil); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	lines := recordLines(t, dir)
	seen := map[int]bool{}
	for _, line := range lines[1 : len(lines)-1] {
		var worker processLine
		if err := json.Unmarshal([]byte(line), &worker); err != nil || worker.Event != eventWorker {
			t.Fatalf("not a worker line: %v: %q", err, line)
		}
		seen[worker.WorkerID] = true
	}
	if len(lines) != workers+2 || len(seen) != workers {
		t.Fatalf("lines = %d with %d workers, want %d with %d", len(lines), len(seen), workers+2, workers)
	}
}

// The sweeper records each new descendant once, sweeps below it too, and is gone
// when Finish returns.
func TestSweeperRecordsEachDescendantOnce(t *testing.T) {
	worker := pi.ProcessIdentity{PID: 100, CreateTime: 1500}
	child := pi.ProcessIdentity{PID: 200, CreateTime: 1600}
	machine := newScriptedMachine()
	machine.sweepEvery = time.Millisecond
	machine.onCreateTime = func(int) (int64, error) { return worker.CreateTime, nil }
	sweeps := make(chan []pi.ProcessIdentity, 1)
	machine.onDescendants = func(roots []pi.ProcessIdentity) [][]pi.ProcessIdentity {
		select {
		case sweeps <- slices.Clone(roots):
		default:
		}
		found := make([][]pi.ProcessIdentity, len(roots))
		for i, root := range roots {
			if root == worker {
				found[i] = []pi.ProcessIdentity{child}
			}
		}
		return found
	}
	dir := t.TempDir()
	recorder, err := machine.startIn(dir, recordStart, "/workspace", oneTask)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	recorder.WorkerProcess(recordStart, 1, worker.PID)

	// The third sweep starts after two others have written what they found.
	var roots []pi.ProcessIdentity
	for range 3 {
		select {
		case roots = <-sweeps:
		case <-time.After(10 * time.Second):
			t.Fatal("no sweep")
		}
	}
	if err := recorder.Finish(recordStart, &run.Result{}, nil); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	select {
	case <-recorder.done:
	default:
		t.Error("the sweeper is still running after Finish")
	}

	if !slices.Contains(roots, child) {
		t.Errorf("roots = %v, want the descendant among them", roots)
	}
	lines := recordLines(t, dir)
	if len(lines) != 4 {
		t.Fatalf("lines = %v, want start, worker, one descendant and finish", lines)
	}
	var found processLine
	if err := json.Unmarshal([]byte(lines[2]), &found); err != nil {
		t.Fatal(err)
	}
	want := processLine{SchemaVersion: 1, Event: eventDescendant, RunID: RunID(recordStart), At: found.At,
		WorkerID: 1, PID: child.PID, CreateTime: child.CreateTime}
	if found != want {
		t.Errorf("descendant line = %+v, want %+v", found, want)
	}
}
