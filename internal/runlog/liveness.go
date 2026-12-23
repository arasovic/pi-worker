package runlog

import (
	"github.com/shirou/gopsutil/v4/process"
	"math"
	"time"
)

// recordProcessAlive answers the one liveness question the three
// readers ask of a record's start-line process: is that process still
// the process that wrote the record? The answer is decided by the
// pid and, when the record carries a usable one, the creation time
// paired with it — the pair is the identity, and an unrelated process
// holding a reused number carries a different creation time. Every
// doubtful case resolves toward alive, the same fail-safe direction
// as every reader here: silence, never a wrong accusation of a dead
// run.
//
// The decision, row for row:
//
//   - pidAlive errors: alive.
//   - pidAlive reports not alive: dead.
//   - the pid does not fit the range the lookup takes — not
//     positive, or beyond its int32 range: alive, the fail-safe
//     answer exactly like an errored lookup, and never truncated
//     into the lookup's range, where it would name a different
//     process. The writer only ever records its own pid, which
//     always fits, so this row guards a record that was corrupted
//     or edited by hand, not one the product wrote.
//   - pidAlive reports alive, the record carries no usable
//     creation time — absent, zero, negative, inside the first
//     second of the epoch, or later than now, instants no real
//     process was created at: alive — the number alone decides, so
//     a record written before the field existed behaves exactly as
//     it always did, and an impossible number is treated exactly
//     like an absent one.
//   - pidAlive reports alive, the record carries a usable
//     creation time, and the creation-time lookup errors: alive.
//   - pidAlive reports alive, the record carries a usable
//     creation time, and the lookup reports a value no real
//     process can have — non-positive, inside the first second of
//     the epoch, or later than now: alive — a lookup that
//     succeeded but reports an impossible value proves nothing, so
//     it resolves toward alive rather than toward a mismatch.
//   - pidAlive reports alive, the record carries a usable
//     creation time, and the lookup reports a different usable
//     one: dead — the number was reused by an unrelated process.
//   - pidAlive reports alive, the record carries a usable
//     creation time, and the lookup reports the same one: alive.
func recordProcessAlive(pid int, createTime int64) bool {
	if pid <= 0 || pid > math.MaxInt32 {
		// A pid outside the range the liveness lookup takes — or not
		// positive at all — is not a pid this reader can answer for:
		// truncating it into int32 would name a different process.
		// The fail-safe answer is alive, exactly like an errored
		// lookup. The writer only ever records its own pid, which
		// always fits this range, so this guard is for a record that
		// was corrupted or edited by hand, not one the product
		// wrote.
		return true
	}
	alive, err := pidAlive(int32(pid))
	if err != nil {
		return true
	}
	if !alive {
		return false
	}
	// Both sides of the comparison are screened by the same rule the
	// leftover sweep applies to its recorded workers and its
	// process-table rows: usableCreateTime, the "no real process was
	// created at this instant" test. A value that fails it — absent,
	// zero, negative, inside the first second of the epoch, or later
	// than now — is no evidence, so it resolves toward alive.
	now := time.Now().UnixMilli()
	if !usableCreateTime(createTime, now) {
		// An unusable recorded creation time is no claim at all: no
		// real process can have been created at it, so the pid alone
		// decides — a live number reads as a live process.
		return true
	}
	seen, err := pidCreateTime(pid)
	if err != nil || !usableCreateTime(seen, now) {
		// A lookup that errors — or succeeds with a value no real
		// process can have — proves nothing: alive.
		return true
	}
	return seen == createTime
}

// usableCreateTime is the one rule that decides whether a creation
// time is evidence at all, applied to recorded workers, process-table
// rows, and both sides of recordProcessAlive's comparison: the
// Unix-second component must be positive — no real process was
// created inside the first second of the epoch, and a sub-second
// value such as 1 must not be estimated into a machine uptime — and
// the value must be no later than the instant the caller measured.
// Either side failing it leaves that comparison unreported,
// resolving toward alive.
func usableCreateTime(createTime, now int64) bool {
	return time.UnixMilli(createTime).Unix() > 0 && createTime <= now
}

// OwnerAlive reports whether the process owning the run in runDir is
// still there. When the run directory has an owner lock file, the lock
// alone decides: held or unknown is alive, free is dead. Without one —
// a run written before the lock existed — the recorded pid and
// creation time decide, by the same rule the record readers use.
func OwnerAlive(runDir string, pid int, createTime int64) bool {
	switch ProbeOwnerLock(runDir) {
	case LockFree:
		return false
	case LockAbsent:
		return recordProcessAlive(pid, createTime)
	default:
		return true
	}
}

// pidAlive is the private dependency-injection seam for process
// liveness. Tests replace it with a scripted answer so the records they
// write can carry pids the test itself chose; the production value
// consults the real process table. Liveness is measured, never assumed.
var pidAlive = process.PidExists
