package admission

import (
	"fmt"
	"os"

	"github.com/shirou/gopsutil/v4/process"
)

// OwnerIdentity names one process by its pid and its creation time, as the
// process table reports them. A pid alone can be reused.
type OwnerIdentity struct {
	PID        int
	CreateTime int64
}

// processes is what the gate asks the operating system about this process.
type processes struct {
	self       func() int
	createTime func(pid int) (int64, error)
}

func systemProcesses() processes {
	return processes{
		self: os.Getpid,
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
