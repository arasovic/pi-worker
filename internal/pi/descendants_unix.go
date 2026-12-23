//go:build darwin || linux

package pi

import (
	"syscall"

	"github.com/shirou/gopsutil/v4/process"
)

// descendantTarget is a process by pid and creation time. A pid alone can be
// reused, so a kill checks both.
type descendantTarget struct {
	pid        int32
	createTime int64
}

// ProcessIdentity names a process by pid and creation time.
type ProcessIdentity struct {
	PID        int
	CreateTime int64
}

// procRow is one process of a table snapshot. The walk works on plain rows so
// that tests can give it cycles and duplicates.
type procRow struct {
	pid        int32
	ppid       int32
	createTime int64
}

// inspectDescendantTargets returns the identities of every live descendant of
// root from one process-table snapshot. It returns nothing when the table
// cannot be read or root's identity no longer matches.
func inspectDescendantTargets(root descendantTarget) []descendantTarget {
	table, err := readProcTable()
	if err != nil {
		return nil
	}
	return buildDescendantTargets(root, table)
}

// readProcTable skips a process whose parent or creation time cannot be read.
func readProcTable() ([]procRow, error) {
	procs, err := process.Processes()
	if err != nil {
		return nil, err
	}
	table := make([]procRow, 0, len(procs))
	for _, p := range procs {
		ppid, err := p.Ppid()
		if err != nil {
			continue // vanishing process; not part of the tree anymore
		}
		created, err := p.CreateTime()
		if err != nil {
			continue // unreadable identity; never kill without one
		}
		table = append(table, procRow{pid: p.Pid, ppid: ppid, createTime: created})
	}
	return table, nil
}

// LiveDescendants returns the live descendants of each root from one snapshot,
// at the root's index. A root that exited or whose pid was reused has none. A
// failed table read returns nil.
func LiveDescendants(roots []ProcessIdentity) [][]ProcessIdentity {
	table, err := readProcTable()
	if err != nil {
		return nil
	}
	return descendantsOfRoots(roots, table)
}

// descendantsOfRoots indexes the table once for all roots.
func descendantsOfRoots(roots []ProcessIdentity, table []procRow) [][]ProcessIdentity {
	idx := newProcIndex(table)
	result := make([][]ProcessIdentity, len(roots))
	for i, root := range roots {
		targets := idx.descendants(descendantTarget{pid: int32(root.PID), createTime: root.CreateTime})
		if len(targets) == 0 {
			continue
		}
		identities := make([]ProcessIdentity, len(targets))
		for j, target := range targets {
			identities[j] = ProcessIdentity{PID: int(target.pid), CreateTime: target.createTime}
		}
		result[i] = identities
	}
	return result
}

// procIndex is the lookup built from one snapshot.
type procIndex struct {
	children map[int32][]int32
	byPID    map[int32]procRow
}

func newProcIndex(table []procRow) procIndex {
	children := make(map[int32][]int32, len(table))
	byPID := make(map[int32]procRow, len(table))
	for _, row := range table {
		children[row.ppid] = append(children[row.ppid], row.pid)
		byPID[row.pid] = row
	}
	return procIndex{children: children, byPID: byPID}
}

// descendants walks breadth first and visits each pid once, so corrupt rows
// cannot loop it. It only goes through parents that are in the snapshot.
func (idx procIndex) descendants(root descendantTarget) []descendantTarget {
	rootRow, ok := idx.byPID[root.pid]
	if !ok || root.pid <= 1 || rootRow.createTime != root.createTime {
		return nil
	}
	var targets []descendantTarget
	seen := map[int32]bool{root.pid: true}
	queue := []int32{root.pid}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if _, ok := idx.byPID[pid]; !ok {
			// Root or an intermediate parent absent from the snapshot:
			// its claimed children cannot be verified as descendants.
			continue
		}
		for _, child := range idx.children[pid] {
			if seen[child] {
				continue
			}
			seen[child] = true
			queue = append(queue, child)
			if row, ok := idx.byPID[child]; ok {
				targets = append(targets, descendantTarget{pid: row.pid, createTime: row.createTime})
			}
		}
	}
	return targets
}

func buildDescendantTargets(root descendantTarget, table []procRow) []descendantTarget {
	return newProcIndex(table).descendants(root)
}

func killDescendantTargets(targets []descendantTarget) {
	for _, target := range targets {
		killDescendantTarget(target)
	}
}

// killDescendantTarget kills only if the pid still has the recorded creation
// time.
func killDescendantTarget(target descendantTarget) {
	p, err := process.NewProcess(target.pid)
	if err != nil {
		return // already gone
	}
	created, err := p.CreateTime()
	if err != nil || created != target.createTime {
		return // pid reused by an unrelated process; do not kill it
	}
	_ = syscall.Kill(int(target.pid), syscall.SIGKILL)
}
