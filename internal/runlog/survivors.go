package runlog

import (
	"errors"
	"io/fs"
	"slices"
	"time"

	"github.com/arasovic/pi-worker/internal/pi"
)

// RunSurvivors names the processes still running from one run that is over.
type RunSurvivors struct {
	RunID string `json:"runId"`
	Path  string `json:"path"` // the run directory, or the flat record
	PIDs  []int  `json:"pids"` // ascending, without repeats
}

// Survivors returns one entry for each run that is over and left live processes
// behind, oldest first. It asks again on every call, because a process left
// running is a condition and not an event. Every doubt reports nothing, and only
// an unreadable records directory is an error.
//
// A pid can be wrong in a rare case (see groupMembers), so a caller may warn
// about these processes but must never signal them.
func (r Reader) Survivors() ([]RunSurvivors, error) {
	entries, err := r.entries()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ended []endedRun
	for _, e := range entries {
		if run, ok := r.endedRun(e); ok {
			ended = append(ended, run)
		}
	}
	// The process table is read only when there is something to look for.
	if len(ended) == 0 {
		return nil, nil
	}
	table, err := r.indexProcesses()
	if err != nil {
		return nil, nil
	}
	var found []RunSurvivors
	for _, run := range ended {
		// Nothing can be done about a process that has ended and stays listed.
		if pids := slices.DeleteFunc(table.survivors(run), r.procs.Ended); len(pids) > 0 {
			found = append(found, RunSurvivors{RunID: run.id, Path: run.path, PIDs: pids})
		}
	}
	return found, nil
}

// endedRun is a run that is over and recorded processes that can be identified.
type endedRun struct {
	entry
	workers     []pi.ProcessIdentity
	descendants []pi.ProcessIdentity
	// ceiling is the latest creation time a group member of this run can have.
	// It is zero, which means no limit, when the record has no finish time. The
	// modification time of the file is not used in its place.
	ceiling int64
}

func (r Reader) endedRun(e entry) (endedRun, bool) {
	rec, err := r.readRecord(e.recordPath())
	if err != nil || r.state(e, rec.finished, rec.pid, rec.createTime) == runRunning {
		return endedRun{}, false
	}
	run := endedRun{
		entry:       e,
		workers:     identified(rec.workers),
		descendants: identified(rec.descendants),
		ceiling:     wholeSecondEnd(rec.finishedAtMillis),
	}
	return run, len(run.workers)+len(run.descendants) > 0
}

// identified keeps the processes that have a recorded creation time. A pid alone
// names no process, so a record without creation times reports nothing.
func identified(processes []pi.ProcessIdentity) []pi.ProcessIdentity {
	return slices.DeleteFunc(processes, func(p pi.ProcessIdentity) bool { return p.CreateTime <= 0 })
}

// wholeSecondEnd returns the last millisecond of the second millis falls in. A
// finish line keeps whole seconds, so a survivor can be created after the
// recorded instant and still before the run ended. Zero stays zero.
func wholeSecondEnd(millis int64) int64 {
	if millis == 0 {
		return 0
	}
	return time.UnixMilli(millis).Truncate(time.Second).Add(time.Second - time.Millisecond).UnixMilli()
}

// processIndex is one snapshot of the process table, ready for lookups.
type processIndex struct {
	byGroup map[int][]int
	byPID   map[int]liveProcess
	// unreadable holds the pids whose identity the snapshot could not tell.
	unreadable map[int]bool
	now        int64 // no process in the snapshot was created after this
}

func (r Reader) indexProcesses() (processIndex, error) {
	rows, err := r.procs.Snapshot()
	if err != nil {
		return processIndex{}, err
	}
	table := processIndex{
		byGroup:    make(map[int][]int, len(rows)),
		byPID:      make(map[int]liveProcess, len(rows)),
		unreadable: make(map[int]bool),
		// Taken after the read, which takes time, so that a process started
		// during it does not look as if it came from the future.
		now: r.now().UnixMilli(),
	}
	for _, row := range rows {
		if row.unreadable || !usableCreateTime(row.createTime, table.now) {
			table.unreadable[row.pid] = true
			continue
		}
		table.byGroup[row.pgid] = append(table.byGroup[row.pgid], row.pid)
		table.byPID[row.pid] = row
	}
	return table, nil
}

// survivors returns the live processes of run.
func (t processIndex) survivors(run endedRun) []int {
	var pids []int
	for _, worker := range run.workers {
		pids = append(pids, t.groupMembers(worker, run.ceiling)...)
	}
	// A descendant is one recorded identity, so no age limit applies to it.
	for _, descendant := range run.descendants {
		if row, ok := t.byPID[descendant.PID]; ok && row.createTime == descendant.CreateTime {
			pids = append(pids, descendant.PID)
		}
	}
	slices.Sort(pids)
	return slices.Compact(pids)
}

// groupMembers returns the live members of the process group of worker that the
// run can have started. Those are not older than the worker and not newer than
// ceiling. A worker leads a group numbered by its pid, and its children stay in
// it after they are reparented.
//
// Pid reuse decides whose group that number is now. A holder of the pid that
// leads its own group and is not the worker owns the group, so nothing is
// reported. A holder in another group leaves the old group to the children of
// the worker. With no holder, a process that reused the pid, led a group and
// died cannot be told from the worker. The ceiling narrows that case, and one
// wrong warning remains possible.
func (t processIndex) groupMembers(worker pi.ProcessIdentity, ceiling int64) []int {
	if t.unreadable[worker.PID] || !usableCreateTime(worker.CreateTime, t.now) {
		return nil
	}
	if holder, ok := t.byPID[worker.PID]; ok && holder.pgid == holder.pid && holder.createTime != worker.CreateTime {
		return nil
	}
	var members []int
	for _, pid := range t.byGroup[worker.PID] {
		created := t.byPID[pid].createTime
		if created >= worker.CreateTime && (ceiling == 0 || created <= ceiling) {
			members = append(members, pid)
		}
	}
	return members
}
