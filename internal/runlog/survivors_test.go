package runlog

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// workerSpec is one line of a test record: the pid the worker
// launched and, when nonzero, its creation time. A zero creation time
// writes the line without the createTime key — the exact shape of
// every record written before the field existed. When descendant is
// true the line carries event "descendant" instead of "worker",
// naming the process directly by pid and creation time.
type workerSpec struct {
	pid        int
	createTime int64
	descendant bool
}

// writeLeftoverRecord writes one hand-built record file into dir: a
// start line carrying the start pid the test chose, the given worker
// lines in order, and — when finished is true — a finish line whose
// finishedAt is the fixed instant every pre-ceiling test was written
// against. Tests that need a chosen finish instant call
// writeLeftoverRecordAt directly. Pids and creation times are chosen
// by the test, never read back out of a record, so the process-table
// script's answers stay independent of what the record carries.
func writeLeftoverRecord(t *testing.T, dir, runID string, startPID int, finished bool, workers ...workerSpec) string {
	t.Helper()
	finishedAt := ""
	if finished {
		finishedAt = "2026-08-30T10:15:30Z"
	}
	return writeLeftoverRecordAt(t, dir, runID, startPID, finishedAt, workers...)
}

// writeLeftoverRecordAt is writeLeftoverRecord with the finish instant
// chosen by the caller: an empty finishedAt writes no finish line at
// all — the settled-because-its-writer-is-gone class, which offers the
// leftover reader no ceiling — while any other value is written
// verbatim as the finish line's finishedAt.
func writeLeftoverRecordAt(t *testing.T, dir, runID string, startPID int, finishedAt string, workers ...workerSpec) string {
	t.Helper()
	lines := []map[string]any{
		{
			"schemaVersion": schemaVersion,
			"event":         "start",
			"runId":         runID,
			"startedAt":     "2026-08-30T10:15:00Z",
			"workspace":     "/workspace",
			"pid":           startPID,
			"tasks":         []any{},
		},
	}
	for i, w := range workers {
		event := "worker"
		if w.descendant {
			event = "descendant"
		}
		line := map[string]any{
			"schemaVersion": schemaVersion,
			"event":         event,
			"runId":         runID,
			"at":            "2026-08-30T10:15:00Z",
			"workerId":      i + 1,
			"pid":           w.pid,
		}
		if w.createTime != 0 {
			line["createTime"] = w.createTime
		}
		lines = append(lines, line)
	}
	if finishedAt != "" {
		lines = append(lines, map[string]any{
			"schemaVersion": schemaVersion,
			"event":         "finish",
			"runId":         runID,
			"finishedAt":    finishedAt,
		})
	}
	var record strings.Builder
	for _, line := range lines {
		data, err := json.Marshal(line)
		if err != nil {
			t.Fatalf("marshal record line: %v", err)
		}
		record.Write(data)
		record.WriteByte('\n')
	}
	path := filepath.Join(dir, runID+".jsonl")
	if err := os.WriteFile(path, []byte(record.String()), 0o600); err != nil {
		t.Fatalf("write record: %v", err)
	}
	return path
}

// withLiveProcesses replaces the process-table seam for the duration
// of one test with the scripted rows and error, and returns a pointer
// to a call counter so a test can assert the sweep stayed untouched.
// Scripted like the other seams in this repo and restored with
// t.Cleanup.
// snapshotDir returns every file's path and bytes under dir, the
// before-and-after shape a reader that must write nothing is compared
// against.
func snapshotDir(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	snapshot := map[string][]byte{}
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		snapshot[path] = data
		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", dir, err)
	}
	return snapshot
}

// TestSurvivorsReportsSettledRunsWorkerGroupMembers asserts a settled
// run — here by its finish line, so the liveness seam is never
// consulted — whose worker group holds two live members reports both,
// sorted ascending with the scripted duplicate removed, under the
// run's id and path. This is the guard the process-table seam
// protects: with Snapshot answering nothing, the report below
// must be empty.
func TestSurvivorsReportsSettledRunsWorkerGroupMembers(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 5011, pgid: 5001, createTime: 1200},
		{pid: 5010, pgid: 5001, createTime: 1500},
		{pid: 5010, pgid: 5001, createTime: 1500},
	}, nil)
	machine.onExists = func(pid int) (bool, error) {
		t.Fatalf("Exists consulted for pid %d of a finished record", pid)
		return false, nil
	}
	dir := t.TempDir()
	path := writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true, workerSpec{pid: 5001, createTime: 1000})

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	want := []RunSurvivors{{RunID: "20260830T101500Z-1", Path: path, PIDs: []int{5010, 5011}}}
	if !reflect.DeepEqual(leftovers, want) {
		t.Fatalf("leftovers = %#v, want %#v", leftovers, want)
	}
}

// TestSurvivorsReportsTheLiveWorkerItself asserts the positive arm of
// the identity check: when the recorded pid is still alive with the
// recorded creation time, it is still the worker, its group is
// genuinely the worker's, and the worker itself — a live process
// carrying its own number as its group — is reported like any other
// group member.
func TestSurvivorsReportsTheLiveWorkerItself(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 5001, pgid: 5001, createTime: 1000},
		{pid: 5011, pgid: 5001, createTime: 1500},
	}, nil)
	dir := t.TempDir()
	path := writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true, workerSpec{pid: 5001, createTime: 1000})

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	want := []RunSurvivors{{RunID: "20260830T101500Z-1", Path: path, PIDs: []int{5001, 5011}}}
	if !reflect.DeepEqual(leftovers, want) {
		t.Fatalf("leftovers = %#v, want %#v", leftovers, want)
	}
}

// TestSurvivorsSkipsWorkerWhoseRowCannotBeRead asserts an unreadable
// process-table row does not establish the recorded worker's identity.
// Another row in that group must not be reported while that identity is
// unconfirmed.
func TestSurvivorsSkipsWorkerWhoseRowCannotBeRead(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 5001, pgid: 5001, createTime: 1000, unreadable: true},
		{pid: 5010, pgid: 5001, createTime: 1100},
	}, nil)
	dir := t.TempDir()
	writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true, workerSpec{pid: 5001, createTime: 1000})

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("leftovers = %#v, want none", leftovers)
	}
}

// TestSurvivorsOneUnreadableWorkerDoesNotSkipTheOtherWorkers asserts
// one unreadable process-table row skips only the worker whose row it
// is, not every worker of the same run: a worker's identity is
// unconfirmed and its group is not the run's to claim, but a second
// worker's group is still fully readable and its survivors must still
// be reported. This is the guard the per-worker skip protects: were
// the skip applied to the whole record, the other worker's genuine
// survivor below would never be reported.
func TestSurvivorsOneUnreadableWorkerDoesNotSkipTheOtherWorkers(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		// The first worker's row cannot be read: that worker is
		// skipped, and its group's member must not be reported.
		{pid: 5001, pgid: 5001, createTime: 1000, unreadable: true},
		{pid: 5010, pgid: 5001, createTime: 1100},
		// The second worker is gone, and its group holds a genuine
		// survivor, which must still be reported.
		{pid: 5020, pgid: 5002, createTime: 2100},
	}, nil)
	dir := t.TempDir()
	path := writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true,
		workerSpec{pid: 5001, createTime: 1000},
		workerSpec{pid: 5002, createTime: 2000},
	)

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	want := []RunSurvivors{{RunID: "20260830T101500Z-1", Path: path, PIDs: []int{5020}}}
	if !reflect.DeepEqual(leftovers, want) {
		t.Fatalf("leftovers = %#v, want %#v", leftovers, want)
	}
}

// TestSurvivorsSkipsWorkerWhoseRowCreateTimeIsUnusable asserts an
// entry whose creation time was read but is unusable — here a
// sub-second epoch value — does not establish the recorded worker's
// identity, exactly like an entry that could not be read at all:
// another row in that group must not be reported while the identity
// is unconfirmed. Were the row merely dropped from the indexes, the
// worker would look absent, the identity comparison would pass
// vacuously, and 5010 would be reported on the strength of a row
// that proved nothing about who 5001 is.
func TestSurvivorsSkipsWorkerWhoseRowCreateTimeIsUnusable(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 5001, pgid: 5001, createTime: 0},
		{pid: 5010, pgid: 5001, createTime: 1100},
	}, nil)
	dir := t.TempDir()
	writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true, workerSpec{pid: 5001, createTime: 1000})

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("leftovers = %#v, want none", leftovers)
	}
}

// TestSurvivorsIndexesProcessCreatedDuringTheTableRead asserts the
// "not in the future" instant is taken after the process table has
// been read, never before it: the scripted read takes measurable
// time and returns a row whose creation time is sampled inside the
// read — later than the instant the sweep used to capture first,
// earlier than the one it captures now. Such a process started
// during the read and is legitimate, so it must be indexed and
// reported, never thrown out as impossible — and never allowed to
// mark the pid unconfirmed, which would skip the whole record. The
// record's finish line is set far enough ahead that the new ceiling
// does not also exclude the row: this test is about the "now"
// instant, not the finish instant.
func TestSurvivorsIndexesProcessCreatedDuringTheTableRead(t *testing.T) {
	machine := newScriptedMachine()
	machine.onSnapshot = func() ([]liveProcess, error) {
		// The process-table read takes real time; the row's creation
		// time is sampled at the end of it.
		time.Sleep(100 * time.Millisecond)
		return []liveProcess{{pid: 5010, pgid: 5001, createTime: time.Now().UnixMilli()}}, nil
	}

	dir := t.TempDir()
	path := writeLeftoverRecordAt(t, dir, "20260830T101500Z-1", 4242, "2026-12-31T23:59:59Z", workerSpec{pid: 5001, createTime: 1000})

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	want := []RunSurvivors{{RunID: "20260830T101500Z-1", Path: path, PIDs: []int{5010}}}
	if !reflect.DeepEqual(leftovers, want) {
		t.Fatalf("leftovers = %#v, want %#v", leftovers, want)
	}
}

func TestSurvivorsSweepsWhenWorkerIsAbsent(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 5010, pgid: 5001, createTime: 1100},
	}, nil)
	dir := t.TempDir()
	path := writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true, workerSpec{pid: 5001, createTime: 1000})

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	want := []RunSurvivors{{RunID: "20260830T101500Z-1", Path: path, PIDs: []int{5010}}}
	if !reflect.DeepEqual(leftovers, want) {
		t.Fatalf("leftovers = %#v, want %#v", leftovers, want)
	}
}

// TestSurvivorsReportsSurvivorWhenRecordedPidHeldByUnrelatedProcess
// asserts the balanced reuse behavior: when the recorded worker pid is
// now held by an unrelated process that does not lead the recorded
// group — its pgid differs from its pid — the number's own group is
// not the new holder's, so any live member of that group is the run's
// genuine survivor and is reported under the existing age floor. The
// holder being a non-leader is the fact that says it cannot own the
// recorded group.
func TestSurvivorsReportsSurvivorWhenRecordedPidHeldByUnrelatedProcess(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		// The recorded pid 5001 now belongs to an unrelated process
		// whose own group is 5099 — its pgid is neither its own pid nor
		// the recorded group's number, so it does not lead group 5001
		// — and the worker's old group still has a survivor.
		{pid: 5001, pgid: 5099, createTime: 9999},
		{pid: 5010, pgid: 5001, createTime: 1100},
	}, nil)
	dir := t.TempDir()
	path := writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true, workerSpec{pid: 5001, createTime: 1000})

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	want := []RunSurvivors{{RunID: "20260830T101500Z-1", Path: path, PIDs: []int{5010}}}
	if !reflect.DeepEqual(leftovers, want) {
		t.Fatalf("leftovers = %#v, want %#v", leftovers, want)
	}
}

// TestSurvivorsSkipsReuseWhereHolderLeadsOwnGroup asserts the other
// reuse shape: when the recorded worker pid is now held by an
// unrelated process that leads its own process group — its pgid is
// its own pid, the recorded number — the old group number is now the
// new holder's own group, whose members are the holder's own
// descendants rather than the run's, so nothing is reported even when
// a member sits under that number. This is the skip that keeps a
// fresh unrelated group from reading as the run's leftovers.
func TestSurvivorsSkipsReuseWhereHolderLeadsOwnGroup(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		// The recorded pid 5001 now leads a fresh group of its own,
		// and a member sits under it.
		{pid: 5001, pgid: 5001, createTime: 9999},
		{pid: 5010, pgid: 5001, createTime: 1100},
	}, nil)
	dir := t.TempDir()
	writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true, workerSpec{pid: 5001, createTime: 1000})

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("leftovers = %#v, want none", leftovers)
	}
}

// TestSurvivorsSkipsWorkerWithoutCreateTime asserts a worker line
// without a creation time is never reportable, not even when live
// processes carry its group number: the identity pair is incomplete,
// so the number alone cannot name a group. The scripted group would
// match, which is what makes the skip observable — and the lazy sweep
// means the process table is never consulted at all. This is the guard
// the §5.2 skip protects: the two records already on this machine are
// exactly this class, and a guard with no test has shipped once
// already.
func TestSurvivorsSkipsWorkerWithoutCreateTime(t *testing.T) {
	machine := newScriptedMachine()
	calls := machine.rows([]liveProcess{
		{pid: 5010, pgid: 5001, createTime: 1100},
	}, nil)
	dir := t.TempDir()
	writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true, workerSpec{pid: 5001})

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("leftovers = %#v, want none", leftovers)
	}
	if *calls != 0 {
		t.Fatalf("Snapshot called %d times, want 0", *calls)
	}
}

// TestSurvivorsSkipsRunStillInFlight asserts a run that is still
// going has not left anything behind: no finish line and its own pid
// still alive — decided through the same liveness seam the
// interrupted-run reader uses — means the record is skipped even
// though its worker groups are fully alive in the scripted table.
// This is the guard the settled test protects: were the settled check
// dropped, the live run below would be reported and this test fails.
func TestSurvivorsSkipsRunStillInFlight(t *testing.T) {
	machine := newScriptedMachine()
	calls := machine.rows([]liveProcess{
		{pid: 5001, pgid: 5001, createTime: 1000},
		{pid: 5011, pgid: 5001, createTime: 1500},
	}, nil)
	machine.onExists = func(pid int) (bool, error) { return pid == 4242, nil }
	dir := t.TempDir()
	writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, false, workerSpec{pid: 5001, createTime: 1000})

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("leftovers = %#v, want none", leftovers)
	}
	if *calls != 0 {
		t.Fatalf("Snapshot called %d times, want 0", *calls)
	}
}

// TestSurvivorsFindsOnlyTheSecondWorkersGroup asserts every worker
// line is collected, not only the first and the last: the only
// leftover sits in the middle worker's group, and the run is reported
// once, under its own id, with pids ascending in spite of the
// scripted table order. This is the guard the every-worker-line
// collection protects: a parse that kept only the first and last
// worker lines would never see the middle group and this test fails.
func TestSurvivorsFindsOnlyTheSecondWorkersGroup(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		// The second worker's group, scripted out of order so the
		// report must sort.
		{pid: 5021, pgid: 5002, createTime: 2100},
		{pid: 5020, pgid: 5002, createTime: 2500},
		// The third worker's group member is older than the worker
		// and must be excluded.
		{pid: 5030, pgid: 5003, createTime: 1000},
	}, nil)
	dir := t.TempDir()
	path := writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true,
		workerSpec{pid: 5001, createTime: 1000},
		workerSpec{pid: 5002, createTime: 2000},
		workerSpec{pid: 5003, createTime: 3000},
	)

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	want := []RunSurvivors{{RunID: "20260830T101500Z-1", Path: path, PIDs: []int{5020, 5021}}}
	if !reflect.DeepEqual(leftovers, want) {
		t.Fatalf("leftovers = %#v, want %#v", leftovers, want)
	}
}

// TestSurvivorsSkipsWorkerWithUnusableCreateTime asserts a positive
// value from the Unix epoch's sub-second interval is not used as worker
// identity evidence, even when the group contains a current row.
func TestSurvivorsSkipsWorkerWithUnusableCreateTime(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 5010, pgid: 5001, createTime: time.Now().UnixMilli()},
	}, nil)
	dir := t.TempDir()
	writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true, workerSpec{pid: 5001, createTime: 1})

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("leftovers = %#v, want none", leftovers)
	}
}

// TestSurvivorsSkipsFutureGroupMember asserts a process-table row
// whose creation time is in the future is not reported.
func TestSurvivorsSkipsFutureGroupMember(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 5010, pgid: 5001, createTime: time.Now().Add(time.Hour).UnixMilli()},
	}, nil)
	dir := t.TempDir()
	writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true, workerSpec{pid: 5001, createTime: 1000})

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("leftovers = %#v, want none", leftovers)
	}
}

// TestSurvivorsExcludesGroupMembersOlderThanWorker asserts the age
// floor: a group member whose creation time is older than the
// worker's already existed before the worker started and was not
// started by it, while a member created at exactly the worker's time
// still counts. This is the guard the age filter protects: without
// it, the older member below would be reported and this test fails.
func TestSurvivorsExcludesGroupMembersOlderThanWorker(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 5010, pgid: 5001, createTime: 900},
		{pid: 5011, pgid: 5001, createTime: 1000},
	}, nil)
	dir := t.TempDir()
	path := writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true, workerSpec{pid: 5001, createTime: 1000})

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	want := []RunSurvivors{{RunID: "20260830T101500Z-1", Path: path, PIDs: []int{5011}}}
	if !reflect.DeepEqual(leftovers, want) {
		t.Fatalf("leftovers = %#v, want %#v", leftovers, want)
	}
}

// TestSurvivorsOrdersRunsOldestFirst asserts runs appear in the
// report by run id ascending — oldest first, like the interrupted-run
// reader — because the run id begins with a fixed-width UTC timestamp
// and ReadDir yields names in sorted order.
func TestSurvivorsOrdersRunsOldestFirst(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 6010, pgid: 6001, createTime: 2500},
		{pid: 5010, pgid: 5001, createTime: 1500},
	}, nil)
	dir := t.TempDir()
	olderPath := writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true, workerSpec{pid: 5001, createTime: 1000})
	newerPath := writeLeftoverRecord(t, dir, "20260830T102000Z-2", 4243, true, workerSpec{pid: 6001, createTime: 2000})

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	want := []RunSurvivors{
		{RunID: "20260830T101500Z-1", Path: olderPath, PIDs: []int{5010}},
		{RunID: "20260830T102000Z-2", Path: newerPath, PIDs: []int{6010}},
	}
	if !reflect.DeepEqual(leftovers, want) {
		t.Fatalf("leftovers = %#v, want %#v", leftovers, want)
	}
}

// TestSurvivorsNeverSweepsWithoutSettledCandidates asserts the sweep
// stays untouched when no settled record carries a reportable worker:
// a finished record with no worker lines and a record still in flight
// both drop out before the process table is ever consulted.
func TestSurvivorsNeverSweepsWithoutSettledCandidates(t *testing.T) {
	machine := newScriptedMachine()
	calls := machine.rows(nil, nil)
	machine.onExists = func(pid int) (bool, error) { return pid == 4242, nil }
	dir := t.TempDir()
	writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true)
	writeLeftoverRecord(t, dir, "20260830T102000Z-2", 4242, false)

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("leftovers = %#v, want none", leftovers)
	}
	if *calls != 0 {
		t.Fatalf("Snapshot called %d times, want 0", *calls)
	}
}

// TestSurvivorsSweepFailureIsSilent asserts a process table that
// cannot be read yields no leftovers and no error: only a records
// directory that cannot be read is an error worth returning, and
// doubtful cases resolve toward silence.
func TestSurvivorsSweepFailureIsSilent(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows(nil, errors.New("process table unavailable"))
	dir := t.TempDir()
	writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true, workerSpec{pid: 5001, createTime: 1000})

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors = %v, want no error", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("leftovers = %#v, want none", leftovers)
	}
}

// TestSurvivorsMissingRecordsDirIsSilent asserts a records directory
// that does not exist produces no leftovers and no error: there are
// no records, hence no runs and nothing to report.
func TestSurvivorsMissingRecordsDirIsSilent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	leftovers, err := NewReader(dir).Survivors()
	if err != nil || leftovers != nil {
		t.Fatalf("Survivors(missing dir) = (%#v, %v), want (nil, nil)", leftovers, err)
	}
}

// TestSurvivorsIgnoresNonRecordFilesAndWritesNothing asserts only
// *.jsonl files at the top level are records — reported.json, plain
// files, and records inside subdirectories are all ignored — and that
// the records directory is byte-identical afterwards: this reader
// answers the question fresh and never writes a marker of its own.
func TestSurvivorsIgnoresNonRecordFilesAndWritesNothing(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 5010, pgid: 5001, createTime: 1500},
		{pid: 6010, pgid: 6001, createTime: 2500},
	}, nil)
	dir := t.TempDir()
	path := writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true, workerSpec{pid: 5001, createTime: 1000})
	// The marker file another reader owns, a non-record file, and a
	// record hidden in a subdirectory: none of them is a record.
	markerPath := filepath.Join(dir, markerFileName)
	if err := os.WriteFile(markerPath, []byte("{\"schemaVersion\":1,\"watermark\":\"20260830T101500Z-1\"}\n"), 0o600); err != nil {
		t.Fatalf("write marker: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("not a record\n"), 0o600); err != nil {
		t.Fatalf("write notes: %v", err)
	}
	sub := filepath.Join(dir, "sub")
	if err := os.Mkdir(sub, 0o700); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	writeLeftoverRecord(t, sub, "20260830T103000Z-3", 4245, true, workerSpec{pid: 6001, createTime: 2000})
	before := snapshotDir(t, dir)

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	want := []RunSurvivors{{RunID: "20260830T101500Z-1", Path: path, PIDs: []int{5010}}}
	if !reflect.DeepEqual(leftovers, want) {
		t.Fatalf("leftovers = %#v, want %#v", leftovers, want)
	}
	after := snapshotDir(t, dir)
	if !maps.EqualFunc(before, after, bytes.Equal) {
		t.Fatalf("records directory changed: before %#v, after %#v", before, after)
	}
}

// The record the four finish-ceiling guards below share: its finish
// line reads 2026-08-30T10:15:30Z, which is 1788084930000ms, so the
// recorded second runs to 1788084930999ms. The worker is older than
// every scripted member, so only the ceiling — never the floor —
// decides each case, and the worker's own pid is absent from the
// scripted table, the shape issue #305 measured: no live holder is
// left to reveal a reused number.

// TestSurvivorsSkipsMemberCreatedAfterTheRecordedFinish asserts the
// ceiling itself: a settled run whose worker is gone, with a live row
// in the worker's group created after the run's recorded finish, did
// not start that row — an unrelated process was given the recorded
// worker's number, led a group under it, and outlived nothing of the
// run — so nothing is reported. This is the guard the ceiling
// protects: delete the upper comparison in survivors.go and the
// six-day-late row below is reported again, reproducing issue #305.
func TestSurvivorsSkipsMemberCreatedAfterTheRecordedFinish(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 5010, pgid: 5001, createTime: 1788084931000},
	}, nil)
	dir := t.TempDir()
	writeLeftoverRecordAt(t, dir, "20260830T101500Z-1", 4242, "2026-08-30T10:15:30Z", workerSpec{pid: 5001, createTime: 1000})

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("leftovers = %#v, want none", leftovers)
	}
}

// TestSurvivorsReportsMemberCreatedBeforeTheRecordedFinish asserts the
// ceiling is not applied backwards: a live row in the worker's group
// created before the run's recorded finish was started by the run and
// must still be reported. This is the guard against an inverted
// comparison, which would reject exactly the survivors the reader
// exists to find.
func TestSurvivorsReportsMemberCreatedBeforeTheRecordedFinish(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 5010, pgid: 5001, createTime: 1788084929500},
	}, nil)
	dir := t.TempDir()
	path := writeLeftoverRecordAt(t, dir, "20260830T101500Z-1", 4242, "2026-08-30T10:15:30Z", workerSpec{pid: 5001, createTime: 1000})

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	want := []RunSurvivors{{RunID: "20260830T101500Z-1", Path: path, PIDs: []int{5010}}}
	if !reflect.DeepEqual(leftovers, want) {
		t.Fatalf("leftovers = %#v, want %#v", leftovers, want)
	}
}

// TestSurvivorsReportsMemberInsideTheRecordedFinishSecond asserts the
// finish line's one-second resolution is handled: finishedAt is
// written to whole seconds, so a run that truly ended at
// 10:15:30.900 records 10:15:30, and a genuine survivor created at
// 10:15:30.500 — before the run ended, after the truncated instant —
// must still be reported. The ceiling therefore takes the whole
// recorded second, to its last millisecond. This is the guard the
// whole-second allowance protects: take the ceiling literally and
// this member is dropped.
func TestSurvivorsReportsMemberInsideTheRecordedFinishSecond(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 5010, pgid: 5001, createTime: 1788084930500},
	}, nil)
	dir := t.TempDir()
	path := writeLeftoverRecordAt(t, dir, "20260830T101500Z-1", 4242, "2026-08-30T10:15:30Z", workerSpec{pid: 5001, createTime: 1000})

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	want := []RunSurvivors{{RunID: "20260830T101500Z-1", Path: path, PIDs: []int{5010}}}
	if !reflect.DeepEqual(leftovers, want) {
		t.Fatalf("leftovers = %#v, want %#v", leftovers, want)
	}
}

// TestSurvivorsReportsMemberNewerThanWorkerWithoutFinishLine asserts a
// record settled because its writer is gone — no finish line at all —
// offers no instant and keeps exactly today's behaviour: the member,
// newer than the worker and far later than any plausible run, is
// still reported. The reader deliberately does not invent a ceiling
// from the file's modification time. This is the guard constraint 2
// protects: route an absent finish line through any ceiling and this
// member is dropped.
func TestSurvivorsReportsMemberNewerThanWorkerWithoutFinishLine(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 5010, pgid: 5001, createTime: 1788084931000},
	}, nil)
	machine.onExists = func(pid int) (bool, error) { return false, nil }
	dir := t.TempDir()
	path := writeLeftoverRecordAt(t, dir, "20260830T101500Z-1", 4242, "", workerSpec{pid: 5001, createTime: 1000})

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	want := []RunSurvivors{{RunID: "20260830T101500Z-1", Path: path, PIDs: []int{5010}}}
	if !reflect.DeepEqual(leftovers, want) {
		t.Fatalf("leftovers = %#v, want %#v", leftovers, want)
	}
}

// TestSurvivorsReportsMemberWhenFinishedAtIsUnparseable asserts the
// other half of constraint 2: a record that does carry a finish line
// but whose finishedAt cannot be parsed is in the same class as one
// with no finish line at all — no ceiling, floor only — never a
// guessed instant. The member here is newer than the worker and
// later than any instant the damaged field could have named, and it
// is still reported. Every uncertainty about the ceiling resolves
// toward silence about the ceiling, never toward dropping a member.
func TestSurvivorsReportsMemberWhenFinishedAtIsUnparseable(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 5010, pgid: 5001, createTime: 1788084931000},
	}, nil)
	dir := t.TempDir()
	// A finish line whose finishedAt is present but not RFC3339.
	path := writeLeftoverRecordAt(t, dir, "20260830T101500Z-1", 4242, "30 Aug 2026 10:15:30", workerSpec{pid: 5001, createTime: 1000})

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	want := []RunSurvivors{{RunID: "20260830T101500Z-1", Path: path, PIDs: []int{5010}}}
	if !reflect.DeepEqual(leftovers, want) {
		t.Fatalf("leftovers = %#v, want %#v", leftovers, want)
	}
}

// TestSurvivorsReportsLiveRecordedDescendant asserts the descendant
// rule: a descendant line names one process directly by the pid and
// creation-time pair recorded while the run was alive, and a live
// process carrying that exact pair is reported on the identity alone.
// The process sits in its own group, outside the worker's, so the
// worker/group sweep would never see it — this is the guard the whole
// issue hangs on.
func TestSurvivorsReportsLiveRecordedDescendant(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 200, pgid: 200, createTime: 1500},
	}, nil)
	dir := t.TempDir()
	path := writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true,
		workerSpec{pid: 100, createTime: 1000},
		workerSpec{pid: 200, createTime: 1500, descendant: true},
	)

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	want := []RunSurvivors{{RunID: "20260830T101500Z-1", Path: path, PIDs: []int{200}}}
	if !reflect.DeepEqual(leftovers, want) {
		t.Fatalf("leftovers = %#v, want %#v", leftovers, want)
	}
}

// TestSurvivorsSkipsDescendantWithOtherCreateTime asserts the pair is
// an exact identity: a live process holding the recorded pid but a
// different creation time is a reused number, not the recorded
// descendant, and is not reported.
func TestSurvivorsSkipsDescendantWithOtherCreateTime(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 200, pgid: 200, createTime: 1501},
	}, nil)
	dir := t.TempDir()
	writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true,
		workerSpec{pid: 100, createTime: 1000},
		workerSpec{pid: 200, createTime: 1500, descendant: true},
	)

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("leftovers = %#v, want none", leftovers)
	}
}

// TestSurvivorsSkipsUnreadableDescendant asserts a process-table row
// that cannot be read confirms no identity, so the recorded descendant
// is not reported: the reader resolves toward silence, never toward a
// pid whose identity it could not confirm.
func TestSurvivorsSkipsUnreadableDescendant(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 200, pgid: 200, createTime: 1500, unreadable: true},
	}, nil)
	dir := t.TempDir()
	writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true,
		workerSpec{pid: 100, createTime: 1000},
		workerSpec{pid: 200, createTime: 1500, descendant: true},
	)

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("leftovers = %#v, want none", leftovers)
	}
}

// TestSurvivorsSkipsAbsentDescendant asserts a recorded descendant
// whose pid is absent from the process table has exited and is not
// reported.
func TestSurvivorsSkipsAbsentDescendant(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows(nil, nil)
	dir := t.TempDir()
	writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true,
		workerSpec{pid: 100, createTime: 1000},
		workerSpec{pid: 200, createTime: 1500, descendant: true},
	)

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("leftovers = %#v, want none", leftovers)
	}
}

// TestSurvivorsReportsDescendantWhenWorkerHasNoCreateTime asserts the
// descendant rule does not depend on any worker line being reportable:
// the worker line without a creation time drops out, but the candidate
// survives on its descendant line alone and the live descendant is
// still reported.
func TestSurvivorsReportsDescendantWhenWorkerHasNoCreateTime(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 200, pgid: 200, createTime: 1500},
	}, nil)
	dir := t.TempDir()
	path := writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true,
		workerSpec{pid: 100},
		workerSpec{pid: 200, createTime: 1500, descendant: true},
	)

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	want := []RunSurvivors{{RunID: "20260830T101500Z-1", Path: path, PIDs: []int{200}}}
	if !reflect.DeepEqual(leftovers, want) {
		t.Fatalf("leftovers = %#v, want %#v", leftovers, want)
	}
}

// TestSurvivorsListsDescendantInWorkerGroupOnce asserts the same live
// process is reported once even when the worker's group sweep already
// found it and the descendant line names it too: the shared seen map
// deduplicates across the two rules.
func TestSurvivorsListsDescendantInWorkerGroupOnce(t *testing.T) {
	machine := newScriptedMachine()
	machine.rows([]liveProcess{
		{pid: 100, pgid: 100, createTime: 1000},
		{pid: 200, pgid: 100, createTime: 1500},
	}, nil)
	dir := t.TempDir()
	path := writeLeftoverRecord(t, dir, "20260830T101500Z-1", 4242, true,
		workerSpec{pid: 100, createTime: 1000},
		workerSpec{pid: 200, createTime: 1500, descendant: true},
	)

	leftovers, err := machine.reader(dir).Survivors()
	if err != nil {
		t.Fatalf("Survivors: %v", err)
	}
	want := []RunSurvivors{{RunID: "20260830T101500Z-1", Path: path, PIDs: []int{100, 200}}}
	if !reflect.DeepEqual(leftovers, want) {
		t.Fatalf("leftovers = %#v, want %#v", leftovers, want)
	}
}
