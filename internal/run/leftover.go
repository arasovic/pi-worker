package run

import (
	"os"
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

// findRunProcesses returns, by pid, the live processes that carry the marker of
// runID. This process gives them the marker, so an older one is skipped unread.
// It returns nil when the listing fails, because a lookup must never fail a run.
func findRunProcesses(runID string, environ func(pid int32) ([]string, error)) []LeftoverProcess {
	procs, err := process.Processes()
	if err != nil {
		return nil
	}
	own, err := (&process.Process{Pid: int32(os.Getpid())}).CreateTime()
	if err != nil {
		return nil
	}
	// In a container two readings of a creation time can be one second apart.
	oldest := own - time.Second.Milliseconds()
	var found []LeftoverProcess
	for _, p := range procs {
		created, err := p.CreateTime()
		if err != nil || created < oldest {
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
