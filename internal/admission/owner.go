package admission

import (
	"fmt"
	"os"

	"github.com/shirou/gopsutil/v4/process"
)

// OwnerIdentity names one process by its pid and its creation time, as the
// process table reports them. A pid alone can be reused. The zero value names no
// process.
type OwnerIdentity struct {
	PID        int
	CreateTime int64
}

// ownerState is what the process table says about a stored owner.
type ownerState int

const (
	ownerSame      ownerState = iota // still running
	ownerStale                       // gone, or the pid has a new holder
	ownerUncertain                   // cannot be checked
)

// processes is what the gate asks the operating system about owners.
type processes struct {
	self       func() int
	exists     func(pid int) (bool, error)
	createTime func(pid int) (int64, error)
}

func systemProcesses() processes {
	return processes{
		self: os.Getpid,
		exists: func(pid int) (bool, error) {
			return process.PidExists(int32(pid))
		},
		createTime: func(pid int) (int64, error) {
			p, err := process.NewProcess(int32(pid))
			if err != nil {
				return 0, err
			}
			return p.CreateTime()
		},
	}
}

// current returns the identity of this process. A lookup that leaves the
// identity incomplete is an error, so that no other process can match it.
func (p processes) current() (OwnerIdentity, error) {
	pid := p.self()
	if pid <= 0 {
		return OwnerIdentity{}, fmt.Errorf("current owner: invalid pid %d", pid)
	}
	createTime, err := p.createTime(pid)
	if err != nil {
		return OwnerIdentity{}, fmt.Errorf("current owner: lookup pid %d: %w", pid, err)
	}
	if createTime <= 0 {
		return OwnerIdentity{}, fmt.Errorf("current owner: invalid createTime %d for pid %d", createTime, pid)
	}
	return OwnerIdentity{PID: pid, CreateTime: createTime}, nil
}

// status classifies a stored owner. Any doubt is ownerUncertain, so that a live
// owner never loses its ticket.
func (p processes) status(stored OwnerIdentity) ownerState {
	if stored.PID <= 0 || stored.CreateTime <= 0 {
		return ownerUncertain
	}
	exists, err := p.exists(stored.PID)
	if err != nil {
		return ownerUncertain
	}
	if !exists {
		return ownerStale
	}
	createTime, err := p.createTime(stored.PID)
	if err != nil || createTime <= 0 {
		return ownerUncertain
	}
	if createTime != stored.CreateTime {
		return ownerStale
	}
	return ownerSame
}
