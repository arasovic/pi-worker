package runlog

import (
	"math"
	"path/filepath"
	"time"
)

// OwnerAlive reports whether the process that owns the run in runDir is still
// there. The owner lock decides when the directory has one. A run from before
// the lock existed is decided by pid and createTime. Doubt counts as alive.
func OwnerAlive(runDir string, pid int, createTime int64) bool {
	return NewReader(filepath.Dir(runDir)).ownerAlive(runDir, pid, createTime)
}

func (r Reader) ownerAlive(runDir string, pid int, createTime int64) bool {
	switch ProbeOwnerLock(runDir) {
	case LockFree:
		return false
	case LockAbsent:
		return r.processAlive(pid, createTime)
	default:
		return true
	}
}

// processAlive reports whether pid is still held by the process that was created
// at createTime. A reader must never call a live run dead, so every doubt
// answers true: a failed lookup, and a creation time that no process can have on
// either side. Without a usable createTime the pid alone decides.
func (r Reader) processAlive(pid int, createTime int64) bool {
	// Converting such a pid to the int32 of the lookup would name another
	// process. Only a damaged record holds one.
	if pid <= 0 || pid > math.MaxInt32 {
		return true
	}
	exists, err := r.procs.Exists(pid)
	if err != nil {
		return true
	}
	if !exists {
		return false
	}
	now := r.now().UnixMilli()
	if !usableCreateTime(createTime, now) {
		return true
	}
	current, err := r.procs.CreateTime(pid)
	if err != nil || !usableCreateTime(current, now) {
		return true
	}
	return current == createTime
}

// usableCreateTime reports whether a process can have been created at
// createTime: after the first second of the epoch and not after now, both in
// milliseconds.
func usableCreateTime(createTime, now int64) bool {
	return time.UnixMilli(createTime).Unix() > 0 && createTime <= now
}
