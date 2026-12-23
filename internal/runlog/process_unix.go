//go:build darwin || linux

package runlog

import (
	"syscall"

	"github.com/shirou/gopsutil/v4/process"
)

func processGroup(pid int) (int, error) {
	return syscall.Getpgid(pid)
}

// Snapshot reads every process once. A row whose creation time or group cannot
// be read, or whose pid changed hands between the reads, is kept as unreadable,
// so one such row does not fail the snapshot.
func (s systemProcesses) Snapshot() ([]liveProcess, error) {
	processes, err := process.Processes()
	if err != nil {
		return nil, err
	}
	table := make([]liveProcess, 0, len(processes))
	for _, p := range processes {
		table = append(table, s.row(p))
	}
	return table, nil
}

func (s systemProcesses) row(p *process.Process) liveProcess {
	pid := int(p.Pid)
	unreadable := liveProcess{pid: pid, unreadable: true}
	created, err := p.CreateTime()
	if err != nil {
		return unreadable
	}
	pgid, err := s.groupOf(pid)
	if err != nil {
		return unreadable
	}
	// The same creation time after the group read proves that both facts belong
	// to one process.
	if confirmed, err := s.createTime(pid); err != nil || confirmed != created {
		return unreadable
	}
	return liveProcess{pid: pid, pgid: pgid, createTime: created}
}
