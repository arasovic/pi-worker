//go:build darwin || linux

package runlog

import (
	"errors"
	"os"
	"testing"
)

// A row counts only when its creation time and its group are those of one
// process.
func TestSnapshotKeepsADoubtfulRowAsUnreadable(t *testing.T) {
	pid := os.Getpid()
	for name, script := range map[string]func(t *testing.T, machine *systemProcesses){
		"the group cannot be read": func(t *testing.T, machine *systemProcesses) {
			machine.groupOf = func(got int) (int, error) {
				if got == pid {
					return 0, errors.New("no group")
				}
				return processGroup(got)
			}
		},
		"the pid changed hands after the group was read": func(t *testing.T, machine *systemProcesses) {
			groupRead := false
			machine.groupOf = func(got int) (int, error) {
				groupRead = groupRead || got == pid
				return processGroup(got)
			}
			machine.createTime = func(got int) (int64, error) {
				if got != pid {
					return processCreateTime(got)
				}
				if !groupRead {
					t.Error("the creation time was confirmed before the group was read")
				}
				return 2000, nil
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			machine := newSystemProcesses()
			script(t, &machine)
			rows, err := machine.Snapshot()
			if err != nil {
				t.Fatalf("Snapshot: %v", err)
			}
			for _, row := range rows {
				if row.pid == pid {
					if !row.unreadable {
						t.Fatalf("row = %+v, want it unreadable", row)
					}
					return
				}
			}
			t.Fatalf("Snapshot lost the row of pid %d", pid)
		})
	}
}
