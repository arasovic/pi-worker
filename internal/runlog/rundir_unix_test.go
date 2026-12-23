//go:build darwin || linux

package runlog

import (
	"reflect"
	"slices"
	"testing"
)

// ownerLock leaves runDir with a lock that is held until the test ends, or with
// a lock file nobody holds, as a dead owner does.
func ownerLock(t *testing.T, runDir string, held bool) {
	t.Helper()
	f, err := AcquireOwnerLock(runDir)
	if err != nil {
		t.Fatal(err)
	}
	if !held {
		f.Close()
		return
	}
	t.Cleanup(func() { f.Close() })
}

// The lock of a run directory outranks the pid lookup, in both directions.
func TestOwnerLockDecidesForARunDirectory(t *testing.T) {
	for _, held := range []bool{true, false} {
		machine := scanMachine()
		machine.rows([]liveProcess{{pid: 5010, pgid: 5001, createTime: 1500}}, nil)
		// The lookup says the opposite of the lock.
		machine.onExists = func(int) (bool, error) { return !held, nil }
		dir := t.TempDir()
		run := writeRunDir(t, dir, idA, map[string]string{
			SnapshotFileName: snapshotOf(deadPID, false),
			RecordFileName:   startOf(deadPID, 0) + "\n" + workerOf(5001, 1000) + "\n",
		})
		ownerLock(t, run, held)

		var interrupted []string
		var survivors []RunSurvivors
		if !held {
			interrupted = []string{run}
			survivors = []RunSurvivors{{RunID: idA, Path: run, PIDs: []int{5010}}}
		}
		if got, err := machine.reader(dir).Survivors(); err != nil || !reflect.DeepEqual(got, survivors) {
			t.Errorf("held %v: Survivors = %v, %v, want %v", held, got, err, survivors)
		}
		if got, err := machine.reader(dir).Interrupted(); err != nil || !slices.Equal(got, interrupted) {
			t.Errorf("held %v: Interrupted = %v, %v, want %v", held, got, err, interrupted)
		}
	}
}
