//go:build darwin || linux

package runlog

import (
	"os"
	"testing"
)

// The pid of this process changes hands between the group read and the second
// creation time read, so the row must stay unreadable.
func TestSnapshotRejectsPIDReusedBetweenGroupAndCreateTimeReads(t *testing.T) {
	pid := os.Getpid()
	machine := newSystemProcesses()
	groupRead := false
	machine.groupOf = func(got int) (int, error) {
		if got == pid {
			groupRead = true
		}
		return processGroup(got)
	}
	machine.createTime = func(got int) (int64, error) {
		if got == pid {
			if !groupRead {
				t.Errorf("creation-time confirmation ran before process-group read")
			}
			return 2000, nil
		}
		return processCreateTime(got)
	}

	rows, err := machine.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	found := false
	for _, row := range rows {
		if row.pid != pid {
			continue
		}
		found = true
		if !row.unreadable {
			t.Fatalf("Snapshot kept mixed identity row: %#v", row)
		}
	}
	if !found {
		t.Fatalf("Snapshot did not retain an unreadable row for pid %d", pid)
	}
}
