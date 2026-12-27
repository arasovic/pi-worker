package runlog

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"
)

// finished is the finish instant of the records below unless a row says
// otherwise, and finishedMillis is the same instant in milliseconds.
const (
	finished       = "2026-08-30T10:15:30Z"
	finishedMillis = int64(1788084930000)
)

func TestSurvivorsOfOneRun(t *testing.T) {
	worker := workerOf(5001, 1000)
	leftover := liveProcess{pid: 5010, pgid: 5001, createTime: 1100}
	for _, tt := range []struct {
		name        string
		processes   []string // the worker and descendant lines
		finishedAt  string   // empty means finished
		unfinished  bool
		writerAlive bool
		writer      int64 // the recorded creation time of the writer
		table       []liveProcess
		tableErr    error
		ended       []int // processes that nobody has collected
		want        []int
		unread      bool // the process table is not read at all
	}{
		{name: "the group of the worker, ascending and without repeats", processes: []string{worker},
			table: []liveProcess{{pid: 5011, pgid: 5001, createTime: 1200}, leftover, leftover}, want: []int{5010, 5011}},
		{name: "the worker itself", processes: []string{worker},
			table: []liveProcess{{pid: 5001, pgid: 5001, createTime: 1000}, leftover}, want: []int{5001, 5010}},
		{name: "every worker line counts",
			processes: []string{worker, workerOf(5002, 2000), workerOf(5003, 3000)},
			table: []liveProcess{{pid: 5021, pgid: 5002, createTime: 2100}, {pid: 5020, pgid: 5002, createTime: 2500},
				{pid: 5030, pgid: 5003, createTime: 1000}},
			want: []int{5020, 5021}},
		{name: "a member older than the worker", processes: []string{worker},
			table: []liveProcess{{pid: 5010, pgid: 5001, createTime: 900}, {pid: 5011, pgid: 5001, createTime: 1000}},
			want:  []int{5011}},

		{name: "the pid of the worker is held outside its group", processes: []string{worker},
			table: []liveProcess{{pid: 5001, pgid: 5099, createTime: 9999}, leftover}, want: []int{5010}},
		{name: "the pid of the worker leads a new group", processes: []string{worker},
			table: []liveProcess{{pid: 5001, pgid: 5001, createTime: 9999}, leftover}},
		{name: "the row of the worker cannot be read", processes: []string{worker},
			table: []liveProcess{{pid: 5001, pgid: 5001, createTime: 1000, unreadable: true}, leftover}},
		{name: "the row of the worker has no usable creation time", processes: []string{worker},
			table: []liveProcess{{pid: 5001, pgid: 5001}, leftover}},
		{name: "one unreadable worker does not hide another",
			processes: []string{worker, workerOf(5002, 2000)},
			table: []liveProcess{{pid: 5001, pgid: 5001, createTime: 1000, unreadable: true}, leftover,
				{pid: 5020, pgid: 5002, createTime: 2100}},
			want: []int{5020}},
		{name: "a worker recorded in the first second of the epoch", processes: []string{workerOf(5001, 1)},
			table: []liveProcess{leftover}},
		{name: "a member from the future", processes: []string{worker}, unfinished: true,
			table: []liveProcess{{pid: 5010, pgid: 5001, createTime: time.Now().Add(time.Hour).UnixMilli()}}},

		{name: "a member created after the run finished", processes: []string{worker},
			table: []liveProcess{{pid: 5010, pgid: 5001, createTime: finishedMillis + 1000}}},
		{name: "a member created before the run finished", processes: []string{worker},
			table: []liveProcess{{pid: 5010, pgid: 5001, createTime: finishedMillis - 500}}, want: []int{5010}},
		// The finish line keeps whole seconds.
		{name: "a member created at the end of the second of the finish", processes: []string{worker},
			table: []liveProcess{{pid: 5010, pgid: 5001, createTime: finishedMillis + 999}}, want: []int{5010}},
		{name: "no finish line sets no upper limit", processes: []string{worker}, unfinished: true,
			table: []liveProcess{{pid: 5010, pgid: 5001, createTime: finishedMillis + 1000}}, want: []int{5010}},
		{name: "an unparsable finish time sets no upper limit", processes: []string{worker}, finishedAt: "30 Aug 2026 10:15:30",
			table: []liveProcess{{pid: 5010, pgid: 5001, createTime: finishedMillis + 1000}}, want: []int{5010}},

		{name: "a recorded descendant in its own group", processes: []string{workerOf(100, 1000), descendantOf(200, 1500)},
			table: []liveProcess{{pid: 200, pgid: 200, createTime: 1500}}, want: []int{200}},
		{name: "another process holds the pid of the descendant", processes: []string{workerOf(100, 1000), descendantOf(200, 1500)},
			table: []liveProcess{{pid: 200, pgid: 200, createTime: 1501}}},
		{name: "the row of the descendant cannot be read", processes: []string{workerOf(100, 1000), descendantOf(200, 1500)},
			table: []liveProcess{{pid: 200, pgid: 200, createTime: 1500, unreadable: true}}},
		{name: "the descendant has exited", processes: []string{workerOf(100, 1000), descendantOf(200, 1500)}},
		{name: "a descendant of a worker without a creation time", processes: []string{workerOf(100, 0), descendantOf(200, 1500)},
			table: []liveProcess{{pid: 200, pgid: 200, createTime: 1500}}, want: []int{200}},
		{name: "a descendant in the group of its worker is listed once",
			processes: []string{workerOf(100, 1000), descendantOf(200, 1500)},
			table:     []liveProcess{{pid: 100, pgid: 100, createTime: 1000}, {pid: 200, pgid: 100, createTime: 1500}},
			want:      []int{100, 200}},
		{name: "processes that have ended and are still listed", processes: []string{worker, descendantOf(200, 1500)},
			table: []liveProcess{{pid: 5001, pgid: 5001, createTime: 1000}, leftover, {pid: 200, pgid: 200, createTime: 1500}},
			ended: []int{200, 5001}, want: []int{5010}},

		{name: "a worker without a creation time", processes: []string{workerOf(5001, 0)},
			table: []liveProcess{leftover}, unread: true},
		{name: "a worker with a negative creation time", processes: []string{workerOf(5001, -1)},
			table: []liveProcess{leftover}, unread: true},
		// The holder of the pid was created at another time than the writer.
		{name: "the pid of the writer was reused", processes: []string{worker}, unfinished: true, writerAlive: true,
			writer: 1000, table: []liveProcess{leftover}, want: []int{5010}},
		{name: "a run without processes", table: []liveProcess{leftover}, unread: true},
		{name: "a run in flight", processes: []string{worker}, unfinished: true, writerAlive: true,
			table: []liveProcess{leftover}, unread: true},
		{name: "the process table cannot be read", processes: []string{worker}, tableErr: errors.New("no process table")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			machine := newScriptedMachine()
			reads := machine.rows(tt.table, tt.tableErr)
			machine.onExists = func(int) (bool, error) {
				if !tt.unfinished {
					t.Error("looked up the writer of a finished run")
				}
				return tt.writerAlive, nil
			}
			machine.onCreateTime = func(int) (int64, error) { return 9999, nil }
			machine.onEnded = func(pid int) bool { return slices.Contains(tt.ended, pid) }
			lines := append([]string{startOf(4242, tt.writer)}, tt.processes...)
			if !tt.unfinished {
				if tt.finishedAt == "" {
					tt.finishedAt = finished
				}
				lines = append(lines, finishOf(tt.finishedAt))
			}
			dir := t.TempDir()
			path := writeRecord(t, dir, "20260830T101500Z-1", lines...)

			got, err := machine.reader(dir).Survivors()
			var want []RunSurvivors
			if tt.want != nil {
				want = []RunSurvivors{{RunID: "20260830T101500Z-1", Path: path, PIDs: tt.want}}
			}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("Survivors = %v, %v, want %v", got, err, want)
			}
			if tt.unread && *reads != 0 {
				t.Errorf("process table read %d times, want none", *reads)
			}
		})
	}
}

// A process started while the table is read must not look as if it came from the
// future.
func TestSurvivorsTakesTheTimeAfterTheProcessTable(t *testing.T) {
	clock := time.Date(2026, 8, 30, 10, 15, 0, 0, time.UTC)
	machine := newScriptedMachine()
	machine.now = func() time.Time { return clock }
	machine.onSnapshot = func() ([]liveProcess, error) {
		clock = clock.Add(time.Second)
		return []liveProcess{{pid: 5010, pgid: 5001, createTime: clock.UnixMilli()}}, nil
	}
	dir := t.TempDir()
	writeRecord(t, dir, "20260830T101500Z-1", startOf(4242, 0), workerOf(5001, 1000), finishOf(finished))

	got, err := machine.reader(dir).Survivors()
	if err != nil || len(got) != 1 || !slices.Equal(got[0].PIDs, []int{5010}) {
		t.Fatalf("Survivors = %v, %v, want pid 5010", got, err)
	}
}

// Only the records of the directory itself count, and nothing is written.
func TestSurvivorsListsRunsOldestFirstAndWritesNothing(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 6010, pgid: 6001, createTime: 2500},
		{pid: 5010, pgid: 5001, createTime: 1500},
		{pid: 7010, pgid: 7001, createTime: 1500},
	}, nil)
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	newer := writeRecord(t, dir, "20260830T102000Z-2", startOf(4243, 0), workerOf(6001, 2000), finishOf(finished))
	older := writeRecord(t, dir, "20260830T101500Z-1", startOf(4242, 0), workerOf(5001, 1000), finishOf(finished))
	writeRecord(t, sub, "20260830T103000Z-3", startOf(4245, 0), workerOf(7001, 1000), finishOf(finished))
	for _, name := range []string{markerFileName, "notes.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	before := filesUnder(t, dir)

	got, err := machine.reader(dir).Survivors()
	want := []RunSurvivors{
		{RunID: "20260830T101500Z-1", Path: older, PIDs: []int{5010}},
		{RunID: "20260830T102000Z-2", Path: newer, PIDs: []int{6010}},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Survivors = %v, %v, want %v", got, err, want)
	}
	if after := filesUnder(t, dir); !maps.EqualFunc(before, after, bytes.Equal) {
		t.Errorf("records directory changed: %q, was %q", after, before)
	}
}

// A missing directory holds no runs. One that cannot be read is the only error.
func TestSurvivorsWithoutReadableRecords(t *testing.T) {
	got, err := NewReader(filepath.Join(t.TempDir(), "missing")).Survivors()
	if err != nil || got != nil {
		t.Errorf("missing directory: Survivors = %v, %v, want nil, nil", got, err)
	}
	dir := t.TempDir()
	lockAway(t, dir)
	if got, err := NewReader(dir).Survivors(); err == nil {
		t.Errorf("unreadable directory: Survivors = %v, want an error", got)
	}
}
