package runlog

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"time"
)

// interruptedRecentWindow is how long a run stays ahead of the watermark. A run
// id is allocated before its directory exists, so the directory of a new run may
// still appear, and a watermark past its id would hide it for good.
//
// Known limit: a directory that appears more than an hour after its id was
// allocated is missed. Creating the directory together with the id would remove
// the window.
const interruptedRecentWindow = time.Hour

// UnknownGrace is how long a run that cannot be classified yet may stay so
// before it counts as abandoned. The scan stops waiting for the snapshot of a
// run directory after it.
const UnknownGrace = time.Hour

// Interrupted returns the paths of the runs that did not finish and whose owner
// is gone, oldest first. A marker file in the directory records what it has
// returned, so each run is returned once. When the marker cannot be written the
// paths come with an error. A missing records directory holds no runs.
//
// Each of these accepted limits costs one wrong or missing warning at worst.
//   - A record without a creation time looks alive while any process holds its
//     pid.
//   - A process that exited and is not reaped yet still looks alive.
//   - Two scans at once can lose one marker update.
//   - A run that finishes between the read of its record and the look at its
//     process is returned.
func (r Reader) Interrupted() ([]string, error) {
	entries, err := r.entries()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	scanned := r.loadLedger()
	var interrupted []string
	for _, e := range entries {
		if e.id <= scanned.watermark {
			continue
		}
		switch r.classify(e) {
		case runPending, runRunning:
			scanned.hold()
		case runSettled:
			scanned.pass(e.id)
		case runInterrupted:
			if !scanned.reported[e.id] {
				interrupted = append(interrupted, e.path)
				scanned.report(e.id)
			}
		}
	}
	if err := r.saveLedger(scanned); err != nil {
		return interrupted, fmt.Errorf("write %s: %w", markerFileName, err)
	}
	return interrupted, nil
}

// classify decides the state of a run for the scan. A damaged run is settled, so
// that one broken file never stops the watermark for good.
func (r Reader) classify(e entry) runState {
	if e.file.IsDir() {
		return r.classifyDirectory(e)
	}
	// The writer creates the file and writes the start line right after.
	if info, err := e.file.Info(); err == nil && info.Size() == 0 {
		return runPending
	}
	rec, err := r.readRecord(e.path)
	if err != nil {
		return runSettled
	}
	return r.state(e, rec.finished, rec.pid, rec.createTime)
}

// classifyDirectory reads the snapshot and not the record, because the snapshot
// turns terminal before the finish line is written. The owner creates the
// directory before the snapshot, so a missing or empty snapshot is pending. A
// directory that stays so for UnknownGrace lost its owner in between.
func (r Reader) classifyDirectory(e entry) runState {
	data, err := r.readFile(filepath.Join(e.path, SnapshotFileName))
	if errors.Is(err, fs.ErrNotExist) || (err == nil && len(data) == 0) {
		if info, err := e.file.Info(); err == nil && r.now().Sub(info.ModTime()) > UnknownGrace {
			return runSettled
		}
		return runPending
	}
	if err != nil {
		return runSettled
	}
	var snapshot struct {
		Terminal   bool `json:"terminal"`
		Supervisor struct {
			PID        int   `json:"pid"`
			CreateTime int64 `json:"createTime"`
		} `json:"supervisor"`
	}
	if err := json.Unmarshal(data, &snapshot); err != nil || snapshot.Supervisor.PID <= 0 {
		return runSettled
	}
	return r.state(e, snapshot.Terminal, snapshot.Supervisor.PID, snapshot.Supervisor.CreateTime)
}
