package runlog

import (
	"github.com/shirou/gopsutil/v4/process"

	"github.com/arasovic/pi-worker/internal/pi"
)

// processTable is what this package asks the operating system about processes.
type processTable interface {
	// Exists reports whether a process holds pid.
	Exists(pid int) (bool, error)
	// CreateTime returns the creation time of the holder of pid in milliseconds
	// since the Unix epoch.
	CreateTime(pid int) (int64, error)
	// Snapshot lists every process.
	Snapshot() ([]liveProcess, error)
	// Ended reports whether pid is listed only because nobody has collected it.
	Ended(pid int) bool
	// Descendants returns the live descendants of each root.
	Descendants(roots []pi.ProcessIdentity) [][]pi.ProcessIdentity
}

// liveProcess is one row of a snapshot. An unreadable row carries only its pid.
type liveProcess struct {
	pid        int
	pgid       int
	createTime int64
	unreadable bool
}

// systemProcesses is the process table of this machine.
type systemProcesses struct {
	// groupOf and createTime are replaced by a test that lets a pid change hands
	// between the two reads of one snapshot row.
	groupOf    func(pid int) (int, error)
	createTime func(pid int) (int64, error)
}

func newSystemProcesses() systemProcesses {
	return systemProcesses{groupOf: processGroup, createTime: processCreateTime}
}

func processCreateTime(pid int) (int64, error) {
	p, err := process.NewProcess(int32(pid))
	if err != nil {
		return 0, err
	}
	return p.CreateTime()
}

func (s systemProcesses) Exists(pid int) (bool, error) {
	return process.PidExists(int32(pid))
}

func (s systemProcesses) CreateTime(pid int) (int64, error) {
	return s.createTime(pid)
}

func (s systemProcesses) Ended(pid int) bool {
	return pi.IsZombie(pid)
}

func (s systemProcesses) Descendants(roots []pi.ProcessIdentity) [][]pi.ProcessIdentity {
	return pi.LiveDescendants(roots)
}
