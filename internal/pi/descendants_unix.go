//go:build darwin || linux

package pi

import (
	"runtime"
	"slices"
	"syscall"
	"time"

	"github.com/shirou/gopsutil/v4/process"
)

// endGrace is how long a descendant has to end after SIGTERM.
const endGrace = time.Second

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

// descendantsOf is LiveDescendants for one root.
func descendantsOf(root ProcessIdentity) []ProcessIdentity {
	table, err := readProcTable()
	if err != nil {
		return nil
	}
	return newProcIndex(table).descendants(root)
}

// endIdentified ends each process that still has its recorded creation time. It
// sends SIGTERM first, because a killed git leaves its lock files behind, and the
// next git command of the user fails on them. What outlives endGrace is killed,
// with everything that it has started since.
func endIdentified(processes []ProcessIdentity) {
	left := signalIdentified(processes, syscall.SIGTERM)
	for deadline := time.Now().Add(endGrace); len(left) > 0; left = signalIdentified(left, 0) {
		if time.Now().After(deadline) {
			for _, started := range LiveDescendants(left) {
				left = append(left, started...)
			}
			signalIdentified(left, syscall.SIGKILL)
			return
		}
		// Pi sends the result of an ended command to the model at once, and the
		// caller is about to stop it.
		time.Sleep(time.Millisecond)
	}
}

// signalIdentified sends sig to each process that still runs and has its recorded
// creation time, and returns those. Signal 0 only finds them.
func signalIdentified(processes []ProcessIdentity, sig syscall.Signal) []ProcessIdentity {
	var found []ProcessIdentity
	for _, target := range processes {
		created, err := createTimeOf(target.PID)
		if err != nil || created != target.CreateTime || isZombie(target.PID) {
			continue
		}
		_ = syscall.Kill(target.PID, sig)
		found = append(found, target)
	}
	return found
}

// isZombie reports whether a process has ended and is only still listed. In a
// container without an init that is what becomes of an orphan. On macOS launchd
// collects it, and gopsutil would have to run ps to tell.
func isZombie(pid int) bool {
	if runtime.GOOS != "linux" {
		return false
	}
	status, err := (&process.Process{Pid: int32(pid)}).Status()
	return err == nil && slices.Contains(status, process.Zombie)
}

func createTimeOf(pid int) (int64, error) {
	p, err := process.NewProcess(int32(pid))
	if err != nil {
		return 0, err
	}
	return p.CreateTime()
}

// procRow is one process of a table snapshot. The walk works on plain rows so
// that tests can give it cycles and duplicates.
type procRow struct {
	ProcessIdentity
	parent int
}

// readProcTable skips a process whose parent or creation time cannot be read.
func readProcTable() ([]procRow, error) {
	procs, err := process.Processes()
	if err != nil {
		return nil, err
	}
	table := make([]procRow, 0, len(procs))
	for _, p := range procs {
		parent, err := p.Ppid()
		if err != nil {
			continue // gone, so no longer part of the tree
		}
		created, err := p.CreateTime()
		if err != nil {
			continue // never kill without an identity
		}
		table = append(table, procRow{ProcessIdentity{PID: int(p.Pid), CreateTime: created}, int(parent)})
	}
	return table, nil
}

// descendantsOfRoots indexes the table once for all roots.
func descendantsOfRoots(roots []ProcessIdentity, table []procRow) [][]ProcessIdentity {
	index := newProcIndex(table)
	result := make([][]ProcessIdentity, len(roots))
	for i, root := range roots {
		result[i] = index.descendants(root)
	}
	return result
}

// procIndex is the lookup built from one snapshot.
type procIndex struct {
	children map[int][]int
	byPID    map[int]ProcessIdentity
}

func newProcIndex(table []procRow) procIndex {
	index := procIndex{
		children: make(map[int][]int, len(table)),
		byPID:    make(map[int]ProcessIdentity, len(table)),
	}
	for _, row := range table {
		index.children[row.parent] = append(index.children[row.parent], row.PID)
		index.byPID[row.PID] = row.ProcessIdentity
	}
	return index
}

// descendants walks breadth first and visits each pid once, so corrupt rows
// cannot loop it.
func (index procIndex) descendants(root ProcessIdentity) []ProcessIdentity {
	if root.PID <= 1 || index.byPID[root.PID] != root {
		return nil
	}
	var found []ProcessIdentity
	seen := map[int]bool{root.PID: true}
	queue := []int{root.PID}
	for len(queue) > 0 {
		parent := queue[0]
		queue = queue[1:]
		for _, child := range index.children[parent] {
			if seen[child] {
				continue
			}
			seen[child] = true
			queue = append(queue, child)
			found = append(found, index.byPID[child])
		}
	}
	return found
}
