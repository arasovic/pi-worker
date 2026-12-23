package runlog

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

// shownStart is a start line with the fields a listing shows.
func shownStart(pid int, tasks string) string {
	return fmt.Sprintf(`{"event":"start","startedAt":"2026-08-30T10:15:00Z","workspace":"/ws","pid":%d,"tasks":[%s]}`, pid, tasks)
}

func TestListDescribesEveryRecord(t *testing.T) {
	const live, dead = livePID, deadPID
	const one = `{"model":"acme/m-1"}`
	const completed = `{"event":"finish","result":{"schemaVersion":1,"outcome":"completed"}}`
	const torn = `{"event":"finish","runId":"`
	shown := func(tasks int, outcome string, models ...string) Run {
		return Run{StartedAt: "2026-08-30T10:15:00Z", Workspace: "/ws", Tasks: tasks, Models: append([]string{}, models...), Outcome: outcome}
	}
	unreadable := Run{Models: []string{}, Outcome: OutcomeUnknown}
	// Oldest first.
	rows := []struct {
		lines []string
		want  Run
	}{
		// The outcome of a result is kept as it is.
		{[]string{shownStart(dead, one+","+one), `{"event":"finish","result":{"schemaVersion":1,"outcome":"undeclared-writes"}}`},
			shown(2, "undeclared-writes", "acme/m-1")},
		{[]string{shownStart(dead, ""), `{"event":"finish","error":"worker exploded"}`}, shown(0, OutcomeError)},
		{[]string{shownStart(dead, ""), `{"event":"finish"}`}, shown(0, OutcomeError)},
		{[]string{shownStart(dead, ""), workerOf(100, 1000), descendantOf(200, 1500), completed}, shown(0, "completed")},
		{[]string{shownStart(dead, ""), workerOf(100, 1000), descendantOf(200, 1500)}, shown(0, OutcomeInterrupted)},
		{[]string{shownStart(live, one+`,{"model":"acme/m-2"},`+one)}, shown(3, OutcomeRunning, "acme/m-1", "acme/m-2")},
		{[]string{shownStart(dead, one)}, shown(1, OutcomeInterrupted, "acme/m-1")},
		{[]string{shownStart(unknownPID, "")}, shown(0, OutcomeRunning)},
		// The holder of the pid was created at another time than the writer.
		{[]string{startOf(live, 1000)}, Run{Models: []string{}, Outcome: OutcomeInterrupted}},
		{[]string{shownStart(live, ""), torn}, shown(0, OutcomeRunning)},
		{[]string{shownStart(dead, ""), torn}, shown(0, OutcomeInterrupted)},
		// A damaged field to show does not change what the run is.
		{[]string{`{"event":"start","startedAt":42,"workspace":"/ws","pid":4244,"tasks":[1,2]}`},
			Run{Models: []string{}, Outcome: OutcomeRunning}},
		{[]string{"not json"}, unreadable},
		{[]string{""}, unreadable},
		{[]string{`{"event":"worker","pid":4242}`}, unreadable},
		{[]string{`{"event":"start"}`}, unreadable},
		{[]string{`{"event":"start","pid":0}`}, unreadable},
		{[]string{`{"event":"finish"}`}, unreadable},
	}
	machine := scanMachine()
	machine.onCreateTime = func(int) (int64, error) { return 9999, nil }
	dir := t.TempDir()
	var want []Run
	for i, row := range rows {
		run := row.want
		run.RunID = fmt.Sprintf("20260830T10%02d00Z-1", i)
		run.Path = writeRecord(t, dir, run.RunID, row.lines...)
		want = append(want, run)
	}
	slices.Reverse(want)

	got, err := machine.reader(dir).List()
	if err != nil || len(got) != len(want) {
		t.Fatalf("List = %d runs, %v, want %d", len(got), err, len(want))
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Errorf("run %d = %#v, want %#v", i, got[i], want[i])
		}
	}
}

// A JSON listing prints [] for no runs.
func TestListWithoutRecordsIsEmptyAndNotNil(t *testing.T) {
	for _, dir := range []string{t.TempDir(), filepath.Join(t.TempDir(), "missing")} {
		if runs, err := NewReader(dir).List(); err != nil || runs == nil || len(runs) != 0 {
			t.Errorf("List = %#v, %v, want an empty list", runs, err)
		}
	}
}

func TestListShowsOnlyFlatRecordsAndWritesNothing(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		markerFileName:                    `{"schemaVersion":1,"watermark":"20260830T101500Z-1"}`,
		".reported.json.tmp-123":          "stale stage",
		"notes.txt":                       "not a record",
		"sub/20260830T100000Z-9.jsonl":    startOf(4242, 0),
		"20260830T100000Z-8/record.jsonl": startOf(4242, 0),
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	record := writeRecord(t, dir, "20260830T101500Z-1", startOf(4242, 0))
	before := filesUnder(t, dir)

	runs, err := NewReader(dir).List()
	if err != nil || len(runs) != 1 || runs[0].Path != record {
		t.Fatalf("List = %v, %v, want only %s", runs, err, record)
	}
	if after := filesUnder(t, dir); !maps.EqualFunc(before, after, bytes.Equal) {
		t.Errorf("records directory changed: %q, was %q", after, before)
	}
}

func TestListOfAnUnreadableDirectoryFails(t *testing.T) {
	dir := t.TempDir()
	writeRecord(t, dir, "20260830T101500Z-1", startOf(4242, 0))
	if err := os.Chmod(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if runs, err := NewReader(dir).List(); err == nil || len(runs) != 0 {
		t.Fatalf("List = %v, %v, want an error", runs, err)
	}
}
