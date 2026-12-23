package runlog

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Reader reads the runs of one records directory. It writes nothing but the
// marker of Interrupted.
type Reader struct {
	dir   string
	procs processTable
	now   func() time.Time
	// beforeOpen runs between the check of a file and its open. A test swaps the
	// file there.
	beforeOpen func()
}

// NewReader returns a Reader of dir that asks this machine about processes and
// time.
func NewReader(dir string) Reader {
	return Reader{dir: dir, procs: newSystemProcesses(), now: time.Now, beforeOpen: func() {}}
}

// entry is one run in the records directory, in either layout: a run directory
// named by its run id, or the older flat <id>.jsonl record.
type entry struct {
	id   string
	path string
	file fs.DirEntry
}

// recordPath is the file that holds the record of the run.
func (e entry) recordPath() string {
	if e.file.IsDir() {
		return filepath.Join(e.path, RecordFileName)
	}
	return e.path
}

// entries lists the runs in id order: os.ReadDir sorts by name and '.' sorts
// before every digit, so the two layouts interleave correctly. Every other entry
// of the directory is left out.
func (r Reader) entries() ([]entry, error) {
	files, err := os.ReadDir(r.dir)
	if err != nil {
		return nil, err
	}
	var entries []entry
	for _, file := range files {
		name := file.Name()
		id, isRecord := strings.CutSuffix(name, ".jsonl")
		if file.IsDir() {
			id = name
			_, err := ParseRunID(name)
			isRecord = err == nil
		}
		if isRecord {
			entries = append(entries, entry{id: id, path: filepath.Join(r.dir, name), file: file})
		}
	}
	return entries, nil
}

// runState is what a reader concludes about one run.
type runState int

const (
	runPending runState = iota // not written yet
	runSettled                 // over, or too damaged to tell
	runRunning
	runInterrupted // not finished, and its owner is gone
)

// state concludes from what could be read of a run. pid and createTime name the
// owner. A run directory is also guarded by its owner lock.
func (r Reader) state(e entry, finished bool, pid int, createTime int64) runState {
	if finished {
		return runSettled
	}
	var alive bool
	if e.file.IsDir() {
		alive = r.ownerAlive(e.path, pid, createTime)
	} else {
		alive = r.processAlive(pid, createTime)
	}
	if alive {
		return runRunning
	}
	return runInterrupted
}
