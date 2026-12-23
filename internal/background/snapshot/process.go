package snapshot

import (
	"fmt"

	"github.com/shirou/gopsutil/v4/process"
)

// ProcessIdentity names a process across pid reuse.
type ProcessIdentity struct {
	PID        int   `json:"pid"`
	CreateTime int64 `json:"createTime"` // milliseconds, as the process table reports it
}

// IdentifyProcess reads the identity of a live process. It fails rather than
// invent a creation time the process table did not answer.
func IdentifyProcess(pid int) (ProcessIdentity, error) {
	if pid <= 0 {
		return ProcessIdentity{}, fmt.Errorf("invalid pid %d", pid)
	}
	p, err := process.NewProcess(int32(pid))
	if err != nil {
		return ProcessIdentity{}, fmt.Errorf("observe process %d: %w", pid, err)
	}
	created, err := p.CreateTime()
	if err != nil {
		return ProcessIdentity{}, fmt.Errorf("observe process %d creation time: %w", pid, err)
	}
	if created <= 0 {
		return ProcessIdentity{}, fmt.Errorf("observe process %d: creation time %d is not positive", pid, created)
	}
	return ProcessIdentity{PID: pid, CreateTime: created}, nil
}
