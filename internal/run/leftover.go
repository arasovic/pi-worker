package run

import (
	"bytes"
	"encoding/binary"
	"path/filepath"
	"sort"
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
	want := runMarkerEnv + "=" + runID
	for _, entry := range env {
		if entry == want {
			return true
		}
	}
	return false
}

// procargsEnvironment returns the environment from a kern.procargs2 buffer. The
// layout, measured on macOS, is a 4-byte little-endian argc, the exec path with
// its NUL, NUL padding to 8 bytes counted from offset 4, argc arguments, then the
// environment up to the first empty string. An argument may be empty. Any other
// layout returns nil, so it cannot produce a false match.
func procargsEnvironment(buf []byte) []string {
	if len(buf) < 4 {
		return nil
	}
	argc := int64(binary.LittleEndian.Uint32(buf[:4]))
	pathEnd := bytes.IndexByte(buf[4:], 0)
	if pathEnd < 0 {
		return nil
	}
	pathEnd += 4
	argvStart := 4 + roundup(pathEnd-4+1, 8)
	if argvStart > len(buf) {
		return nil
	}
	for _, b := range buf[pathEnd:argvStart] {
		if b != 0 {
			return nil
		}
	}
	chunks := bytes.Split(buf[argvStart:], []byte{0})
	if argc < 0 || argc > int64(len(chunks)) {
		return nil
	}
	i := int(argc)
	var env []string
	for ; i < len(chunks) && len(chunks[i]) > 0; i++ {
		env = append(env, string(chunks[i]))
	}
	return env
}

func roundup(n, multiple int) int {
	return (n + multiple - 1) / multiple * multiple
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
	sort.Slice(found, func(i, j int) bool { return found[i].PID < found[j].PID })
	return found
}
