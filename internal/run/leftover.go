package run

import (
	"path/filepath"
	"slices"
	"time"

	"github.com/shirou/gopsutil/v4/process"
)

// runMarkerEnv is set in pi-worker's own environment before any worker starts.
// A process that still carries it after the run belongs to the run.
const runMarkerEnv = "PI_WORKER_RUN"

// LeftoverProcess is such a process. It is reported and never ended. Name is the
// program file's base name, never its arguments.
type LeftoverProcess struct {
	PID  int    `json:"pid"`
	Name string `json:"name,omitempty"`
}

// leftoverName prefers the program file. On Linux the process name is the main
// thread's, which a program can change (node reports "MainThread").
func leftoverName(exe string, exeErr error, name string, nameErr error) string {
	if exeErr == nil && exe != "" {
		return filepath.Base(exe)
	}
	if nameErr == nil {
		return name
	}
	return ""
}

// hasRunMarker matches the whole entry, so a longer run id does not count.
func hasRunMarker(env []string, runID string) bool {
	return slices.Contains(env, runMarkerEnv+"="+runID)
}

// createdFloor is the earliest creation time, in Unix milliseconds, of a process
// started at or after since. Linux counts boot time in whole seconds and can
// report a second early, hence the margin.
func createdFloor(since time.Time) int64 {
	return since.Truncate(time.Second).Add(-2 * time.Second).UnixMilli()
}

// findRunProcesses returns, by pid, the live processes created since that carry
// the marker of runID. Older ones are skipped unread. It returns nil when the
// listing fails, because a lookup must never fail a run.
func findRunProcesses(runID string, since time.Time, environ func(pid int32) ([]string, error)) []LeftoverProcess {
	procs, err := process.Processes()
	if err != nil {
		return nil
	}
	cutoff := createdFloor(since)
	var found []LeftoverProcess
	for _, p := range procs {
		created, err := p.CreateTime()
		if err != nil || created < cutoff {
			continue
		}
		env, err := environ(p.Pid)
		if err != nil {
			continue
		}
		if !hasRunMarker(env, runID) {
			continue
		}
		exe, exeErr := p.Exe()
		name, nameErr := p.Name()
		found = append(found, LeftoverProcess{PID: int(p.Pid), Name: leftoverName(exe, exeErr, name, nameErr)})
	}
	slices.SortFunc(found, func(a, b LeftoverProcess) int { return a.PID - b.PID })
	return found
}
